package web

import (
	"context"
	"testing"

	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/texting"
)

type countingProv struct{ n int }

func (c *countingProv) Send(context.Context, string, string, string) (string, error) {
	c.n++
	return "x", nil
}
func (c *countingProv) NumberStatus(context.Context, string) (texting.NumberStatus, error) {
	return texting.NumberStatus{}, nil
}

func TestNoSendToArbitraryNumber(t *testing.T) {
	s, h := newTestServer(t)
	p := &countingProv{}
	s.Texting = &texting.Sender{P: p, Msgs: &texting.Messages{Path: t.TempDir() + "/messages.json"},
		State:  s.Store.Snapshot,
		Update: func(f func(*store.State) error) error { return s.Store.Update(false, f) }}
	c := login(t, h, "admin", "correct horse battery")

	// A bare number, with or without a person, is refused and nothing goes out.
	for _, body := range []map[string]any{
		{"to": "+15555550123", "text": "hi"},
		{"to": "+15555550123", "from": "+15555550100", "text": "hi"},
		{"person": "", "from": "+15555550100", "text": "hi", "to": "+15555550123"},
		{"person": "", "from": "+15555550100", "text": "hi"},
		{"person": "aaaaaaaaaaaaaaaa", "from": "+15555550100", "text": "hi"},
	} {
		if rec, _ := c.do("POST", "/api/messages/new", body); rec.Code < 400 {
			t.Errorf("%v: %d", body, rec.Code)
		}
	}
	// A reply to a conversation that doesn't exist, or one named by a bare number.
	for _, conv := range []string{"%2B15555550123", "%2B15555550100%7C%2B15555550123"} {
		if rec, _ := c.do("POST", "/api/messages/"+conv+"/reply", map[string]any{"text": "hi"}); rec.Code < 400 {
			t.Errorf("reply %s: %d", conv, rec.Code)
		}
	}
	if p.n != 0 {
		t.Fatalf("%d texts went out", p.n)
	}
}
