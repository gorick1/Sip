package web

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/audit"
	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/store"
)

// Activity log: every change made through the API is recorded by authed()
// (who, from where, what, which item, whether it worked). Sign-ins are
// recorded where they happen. Request bodies are never logged.

func (s *Server) auditRoutes() {
	a := s.authed
	s.mux.HandleFunc("GET /api/audit", a(s.handleAudit))
	s.mux.HandleFunc("GET /api/audit.csv", a(s.handleAuditCSV))
}

// nouns names each CRUD collection for the log.
var nouns = map[string]string{
	"extensions": "extension", "mailboxes": "shared mailbox", "assistants": "AI assistant", "phones": "phone", "trunks": "phone line", "ringgroups": "ring group", "ivrs": "call menu",
	"menus": "wake-up menu", "inbound": "incoming call rule", "outbound": "outgoing call rule", "pagegroups": "page group",
	"haactions": "Home Assistant button", "keyprofiles": "button layout", "settingprofiles": "saved set of phone settings",
	"timerules": "schedule", "featurecodes": "star code", "moh": "hold music class", "characters": "wake-up character",
	"contacts": "contact", "screenlist": "block/allow list entry", "doorbells": "doorbell", "media": "recording",
	"pictures": "picture", "users": "account", "wakeupcalls": "wake-up call", "visits": "doorbell visit",
}

