// Package pbx ties the store, the config generator and AMI together:
// Apply writes the generated files and reloads only what changed.
package pbx

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/ami"
	"github.com/gorick1/Sip/internal/gen"
	"github.com/gorick1/Sip/internal/media"
	"github.com/gorick1/Sip/internal/store"
)

type PBX struct {
	Store       *store.Store
	AMI         *ami.Client
	Media       *media.Converter
	AsteriskDir string
	Paths       gen.Paths
	mu          sync.Mutex // one apply at a time

	watchOnce sync.Once
	watchMu   sync.Mutex
	watching  map[string]chan string // AI check channel -> OriginateResponse reason
}

type ApplyResult struct {
	Changed  []string `json:"changed"`
	Reloaded []string `json:"reloaded"`
	Warning  string   `json:"warning,omitempty"`
	// Restarting is set when SIP transports changed: Asterisk cannot reload
	// those, so a graceful restart ("when convenient") was requested.
	Restarting bool `json:"restarting,omitempty"`
}

// transportBlocks returns each [name] section whose body has
// type=transport, keyed by name, from a pjsip config.
func transportBlocks(conf string) map[string]string {
	out := map[string]string{}
	var name string
	var body strings.Builder
	flush := func() {
		if name != "" && strings.Contains(body.String(), "\ntype=transport\n") {
			out[name] = body.String()
		}
	}
	for _, line := range strings.Split(conf, "\n") {
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			flush()
			name = line
			body.Reset()
			body.WriteString("\n")
			continue
		}
		body.WriteString(line + "\n")
	}
	flush()
	return out
}

// transportsChanged reports whether an existing transport was modified or
// removed (adding a new one is picked up by a reload).
func transportsChanged(oldConf, newConf string) bool {
	o, n := transportBlocks(oldConf), transportBlocks(newConf)
	for k, v := range o {
		if n[k] != v {
			return true
		}
	}
	return false
}

func (p *PBX) Apply(ctx context.Context) (*ApplyResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.Store.Snapshot()
	files, err := gen.Render(st, p.Paths)
	if err != nil {
		return nil, err
	}
	if err := p.Media.SyncMOH(st.MOHClasses); err != nil {
		return nil, fmt.Errorf("hold music folders: %w", err)
	}
	res := &ApplyResult{}
	needRestart := false
	for _, f := range gen.Owned {
		content := []byte(files[f.Name])
		path := filepath.Join(p.AsteriskDir, f.Name)
		old, err := os.ReadFile(path)
		if err == nil && bytes.Equal(old, content) {
			continue
		}
		if err == nil && strings.HasSuffix(f.Name, "pjsip.conf") && transportsChanged(string(old), string(content)) {
			needRestart = true
		}
		if err := store.WriteFileAtomic(path, content, 0o640); err != nil {
			return nil, fmt.Errorf("write %s: %w", f.Name, err)
		}
		res.Changed = append(res.Changed, f.Name)
	}
	if p.AMI.Connected() {
		for _, f := range gen.Owned {
			for _, c := range res.Changed {
				if c == f.Name {
					if _, err := p.AMI.Command(ctx, f.Reload); err != nil {
						res.Warning = "reload failed: " + err.Error()
					} else {
						res.Reloaded = append(res.Reloaded, f.Reload)
					}
				}
			}
		}
		if needRestart {
			// Waits for active calls to end, then restarts.
			// With no calls up Asterisk restarts at once and drops the AMI
			// connection before replying, so a lost connection means success.
			_, err := p.AMI.Command(ctx, "core restart when convenient")
			for i := 0; err != nil && i < 30 && p.AMI.Connected(); i++ {
				time.Sleep(100 * time.Millisecond) // let the client notice the drop
			}
			if err != nil && p.AMI.Connected() {
				res.Warning = "SIP network settings changed but Asterisk could not be restarted: " + err.Error() + ". Restart Asterisk to apply them."
			} else {
				res.Restarting = true
				res.Warning = "SIP network settings changed: Asterisk will restart as soon as no calls are active (phones re-register within a minute)."
			}
		}
	} else if len(res.Changed) > 0 {
		res.Warning = "Asterisk is not connected; files were written and will load when it starts"
	}
	now := time.Now()
	err = p.Store.Update(false, func(s *store.State) error {
		s.Dirty = false
		s.AppliedAt = &now
		return nil
	})
	return res, err
}

