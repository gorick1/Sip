package freepbx

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
)

// ErrNotBackup is returned for a file that isn't a FreePBX backup.
var ErrNotBackup = errors.New("This isn't a FreePBX backup (.tar.gz or .tgz)")

var errTooBig = errors.New("the backup is bigger than SipDeck will read")

// limitReader stops with errTooBig once its budget is spent.
type limitReader struct {
	r    io.Reader
	left int64
	err  error // what to return when the budget is spent
}

var errFileCap = errors.New("a file in the backup is bigger than SipDeck will read")

func (l *limitReader) Read(p []byte) (int, error) {
	if l.left <= 0 {
		if l.err != nil {
			return 0, l.err
		}
		return 0, errTooBig
	}
	if int64(len(p)) > l.left {
		p = p[:l.left]
	}
	n, err := l.r.Read(p)
	l.left -= int64(n)
	return n, err
}

// Modules whose settings SipDeck reads. Others are only counted.
var readModules = map[string]bool{"core": true, "voicemail": true, "ringgroups": true, "paging": true, "contactmanager": true}

// maxModuleFiles bounds how many modulejson files are looked at.
const maxModuleFiles = 400

// maxSQLFiles bounds how many dumps are read.
const maxSQLFiles = 4

// SQL tables read, with their row caps. A cap is the largest number of rows a
// list could need, plus one so going over is noticed.
var sqlTables = map[string]sqlWant{
	"users":                   {cap: CapExtensions + 1},
	"devices":                 {cap: CapExtensions + 1},
	"ringgroups":              {cap: CapRingGroups + 1},
	"paging_groups":           {cap: (CapPageGroups + 1) * 64},
	"paging_config":           {cap: CapPageGroups + 1},
	"incoming":                {cap: CapDIDs + 1},
	"trunks":                  {cap: CapTrunks + 1},
	"pjsip":                   {cap: (CapTrunks + 1) * 80},
	"sip":                     {cap: (CapTrunks + 1) * 80, keep: func(r map[string]string) bool { return strings.HasPrefix(r["id"], "tr-") }},
	"outbound_routes":         {cap: CapRoutes + 1},
	"outbound_route_patterns": {cap: (CapRoutes + 1) * 32},
	"outbound_route_trunks":   {cap: (CapRoutes + 1) * 8},
	"outbound_route_sequence": {cap: CapRoutes + 1},
	"featurecodes":            {cap: CapFeatures + 1},
	"admin":                   {cap: 200},
}

// Tables whose rows are only counted, to name what SipDeck doesn't read.
var countedTables = map[string]string{
	"ivr_details": "Ivr", "timeconditions": "Timeconditions", "miscdests": "Miscdests", "findmefollow": "Findmefollow",
	"queues_config": "Queues", "announcement": "Announcement", "recordings": "Recordings", "conferences": "Conferences",
	"daynight": "Daynight", "disa": "Disa", "setcid": "Setcid", "callback": "Callback", "parkinglot": "Parking",
	"directory_details": "Directory", "vmblast": "Vmblast", "customcontexts": "Customcontexts",
}

type pending struct {
	core, voicemail, ringgroups, paging, contacts json.RawMessage
	coreSeen                                      bool
	sqls                                          []*sqlResult
	meta                                          json.RawMessage
	others                                        map[string]int
	found                                         bool // anything recognised at all
}

// Read parses a FreePBX backup as it streams in. Nothing is written to disk.
// It always reads r to the end it needs and never keeps more than the limits
// allow; a damaged or oversized archive gives what could be read, with
// Problems saying so, or an error when nothing could be.
func Read(r io.Reader) (*Found, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	if m, err := br.Peek(2); err != nil || m[0] != 0x1f || m[1] != 0x8b {
		return nil, ErrNotBackup
	}
	gz, err := gzip.NewReader(br)
	if err != nil {
		return nil, ErrNotBackup
	}
	defer gz.Close()
	lim := &limitReader{r: gz, left: maxTotal}
	tr := tar.NewReader(lim)
	f := &Found{}
	p := &pending{others: map[string]int{}}
	skipped, sqlFiles, mods := 0, 0, 0
	seen := map[string]bool{}
	var readErr error
	for {
		hdr, err := tr.Next()
		if err != nil {
			if err != io.EOF {
				readErr = err
			}
			break
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			skipped++
			continue
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue // folders and special files hold nothing
		}
		name, ok := cleanName(hdr.Name)
		if !ok {
			skipped++
			continue
		}
		base := path.Base(name)
		parent := path.Base(path.Dir(name))
		depth := strings.Count(name, "/")
		switch {
		case base == "metadata.json" && depth <= 1:
			if b, ok := readCapped(tr, maxJSON, f, name); ok && p.meta == nil {
				p.meta = b
				p.found = true
			}
		case parent == "modulejson" && depth <= 2 && strings.HasSuffix(base, ".json"):
			mod := strings.TrimSuffix(base, ".json")
			key := strings.ToLower(mod)
			if seen[key] {
				continue
			}
			seen[key] = true
			if mods++; mods > maxModuleFiles {
				continue
			}
			b, ok := readCapped(tr, maxJSON, f, "The "+safeText(mod)+" part")
			if !ok {
				continue
			}
			p.found = true
			switch key {
			case "core":
				p.core, p.coreSeen = b, true
			case "voicemail":
				p.voicemail = b
			case "ringgroups":
				p.ringgroups = b
			case "paging":
				p.paging = b
			case "contactmanager":
				p.contacts = b
			default:
				if n := countItems(b); n > 0 {
					p.others[safeModule(mod)] += n
				}
			}
		case base == "Devices.sql" || (strings.HasPrefix(base, "mysql-") && strings.HasSuffix(base, ".sql")):
			if sqlFiles++; sqlFiles > maxSQLFiles {
				continue
			}
			sr := &limitReader{r: tr, left: maxSQL, err: errFileCap}
			res, err := parseSQL(sr, sqlTables, countedSet())
			if res != nil {
				p.sqls = append(p.sqls, res)
				p.found = true
			}
			switch {
			case errors.Is(err, errFileCap):
				f.Problems = append(f.Problems, "A database dump in the backup was larger than "+strconv.FormatInt(maxSQL>>20, 10)+" MiB, so only the start of it was read.")
			case err != nil:
				readErr = err
			}
			if strings.HasPrefix(base, "mysql-") {
				f.Legacy = true
			}
		}
		if readErr != nil {
			break
		}
	}
	if skipped > 0 {
		f.Problems = append(f.Problems, fmt.Sprintf("%d entries in the backup were ignored: links, or names that point outside the backup.", skipped))
	}
	if readErr != nil {
		if errors.Is(readErr, errTooBig) {
			f.Problems = append(f.Problems, "The backup is larger than SipDeck will read, so it stopped partway. What was read before that is shown.")
		} else if !p.found {
			return nil, ErrNotBackup
		} else {
			f.Problems = append(f.Problems, "The file ends early or is damaged, so only part of it could be read.")
		}
	}
	if !p.found {
		return nil, errors.New("There's nothing SipDeck can read in this file. Make the backup in FreePBX with every module ticked, and try again.")
	}
	if p.meta != nil {
		f.Legacy = false
	}
	assemble(f, p)
	return f, nil
}