// actions names the routes that aren't plain add/change/remove.
var actions = map[string]string{
	"POST /api/apply":                                 "Applied changes to Asterisk",
	"POST /api/logout":                                "Signed out",
	"POST /api/reauth":                                "Confirmed it's them (password)",
	"POST /api/password":                              "Changed own password",
	"PUT /api/account":                                "Changed own account details",
	"DELETE /api/account/sessions/{id}":               "Signed out a device",
	"POST /api/account/sessions/revoke-others":        "Signed out all other devices",
	"POST /api/users/{id}/invite":                     "Made a new sign-in link",
	"PUT /api/settings":                               "Changed settings",
	"PUT /api/speech":                                 "Changed voice settings",
	"PUT /api/thunderphone":                           "Changed the ThunderPhone connection",
	"PUT /api/texting":                                "Changed texting settings",
	"DELETE /api/texting/key":                         "Removed the Telnyx key",
	"PUT /api/tunnel":                                 "Changed the internet tunnel",
	"POST /api/tunnel/check":                          "Checked the internet tunnel",
	"POST /api/tunnel/cloudflare/start":               "Started a Cloudflare sign-in",
	"POST /api/tunnel/cloudflare/create":              "Made the internet tunnel in Cloudflare",
	"POST /api/tunnel/cloudflare/disconnect":          "Removed the internet tunnel from Cloudflare",
	"POST /api/assistants/thunderphone":               "Added AI assistant",
	"POST /api/assistants/{id}/check":                 "Tried a call to AI assistant",
	"POST /api/assistants/{id}/tool-token":            "Made a new token for an AI assistant's tools",
	"POST /api/assistants/{id}/tools-to-thunderphone": "Added AI tools in ThunderPhone",
	"POST /api/assistants/{id}/sync":                  "Updated AI assistant's transfer list in ThunderPhone",
	"PUT /api/wakeup/settings":                        "Changed wake-up settings",
	"PUT /api/wakeup/flow":                            "Changed the wake-up call path",
	"PUT /api/screening":                              "Changed spam screening",
	"POST /api/screening/block":                       "Blocked a caller",
	"DELETE /api/screenlog":                           "Cleared the screening log",
	"PUT /api/mail":                                   "Changed e-mail settings",
	"POST /api/mail/test":                             "Sent a test e-mail",
	"PUT /api/backups/settings":                       "Changed backup settings",
	"PUT /api/backups/passphrase":                     "Changed the backup passphrase",
	"POST /api/backups/run":                           "Made a backup",
	"POST /api/backups/download":                      "Downloaded a backup",
	"POST /api/backups/restore":                       "Checked a backup for restore",
	"POST /api/backups/restore/{token}":               "Restored a backup",
	"DELETE /api/backups/restore/{token}":             "Cancelled a restore",
	"POST /api/versions/{id}/restore":                 "Rolled back the configuration",
	"PUT /api/security/sip/settings":                  "Changed SIP blocking settings",
	"POST /api/security/sip/blocks":                   "Blocked an address",
	"DELETE /api/security/sip/blocks":                 "Unblocked an address",
	"PUT /api/sso":                                    "Changed the login system",
	"DELETE /api/sso":                                 "Turned off the login system",
	"DELETE /api/account/sso":                         "Disconnected their login",
	"POST /api/totp/start":                            "Started setting up two-step sign-in",
	"POST /api/totp/enable":                           "Turned on two-step sign-in",
	"POST /api/totp/disable":                          "Turned off two-step sign-in",
	"POST /api/totp/recovery":                         "Made new recovery codes",
	"POST /api/users/{id}/totp/reset":                 "Turned off two-step sign-in for an account",
	"POST /api/extensions/{id}/reveal":                "Revealed an extension password",
	"POST /api/extensions/{id}/mobile":                "Made an iPhone setup link",
	"PUT /api/extensions/{id}/followme":               "Changed Ring my cell too",
	"PUT /api/extensions/{id}/alerts":                 "Changed a person's alerts",
	"POST /api/extensions/{id}/alerts/test":           "Sent a test alert",
	"POST /api/provisioning/rotate":                   "Changed the phone provisioning password",
	"POST /api/provisioning/reveal":                   "Revealed the phone provisioning password",
	"POST /api/phones/bulk":                           "Changed several phones",
	"POST /api/phones/{id}/resync":                    "Updated a phone",
	"POST /api/discovery/scan":                        "Scanned the network for phones",
	"POST /api/phone-setup":                           "Started setting up a phone",
	"POST /api/phone-setup/{id}/retry":                "Tried a phone setup again",
	"POST /api/phones/{id}/put-back":                  "Put a phone back the way it was",
	"POST /api/phone-admin/forget":                    "Forgot the phone passwords",
	"POST /api/discovery/{id}/adopt":                  "Adopted a phone",
	"POST /api/discovery/{id}/ignore":                 "Ignored a discovered device",
	"POST /api/doorbells/{id}/newkey":                 "Made a new doorbell key",
	"POST /api/doorbells/{id}/ring":                   "Rang a doorbell (test)",
	"POST /api/doorbells/{id}/test":                   "Tested a doorbell",
	"DELETE /api/visits":                              "Cleared the visit log",
	"DELETE /api/calls":                               "Cleared call history",
	"POST /api/live/hangup":                           "Hung up a call",
	"POST /api/live/transfer":                         "Transferred a call",
	"POST /api/haactions/{id}/push":                   "Sent an automation to Home Assistant",
	"POST /api/haactions/{id}/test":                   "Tested a Home Assistant button",
	"POST /api/ha/check":                              "Checked the Home Assistant connection",
	"POST /api/contacts/import":                       "Imported contacts",
	"POST /api/pagegroups/{id}/page":                  "Paged a group",
	"POST /api/tts/save":                              "Saved a voice recording",
	"POST /api/wakeupcalls/{id}/now":                  "Started a wake-up call now",
	"DELETE /api/voicemail/{ext}/{folder}/{msg}":      "Deleted a voicemail",
	"POST /api/speech/test":                           "Tested the voice servers",
	"PUT /api/health/alerts":                          "Changed alert settings",
	"POST /api/health/test":                           "Sent a test alert",
	"POST /api/wizard/address":                        "Set the PBX address (guided setup)",
	"POST /api/wizard/people":                         "Added extensions (guided setup)",
	"POST /api/wizard/line":                           "Connected a phone number (guided setup)",
	"POST /api/wizard/done":                           "Finished guided setup",
	"POST /api/update/download":                       "Downloaded an update",
	"POST /api/update/upload":                         "Uploaded an update",
	"POST /api/update/install":                        "Installed an update",
	"POST /api/update/rollback":                       "Went back to the previous version",
	"POST /api/tls/renew":                             "Made a new HTTPS certificate",
	"PUT /api/music":                                  "Changed Music Assistant settings",
	"POST /api/music/check":                           "Checked the Music Assistant connection",
	"POST /api/music/speakers/{id}/play":              "Played music on a speaker",
	"POST /api/music/speakers/{id}/stop":              "Stopped music on a speaker",
	"POST /api/music/ringtone":                        "Made a ringtone from Music Assistant",
}

// quiet routes change nothing worth logging.
// Texts are logged by the texting gate, which also logs the refusals.
var quietRoutes = map[string]bool{"POST /api/tts/preview": true,
	// Coming back from the login system is what gets logged.
	"POST /api/account/sso": true, "POST /api/reauth/sso": true, "POST /api/sso/test": true,
	"POST /api/health/check": true,
	"POST /api/messages/new": true, "POST /api/messages/{conv}/reply": true,
	// The Telnyx routes write their own, more exact, log lines.
	"POST /api/telnyx/signin": true, "POST /api/telnyx/key": true, "POST /api/telnyx/signout": true,
	"POST /api/telnyx/line": true,
	// The FreePBX move writes its own lines (a summary, never the file's contents).
	"POST /api/move/freepbx/upload": true, "POST /api/move/freepbx/plan": true, "POST /api/move/freepbx/apply": true,
	"POST /api/move/freepbx/drop": true, "POST /api/move": true, "POST /api/trunks/{id}/telnyx/move": true, "POST /api/trunks/{id}/telnyx/move-back": true}

