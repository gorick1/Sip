package web

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/csv"
	"fmt"
	"io"
	"mime/quotedprintable"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/mobile"
	"github.com/gorick1/Sip/internal/qr"
	"github.com/gorick1/Sip/internal/screen"
	"github.com/gorick1/Sip/internal/store"
)

// contactRoutes: contacts, spam screening, follow-me and phone-app setup.
func (s *Server) contactRoutes() {
	a := s.authed
	crud[store.Contact](s, "contacts", func(st *store.State) *[]store.Contact { return &st.Contacts }, crudOpts[store.Contact]{
		prepare: func(st *store.State, c *store.Contact, old *store.Contact) error {
			c.Name, c.Company = cleanName(c.Name), cleanName(c.Company)
			var nums []store.ContactNumber
			for _, n := range c.Numbers {
				n.Number = screen.Normalize(n.Number)
				if n.Label == "" {
					n.Label = "mobile"
				}
				if n.Number != "" {
					nums = append(nums, n)
				}
			}
			c.Numbers = nums
			if c.Numbers == nil {
				c.Numbers = []store.ContactNumber{}
			}
			return nil
		},
	})
	s.mux.HandleFunc("POST /api/contacts/import", a(s.handleContactsImport))
	s.mux.HandleFunc("GET /api/contacts/export", a(s.handleContactsExport))

	s.mux.HandleFunc("GET /api/screening", a(func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		var sc store.Screening
		s.Store.Read(func(st *store.State) { sc = st.Screening })
		jsonOut(w, http.StatusOK, sc)
	}))
	s.mux.HandleFunc("PUT /api/screening", a(func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		var sc store.Screening
		if !readJSON(w, r, &sc) {
			return
		}
		// The block action is part of the dialplan; the rest is read live.
		err := s.Store.Update(false, func(st *store.State) error {
			if st.Screening.BlockAction != sc.BlockAction {
				st.Dirty = true
			}
			st.Screening = sc
			return nil
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		jsonOut(w, http.StatusOK, sc)
	}))
	crud[store.ScreenEntry](s, "screenlist", func(st *store.State) *[]store.ScreenEntry { return &st.ScreenList }, crudOpts[store.ScreenEntry]{
		prepare: func(st *store.State, e *store.ScreenEntry, old *store.ScreenEntry) error {
			n, ok := screen.Typed(e.Number, true)
			if !ok {
				return &store.ValidationError{Msg: "Type a phone number (digits, optionally ending in * for a prefix)"}
			}
			e.Number = n
			e.Label = strings.TrimSpace(e.Label)
			if old == nil {
				e.Source, e.CreatedAt, e.Hits, e.LastHit = "manual", time.Now().UTC(), 0, nil
			} else {
				e.Source, e.CreatedAt, e.Hits, e.LastHit = old.Source, old.CreatedAt, old.Hits, old.LastHit
			}
			return nil
		},
	})
	s.mux.HandleFunc("GET /api/screenlog", a(func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		var out []store.ScreenEvent
		s.Store.Read(func(st *store.State) { out = append(out, st.ScreenLog...) })
		if out == nil {
			out = []store.ScreenEvent{}
		}
		jsonOut(w, http.StatusOK, out)
	}))
	s.mux.HandleFunc("DELETE /api/screenlog", a(func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		err := s.Store.Update(false, func(st *store.State) error { st.ScreenLog = nil; return nil })
		if err != nil {
			s.fail(w, err)
			return
		}
		jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
	}))
	s.mux.HandleFunc("POST /api/screening/block", a(s.handleQuickList))

	s.mux.HandleFunc("GET /api/followme", a(s.handleFollowMeList))
	s.mux.HandleFunc("PUT /api/extensions/{id}/followme", a(s.handleFollowMeSave))
	s.mux.HandleFunc("POST /api/extensions/{id}/mobile", a(s.handleMobileSetup))
}

// cleanName trims and drops characters contacts can't hold.
func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune("<>\"\\;$", r) || r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > 60 {
		s = string([]rune(s)[:60])
	}
	return strings.TrimSpace(s)
}

