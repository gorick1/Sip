package freepbx

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"
)

func mustRead(t *testing.T, b []byte) *Found {
	t.Helper()
	f, err := Read(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	return f
}

func TestReadModernFixture(t *testing.T) {
	f := mustRead(t, BuildFixture(FixtureOpts{}))
	if f.Version != "16.0.40.7" || f.Legacy {
		t.Fatalf("version %q legacy %v", f.Version, f.Legacy)
	}
	by := map[string]User{}
	for _, u := range f.Users {
		by[u.Number] = u
	}
	if len(f.Users) != 6 {
		t.Fatalf("users: %+v", f.Users)
	}
	if u := by["201"]; !u.Voicemail || u.PIN != FixtureVMPin || u.Email != "office@example.invalid" || u.Name != "Office" {
		t.Fatalf("201: %+v", u)
	}
	if by["203"].Voicemail || by["204"].Voicemail {
		t.Fatalf("203/204 should have voicemail off: %+v %+v", by["203"], by["204"])
	}
	if by["206"].Name != "Garage Phone" {
		t.Fatalf("a device with no user row should still count: %+v", by["206"])
	}
	if len(f.SharedBoxes) != 1 || f.SharedBoxes[0].Number != "300" || f.SharedBoxes[0].PIN != "5566" {
		t.Fatalf("shared boxes: %+v", f.SharedBoxes)
	}
	if len(f.RingGroups) != 2 || f.RingGroups[0].Members[3] != "5550177#" || f.RingGroups[0].RingSeconds != 20 {
		t.Fatalf("ring groups: %+v", f.RingGroups)
	}
	if len(f.PageGroups) != 1 || len(f.PageGroups[0].Members) != 3 {
		t.Fatalf("page groups: %+v", f.PageGroups)
	}
	if len(f.Trunks) != 2 || f.Trunks[0].Host != "sip.telnyx.com" || f.Trunks[0].Secret != FixtureTrunkSecret || f.Trunks[0].User != "fixtureuser1" || f.Trunks[0].Register != "send" {
		t.Fatalf("trunks: %+v", f.Trunks)
	}
	if f.Trunks[1].Secret != "" {
		t.Fatalf("the second line has no password: %+v", f.Trunks[1])
	}
	if len(f.Routes) != 5 || len(f.Routes[1].Patterns) != 2 || f.Routes[1].Patterns[0].Prefix != "9" || f.Routes[2].Patterns[0].CID != "5550123" {
		t.Fatalf("routes: %+v", f.Routes)
	}
	if len(f.DIDs) != 6 || f.DIDs[0].Dest != "ext-group,700,1" {
		t.Fatalf("dids: %+v", f.DIDs)
	}
	if len(f.Features) != 4 {
		t.Fatalf("features: %+v", f.Features)
	}
	for _, x := range f.Features {
		if x.Name == "dnd_toggle" && x.Code != "*77" {
			t.Fatalf("a custom code wins over the default: %+v", x)
		}
	}
	if len(f.Contacts) != 1 || len(f.Contacts[0].Numbers) != 2 {
		t.Fatalf("contacts: %+v", f.Contacts)
	}
	want := map[string]int{"Ivr": 2, "Timeconditions": 1}
	for _, p := range f.Other {
		if want[p.Module] != p.Count {
			t.Fatalf("other: %+v", f.Other)
		}
		delete(want, p.Module)
	}
	if len(want) != 0 {
		t.Fatalf("other missing %v: %+v", want, f.Other)
	}
	// Nothing was lost quietly: every odd row is in Dropped with a reason.
	why := map[string]bool{}
	for _, d := range f.Dropped {
		if d.Why == "" || d.State != "cant" {
			t.Fatalf("dropped without a reason: %+v", d)
		}
		why[d.Kind] = true
	}
	for _, k := range []string{"user", "ringgroup", "trunk", "contact"} {
		if !why[k] {
			t.Fatalf("expected a dropped %s: %+v", k, f.Dropped)
		}
	}
	if strings.Contains(fmt.Sprintf("%+v", f), "NotKeptPhoneSecret1") {
		t.Fatal("a phone's own SIP password was read")
	}
}

func TestReadVersionIsTrimmed(t *testing.T) {
	f := mustRead(t, BuildFixture(FixtureOpts{Version: "16.0.1 <script>alert(1)</script> and a very long tail 0123456789"}))
	if len(f.Version) > 32 || strings.ContainsAny(f.Version, "<> ()") {
		t.Fatalf("version %q", f.Version)
	}
}

func TestReadLegacyFixture(t *testing.T) {
	f := mustRead(t, BuildLegacyFixture())
	if !f.Legacy || f.Version != "2.11.0.7" {
		t.Fatalf("legacy %v version %q", f.Legacy, f.Version)
	}
	// users win over devices for name and voicemail, whatever order the tables come in;
	// a device with no user row still adds its person, and nobody is listed twice.
	if len(f.Users) != 4 || f.Users[0].Name != "Office" || !f.Users[0].Voicemail || f.Users[1].Voicemail || f.Users[2].Name != "It's a; Kitchen" ||
		f.Users[3].Number != "204" || f.Users[3].Name != "Spare Phone" {
		t.Fatalf("users: %+v", f.Users)
	}
	for _, d := range f.Dropped {
		if d.Kind == "user" {
			t.Fatalf("a person was dropped as a duplicate: %+v", d)
		}
	}
	if len(f.RingGroups) != 1 || len(f.RingGroups[0].Members) != 2 || len(f.DIDs) != 1 || f.DIDs[0].Number != "5550100" {
		t.Fatalf("groups %+v dids %+v", f.RingGroups, f.DIDs)
	}
	if len(f.Trunks) != 1 || f.Trunks[0].Host != "sip.example.invalid" || f.Trunks[0].Secret != "LegacySecretValue1" || f.Trunks[0].User != "legacyuser" {
		t.Fatalf("trunks: %+v", f.Trunks)
	}
	if len(f.Routes) != 1 || len(f.Routes[0].Trunks) != 1 || f.Routes[0].Trunks[0] != "1" || f.Routes[0].Patterns[0].Pass != "NXXNXXXXXX" {
		t.Fatalf("routes: %+v", f.Routes)
	}
	if len(f.Other) != 1 || f.Other[0].Module != "Ivr" || f.Other[0].Count != 2 {
		t.Fatalf("other: %+v", f.Other)
	}
	if strings.Contains(fmt.Sprintf("%+v", f), "NotKeptPhoneSecret1") {
		t.Fatal("a phone's own SIP password was read")
	}
}

// ---- hostile archives ----

func coreJSON(configs string) []byte { return []byte(`{"configs":` + configs + `}`) }

func tarOf(t *testing.T, hs []tar.Header, bodies [][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for i := range hs {
		h := hs[i]
		if h.Typeflag == 0 {
			h.Typeflag = tar.TypeReg
		}
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(bodies[i]))
		}
		h.Mode = 0o644
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write(bodies[i])
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestHostileArchives(t *testing.T) {
	validCore := coreJSON(`{"Users":{"users":[{"extension":"201","name":"Office","voicemail":"default"}]}}`)
	big := append(append([]byte(`{"configs":{"pad":"`), bytes.Repeat([]byte("a"), 40<<20)...), []byte(`"}}`)...)
	trunc := BuildFixture(FixtureOpts{})
	trunc = trunc[:len(trunc)*6/10]
	type tc struct {
		name    string
		data    []byte
		wantErr bool   // nothing readable
		problem string // a Problem containing this when something was read
		users   int
	}
	cases := []tc{
		{name: "dot-dot name", data: tarOf(t, []tar.Header{{Name: "../modulejson/Core.json"}}, [][]byte{validCore}), wantErr: true},
		{name: "dot-dot inside", data: tarOf(t, []tar.Header{{Name: "modulejson/../../Core.json"}}, [][]byte{validCore}), wantErr: true},
		{name: "absolute name", data: tarOf(t, []tar.Header{{Name: "/modulejson/Core.json"}}, [][]byte{validCore}), wantErr: true},
		{name: "absolute etc", data: tarOf(t, []tar.Header{{Name: "/etc/x"}}, [][]byte{[]byte("x")}), wantErr: true},
		{name: "symlink Core.json", data: tarOf(t, []tar.Header{{Name: "modulejson/Core.json", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}}, [][]byte{nil}), wantErr: true},
		{name: "hard link Core.json", data: tarOf(t, []tar.Header{{Name: "modulejson/Core.json", Typeflag: tar.TypeLink, Linkname: "modulejson/Other.json"}}, [][]byte{nil}), wantErr: true},
		{name: "40 MiB Core.json", data: tarOf(t, []tar.Header{{Name: "modulejson/Core.json"}, {Name: "modulejson/Ringgroups.json"}},
			[][]byte{big, coreJSON(`{"groups":[{"grpnum":"700","description":"All","grplist":"201"}]}`)}), problem: "larger than 32 MiB"},
		{name: "truncated gzip", data: trunc},
		{name: "zip renamed", data: append([]byte("PK\x03\x04"), bytes.Repeat([]byte{0}, 200)...), wantErr: true},
		{name: "not a tar", data: func() []byte {
			var b bytes.Buffer
			g := gzip.NewWriter(&b)
			g.Write(bytes.Repeat([]byte("hello world "), 500))
			g.Close()
			return b.Bytes()
		}(), wantErr: true},
		{name: "empty", data: nil, wantErr: true},
		{name: "wrong types: Users is a number", data: tarOf(t, []tar.Header{{Name: "modulejson/Core.json"}},
			[][]byte{coreJSON(`{"Users":5,"Did":[{"extension":"5550100","destination":"ext-local,201,1"}]}`)}), problem: "list of people"},
		{name: "wrong types: users is a string", data: tarOf(t, []tar.Header{{Name: "modulejson/Core.json"}},
			[][]byte{coreJSON(`{"Users":{"users":"nope"},"Trunks":[1,2],"Routing":"x","Did":{"did":[1,"a",{"extension":5550100}]},"features":7}`)}), problem: "list of people"},
		{name: "wrong types: rows", data: tarOf(t, []tar.Header{{Name: "modulejson/Core.json"}},
			[][]byte{coreJSON(`{"Users":{"users":["x",5,{"extension":{"a":1},"name":["b"]},{"extension":201,"name":"Num"}]}}`)}), problem: "couldn't be read", users: 1},
		{name: "wrong types: whole file", data: tarOf(t, []tar.Header{{Name: "modulejson/Core.json"}}, [][]byte{[]byte(`[1,2,3]`)}), problem: "isn't in a shape"},
		{name: "wrong types: not JSON", data: tarOf(t, []tar.Header{{Name: "modulejson/Core.json"}}, [][]byte{[]byte("not json at all")}), problem: "isn't in a shape"},
		{name: "link next to a real file", data: tarOf(t, []tar.Header{{Name: "evil", Typeflag: tar.TypeSymlink, Linkname: "/"}, {Name: "modulejson/Core.json"}},
			[][]byte{nil, validCore}), problem: "ignored", users: 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, err := Read(bytes.NewReader(c.data))
			if c.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %+v", f)
				}
				if err.Error() == "" {
					t.Fatal("empty error")
				}
				return
			}
			if err != nil {
				if c.name == "truncated gzip" {
					return // a clear error is fine too
				}
				t.Fatalf("unexpected error %v", err)
			}
			if c.name == "truncated gzip" {
				if len(f.Problems) == 0 {
					t.Fatal("a cut-off file should say so")
				}
				return
			}
			found := false
			for _, p := range f.Problems {
				if strings.Contains(p, c.problem) {
					found = true
				}
			}
			if !found {
				t.Fatalf("want a problem with %q, got %q", c.problem, f.Problems)
			}
			if c.users != 0 && len(f.Users) != c.users {
				t.Fatalf("users: %+v", f.Users)
			}
		})
	}
}