func countedSet() map[string]bool {
	m := map[string]bool{}
	for k := range countedTables {
		m[k] = true
	}
	return m
}

// cleanName turns a tar entry name into a safe relative path, or says it isn't.
func cleanName(n string) (string, bool) {
	for strings.HasPrefix(n, "./") {
		n = n[2:]
	}
	if n == "" || strings.HasPrefix(n, "/") || strings.Contains(n, "\\") || strings.ContainsRune(n, 0) {
		return "", false
	}
	for _, part := range strings.Split(n, "/") {
		if part == ".." {
			return "", false
		}
	}
	return strings.TrimSuffix(n, "/"), true
}

// readCapped reads up to max bytes of one entry. A longer one is skipped, with a note.
func readCapped(r io.Reader, max int64, f *Found, what string) ([]byte, bool) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil && !errors.Is(err, errTooBig) {
		// A damaged file: let the caller's next read report it.
		return nil, false
	}
	if errors.Is(err, errTooBig) {
		return nil, false
	}
	if int64(len(b)) > max {
		f.Problems = append(f.Problems, fmt.Sprintf("%s of the backup is larger than %d MiB, so it was skipped.", what, max>>20))
		return nil, false
	}
	return b, true
}

func safeText(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= ' ' && r < 0x7f && b.Len() < 40 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func safeModule(s string) string {
	s = safeText(s)
	if s == "" {
		return "Unknown"
	}
	return s
}

// countItems counts the list items in a module's settings.
func countItems(b []byte) int {
	var doc struct {
		Configs json.RawMessage `json:"configs"`
	}
	if json.Unmarshal(b, &doc) != nil {
		return 0
	}
	n := 0
	var walk func(raw json.RawMessage, depth int)
	walk = func(raw json.RawMessage, depth int) {
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 {
			return
		}
		switch raw[0] {
		case '[':
			var l []json.RawMessage
			if json.Unmarshal(raw, &l) == nil {
				n += len(l)
			}
		case '{':
			if depth > 1 {
				return
			}
			var m map[string]json.RawMessage
			if json.Unmarshal(raw, &m) == nil {
				for _, v := range m {
					walk(v, depth+1)
				}
			}
		}
	}
	walk(doc.Configs, 0)
	return n
}

// ---- tolerant JSON ----

// flex is text that FreePBX may store as a string, number or flag. Anything
// else (a list, an object) reads as empty.
type flex string

func (f *flex) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || b[0] == '[' || b[0] == '{' || string(b) == "null" {
		*f = ""
		return nil
	}
	if b[0] == '"' {
		var s string
		if json.Unmarshal(b, &s) != nil {
			*f = ""
			return nil
		}
		*f = flex(strings.TrimSpace(s))
		return nil
	}
	*f = flex(strings.TrimSpace(string(b))) // number, true, false
	return nil
}

func (f flex) s() string { return string(f) }
func (f flex) int() int {
	n, err := strconv.Atoi(strings.TrimSpace(string(f)))
	if err != nil {
		return 0
	}
	return n
}

// on reads a FreePBX flag: on, yes, 1, true.
func (f flex) on() bool {
	switch strings.ToLower(string(f)) {
	case "on", "yes", "1", "true", "y", "enabled":
		return true
	}
	return false
}

// listAt finds the list under key in raw, which may be the list itself or an
// object holding it. A missing key is an empty list.
func listAt(raw json.RawMessage, key string) (json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	switch raw[0] {
	case '[':
		return raw, nil
	case '{':
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		return m[key], nil
	}
	return nil, errors.New("not a list")
}

