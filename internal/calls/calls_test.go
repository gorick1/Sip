package calls

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/ami"
)

func cdr(kv ...string) ami.Message {
	m := ami.Message{"Event": "Cdr"}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

func TestFromCdr(t *testing.T) {
	now := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		m    ami.Message
		ok   bool
		dir  string
		disp string
		by   string
	}{
		{"inbound answered", cdr("UniqueID", "1.1", "Source", "+15551234567", "Destination", "+15550000000", "CallerID", `"Jane Doe" <+15551234567>`,
			"Channel", "PJSIP/trunk-abc123-00000001", "DestinationChannel", "PJSIP/101-00000002", "Duration", "30", "BillableSeconds", "20", "Disposition", "ANSWERED", "LastApplication", "Dial"), true, "in", "answered", "101"},
		{"inbound voicemail", cdr("UniqueID", "1.2", "Source", "+1555", "Channel", "PJSIP/trunk-abc123-00000003", "Duration", "40", "BillableSeconds", "35", "Disposition", "ANSWERED", "LastApplication", "VoiceMail"), true, "in", "voicemail", ""},
		{"inbound only met the screener", cdr("UniqueID", "1.9", "Source", "+1555", "Channel", "PJSIP/trunk-abc123-00000011", "Duration", "3", "BillableSeconds", "3", "Disposition", "ANSWERED", "LastApplication", "AGI"), true, "in", "missed", ""},
		{"inbound to follow-me", cdr("UniqueID", "1.10", "Source", "+1555", "Channel", "PJSIP/trunk-abc123-00000012", "DestinationChannel", "Local/15552223333@sipdeck-fmout-00000001;1", "Duration", "30", "BillableSeconds", "25", "Disposition", "ANSWERED", "LastApplication", "Dial"), true, "in", "answered", ""},
		{"inbound missed", cdr("UniqueID", "1.3", "Source", "+1555", "Channel", "PJSIP/trunk-abc123-00000004", "DestinationChannel", "PJSIP/101-00000005", "Duration", "20", "BillableSeconds", "0", "Disposition", "NO ANSWER"), true, "in", "missed", ""},
		{"outbound", cdr("UniqueID", "1.4", "Source", "101", "Destination", "5551234", "Channel", "PJSIP/101-00000006", "DestinationChannel", "PJSIP/trunk-abc123-00000007", "Duration", "9", "BillableSeconds", "5", "Disposition", "ANSWERED"), true, "out", "answered", ""},
		{"internal busy", cdr("UniqueID", "1.5", "Source", "101", "Destination", "102", "Channel", "PJSIP/101-00000008", "DestinationChannel", "PJSIP/102-00000009", "Duration", "1", "Disposition", "BUSY"), true, "internal", "busy", ""},
		{"local half", cdr("UniqueID", "1.6", "Channel", "Local/101@sipdeck-fmout-00000001;2", "Disposition", "ANSWERED"), false, "", "", ""},
		{"door ;1", cdr("UniqueID", "1.7", "Channel", "Local/s@sipdeck-door-abc-00000001;1", "Disposition", "ANSWERED"), false, "", "", ""},
		{"door ;2", cdr("UniqueID", "1.8", "Channel", "Local/s@sipdeck-door-abc-00000001;2", "DestinationChannel", "PJSIP/102-0000000a", "Duration", "12", "BillableSeconds", "8", "Disposition", "ANSWERED"), true, "door", "answered", "102"},
	}
	for _, c := range cases {
		r, ok := FromCdr(c.m, now)
		if ok != c.ok {
			t.Fatalf("%s: ok=%v", c.name, ok)
		}
		if !ok {
			continue
		}
		if r.Direction != c.dir || r.Disposition != c.disp || r.AnsweredBy != c.by {
			t.Errorf("%s: got %s/%s/%q", c.name, r.Direction, r.Disposition, r.AnsweredBy)
		}
	}
	r, _ := FromCdr(cases[0].m, now)
	if r.FromName != "Jane Doe" || r.Trunk != "trunk-abc123" || !r.Start.Equal(now.Add(-30*time.Second)) || r.Talk != 20 {
		t.Errorf("record %+v", r)
	}
	// Hostile values are clipped and stripped.
	r, _ = FromCdr(cdr("UniqueID", "x", "Source", "1\x002\n3", "Duration", "-5", "BillableSeconds", "99"), now)
	if r.From != "123" || r.Duration != 0 || r.Talk != 0 {
		t.Errorf("sanitise %+v", r)
	}
}