// handleQuickList blocks or allows a number in one tap (from the log).
func (s *Server) handleQuickList(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var req struct {
		Number string `json:"number"`
		Kind   string `json:"kind"`
		Label  string `json:"label"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	num, ok := screen.Typed(req.Number, false)
	if !ok || (req.Kind != "block" && req.Kind != "allow") {
		jsonErr(w, http.StatusBadRequest, "need a number and block or allow")
		return
	}
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.ScreenList {
			if st.ScreenList[i].Number == num {
				st.ScreenList[i].Kind = req.Kind
				return nil
			}
		}
		st.ScreenList = append(st.ScreenList, store.ScreenEntry{ID: store.NewID(), Number: num, Label: cleanName(req.Label),
			Kind: req.Kind, Source: "manual", CreatedAt: time.Now().UTC()})
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("screening list changed", "user", sess.Username, "kind", req.Kind)
	jsonOut(w, http.StatusOK, map[string]string{"number": num, "kind": req.Kind})
}

// ---------------- contacts import / export ----------------

func (s *Server) handleContactsImport(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	r.Body = http.MaxBytesReader(w, r.Body, 20<<20)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		jsonErr(w, http.StatusRequestEntityTooLarge, "file too large (20 MB max)")
		return
	}
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	var in []store.Contact
	switch {
	case bytes.Contains(bytes.ToUpper(raw[:min(len(raw), 4096)]), []byte("BEGIN:VCARD")):
		in = ParseVCards(raw)
	default:
		in, err = ParseContactsCSV(raw)
		if err != nil {
			jsonErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	added, skipped := 0, 0
	err = s.Store.Update(false, func(st *store.State) error {
		for _, c := range in {
			dup := false
			for _, n := range c.Numbers {
				if screen.ContactFor(st, n.Number) != nil {
					dup = true
				}
			}
			if dup || len(st.Contacts) >= 5000 || !store.ValidContactName(c.Name) || (c.Company != "" && !store.ValidContactName(c.Company)) {
				skipped++
				continue
			}
			c.ID = store.NewID()
			st.Contacts = append(st.Contacts, c)
			added++
		}
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("contacts imported", "user", sess.Username, "added", added, "skipped", skipped)
	jsonOut(w, http.StatusOK, map[string]int{"added": added, "skipped": skipped, "found": len(in)})
}

func labelFromTypes(types string) string {
	t := strings.ToUpper(types)
	switch {
	case strings.Contains(t, "CELL") || strings.Contains(t, "IPHONE") || strings.Contains(t, "MOBILE"):
		return "mobile"
	case strings.Contains(t, "HOME"):
		return "home"
	case strings.Contains(t, "WORK"):
		return "work"
	}
	return "other"
}

func vcardUnescape(v string) string {
	r := strings.NewReplacer(`\,`, ",", `\;`, " ", `\n`, " ", `\N`, " ", `\\`, `\`)
	return r.Replace(v)
}

// ParseVCards reads vCard 2.1/3.0/4.0 (an iPhone or Google export). Photos
// and every field other than names, company and phone numbers are ignored.
func ParseVCards(raw []byte) []store.Contact {
	// Unfold continuation lines.
	var lines []string
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), "\r")
		if (strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t")) && len(lines) > 0 {
			lines[len(lines)-1] += l[1:]
			continue
		}
		// Quoted-printable soft line breaks.
		if n := len(lines); n > 0 && strings.HasSuffix(lines[n-1], "=") && strings.Contains(strings.ToUpper(lines[n-1]), "QUOTED-PRINTABLE") {
			lines[n-1] = lines[n-1][:len(lines[n-1])-1] + l
			continue
		}
		lines = append(lines, l)
	}
	var out []store.Contact
	var cur *store.Contact
	var nField string
	for _, l := range lines {
		key, val, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		params := ""
		name := key
		if i := strings.Index(key, ";"); i >= 0 {
			name, params = key[:i], key[i+1:]
		}
		if i := strings.LastIndex(name, "."); i >= 0 { // item1.TEL
			name = name[i+1:]
		}
		name = strings.ToUpper(name)
		if strings.Contains(strings.ToUpper(params), "QUOTED-PRINTABLE") {
			if b, err := io.ReadAll(quotedprintable.NewReader(strings.NewReader(val))); err == nil {
				val = string(b)
			}
		}
		if !utf8.ValidString(val) {
			val = strings.ToValidUTF8(val, "")
		}
		switch name {
		case "BEGIN":
			cur, nField = &store.Contact{}, ""
		case "END":
			if cur != nil {
				if cur.Name == "" && nField != "" {
					cur.Name = cleanName(nField)
				}
				if cur.Name == "" && cur.Company != "" {
					cur.Name, cur.Company = cur.Company, ""
				}
				if cur.Name == "" && len(cur.Numbers) > 0 {
					cur.Name = cur.Numbers[0].Number
				}
				if len(cur.Numbers) > 0 && cur.Name != "" {
					out = append(out, *cur)
				}
			}
			cur = nil
		case "FN":
			if cur != nil {
				cur.Name = cleanName(vcardUnescape(val))
			}
		case "N":
			if cur != nil {
				parts := strings.Split(val, ";")
				var given, family string
				if len(parts) > 1 {
					given = parts[1]
				}
				family = parts[0]
				nField = vcardUnescape(strings.TrimSpace(given + " " + family))
			}
		case "ORG":
			if cur != nil {
				org, _, _ := strings.Cut(val, ";")
				cur.Company = cleanName(vcardUnescape(org))
			}
		case "TEL":
			if cur == nil || len(cur.Numbers) >= 8 {
				continue
			}
			val = strings.TrimPrefix(strings.TrimPrefix(val, "tel:"), "TEL:")
			num := screen.Normalize(val)
			if num == "" {
				continue
			}
			cur.Numbers = append(cur.Numbers, store.ContactNumber{Label: labelFromTypes(params), Number: num})
		}
	}
	return out
}

// ParseContactsCSV reads a CSV with a header row: name, company, mobile,
// home, work, other (or number/phone), favorite. Without a recognised
// header the columns are taken as name, number.
func ParseContactsCSV(raw []byte) ([]store.Contact, error) {
	r := csv.NewReader(bytes.NewReader(raw))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("could not read the file as vCard or CSV")
	}
	if len(rows) == 0 {
		return nil, nil
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		h = strings.ToLower(strings.TrimSpace(h))
		switch {
		case h == "name" || h == "full name" || h == "display name":
			col["name"] = i
		case h == "first name" || h == "given name":
			col["first"] = i
		case h == "last name" || h == "family name":
			col["last"] = i
		case h == "company" || h == "organization" || strings.HasPrefix(h, "organization 1 - name"):
			col["company"] = i
		case h == "mobile" || h == "cell" || h == "mobile phone":
			col["mobile"] = i
		case h == "home" || h == "home phone":
			col["home"] = i
		case h == "work" || h == "work phone" || h == "business phone":
			col["work"] = i
		case h == "other" || h == "number" || h == "phone" || h == "phone 1 - value":
			col["other"] = i
		case h == "favorite" || h == "favourite":
			col["favorite"] = i
		}
	}
	start := 1
	if len(col) == 0 {
		col = map[string]int{"name": 0, "other": 1}
		start = 0
	}
	get := func(row []string, k string) string {
		if i, ok := col[k]; ok && i < len(row) {
			return strings.TrimSpace(row[i])
		}
		return ""
	}
	var out []store.Contact
	for _, row := range rows[start:] {
		c := store.Contact{Name: cleanName(get(row, "name")), Company: cleanName(get(row, "company"))}
		if c.Name == "" {
			c.Name = cleanName(get(row, "first") + " " + get(row, "last"))
		}
		for _, l := range []string{"mobile", "home", "work", "other"} {
			// "Phone 1 - Value" in Google exports can hold "a ::: b".
			for _, part := range strings.Split(get(row, l), ":::") {
				if n := screen.Normalize(part); n != "" && len(c.Numbers) < 8 {
					c.Numbers = append(c.Numbers, store.ContactNumber{Label: l, Number: n})
				}
			}
		}
		f := strings.ToLower(get(row, "favorite"))
		c.Favorite = f == "1" || f == "yes" || f == "true" || f == "y"
		if c.Name == "" && len(c.Numbers) > 0 {
			c.Name = c.Numbers[0].Number
		}
		if c.Name != "" && len(c.Numbers) > 0 {
			out = append(out, c)
		}
	}
	return out, nil
}

func (s *Server) handleContactsExport(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var cs []store.Contact
	s.Store.Read(func(st *store.State) { cs = append(cs, st.Contacts...) })
	sort.Slice(cs, func(i, j int) bool { return strings.ToLower(cs[i].Name) < strings.ToLower(cs[j].Name) })
	var b bytes.Buffer
	if r.URL.Query().Get("format") == "csv" {
		cw := csv.NewWriter(&b)
		cw.Write([]string{"name", "company", "mobile", "home", "work", "other", "favorite"})
		for _, c := range cs {
			byLabel := map[string][]string{}
			for _, n := range c.Numbers {
				byLabel[n.Label] = append(byLabel[n.Label], n.Number)
			}
			fav := ""
			if c.Favorite {
				fav = "yes"
			}
			cw.Write([]string{csvSafe(c.Name), csvSafe(c.Company), strings.Join(byLabel["mobile"], " ::: "), strings.Join(byLabel["home"], " ::: "),
				strings.Join(byLabel["work"], " ::: "), strings.Join(byLabel["other"], " ::: "), fav})
		}
		cw.Flush()
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="sipdeck-contacts.csv"`)
	} else {
		esc := strings.NewReplacer(`\`, `\\`, ",", `\,`, ";", `\;`)
		tel := map[string]string{"mobile": "CELL", "home": "HOME", "work": "WORK", "other": "VOICE"}
		for _, c := range cs {
			fmt.Fprintf(&b, "BEGIN:VCARD\r\nVERSION:3.0\r\nFN:%s\r\nN:;%s;;;\r\n", esc.Replace(c.Name), esc.Replace(c.Name))
			if c.Company != "" {
				fmt.Fprintf(&b, "ORG:%s\r\n", esc.Replace(c.Company))
			}
			for _, n := range c.Numbers {
				fmt.Fprintf(&b, "TEL;TYPE=%s:%s\r\n", tel[n.Label], n.Number)
			}
			b.WriteString("END:VCARD\r\n")
		}
		w.Header().Set("Content-Type", "text/vcard; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="sipdeck-contacts.vcf"`)
	}
	w.Write(b.Bytes())
}