// rowsOf decodes each element of a list into T. Elements that don't fit are
// counted, not fatal.
func rowsOf[T any](raw json.RawMessage) (out []T, bad int, err error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, 0, nil
	}
	if raw[0] != '[' {
		return nil, 0, errors.New("not a list")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return nil, 0, err
	}
	n := 0
	for dec.More() {
		var it json.RawMessage
		if err := dec.Decode(&it); err != nil {
			return nil, 0, err
		}
		n++
		// Only as many as any list could use are looked at; the rest are
		// counted as unreadable so a list of millions costs no memory.
		if n > maxRows {
			bad++
			continue
		}
		var v T
		if json.Unmarshal(it, &v) != nil {
			bad++
			continue
		}
		out = append(out, v)
	}
	if _, err := dec.Token(); err != nil {
		return nil, 0, err
	}
	return out, bad, nil
}

// maxRows is how many elements of one list are decoded: the largest cap plus
// room for duplicates and unusable rows.
const maxRows = 2 * CapContacts

// maxDropped is how many can't-come-over rows a backup keeps by name; the
// rest are counted by kind.
const maxDropped = 500

// ---- assembling ----

type builder struct {
	f *Found
}

func (b *builder) drop(id, kind, number, name, why string) {
	if len(b.f.Dropped) >= maxDropped {
		if b.f.MoreDropped == nil {
			b.f.MoreDropped = map[string]int{}
		}
		b.f.MoreDropped[kind]++
		return
	}
	b.f.Dropped = append(b.f.Dropped, Item{ID: id, Kind: kind, Number: number, Name: name, State: "cant", Why: why})
}

func (b *builder) problem(format string, a ...any) {
	b.f.Problems = append(b.f.Problems, fmt.Sprintf(format, a...))
}

func clip(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if len([]rune(s)) > n {
		s = string([]rune(s)[:n])
	}
	return s
}

func assemble(f *Found, p *pending) {
	b := &builder{f: f}
	f.Version = versionOf(p.meta)
	vm := &vmInfo{}
	if p.core != nil || p.coreSeen {
		b.readCore(p.core)
	}
	if len(p.sqls) > 0 {
		b.readSQL(p.sqls)
	}
	if p.voicemail != nil {
		b.readVoicemail(p.voicemail, vm)
	}
	if p.ringgroups != nil {
		b.readRingGroups(p.ringgroups)
	}
	if p.paging != nil {
		b.readPaging(p.paging)
	}
	if p.contacts != nil {
		b.readContacts(p.contacts)
	}
	b.mergeVoicemail(vm)
	for m, n := range p.others {
		f.Other = append(f.Other, Part{Module: m, Count: n})
	}
	for _, s := range p.sqls {
		for t, mod := range countedTables {
			if n := s.Counts[t]; n > 0 {
				f.Other = append(f.Other, Part{Module: mod, Count: n})
			}
		}
	}
	sort.Slice(f.Other, func(i, j int) bool { return f.Other[i].Module < f.Other[j].Module })
	if f.Legacy {
		b.problem("This is an older FreePBX backup. It keeps voicemail PINs in a file SipDeck doesn't read, so people with voicemail get a new PIN.")
	}
}