// A bomb is a huge entry that compresses to nothing. It is generated as a
// stream, never held in memory, and the reader must stop and not hang.
func TestGzipBomb(t *testing.T) {
	old := maxTotal
	maxTotal = 24 << 20
	defer func() { maxTotal = old }()
	for _, withCore := range []bool{false, true} {
		pr, pw := io.Pipe()
		go func() {
			gz, _ := gzip.NewWriterLevel(pw, gzip.BestSpeed)
			tw := tar.NewWriter(gz)
			if withCore {
				core := coreJSON(`{"Users":{"users":[{"extension":"201","name":"Office","voicemail":"default"}]}}`)
				tw.WriteHeader(&tar.Header{Name: "modulejson/Core.json", Mode: 0o644, Size: int64(len(core)), Typeflag: tar.TypeReg})
				tw.Write(core)
			}
			const five = int64(5) << 30
			tw.WriteHeader(&tar.Header{Name: "files/bomb.bin", Mode: 0o644, Size: five, Typeflag: tar.TypeReg})
			chunk := make([]byte, 1<<20)
			for sent := int64(0); sent < five; sent += int64(len(chunk)) {
				if _, err := tw.Write(chunk); err != nil {
					return // the reader gave up: good
				}
			}
			tw.Close()
			gz.Close()
			pw.Close()
		}()
		done := make(chan struct{})
		var f *Found
		var err error
		go func() { f, err = Read(pr); close(done) }()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("reading a bomb did not stop")
		}
		pr.Close() // the upload is closed, which frees the writer
		if withCore {
			if err != nil || len(f.Users) != 1 {
				t.Fatalf("the part before the bomb should be kept: %v %+v", err, f)
			}
			if !containsAny(f.Problems, "larger than SipDeck will read") {
				t.Fatalf("problems: %q", f.Problems)
			}
		} else if err == nil {
			t.Fatalf("a bomb alone should be an error, got %+v", f)
		}
	}
}