// describe turns a route pattern into log text.
func describe(pattern string) string {
	if a, ok := actions[pattern]; ok {
		return a
	}
	method, path, _ := strings.Cut(pattern, " ")
	parts := strings.Split(strings.TrimPrefix(path, "/api/"), "/")
	noun := nouns[parts[0]]
	if noun == "" {
		noun = strings.ReplaceAll(parts[0], "_", " ")
	}
	switch {
	case method == "POST" && len(parts) == 1:
		return "Added " + noun
	case method == "PUT" && len(parts) == 2:
		return "Changed " + noun
	case method == "DELETE" && len(parts) == 2:
		return "Removed " + noun
	}
	return method + " " + path
}

var kindOf = map[string]string{
	"POST /api/logout": "signin", "POST /api/reauth": "signin", "POST /api/password": "security",
	"DELETE /api/account/sessions/{id}": "security", "POST /api/account/sessions/revoke-others": "security",
	"PUT /api/backups/passphrase": "security", "POST /api/backups/download": "security", "POST /api/backups/restore/{token}": "security",
	"POST /api/extensions/{id}/reveal": "security", "POST /api/provisioning/rotate": "security", "POST /api/provisioning/reveal": "security", "POST /api/phone-admin/forget": "security", "PUT /api/security/sip/settings": "security",
	"POST /api/security/sip/blocks": "security", "DELETE /api/security/sip/blocks": "security", "POST /api/users": "security",
	"DELETE /api/users/{id}": "security", "POST /api/users/{id}/invite": "security", "POST /api/totp/enable": "security",
	"PUT /api/sso": "security", "DELETE /api/sso": "security", "DELETE /api/account/sso": "security",
	"POST /api/totp/disable": "security", "POST /api/totp/recovery": "security", "POST /api/users/{id}/totp/reset": "security",
}

// itemName finds a readable name for the item with this id anywhere in the
// state: "101 · Kitchen", a name, or a username.
func itemName(st *store.State, id string) string {
	if !store.ValidID(id) {
		return ""
	}
	v := reflect.ValueOf(st).Elem()
	for i := 0; i < v.NumField(); i++ {
		f := v.Field(i)
		if f.Kind() != reflect.Slice || f.Type().Elem().Kind() != reflect.Struct {
			continue
		}
		for j := 0; j < f.Len(); j++ {
			it := f.Index(j)
			idf := it.FieldByName("ID")
			if !idf.IsValid() || idf.Kind() != reflect.String || idf.String() != id {
				continue
			}
			str := func(n string) string {
				if x := it.FieldByName(n); x.IsValid() && x.Kind() == reflect.String {
					return x.String()
				}
				return ""
			}
			num, name := str("Number"), str("Name")
			switch {
			case num != "" && name != "":
				return num + " · " + name
			case name != "":
				return name
			case str("Username") != "":
				return str("Username")
			case num != "":
				return num
			case str("Code") != "":
				return str("Code")
			case str("Pattern") != "":
				return str("Pattern")
			case str("MAC") != "":
				return str("MAC")
			}
			return id
		}
	}
	return id
}

func (s *Server) auditTarget(r *http.Request) string {
	if id := r.PathValue("id"); id != "" {
		var name string
		s.Store.Read(func(st *store.State) { name = itemName(st, id) })
		return name
	}
	if ext := r.PathValue("ext"); ext != "" {
		return "mailbox " + ext
	}
	if p := r.URL.Query().Get("prefix"); p != "" {
		return p
	}
	return ""
}

// auditWriter remembers the status and the error message of a response.
type auditWriter struct {
	http.ResponseWriter
	status int
	errBuf []byte
	keepOK bool // keep a successful body too (to name a newly created item)
	okBuf  []byte
}

func (a *auditWriter) WriteHeader(code int) {
	if a.status == 0 {
		a.status = code
	}
	a.ResponseWriter.WriteHeader(code)
}