// versionOf reads the FreePBX version out of metadata.json, trimmed to
// something safe to show.
func versionOf(meta json.RawMessage) string {
	if meta == nil {
		return ""
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(meta, &m) != nil {
		return ""
	}
	str := func(k string) string {
		var v flex
		if raw, ok := m[k]; ok {
			json.Unmarshal(raw, &v)
		}
		return v.s()
	}
	v := str("pbx_version")
	if v == "" {
		v = str("freepbx_version")
	}
	if v == "" {
		if mods, _, err := rowsOf[struct{ Module, Version flex }](m["modules"]); err == nil {
			for _, x := range mods {
				if strings.EqualFold(x.Module.s(), "framework") {
					v = x.Version.s()
				}
			}
		}
	}
	if v == "" {
		v = str("version")
	}
	return CleanVersion(v)
}

// CleanVersion keeps the characters of a version number, at most 32.
func CleanVersion(v string) string {
	var out []rune
	for _, r := range v {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '.' || r == '+' || r == '-' {
			out = append(out, r)
		}
		if len(out) >= 32 {
			break
		}
	}
	return string(out)
}

// Tested reports whether SipDeck has been checked against a real backup of this version.
func Tested(version string) bool {
	for _, v := range testedVersions {
		if v == version {
			return true
		}
	}
	return false
}

// ---- Core ----

type coreUser struct{ Extension, Name, Voicemail flex }
type coreTrunk struct {
	Trunkid, Name, Tech, Outcid, Channelid, Disabled flex
}
type techRow struct{ ID, Keyword, Data flex }
type corePattern struct {
	Prefix flex `json:"match_pattern_prefix"`
	Pass   flex `json:"match_pattern_pass"`
	CID    flex `json:"match_cid"`
	Prep   flex `json:"prepend_digits"`
}
type coreRoute struct {
	Name     flex            `json:"name"`
	Patterns json.RawMessage `json:"patterns"`
	Trunks   json.RawMessage `json:"trunks"`
}
type coreDID struct {
	Extension   flex `json:"extension"`
	CIDNum      flex `json:"cidnum"`
	Description flex `json:"description"`
	Destination flex `json:"destination"`
}

func (b *builder) readCore(raw []byte) {
	var doc struct {
		Configs map[string]json.RawMessage `json:"configs"`
	}
	if raw == nil || json.Unmarshal(raw, &doc) != nil {
		b.problem("The Core part of the backup isn't in a shape SipDeck knows, so people, phone lines and call rules couldn't be read.")
		return
	}
	cfg := doc.Configs
	// people
	if l, err := listAt(cfg["Users"], "users"); err != nil {
		b.problem("The list of people in the backup is in a shape SipDeck doesn't know, so it was skipped.")
	} else if rows, bad, err := rowsOf[coreUser](l); err != nil {
		b.problem("The list of people in the backup is in a shape SipDeck doesn't know, so it was skipped.")
	} else {
		if bad > 0 {
			b.problem("%d people in the backup couldn't be read.", bad)
		}
		for _, r := range rows {
			b.addUser(User{Number: r.Extension.s(), Name: clip(r.Name.s(), 80),
				Voicemail: r.Voicemail.s() != "" && !strings.EqualFold(r.Voicemail.s(), "novm")})
		}
	}
	b.readTrunks(cfg["Trunks"])
	b.readRoutes(cfg["Routing"])
	// incoming
	if l, err := listAt(cfg["Did"], "did"); err != nil {
		b.problem("The incoming call rules in the backup are in a shape SipDeck doesn't know, so they were skipped.")
	} else if rows, bad, err := rowsOf[coreDID](l); err != nil {
		b.problem("The incoming call rules in the backup are in a shape SipDeck doesn't know, so they were skipped.")
	} else {
		if bad > 0 {
			b.problem("%d incoming call rules in the backup couldn't be read.", bad)
		}
		for _, r := range rows {
			b.addDID(DID{Number: r.Extension.s(), CIDNum: r.CIDNum.s(), Name: clip(r.Description.s(), 80), Dest: r.Destination.s()})
		}
	}
	b.readFeatures(cfg["features"])
}

func (b *builder) addUser(u User) {
	u.Number = strings.TrimSpace(u.Number)
	if u.Number == "" {
		b.drop("", "user", "", u.Name, "It has no extension number.")
		return
	}
	for _, x := range b.f.Users {
		if x.Number == u.Number {
			b.drop("", "user", u.Number, u.Name, "Extension "+clip(u.Number, 20)+" is listed twice in the backup. The first one is used.")
			return
		}
	}
	if len(b.f.Users) >= CapExtensions {
		b.drop("", "user", u.Number, u.Name, "Too many in one backup (SipDeck reads "+strconv.Itoa(CapExtensions)+" people).")
		return
	}
	u.Number = clip(u.Number, 20)
	b.f.Users = append(b.f.Users, u)
}

func (b *builder) addDID(d DID) {
	if len(b.f.DIDs) >= CapDIDs {
		b.drop("", "did", d.Number, d.Name, "Too many in one backup (SipDeck reads "+strconv.Itoa(CapDIDs)+" incoming call rules).")
		return
	}
	d.Number, d.CIDNum, d.Dest = clip(d.Number, 40), clip(d.CIDNum, 40), clip(d.Dest, 120)
	b.f.DIDs = append(b.f.DIDs, d)
}

func (b *builder) readTrunks(raw json.RawMessage) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return
	}
	var doc struct {
		Trunks     json.RawMessage            `json:"trunks"`
		TechTables map[string]json.RawMessage `json:"techTables"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		if l, err := listAt(raw, "trunks"); err == nil && l != nil {
			doc.Trunks = l
		} else {
			b.problem("The phone lines in the backup are in a shape SipDeck doesn't know, so they were skipped.")
			return
		}
	}
	rows, bad, err := rowsOf[coreTrunk](doc.Trunks)
	if err != nil {
		b.problem("The phone lines in the backup are in a shape SipDeck doesn't know, so they were skipped.")
		return
	}
	if bad > 0 {
		b.problem("%d phone lines in the backup couldn't be read.", bad)
	}
	kw := map[string]map[string]string{}
	for _, tech := range []string{"pjsip", "sip"} {
		tt, _, _ := rowsOf[techRow](doc.TechTables[tech])
		for _, r := range tt {
			id := r.ID.s()
			if kw[id] == nil {
				kw[id] = map[string]string{}
			}
			kw[id][strings.ToLower(r.Keyword.s())] = r.Data.s()
		}
	}
	for _, r := range rows {
		b.addTrunk(r, kw[r.Trunkid.s()])
	}
}

func (b *builder) addTrunk(r coreTrunk, k map[string]string) {
	id, name := r.Trunkid.s(), clip(r.Name.s(), 80)
	tid := "trunk:" + id
	tech := strings.ToLower(r.Tech.s())
	switch {
	case name == "":
		b.drop("dropped-"+tid, "trunk", "", "", "This phone line has no name in the backup, so it can't be told apart.")
		return
	case tech != "pjsip" && tech != "sip":
		b.drop("dropped-"+tid, "trunk", "", name, "It isn't an internet (SIP) line ("+safeText(tech)+"), which is all SipDeck uses.")
		return
	case len(b.f.Trunks) >= CapTrunks:
		b.drop("dropped-"+tid, "trunk", "", name, "Too many in one backup (SipDeck reads "+strconv.Itoa(CapTrunks)+" phone lines).")
		return
	}
	for _, x := range b.f.Trunks {
		if x.ID == id {
			b.drop("dropped-"+tid, "trunk", "", name, "This phone line is listed twice in the backup.")
			return
		}
	}
	t := Trunk{ID: clip(id, 20), Name: name, CallerID: clip(r.Outcid.s(), 40), Disabled: r.Disabled.on()}
	first := func(keys ...string) string {
		for _, key := range keys {
			if v := k[key]; v != "" {
				return v
			}
		}
		return ""
	}
	t.Host = clip(first("sip_server", "host"), 253)
	t.Port, _ = strconv.Atoi(first("sip_server_port", "port"))
	t.Transport = clip(first("transport"), 40)
	t.User = clip(first("auth_username", "username", "user"), 80)
	t.Secret = first("secret", "password")
	if len(t.Secret) > 200 {
		t.Secret = t.Secret[:200]
	}
	t.FromDomain = clip(first("from_domain", "fromdomain"), 253)
	t.Register = strings.ToLower(clip(first("registration"), 20))
	b.f.Trunks = append(b.f.Trunks, t)
}

func (b *builder) readRoutes(raw json.RawMessage) {
	l, err := listAt(raw, "routes")
	if err != nil {
		b.problem("The outgoing call rules in the backup are in a shape SipDeck doesn't know, so they were skipped.")
		return
	}
	rows, bad, err := rowsOf[coreRoute](l)
	if err != nil {
		b.problem("The outgoing call rules in the backup are in a shape SipDeck doesn't know, so they were skipped.")
		return
	}
	if bad > 0 {
		b.problem("%d outgoing call rules in the backup couldn't be read.", bad)
	}
	for _, r := range rows {
		name := clip(r.Name.s(), 80)
		if len(b.f.Routes) >= CapRoutes {
			b.drop("", "route", "", name, "Too many in one backup (SipDeck reads "+strconv.Itoa(CapRoutes)+" outgoing call rules).")
			continue
		}
		rt := Route{Name: name}
		pats, _, _ := rowsOf[corePattern](r.Patterns)
		for _, p := range pats {
			rt.Patterns = append(rt.Patterns, Pattern{Prepend: clip(p.Prep.s(), 40), Prefix: clip(p.Prefix.s(), 40), Pass: clip(p.Pass.s(), 80), CID: clip(p.CID.s(), 40)})
		}
		var ids []json.RawMessage
		if json.Unmarshal(bytes.TrimSpace(r.Trunks), &ids) == nil {
			for _, it := range ids {
				if id := flexID(it); id != "" {
					rt.Trunks = append(rt.Trunks, clip(id, 20))
				}
			}
		}
		b.f.Routes = append(b.f.Routes, rt)
	}
}

// flexID reads a trunk id that FreePBX wrote as a number, a string or an object.
func flexID(raw json.RawMessage) string {
	var v flex
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '{' {
		var o struct {
			A flex `json:"trunk_id"`
			B flex `json:"trunkid"`
			C flex `json:"id"`
		}
		json.Unmarshal(raw, &o)
		for _, x := range []flex{o.A, o.B, o.C} {
			if x != "" {
				return x.s()
			}
		}
		return ""
	}
	json.Unmarshal(raw, &v)
	return v.s()
}

type featRow struct {
	Featurename, Defaultcode, Customcode, Enabled flex
}

func (b *builder) readFeatures(raw json.RawMessage) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return
	}
	var rows []featRow
	switch raw[0] {
	case '[':
		var bad int
		var err error
		rows, bad, err = rowsOf[featRow](raw)
		if err != nil || bad > 0 {
			b.problem("Some star codes in the backup couldn't be read.")
		}
	case '{':
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			b.problem("The star codes in the backup are in a shape SipDeck doesn't know, so they were skipped.")
			return
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			var r featRow
			if json.Unmarshal(m[k], &r) != nil {
				b.problem("A star code in the backup couldn't be read.")
				continue
			}
			if r.Featurename == "" {
				r.Featurename = flex(k)
			}
			rows = append(rows, r)
		}
	default:
		b.problem("The star codes in the backup are in a shape SipDeck doesn't know, so they were skipped.")
		return
	}
	for _, r := range rows {
		b.addFeature(r)
	}
}

func (b *builder) addFeature(r featRow) {
	name := clip(r.Featurename.s(), 60)
	if name == "" {
		return
	}
	code := r.Customcode.s()
	if code == "" {
		code = r.Defaultcode.s()
	}
	en := r.Enabled.on() || r.Enabled == ""
	if len(b.f.Features) >= CapFeatures {
		b.drop("", "feature", clip(code, 20), name, "Too many in one backup (SipDeck reads "+strconv.Itoa(CapFeatures)+" star codes).")
		return
	}
	b.f.Features = append(b.f.Features, Feature{Name: name, Code: clip(code, 20), Enabled: en})
}

// ---- Voicemail ----

type vmInfo struct {
	byExt  map[string]User // PIN, email and on/off, by extension
	shared []Box
}

func (b *builder) readVoicemail(raw []byte, vm *vmInfo) {
	var doc struct {
		Configs map[string]json.RawMessage `json:"configs"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		b.problem("The Voicemail part of the backup isn't in a shape SipDeck knows, so PINs and shared mailboxes couldn't be read.")
		return
	}
	vm.byExt = map[string]User{}
	var data map[string]json.RawMessage
	if r := bytes.TrimSpace(doc.Configs["mailboxData"]); len(r) > 0 && r[0] == '{' {
		if json.Unmarshal(r, &data) != nil {
			b.problem("The voicemail settings in the backup couldn't be read.")
		}
	}
	for ext, rawBox := range data {
		var row struct {
			Enable flex `json:"voicemail_enable"`
			PIN    flex `json:"voicemail_vmpwd"`
			Email  flex `json:"voicemail_email"`
		}
		if json.Unmarshal(rawBox, &row) != nil {
			continue
		}
		on := row.Enable.on()
		if row.Enable == "" {
			on = row.PIN != ""
		}
		vm.byExt[clip(ext, 20)] = User{Voicemail: on, PIN: clip(row.PIN.s(), 20), Email: clip(row.Email.s(), 120)}
	}
	// voicemail.conf as data: contexts, then boxes, then fields.
	var ctxs map[string]json.RawMessage
	if r := bytes.TrimSpace(doc.Configs["voicemailConf"]); len(r) > 0 && r[0] == '{' {
		json.Unmarshal(r, &ctxs)
	}
	users := map[string]bool{}
	for _, u := range b.f.Users {
		users[u.Number] = true
	}
	for ctx, rawCtx := range ctxs {
		if ctx == "general" || ctx == "zonemessages" {
			continue
		}
		var boxes map[string]json.RawMessage
		if json.Unmarshal(rawCtx, &boxes) != nil {
			continue
		}
		for num, rawBox := range boxes {
			num = clip(num, 20)
			if !isDigits(num) {
				continue
			}
			u := readBoxFields(rawBox)
			if users[num] {
				if _, ok := vm.byExt[num]; !ok {
					vm.byExt[num] = User{Voicemail: true, PIN: u.PIN, Email: u.Email}
				}
				continue
			}
			if _, ok := vm.byExt[num]; ok {
				continue // mailboxData names extensions only; a number there is a person
			}
			vm.shared = append(vm.shared, Box{Number: num, Name: u.Name, PIN: u.PIN, Email: u.Email})
		}
	}
	sort.Slice(vm.shared, func(i, j int) bool { return vm.shared[i].Number < vm.shared[j].Number })
}