func TestHistory(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
	// An expired month file is pruned on load.
	os.WriteFile(filepath.Join(dir, "calls-2025-01.jsonl"), []byte(`{"id":"old","start":"2025-01-02T00:00:00Z"}`+"\n"), 0o600)
	h := &History{Dir: dir, now: func() time.Time { return now }}
	if err := h.Load(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "calls-2025-01.jsonl")); !os.IsNotExist(err) {
		t.Fatal("old month not pruned")
	}
	var got []Record
	h.Subscribe(func(r Record) { got = append(got, r) })
	add := func(id, from, dir, disp string, ago time.Duration, talk int) {
		if err := h.Add(Record{ID: id, From: from, To: "101", FromName: "Name " + id, Direction: dir, Disposition: disp, Start: now.Add(-ago), Talk: talk}); err != nil {
			t.Fatal(err)
		}
	}
	add("a", "+15551110000", "in", "answered", 3*time.Hour, 60)
	add("b", "+15552220000", "in", "missed", 2*time.Hour, 0)
	add("c", "101", "out", "answered", 1*time.Hour, 30)
	add("c", "101", "out", "answered", 1*time.Hour, 30) // same UniqueID: kept as c-2
	add("d", "door", "door", "answered", 30*time.Minute, 5)
	add("e", "102", "internal", "answered", 40*24*time.Hour, 5) // last month
	if len(got) != 6 || got[3].ID != "c-2" {
		t.Fatalf("subscribers saw %d", len(got))
	}
	rs, total := h.Find(Query{}, nil)
	if total != 6 || rs[0].ID != "d" || rs[5].ID != "e" {
		t.Fatalf("find all %d %+v", total, rs)
	}
	if rs, _ = h.Find(Query{Text: "222"}, nil); len(rs) != 1 || rs[0].ID != "b" {
		t.Fatalf("text %+v", rs)
	}
	if rs, _ = h.Find(Query{Text: "name a"}, nil); len(rs) != 1 || rs[0].ID != "a" {
		t.Fatalf("name %+v", rs)
	}
	if rs, _ = h.Find(Query{Disposition: "missed"}, nil); len(rs) != 1 {
		t.Fatalf("disp %+v", rs)
	}
	if rs, total = h.Find(Query{Limit: 2, Offset: 1}, nil); len(rs) != 2 || total != 6 || rs[0].ID != "c" && rs[0].ID != "c-2" {
		t.Fatalf("page %+v", rs)
	}
	if rs, _ = h.Find(Query{Since: now.Add(-24 * time.Hour)}, nil); len(rs) != 5 {
		t.Fatalf("since %d", len(rs))
	}
	if rs, _ = h.Find(Query{Text: "zzz"}, func(r Record, t string) bool { return r.ID == "a" }); len(rs) != 1 {
		t.Fatal("extra matcher")
	}
	st := h.Stats(now.Add(-24 * time.Hour))
	if st.Total != 4 || st.Inbound != 2 || st.Missed != 1 || st.Outbound != 2 || st.TalkSecs != 120 {
		t.Fatalf("stats %+v", st)
	}
	// Reload from disk keeps everything and the file is private.
	h2 := &History{Dir: dir, now: h.now}
	h2.Load()
	if _, total := h2.Find(Query{}, nil); total != 6 {
		t.Fatalf("reload %d", total)
	}
	fi, _ := os.Stat(filepath.Join(dir, "calls-2026-12.jsonl"))
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if err := h2.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, total := h2.Find(Query{}, nil); total != 0 {
		t.Fatal("clear")
	}
}

type fakeAMI struct {
	evs     []ami.Message
	actions []ami.Message
}

func (f *fakeAMI) List(ctx context.Context, action string, _ ami.Message) ([]ami.Message, error) {
	return f.evs, nil
}
func (f *fakeAMI) Action(ctx context.Context, action string, m ami.Message) (ami.Message, error) {
	m2 := ami.Message{"Action": action}
	for k, v := range m {
		m2[k] = v
	}
	f.actions = append(f.actions, m2)
	return ami.Message{"Response": "Success"}, nil
}