// MarkStale sets "changes waiting" when the files on disk differ from what
// Apply would write now, so a box updated to a version that generates
// something new is offered an Apply. It never applies anything. A box that was
// never applied is left alone: it has no files to compare.
func (p *PBX) MarkStale() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.Store.Snapshot()
	if st.Dirty || st.AppliedAt == nil {
		return nil
	}
	files, err := gen.Render(st, p.Paths)
	if err != nil {
		return err
	}
	stale := false
	var readErr error
	for _, f := range gen.Owned {
		old, err := os.ReadFile(filepath.Join(p.AsteriskDir, f.Name))
		switch {
		case errors.Is(err, os.ErrNotExist) || (err == nil && !bytes.Equal(old, []byte(files[f.Name]))):
			stale = true
		case err != nil && readErr == nil:
			readErr = err
		}
	}
	// One stale file is enough to ask for Apply, even if another can't be read.
	if stale {
		if err := p.Store.Update(true, func(*store.State) error { return nil }); err != nil {
			return err
		}
	}
	return readErr
}

// Contact is a registered device as Asterisk sees it.
type Contact struct {
	Endpoint  string `json:"endpoint"`
	URI       string `json:"uri"`
	Status    string `json:"status"`
	RTT       string `json:"rtt_ms"`
	UserAgent string `json:"user_agent"`
	IP        string `json:"ip"`
	// Reg changes each time the phone registers. Blank if Asterisk didn't say.
	Reg string `json:"-"`
}

func (p *PBX) Contacts(ctx context.Context) ([]Contact, error) {
	evs, err := p.AMI.List(ctx, "PJSIPShowContacts", nil)
	if err != nil {
		return nil, err
	}
	var out []Contact
	for _, e := range evs {
		if e["Event"] != "ContactList" {
			continue
		}
		c := Contact{Endpoint: e["Endpoint"], URI: e["Uri"], Status: e["Status"], UserAgent: e["UserAgent"], IP: e["ViaAddress"]}
		c.Reg = strings.Trim(cmp.Or(e["CallID"], e["CallId"])+" "+cmp.Or(e["RegExpire"], e["ExpirationTime"]), " ")
		if rtt := e["RoundtripUsec"]; rtt != "" && rtt != "N/A" && len(rtt) > 3 {
			c.RTT = rtt[:len(rtt)-3]
		}
		if c.IP == "" {
			c.IP = hostFromURI(c.URI)
		} else if i := strings.LastIndex(c.IP, ":"); i > 0 && !strings.Contains(c.IP[:i], ":") {
			c.IP = c.IP[:i]
		}
		out = append(out, c)
	}
	return out, nil
}

// Registrations lists outbound trunk registrations.
func (p *PBX) Registrations(ctx context.Context) (map[string]string, error) {
	evs, err := p.AMI.List(ctx, "PJSIPShowRegistrationsOutbound", nil)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, e := range evs {
		if e["Event"] == "OutboundRegistrationDetail" {
			out[strings.TrimSuffix(e["ObjectName"], "-reg")] = e["Status"]
		}
	}
	return out, nil
}

func hostFromURI(u string) string {
	u = strings.TrimPrefix(strings.TrimPrefix(u, "sips:"), "sip:")
	if i := strings.Index(u, "@"); i >= 0 {
		u = u[i+1:]
	}
	if i := strings.IndexAny(u, ";>"); i >= 0 {
		u = u[:i]
	}
	if i := strings.LastIndex(u, ":"); i >= 0 && !strings.Contains(u[:i], ":") {
		u = u[:i]
	}
	return u
}