func containsAny(list []string, sub string) bool {
	for _, s := range list {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func TestOversizeSQLStopsAtLimit(t *testing.T) {
	old := maxSQL
	maxSQL = 1 << 20
	defer func() { maxSQL = old }()
	var sb strings.Builder
	sb.WriteString("CREATE TABLE `users` (`extension` varchar(20), `name` varchar(50), `voicemail` varchar(20));\nINSERT INTO `users` VALUES ('201','Office','default');\n")
	sb.WriteString("CREATE TABLE `cdr` (`x` text);\nINSERT INTO `cdr` VALUES ('")
	sb.WriteString(strings.Repeat("z", 3<<20))
	sb.WriteString("');\n")
	f := mustRead(t, tarGz([]entry{{"mysql-x.sql", []byte(sb.String())}}))
	if len(f.Users) != 1 || !containsAny(f.Problems, "larger than 1 MiB") {
		t.Fatalf("users %+v problems %q", f.Users, f.Problems)
	}
}

func TestListCapsPlusOne(t *testing.T) {
	var users, dids []string
	for i := 0; i < CapExtensions+1; i++ {
		users = append(users, fmt.Sprintf(`{"extension":"%d","name":"P %d","voicemail":"novm"}`, 1000+i, i))
	}
	for i := 0; i < CapDIDs+1; i++ {
		dids = append(dids, fmt.Sprintf(`{"extension":"555%07d","destination":"app-blackhole,hangup,1"}`, i))
	}
	core := coreJSON(`{"Users":{"users":[` + strings.Join(users, ",") + `]},"Did":[` + strings.Join(dids, ",") + `]}`)
	f := mustRead(t, tarOf(t, []tar.Header{{Name: "modulejson/Core.json"}}, [][]byte{core}))
	if len(f.Users) != CapExtensions || len(f.DIDs) != CapDIDs {
		t.Fatalf("users %d dids %d", len(f.Users), len(f.DIDs))
	}
	n := 0
	for _, d := range f.Dropped {
		if strings.Contains(d.Why, "Too many in one backup") {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("the extras should be listed: %+v", f.Dropped)
	}
}

func TestParseDest(t *testing.T) {
	cases := map[string]Dest{
		"from-did-direct,201,1":  {Kind: "extension", Target: "201"},
		"ext-local,201,1":        {Kind: "extension", Target: "201"},
		"ext-local,vmu201,1":     {Kind: "voicemail", Target: "201"},
		"ext-local,vmb201,1":     {Kind: "voicemail", Target: "201"},
		"ext-local,vms201,1":     {Kind: "voicemail", Target: "201"},
		"ext-local,vmi201,1":     {Kind: "voicemail", Target: "201"},
		"ext-group,700,1":        {Kind: "ringgroup", Target: "700"},
		"ext-paging,600,1":       {Kind: "page", Target: "600"},
		"app-blackhole,hangup,1": {Kind: "hangup"},
		"ivr-3,s,1":              {Kind: "other"},
		"ext-local,vmuabc,1":     {Kind: "other"},
		"ext-group,700,2":        {Kind: "other"},
		"":                       {Kind: "other"},
		"garbage":                {Kind: "other"},
		"from-did-direct,,1":     {Kind: "other"},
	}
	for in, want := range cases {
		got := ParseDest(in)
		if got.Kind != want.Kind || got.Target != want.Target {
			t.Errorf("%q: got %+v want %+v", in, got, want)
		}
	}
}

func TestSQLParser(t *testing.T) {
	dump := "-- a comment; with a semicolon\n" +
		"/*!40101 SET @x = 1 */;\n" +
		"LOCK TABLES `t` WRITE;\n" +
		"CREATE TABLE `t` (\n  `a` varchar(10) NOT NULL default 'x,y',\n  `b` varchar(10),\n  `c` int(11),\n  PRIMARY KEY (`a`),\n  KEY `k` (`b`)\n) ENGINE=InnoDB;\n" +
		"INSERT INTO `t` (`b`,`a`) VALUES ('B1','A1');\n" +
		"INSERT INTO `t` (`a`,`b`,`c`) VALUES ('A2','B2',2),('it\\'s','a''b',NULL),('semi;colon','q\"q',0x41);\n" +
		"INSERT INTO `t` VALUES ('A4','B4',4);\n" +
		"INSERT INTO `other` VALUES ('ignored');\n" +
		"INSERT INTO `t` VALUES (_binary 'A5','B5',-5);\n"
	res, err := parseSQL(strings.NewReader(dump), map[string]sqlWant{"t": {cap: 100}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows := res.Rows["t"]
	if len(rows) != 6 {
		t.Fatalf("rows: %+v", rows)
	}
	chk := func(i int, a, b, c string) {
		t.Helper()
		if rows[i]["a"] != a || rows[i]["b"] != b || rows[i]["c"] != c {
			t.Fatalf("row %d = %+v, want a=%q b=%q c=%q", i, rows[i], a, b, c)
		}
	}
	// Two INSERTs with different column lists map by name; the first one's
	// rows are not re-mapped by the second.
	chk(0, "A1", "B1", "")
	chk(1, "A2", "B2", "2")
	chk(2, "it's", "a'b", "")
	chk(3, "semi;colon", `q"q`, "0x41")
	chk(4, "A4", "B4", "4")
	chk(5, "A5", "B5", "-5")
	if _, ok := res.Rows["other"]; ok {
		t.Fatal("kept an unwanted table")
	}
}

func TestSQLKeepsOnlyUsedTables(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("CREATE TABLE `big` (`x` varchar(20));\nINSERT INTO `big` VALUES ")
	for i := 0; i < 30000; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb, "('row %d')", i)
	}
	sb.WriteString(";\nCREATE TABLE `users` (`extension` varchar(20));\nINSERT INTO `users` VALUES ")
	for i := 0; i < 12; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb, "('%d')", 200+i)
	}
	sb.WriteString(";\nCREATE TABLE `ivr_details` (`id` int);\nINSERT INTO `ivr_details` VALUES (1),(2),(3);\n")
	res, err := parseSQL(strings.NewReader(sb.String()), map[string]sqlWant{"users": {cap: 10}}, map[string]bool{"ivr_details": true})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.Rows["big"]; ok || res.Counts["big"] != 0 {
		t.Fatalf("an unrelated table was kept or counted: %d", res.Counts["big"])
	}
	if len(res.Rows["users"]) != 10 || !res.Over["users"] {
		t.Fatalf("the cap: %d over=%v", len(res.Rows["users"]), res.Over["users"])
	}
	if res.Counts["ivr_details"] != 3 || len(res.Rows["ivr_details"]) != 0 {
		t.Fatalf("counted table: %+v", res.Counts)
	}
}

func TestSQLTruncatedAndReadError(t *testing.T) {
	dump := "CREATE TABLE `users` (`extension` varchar(20));\nINSERT INTO `users` VALUES ('201'),('202'),('2"
	res, err := parseSQL(strings.NewReader(dump), map[string]sqlWant{"users": {cap: 10}}, nil)
	if err != nil {
		t.Fatalf("a cut-off dump is not an error: %v", err)
	}
	if len(res.Rows["users"]) < 2 {
		t.Fatalf("rows before the cut should be kept: %+v", res.Rows)
	}
	bad := io.MultiReader(strings.NewReader("CREATE TABLE `users` (`extension` varchar(20));\nINSERT INTO `users` VALUES ('201'),"), errReader{})
	res, err = parseSQL(bad, map[string]sqlWant{"users": {cap: 10}}, nil)
	if err == nil || len(res.Rows["users"]) != 1 {
		t.Fatalf("err %v rows %+v", err, res.Rows)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

// One enormous row in a dump uses memory in proportion to nothing: it's dropped.
func TestWideSQLRowIsBounded(t *testing.T) {
	const n = 4 << 20 // values in the row
	var sb strings.Builder
	sb.WriteString("CREATE TABLE `users` (`extension` varchar(20), `name` varchar(50));\nINSERT INTO `users` VALUES ('201','Fine'),(")
	sb.WriteString(strings.Repeat("'',", n))
	sb.WriteString("''),('202','AlsoFine');\n")
	sb.WriteString("CREATE TABLE `ivr_details` (`id` int);\nINSERT INTO `ivr_details` VALUES (")
	sb.WriteString(strings.Repeat("1,", n))
	sb.WriteString("1);\n")
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	res, err := parseSQL(strings.NewReader(sb.String()), map[string]sqlWant{"users": {cap: 100}}, map[string]bool{"ivr_details": true})
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	if rows := res.Rows["users"]; len(rows) != 2 || rows[0]["name"] != "Fine" || rows[1]["extension"] != "202" || res.Wide["users"] != 1 {
		t.Fatalf("rows %v wide %v", res.Rows["users"], res.Wide)
	}
	if res.Counts["ivr_details"] != 1 {
		t.Fatalf("counts %v", res.Counts)
	}
	// The input alone is about 12 MB; a row kept in full would need hundreds.
	if grown := int64(after.TotalAlloc - before.TotalAlloc); grown > 64<<20 {
		t.Fatalf("parsing allocated %d MiB for one wide row", grown>>20)
	}
}

// A table definition with millions of columns is bounded too.
func TestWideCreateTableIsBounded(t *testing.T) {
	const n = 2 << 20
	var sb strings.Builder
	sb.WriteString("CREATE TABLE `users` (")
	sb.WriteString(strings.Repeat("`c`,", n))
	sb.WriteString("`last`);\nINSERT INTO `users` VALUES ('201','Fine');\n")
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	res, err := parseSQL(strings.NewReader(sb.String()), map[string]sqlWant{"users": {cap: 10}}, nil)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	if res.Wide["users"] != 1 || len(res.Rows["users"]) != 0 {
		t.Fatalf("rows %v wide %v", res.Rows["users"], res.Wide)
	}
	if grown := int64(after.TotalAlloc - before.TotalAlloc); grown > 32<<20 {
		t.Fatalf("parsing allocated %d MiB for one wide table definition", grown>>20)
	}
}