// csvSafe stops spreadsheet apps from running a cell as a formula.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// ---------------- follow-me ----------------

type followMeRow struct {
	ExtID  string         `json:"extension_id"`
	Number string         `json:"number"`
	Name   string         `json:"name"`
	Config store.FollowMe `json:"config"`
	On     *bool          `json:"on"` // nil when Asterisk can't be asked
	// Unroutable lists follow-me numbers no outbound route can dial (for
	// example after a route was edited), so the page can warn.
	Unroutable []string `json:"unroutable"`
}

func (s *Server) handleFollowMeList(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var rows []followMeRow
	s.Store.Read(func(st *store.State) {
		for _, e := range st.Extensions {
			row := followMeRow{ExtID: e.ID, Number: e.Number, Name: e.Name, Config: e.FollowMe, Unroutable: []string{}}
			if row.Config.Numbers == nil {
				row.Config.Numbers = []string{} // the page expects a list, never null
			}
			for _, n := range e.FollowMe.Numbers {
				if !st.Routable(n) {
					row.Unroutable = append(row.Unroutable, n)
				}
			}
			rows = append(rows, row)
		}
	})
	if s.PBX != nil {
		if vals, err := s.PBX.DBFamily(r.Context(), "SIPDECK_FM"); err == nil {
			for i := range rows {
				on := vals[rows[i].Number] == "1"
				rows[i].On = &on
			}
		}
	}
	if rows == nil {
		rows = []followMeRow{}
	}
	jsonOut(w, http.StatusOK, rows)
}