// readBoxFields reads one mailbox: either "pwd,Name,email,..." or an object.
func readBoxFields(raw json.RawMessage) User {
	raw = bytes.TrimSpace(raw)
	var u User
	if len(raw) == 0 {
		return u
	}
	if raw[0] == '{' {
		var o struct{ Pwd, Name, Email flex }
		json.Unmarshal(raw, &o)
		return User{PIN: clip(o.Pwd.s(), 20), Name: clip(o.Name.s(), 80), Email: clip(o.Email.s(), 120)}
	}
	var s flex
	if json.Unmarshal(raw, &s) == nil {
		parts := strings.Split(s.s(), ",")
		if len(parts) > 0 {
			u.PIN = clip(parts[0], 20)
		}
		if len(parts) > 1 {
			u.Name = clip(parts[1], 80)
		}
		if len(parts) > 2 {
			u.Email = clip(parts[2], 120)
		}
	}
	return u
}

func (b *builder) mergeVoicemail(vm *vmInfo) {
	for i := range b.f.Users {
		u := &b.f.Users[i]
		if x, ok := vm.byExt[u.Number]; ok {
			u.PIN, u.Email, u.Voicemail = x.PIN, x.Email, x.Voicemail
		}
	}
	for _, s := range vm.shared {
		if len(b.f.SharedBoxes) >= CapMailboxes {
			b.drop("", "box", s.Number, s.Name, "Too many in one backup (SipDeck reads "+strconv.Itoa(CapMailboxes)+" shared mailboxes).")
			continue
		}
		b.f.SharedBoxes = append(b.f.SharedBoxes, s)
	}
}