// CheckSync asks a phone registered on extension number to re-fetch its config.
func (p *PBX) CheckSync(ctx context.Context, extNumber, vendor string) error {
	if !store.ValidExtNum(extNumber) {
		return errors.New("bad extension")
	}
	event := "check-sync"
	if vendor == "yealink" {
		event = "check-sync;reboot=true"
	}
	m, err := p.AMI.Action(ctx, "PJSIPNotify", ami.Message{"Endpoint": extNumber, "Variable": "Event=" + event})
	if err != nil {
		return err
	}
	if m["Response"] != "Success" {
		return fmt.Errorf("notify failed: %s", m["Message"])
	}
	return nil
}

// Originate places a call to extension number and connects it to the AGI
// script at agiPath (e.g. "deliver,<id>").
// With intercom, the call goes through sipdeck-wakeup-ic so the phone is
// told to answer by itself on its speaker.
func (p *PBX) OriginateAGI(ctx context.Context, extNumber, agiArgs, callerName string, ringSeconds int, intercom bool) error {
	if !store.ValidExtNum(extNumber) {
		return errors.New("bad extension")
	}
	channel := "PJSIP/" + extNumber
	if intercom {
		channel = "Local/" + extNumber + "@sipdeck-wakeup-ic/n"
	}
	m, err := p.AMI.Action(ctx, "Originate", ami.Message{
		"Channel":     channel,
		"Application": "AGI",
		"Data":        "agi://" + p.Paths.AGIAddr + "/" + agiArgs,
		"Timeout":     fmt.Sprint(ringSeconds * 1000),
		"CallerID":    fmt.Sprintf("%q <*62>", callerName),
		"Async":       "true",
	})
	if err != nil {
		return err
	}
	if m["Response"] != "Success" {
		return fmt.Errorf("originate failed: %s", m["Message"])
	}
	return nil
}

func (p *PBX) VoicemailRefresh(ctx context.Context, mailbox string) {
	if !store.ValidExtNum(mailbox) || !p.AMI.Connected() {
		return
	}
	p.AMI.Action(ctx, "VoicemailRefresh", ami.Message{"Context": "sipdeck", "Mailbox": mailbox})
}

// PageAnnounce plays a recording through a page group's speakers. The Local
// channel runs the group's dialplan with SIPDECK_ANNOUNCE set; the other half
// waits a little longer than the recording, then hangs up, which ends the page.
func (p *PBX) PageAnnounce(ctx context.Context, groupID, soundPath string, seconds float64) error {
	if !store.ValidID(groupID) || !reSoundPath.MatchString(soundPath) {
		return errors.New("bad page request")
	}
	wait := int(seconds) + 6
	if wait > 600 {
		wait = 600
	}
	m, err := p.AMI.Action(ctx, "Originate", ami.Message{
		"Channel":     "Local/s@sipdeck-page-" + groupID,
		"Application": "Wait",
		"Data":        fmt.Sprint(wait),
		"Timeout":     "30000",
		"CallerID":    `"SipDeck" <page>`,
		"Variable":    "SIPDECK_ANNOUNCE=" + soundPath,
		"Async":       "true",
	})
	if err != nil {
		return err
	}
	if m["Response"] != "Success" {
		return fmt.Errorf("page failed: %s", m["Message"])
	}
	return nil
}