func (s *Server) handleFollowMeSave(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	id := r.PathValue("id")
	var req struct {
		Config store.FollowMe `json:"config"`
		On     *bool          `json:"on"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	var num string
	var nums []string
	for _, n := range req.Config.Numbers {
		if strings.TrimSpace(n) == "" {
			continue
		}
		t, ok := screen.Typed(n, false)
		if !ok {
			jsonErr(w, http.StatusUnprocessableEntity, "“"+n+"” isn't a phone number")
			return
		}
		nums = append(nums, t)
	}
	req.Config.Numbers = nums
	if req.Config.Numbers == nil {
		req.Config.Numbers = []string{}
	}
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Extensions {
			e := &st.Extensions[i]
			if e.ID != id {
				continue
			}
			num = e.Number
			for i, n := range req.Config.Numbers {
				d := st.DialableForm(n)
				if d == "" {
					return &store.ValidationError{Msg: "Your phones can't call " + n + " yet. Check the number, or allow it in Where calls go, under Going out."}
				}
				req.Config.Numbers[i] = d
			}
			if fmt.Sprint(e.FollowMe) != fmt.Sprint(req.Config) {
				st.Dirty = true
			}
			e.FollowMe = req.Config
			return nil
		}
		return &store.ValidationError{Msg: "extension not found"}
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	if req.On != nil {
		if s.PBX == nil {
			jsonErr(w, http.StatusServiceUnavailable, "Asterisk isn't connected, so this can't be switched now")
			return
		}
		if err := s.PBX.DBSet(r.Context(), "SIPDECK_FM", num, *req.On); err != nil {
			jsonErr(w, http.StatusBadGateway, "Asterisk: "+err.Error())
			return
		}
	}
	s.Log.Info("follow-me changed", "user", sess.Username, "extension", num)
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---------------- phone app (QR) setup ----------------

func (s *Server) handleMobileSetup(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	id := r.PathValue("id")
	var req struct {
		Host      string `json:"host"`
		Transport string `json:"transport"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if s.Mobile == nil {
		jsonErr(w, http.StatusServiceUnavailable, "phone app setup is not available")
		return
	}
	var ext store.Extension
	var tcp bool
	var sipPort int
	found := false
	s.Store.Read(func(st *store.State) {
		tcp, sipPort = st.Settings.EnableTCP, st.Settings.SIPPort
		for _, e := range st.Extensions {
			if e.ID == id {
				ext, found = e, true
			}
		}
	})
	if !found {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	host := strings.TrimSpace(req.Host)
	if host == "" {
		host = s.pbxHost()
	}
	if req.Transport == "" {
		req.Transport = "udp"
	}
	if req.Transport == "tcp" && !tcp {
		jsonErr(w, http.StatusBadRequest, "turn on TCP in Settings first, or use UDP")
		return
	}
	if !store.ValidHost(host) {
		jsonErr(w, http.StatusBadRequest, "set the PBX address in Settings (or type the address the app should use)")
		return
	}
	provHost := s.pbxHost()
	_, port, _ := strings.Cut(s.Cfg.ProvListenAddr, ":")
	if !store.ValidHost(provHost) || port == "" {
		jsonErr(w, http.StatusBadRequest, "set the PBX address in Settings first")
		return
	}
	tok, exp, err := s.Mobile.Issue(id, host, req.Transport)
	if err != nil {
		jsonErr(w, http.StatusBadRequest, err.Error())
		return
	}
	hp := provHost
	if strings.Contains(hp, ":") {
		hp = "[" + hp + "]"
	}
	link := "http://" + hp + ":" + port + "/m/" + tok
	code, err := qr.Encode([]byte(link))
	if err != nil {
		s.fail(w, err)
		return
	}
	img, err := code.PNG(8)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("phone app setup link made", "user", sess.Username, "extension", ext.Number)
	jsonOut(w, http.StatusOK, map[string]any{
		"qr":           "data:image/png;base64," + base64.StdEncoding.EncodeToString(img),
		"link":         link,
		"expires":      exp.UTC(),
		"minutes":      int(mobile.TTL.Minutes()),
		"server":       host,
		"port":         sipPort,
		"username":     ext.Number,
		"transport":    req.Transport,
		"max_contacts": ext.MaxContacts,
	})
}