func (a *auditWriter) Write(b []byte) (int, error) {
	if a.status == 0 {
		a.status = http.StatusOK
	}
	if a.status >= 400 && len(a.errBuf) < 600 {
		a.errBuf = append(a.errBuf, b[:min(len(b), 600-len(a.errBuf))]...)
	}
	if a.keepOK && a.status < 300 && len(a.okBuf) < 256<<10 {
		a.okBuf = append(a.okBuf, b[:min(len(b), 256<<10-len(a.okBuf))]...)
	}
	return a.ResponseWriter.Write(b)
}

func (a *auditWriter) Flush() {
	if f, ok := a.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// audited runs h and records the change.
func (s *Server) audited(w http.ResponseWriter, r *http.Request, sess *auth.Session, h handlerFunc) {
	if s.Audit == nil || r.Method == http.MethodGet || r.Method == http.MethodHead || quietRoutes[r.Pattern] {
		h(w, r, sess)
		return
	}
	before := s.auditTarget(r) // deleted items have no name afterwards
	aw := &auditWriter{ResponseWriter: w, keepOK: r.Method == http.MethodPost && r.PathValue("id") == ""}
	h(aw, r, sess)
	if aw.status == 0 {
		aw.status = http.StatusOK
	}
	target := before
	if after := s.auditTarget(r); after != "" && after != r.PathValue("id") {
		target = after
	}
	if target == "" && aw.keepOK && aw.status == http.StatusCreated {
		var created struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(aw.okBuf, &created) == nil && created.ID != "" {
			s.Store.Read(func(st *store.State) { target = itemName(st, created.ID) })
		}
	}
	e := audit.Entry{User: sess.Username, IP: s.clientIP(r), Action: describe(r.Pattern), Target: target,
		Kind: kindOf[r.Pattern], OK: aw.status < 400}
	if e.Kind == "" {
		e.Kind = "change"
	}
	if !e.OK {
		var j struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(aw.errBuf, &j) == nil && j.Error != "" {
			e.Detail = j.Error
		} else {
			e.Detail = http.StatusText(aw.status)
		}
	}
	s.Audit.Add(e)
}

// auditSignIn records a sign-in event outside authed().
func (s *Server) auditSignIn(r *http.Request, user, action string, ok bool, detail string) {
	if s.Audit == nil {
		return
	}
	s.Audit.Add(audit.Entry{User: user, IP: s.clientIP(r), Action: action, Kind: "signin", OK: ok, Detail: detail})
}

func auditQuery(r *http.Request) audit.Query {
	q := r.URL.Query()
	aq := audit.Query{Text: q.Get("q"), User: q.Get("user"), Kind: q.Get("kind"), Failed: q.Get("failed") == "1"}
	if len(aq.Text) > 100 {
		aq.Text = aq.Text[:100]
	}
	if aq.Kind != "" && aq.Kind != "change" && aq.Kind != "signin" && aq.Kind != "security" {
		aq.Kind = "-"
	}
	aq.Limit, _ = strconv.Atoi(q.Get("limit"))
	aq.Offset, _ = strconv.Atoi(q.Get("offset"))
	if aq.Offset < 0 || aq.Offset > 1_000_000 {
		aq.Offset = 0
	}
	if t, err := time.Parse("2006-01-02", q.Get("since")); err == nil {
		aq.Since = t
	}
	if t, err := time.Parse("2006-01-02", q.Get("until")); err == nil {
		aq.Until = t.AddDate(0, 0, 1)
	}
	return aq
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if s.Audit == nil {
		jsonErr(w, http.StatusServiceUnavailable, "the activity log isn't running")
		return
	}
	entries, total := s.Audit.Find(auditQuery(r))
	jsonOut(w, http.StatusOK, map[string]any{"entries": entries, "total": total, "users": s.Audit.Users()})
}

func (s *Server) handleAuditCSV(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if s.Audit == nil {
		jsonErr(w, http.StatusServiceUnavailable, "the activity log isn't running")
		return
	}
	q := auditQuery(r)
	q.Limit, q.Offset = 500, 0
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="sipdeck-activity.csv"`)
	cw := csv.NewWriter(w)
	cw.Write([]string{"time", "user", "address", "action", "item", "result", "detail"})
	for {
		entries, total := s.Audit.Find(q)
		for _, e := range entries {
			res := "ok"
			if !e.OK {
				res = "failed"
			}
			cw.Write([]string{e.Time.Format(time.RFC3339), csvSafe(e.User), csvSafe(e.IP), csvSafe(e.Action), csvSafe(e.Target), res, csvSafe(e.Detail)})
		}
		q.Offset += len(entries)
		if len(entries) == 0 || q.Offset >= total || q.Offset >= 100_000 {
			break
		}
	}
	cw.Flush()
}