// ---- Ring groups, paging, contacts ----

func (b *builder) readRingGroups(raw []byte) {
	var doc struct {
		Configs map[string]json.RawMessage `json:"configs"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		b.problem("The Ringgroups part of the backup isn't in a shape SipDeck knows, so it was skipped.")
		return
	}
	type row struct{ Grpnum, Description, Grplist, Grptime, Postdest, Strategy flex }
	l, err := listAt(doc.Configs["groups"], "groups")
	rows, bad, err2 := rowsOf[row](l)
	if err != nil || err2 != nil {
		b.problem("The ring groups in the backup are in a shape SipDeck doesn't know, so they were skipped.")
		return
	}
	if bad > 0 {
		b.problem("%d ring groups in the backup couldn't be read.", bad)
	}
	for _, r := range rows {
		b.addRingGroup(r.Grpnum.s(), r.Description.s(), r.Grplist.s(), r.Grptime.int(), r.Postdest.s(), r.Strategy.s())
	}
}

func (b *builder) addRingGroup(num, name, list string, secs int, post, strategy string) {
	num, name = clip(num, 20), clip(name, 80)
	if num == "" {
		b.drop("", "ringgroup", "", name, "It has no number.")
		return
	}
	for _, x := range b.f.RingGroups {
		if x.Number == num {
			b.drop("", "ringgroup", num, name, "Ring group "+num+" is listed twice in the backup. The first one is used.")
			return
		}
	}
	if len(b.f.RingGroups) >= CapRingGroups {
		b.drop("", "ringgroup", num, name, "Too many in one backup (SipDeck reads "+strconv.Itoa(CapRingGroups)+" ring groups).")
		return
	}
	g := RingGroup{Number: num, Name: name, RingSeconds: secs, Failover: clip(post, 120), Strategy: clip(strategy, 30)}
	for _, m := range strings.Split(list, "-") {
		if m = strings.TrimSpace(m); m != "" {
			g.Members = append(g.Members, clip(m, 40))
		}
	}
	b.f.RingGroups = append(b.f.RingGroups, g)
}

func (b *builder) readPaging(raw []byte) {
	var doc struct {
		Configs map[string]json.RawMessage `json:"configs"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		b.problem("The Paging part of the backup isn't in a shape SipDeck knows, so it was skipped.")
		return
	}
	type prow struct {
		PageGroup   flex            `json:"page_group"`
		Description flex            `json:"description"`
		Plist       json.RawMessage `json:"plist"`
	}
	l, err := listAt(doc.Configs["data"], "data")
	rows, bad, err2 := rowsOf[prow](l)
	if err != nil || err2 != nil {
		b.problem("The page groups in the backup are in a shape SipDeck doesn't know, so they were skipped.")
		return
	}
	if bad > 0 {
		b.problem("%d page groups in the backup couldn't be read.", bad)
	}
	for _, r := range rows {
		var members []string
		var items []json.RawMessage
		if json.Unmarshal(bytes.TrimSpace(r.Plist), &items) == nil {
			for _, it := range items {
				var m flex
				if json.Unmarshal(it, &m) == nil && m != "" {
					members = append(members, clip(m.s(), 20))
				}
			}
		}
		b.addPageGroup(r.PageGroup.s(), r.Description.s(), members)
	}
}