func TestOnAMIFollowOn(t *testing.T) {
	now := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
	h := &History{Dir: t.TempDir(), now: func() time.Time { return now }}
	// An outgoing call: the Source is already the trunk caller ID.
	h.OnAMI(cdr("UniqueID", "9.1", "Source", "5550000", "Destination", "5552223333", "Channel", "PJSIP/100-00000009",
		"DestinationChannel", "PJSIP/trunk-abc123-0000000a", "Duration", "30", "BillableSeconds", "0", "Disposition", "NO ANSWER"))
	// …then the empty follow-on record from Congestion().
	h.OnAMI(cdr("UniqueID", "9.1", "Source", "5550000", "Destination", "5552223333", "Channel", "PJSIP/100-00000009",
		"LastApplication", "Congestion", "Duration", "0", "Disposition", "CONGESTION"))
	// A call to an unregistered phone is kept even though it looks the same.
	h.OnAMI(cdr("UniqueID", "9.2", "Source", "101", "Destination", "102", "Channel", "PJSIP/101-0000000b",
		"LastApplication", "Congestion", "Duration", "0", "Disposition", "CONGESTION"))
	// A transfer: the second record keeps the first Destination.
	h.OnAMI(cdr("UniqueID", "9.3", "Source", "101", "Destination", "100", "Channel", "PJSIP/101-0000000c", "DestinationChannel", "PJSIP/100-0000000d",
		"Duration", "4", "BillableSeconds", "4", "Disposition", "ANSWERED"))
	h.OnAMI(cdr("UniqueID", "9.3", "Source", "101", "Destination", "100", "Channel", "PJSIP/101-0000000c", "DestinationChannel", "PJSIP/102-0000000e",
		"Duration", "4", "BillableSeconds", "4", "Disposition", "ANSWERED"))
	var leg *Record
	all, _ := h.Find(Query{}, nil)
	for i := range all {
		if all[i].ID == "9.3-2" {
			leg = &all[i]
		}
	}
	if leg == nil || leg.To != "102" || !leg.Transferred {
		t.Fatalf("transfer leg %+v", all)
	}
	h.Clear()
	h.OnAMI(cdr("UniqueID", "9.1", "Source", "5550000", "Destination", "5552223333", "Channel", "PJSIP/100-00000009",
		"DestinationChannel", "PJSIP/trunk-abc123-0000000a", "Duration", "30", "BillableSeconds", "0", "Disposition", "NO ANSWER"))
	h.OnAMI(cdr("UniqueID", "9.2", "Source", "101", "Destination", "102", "Channel", "PJSIP/101-0000000b",
		"LastApplication", "Congestion", "Duration", "0", "Disposition", "CONGESTION"))
	rs, total := h.Find(Query{}, nil)
	if total != 2 || rs[1].From != "100" || rs[1].Direction != "out" || rs[0].Disposition != "failed" {
		t.Fatalf("%d %+v", total, rs)
	}
}

func TestLive(t *testing.T) {
	f := &fakeAMI{evs: []ami.Message{
		{"Event": "CoreShowChannel", "Channel": "PJSIP/101-00000002", "Uniqueid": "2", "Linkedid": "1", "CallerIDNum": "101", "ConnectedLineNum": "+1555", "Duration": "00:01:05", "BridgeId": "x", "ChannelStateDesc": "Up"},
		{"Event": "CoreShowChannel", "Channel": "PJSIP/trunk-abc-00000001", "Uniqueid": "1", "Linkedid": "1", "CallerIDNum": "+1555", "CallerIDName": "<unknown>", "Duration": "00:01:10", "BridgeId": "x", "ChannelStateDesc": "Up"},
		{"Event": "CoreShowChannel", "Channel": "PJSIP/102-00000003", "Uniqueid": "3", "Linkedid": "3", "CallerIDNum": "102", "Duration": "00:00:04", "Application": "VoiceMailMain"},
	}}
	calls, err := Live(context.Background(), f)
	if err != nil || len(calls) != 2 {
		t.Fatal(calls, err)
	}
	c := calls[0]
	if c.Direction != "in" || c.Seconds != 70 || c.Channels[0].Channel != "PJSIP/trunk-abc-00000001" || c.Channels[0].Name != "" || !c.Channels[1].Bridged {
		t.Fatalf("%+v", c)
	}
	if calls[1].Direction != "internal" {
		t.Fatalf("%+v", calls[1])
	}
	ctx := context.Background()
	if err := Hangup(ctx, f, "PJSIP/999-00000009"); err != ErrNoChannel {
		t.Fatal("hangup of an unknown channel", err)
	}
	if err := Hangup(ctx, f, "PJSIP/101-00000002\r\nAction: Originate"); err == nil {
		t.Fatal("injection accepted")
	}
	if err := Hangup(ctx, f, "PJSIP/101-00000002"); err != nil || f.actions[0]["Action"] != "Hangup" {
		t.Fatal(err, f.actions)
	}
	if err := Transfer(ctx, f, "PJSIP/trunk-abc-00000001", "10a"); err == nil {
		t.Fatal("bad target accepted")
	}
	if err := Transfer(ctx, f, "PJSIP/trunk-abc-00000001", "102"); err != nil {
		t.Fatal(err)
	}
	last := f.actions[len(f.actions)-1]
	if last["Action"] != "Redirect" || last["Exten"] != "102" || last["Context"] != "sipdeck-internal" {
		t.Fatal(last)
	}
}