// AnnounceExtension rings one extension and plays a recording when it is
// answered, once. The other half waits a little longer than the recording.
func (p *PBX) AnnounceExtension(ctx context.Context, extNumber, soundPath string) error {
	if !store.ValidExtNum(extNumber) || !reSoundPath.MatchString(soundPath) {
		return errors.New("bad announcement")
	}
	m, err := p.AMI.Action(ctx, "Originate", ami.Message{
		"Channel":     "PJSIP/" + extNumber,
		"Application": "Playback",
		"Data":        soundPath,
		"Timeout":     "30000",
		"CallerID":    `"SipDeck" <page>`,
		"Async":       "true",
	})
	if err != nil {
		return err
	}
	if m["Response"] != "Success" {
		return fmt.Errorf("ring failed: %s", m["Message"])
	}
	return nil
}

var reUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// OriginateDoor rings a doorbell's phones. When someone answers, the Local
// channel's other half runs AudioSocket, which hands SipDeck the call audio.
func (p *PBX) OriginateDoor(ctx context.Context, doorID, uuid, callerName, number string, ringSeconds int, picURL string) error {
	if !store.ValidID(doorID) || !reUUID.MatchString(uuid) || !store.ValidExtNum(number) || !reCallerName.MatchString(callerName) ||
		(picURL != "" && !reDoorPic.MatchString(picURL)) {
		return errors.New("bad doorbell request")
	}
	msg := ami.Message{
		"Channel":     "Local/s@sipdeck-door-" + doorID + "/n",
		"Application": "AudioSocket",
		"Data":        uuid + "," + p.Paths.AudioAddr,
		"Timeout":     fmt.Sprint((ringSeconds + 5) * 1000),
		"CallerID":    fmt.Sprintf("%q <%s>", callerName, number),
		"Async":       "true",
	}
	if picURL != "" {
		// Inherited by the phones' channels; sipdeck-doorpic turns it into
		// a Call-Info header so colour-screen phones show the visitor.
		msg["Variable"] = "__SIPDECK_DOORPIC=" + picURL
	}
	m, err := p.AMI.Action(ctx, "Originate", msg)
	if err != nil {
		return err
	}
	if m["Response"] != "Success" {
		return fmt.Errorf("couldn't ring the phones: %s", m["Message"])
	}
	return nil
}

var reLoopAddr = regexp.MustCompile(`^127\.0\.0\.1:[0-9]{1,5}$|^\[::1\]:[0-9]{1,5}$`)

// OriginateMusic plays Music Assistant through a page group: the Local
// channel pages the phones and its other half runs AudioSocket, through
// which SipDeck sends the music. SIPDECK_MUSIC keeps the phones' microphones
// out of it, also in a two-way group.
func (p *PBX) OriginateMusic(ctx context.Context, groupID, uuid, addr string) error {
	if !store.ValidID(groupID) || !reUUID.MatchString(uuid) || !reLoopAddr.MatchString(addr) {
		return errors.New("bad music request")
	}
	m, err := p.AMI.Action(ctx, "Originate", ami.Message{
		"Channel":     "Local/s@sipdeck-page-" + groupID + "/n",
		"Application": "AudioSocket",
		"Data":        uuid + "," + addr,
		"Timeout":     "30000",
		"CallerID":    `"Music" <music>`,
		"Variable":    "SIPDECK_MUSIC=1",
		"Async":       "true",
	})
	if err != nil {
		return err
	}
	if m["Response"] != "Success" {
		return fmt.Errorf("couldn't page the phones: %s", m["Message"])
	}
	return nil
}

var reCallerName = regexp.MustCompile(`^[A-Za-z0-9 ._'&-]{1,40}$`)

// reDoorPic is a ring picture address on the provisioning server.
var reDoorPic = regexp.MustCompile(`^http://[A-Za-z0-9.-]{1,253}(:[0-9]{1,5})?/door/pic/[a-f0-9]{32}\.jpg$`)

var reSoundPath = regexp.MustCompile(`^/[A-Za-z0-9/_.-]{1,200}$`)

var reDBFamily = regexp.MustCompile(`^SIPDECK_[A-Z]{2,12}$`)