func (b *builder) addPageGroup(num, name string, members []string) {
	num, name = clip(num, 20), clip(name, 80)
	if num == "" {
		b.drop("", "page", "", name, "It has no number.")
		return
	}
	for _, x := range b.f.PageGroups {
		if x.Number == num {
			b.drop("", "page", num, name, "Page group "+num+" is listed twice in the backup. The first one is used.")
			return
		}
	}
	if len(b.f.PageGroups) >= CapPageGroups {
		b.drop("", "page", num, name, "Too many in one backup (SipDeck reads "+strconv.Itoa(CapPageGroups)+" page groups).")
		return
	}
	b.f.PageGroups = append(b.f.PageGroups, PageGroup{Number: num, Name: name, Members: members})
}

func (b *builder) readContacts(raw []byte) {
	var doc struct {
		Configs map[string]json.RawMessage `json:"configs"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		b.problem("The Contactmanager part of the backup isn't in a shape SipDeck knows, so the phone book was skipped.")
		return
	}
	var all []json.RawMessage
	data := bytes.TrimSpace(doc.Configs["data"])
	switch {
	case len(data) == 0 || string(data) == "null":
	case data[0] == '[':
		json.Unmarshal(data, &all)
	case data[0] == '{':
		// Contacts grouped under a group id, or the contacts themselves keyed by id.
		var m map[string]json.RawMessage
		if json.Unmarshal(data, &m) == nil {
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				v := bytes.TrimSpace(m[k])
				if len(v) > 0 && v[0] == '[' {
					var l []json.RawMessage
					json.Unmarshal(v, &l)
					all = append(all, l...)
				} else {
					all = append(all, v)
				}
			}
		}
	default:
		b.problem("The phone book in the backup is in a shape SipDeck doesn't know, so it was skipped.")
		return
	}
	for _, it := range all {
		b.addContact(it)
	}
}

func (b *builder) addContact(raw json.RawMessage) {
	var r struct {
		Displayname, Fname, Lname, Company flex
		Numbers                            json.RawMessage `json:"numbers"`
		Number, Type                       flex
	}
	if json.Unmarshal(raw, &r) != nil {
		b.drop("", "contact", "", "", "A phone book entry in the backup couldn't be read.")
		return
	}
	name := r.Displayname.s()
	if name == "" {
		name = strings.TrimSpace(r.Fname.s() + " " + r.Lname.s())
	}
	if name == "" {
		name = r.Company.s()
	}
	name = clip(name, 80)
	c := Contact{Name: name, Company: clip(r.Company.s(), 80)}
	nums, _, _ := rowsOf[struct{ Number, Type flex }](r.Numbers)
	for _, n := range nums {
		if n.Number != "" {
			c.Numbers = append(c.Numbers, Number{Number: clip(n.Number.s(), 40), Type: clip(n.Type.s(), 20)})
		}
	}
	if r.Number != "" {
		c.Numbers = append(c.Numbers, Number{Number: clip(r.Number.s(), 40), Type: clip(r.Type.s(), 20)})
	}
	if c.Name == "" || len(c.Numbers) == 0 {
		b.drop("", "contact", "", c.Name, "It has no name or no phone number.")
		return
	}
	if len(b.f.Contacts) >= CapContacts {
		b.drop("", "contact", "", c.Name, "Too many in one backup (SipDeck reads "+strconv.Itoa(CapContacts)+" contacts).")
		return
	}
	if len(c.Numbers) > 16 {
		c.Numbers = c.Numbers[:16]
	}
	b.f.Contacts = append(b.f.Contacts, c)
}

// ---- SQL ----

func (b *builder) readSQL(all []*sqlResult) {
	rows := func(t string) []map[string]string {
		var out []map[string]string
		for _, s := range all {
			out = append(out, s.Rows[t]...)
		}
		return out
	}
	over := func(t string) bool {
		for _, s := range all {
			if s.Over[t] {
				return true
			}
		}
		return false
	}
	// A table with more rows or columns than SipDeck keeps: say so, because
	// what's missing from it would otherwise vanish quietly.
	names := make([]string, 0, len(sqlTables))
	for t := range sqlTables {
		names = append(names, t)
	}
	sort.Strings(names)
	for _, t := range names {
		if over(t) {
			b.problem("The backup has more rows in its %s table than SipDeck reads, so some may be missing.", t)
		}
		for _, s := range all {
			if n := s.Wide[t]; n > 0 {
				b.problem("%d rows in the backup's %s table were too wide to read.", n, t)
			}
		}
	}
	// devices: someone who has a phone but no user row still counts. In an
	// older backup the users table comes first, so its names and voicemail win.
	devices := func() {
		for _, d := range rows("devices") {
			num := strings.TrimSpace(d["user"])
			if !isDigits(num) {
				num = strings.TrimSpace(d["id"])
			}
			if !isDigits(num) {
				continue
			}
			have := false
			for _, u := range b.f.Users {
				if u.Number == num {
					have = true
				}
			}
			if !have {
				b.addUser(User{Number: num, Name: clip(d["description"], 80)})
			}
		}
	}
	if !b.f.Legacy {
		devices()
		return
	}
	// A full dump (FreePBX 13 and 14): everything comes from its tables.
	for _, r := range rows("admin") {
		if r["variable"] == "version" && b.f.Version == "" {
			b.f.Version = CleanVersion(r["value"])
		}
	}
	for _, r := range rows("users") {
		b.addUser(User{Number: r["extension"], Name: clip(r["name"], 80),
			Voicemail: r["voicemail"] != "" && !strings.EqualFold(r["voicemail"], "novm")})
	}
	devices()
	for _, r := range rows("ringgroups") {
		secs, _ := strconv.Atoi(r["grptime"])
		b.addRingGroup(r["grpnum"], r["description"], r["grplist"], secs, r["postdest"], r["strategy"])
	}
	pg := map[string][]string{}
	var order []string
	for _, r := range rows("paging_groups") {
		n := strings.TrimSpace(r["page_number"])
		if _, ok := pg[n]; !ok {
			order = append(order, n)
		}
		pg[n] = append(pg[n], clip(r["ext"], 20))
	}
	for _, n := range order {
		b.addPageGroup(n, "Page group "+clip(n, 20), pg[n])
	}
	for _, r := range rows("incoming") {
		b.addDID(DID{Number: r["extension"], CIDNum: r["cidnum"], Name: clip(r["description"], 80), Dest: r["destination"]})
	}
	for _, r := range rows("featurecodes") {
		b.addFeature(featRow{Featurename: flex(r["featurename"]), Defaultcode: flex(r["defaultcode"]), Customcode: flex(r["customcode"]), Enabled: flex(r["enabled"])})
	}
	// Phone lines: the trunks table, with host and password in pjsip or sip rows.
	kw := map[string]map[string]string{}
	for _, r := range rows("pjsip") {
		id := r["id"]
		if kw[id] == nil {
			kw[id] = map[string]string{}
		}
		kw[id][strings.ToLower(r["keyword"])] = r["data"]
	}
	for _, r := range rows("sip") {
		id := r["id"]
		if i := strings.LastIndex(id, "-"); i >= 0 && strings.HasPrefix(id, "tr-") {
			id = id[i+1:]
		}
		if r["keyword"] == "register" {
			continue
		}
		if kw[id] == nil {
			kw[id] = map[string]string{}
		}
		if _, ok := kw[id][strings.ToLower(r["keyword"])]; !ok {
			kw[id][strings.ToLower(r["keyword"])] = r["data"]
		}
	}
	for _, r := range rows("trunks") {
		b.addTrunk(coreTrunk{Trunkid: flex(r["trunkid"]), Name: flex(r["name"]), Tech: flex(r["tech"]), Outcid: flex(r["outcid"]),
			Channelid: flex(r["channelid"]), Disabled: flex(r["disabled"])}, kw[r["trunkid"]])
	}
	// Outgoing rules.
	pats := map[string][]Pattern{}
	for _, r := range rows("outbound_route_patterns") {
		id := r["route_id"]
		pats[id] = append(pats[id], Pattern{Prepend: clip(r["prepend_digits"], 40), Prefix: clip(r["match_pattern_prefix"], 40), Pass: clip(r["match_pattern_pass"], 80), CID: clip(r["match_cid"], 40)})
	}
	type seqTrunk struct {
		seq int
		id  string
	}
	rts := map[string][]seqTrunk{}
	for _, r := range rows("outbound_route_trunks") {
		seq, _ := strconv.Atoi(r["seq"])
		rts[r["route_id"]] = append(rts[r["route_id"]], seqTrunk{seq, clip(r["trunk_id"], 20)})
	}
	// FreePBX keeps the order people set in outbound_route_sequence.
	seq := map[string]int{}
	for _, r := range rows("outbound_route_sequence") {
		n, _ := strconv.Atoi(r["seq"])
		seq[r["route_id"]] = n + 1
	}
	routeRows := rows("outbound_routes")
	sort.SliceStable(routeRows, func(i, j int) bool {
		a, c := seq[routeRows[i]["route_id"]], seq[routeRows[j]["route_id"]]
		if a == 0 || c == 0 {
			return a != 0 && c == 0
		}
		return a < c
	})
	for _, r := range routeRows {
		if len(b.f.Routes) >= CapRoutes {
			b.drop("", "route", "", clip(r["name"], 80), "Too many in one backup (SipDeck reads "+strconv.Itoa(CapRoutes)+" outgoing call rules).")
			continue
		}
		rt := Route{Name: clip(r["name"], 80), Patterns: pats[r["route_id"]]}
		l := rts[r["route_id"]]
		sort.SliceStable(l, func(i, j int) bool { return l[i].seq < l[j].seq })
		for _, t := range l {
			rt.Trunks = append(rt.Trunks, t.id)
		}
		b.f.Routes = append(b.f.Routes, rt)
	}
}
