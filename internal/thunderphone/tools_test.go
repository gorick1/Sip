package thunderphone

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// toolsFake is a ThunderPhone with one agent (id 12) and an integrations list.
type toolsFake struct {
	mu       sync.Mutex
	attached []json.RawMessage
	made     int
	deploys  int
	headers  []string // token values received
}

func (f *toolsFake) server(t *testing.T) *Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/agents/12":
			ids, _ := json.Marshal(f.attached)
			fmt.Fprintf(w, `{"id":12,"name":"Helper","has_draft":false,"updated_at":"T1","integration_ids":%s}`, ids)
		case "PATCH /v1/agents/12":
			var in struct {
				IDs []json.RawMessage `json:"integration_ids"`
			}
			json.Unmarshal(b, &in)
			f.attached = in.IDs
			io.WriteString(w, `{"id":12,"updated_at":"T2"}`)
		case "POST /v1/agents/12/deploy":
			f.deploys++
		case "POST /v1/integrations":
			f.made++
			var in IntegrationDef
			json.Unmarshal(b, &in)
			f.headers = append(f.headers, in.Headers[0].Value)
			fmt.Fprintf(w, `{"id":"int_%d"}`, f.made)
		default:
			if strings.HasPrefix(r.URL.Path, "/v1/integrations/") && r.Method == "PATCH" {
				return
			}
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL + "/v1", Key: "sk_test_key"}
}

func (f *toolsFake) attachedText() string {
	var out []string
	for _, r := range f.attached {
		out = append(out, string(r))
	}
	return strings.Join(out, ",")
}

func TestToolsToThunderPhoneKeepsOtherIntegrations(t *testing.T) {
	f := &toolsFake{attached: []json.RawMessage{json.RawMessage(`7`), json.RawMessage(`"someone_elses"`)}}
	c := f.server(t)
	ctx := context.Background()

	ids, err := AddTools(ctx, c, 12, []string{"text_person", "send_alert"}, "https://sipdeck.example.com", "sdt_x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 {
		t.Fatalf("ids: %v", ids)
	}
	got := f.attachedText()
	if !strings.HasPrefix(got, `7,"someone_elses"`) || !strings.Contains(got, `"`+ids["text_person"]+`"`) || !strings.Contains(got, `"`+ids["send_alert"]+`"`) {
		t.Fatalf("after adding: %s", got)
	}
	if f.deploys != 1 {
		t.Fatalf("deploys: %d", f.deploys)
	}

	// Unticking one removes only SipDeck's own; the unrelated ones stay.
	ids, err = AddTools(ctx, c, 12, []string{"text_person"}, "https://sipdeck.example.com", "", ids)
	if err != nil {
		t.Fatal(err)
	}
	got = f.attachedText()
	if got != `7,"someone_elses","`+ids["text_person"]+`"` {
		t.Fatalf("after unticking: %s", got)
	}
	if f.made != 2 {
		t.Fatalf("re-made integrations: %d", f.made)
	}
	if ids["send_alert"] == "" {
		t.Fatal("the unticked tool's integration should be remembered for next time")
	}
}