// DBFamily returns the keys and values of one AstDB family (e.g. which
// extensions have follow-me or DND switched on).
func (p *PBX) DBFamily(ctx context.Context, family string) (map[string]string, error) {
	if !reDBFamily.MatchString(family) {
		return nil, errors.New("bad family")
	}
	out, err := p.AMI.Command(ctx, "database show "+family)
	if err != nil {
		return nil, err
	}
	vals := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if rest, ok := strings.CutPrefix(k, "/"+family+"/"); ok && store.ValidExtNum(rest) {
			vals[rest] = strings.TrimSpace(v)
		}
	}
	return vals, nil
}

// DBSet sets (on) or deletes (off) family/ext in AstDB.
func (p *PBX) DBSet(ctx context.Context, family, ext string, on bool) error {
	if !reDBFamily.MatchString(family) || !store.ValidExtNum(ext) {
		return errors.New("bad key")
	}
	var m ami.Message
	var err error
	if on {
		m, err = p.AMI.Action(ctx, "DBPut", ami.Message{"Family": family, "Key": ext, "Val": "1"})
	} else {
		m, err = p.AMI.Action(ctx, "DBDel", ami.Message{"Family": family, "Key": ext})
		if err == nil && m["Response"] != "Success" {
			return nil // already off
		}
	}
	if err != nil {
		return err
	}
	if m["Response"] != "Success" {
		return fmt.Errorf("database: %s", m["Message"])
	}
	return nil
}

// ContactUp reports whether a PJSIP contact status means the phone is online.
func ContactUp(status string) bool {
	s := strings.ToLower(status)
	return strings.Contains(s, "avail") && !strings.Contains(s, "unavail") || strings.Contains(s, "reachable") && !strings.Contains(s, "unreachable") ||
		s == "created" || s == "unknown"
}

// onOriginate passes the result of a CheckAssistant call to whoever waits for it.
func (p *PBX) onOriginate(m ami.Message) {
	if m["Event"] != "OriginateResponse" {
		return
	}
	p.watchMu.Lock()
	defer p.watchMu.Unlock()
	for ch, w := range p.watching {
		_, line, _ := strings.Cut(ch, "@")
		if m["Channel"] == ch || strings.HasPrefix(m["Channel"], "PJSIP/"+line+"-") {
			select {
			case w <- m["Reason"]:
			default:
			}
		}
	}
}

// CheckAssistant places a short test call to an assistant's AI over its own
// line and says whether it answered. A call that isn't answered says why in
// plain words.
func (p *PBX) CheckAssistant(ctx context.Context, trunkID, agent string) (answered bool, reason string, err error) {
	if !store.ValidID(trunkID) || !store.ValidAgent(agent) {
		return false, "", errors.New("bad assistant")
	}
	p.watchOnce.Do(func() {
		p.watching = map[string]chan string{}
		p.AMI.Subscribe(p.onOriginate)
	})
	ch := "PJSIP/" + agent + "@" + gen.TrunkName(trunkID)
	w := make(chan string, 1)
	p.watchMu.Lock()
	p.watching[ch] = w
	p.watchMu.Unlock()
	defer func() {
		p.watchMu.Lock()
		delete(p.watching, ch)
		p.watchMu.Unlock()
	}()
	m, err := p.AMI.Action(ctx, "Originate", ami.Message{
		"Channel":     ch,
		"Application": "Wait",
		"Data":        "3",
		"Timeout":     "15000",
		"CallerID":    `"SipDeck check" <0>`,
	})
	if err != nil {
		return false, "", err
	}
	if m["Response"] == "Success" {
		return true, "", nil
	}
	code := ""
	select {
	case code = <-w:
	case <-time.After(2 * time.Second):
	case <-ctx.Done():
	}
	if code == "" {
		code = m["Reason"]
	}
	switch code {
	case "3":
		return false, "no answer", nil
	case "5":
		return false, "busy", nil
	case "8":
		return false, "couldn't reach it", nil
	}
	return false, "it refused the call", nil
}
