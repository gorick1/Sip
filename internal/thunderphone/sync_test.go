package thunderphone

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fake is a ThunderPhone that records what it is asked.
type fake struct {
	mu        sync.Mutex
	agent     string // JSON of agent 12
	endpoints string // JSON array of endpoints
	reqs      []string
	patch409  int    // answer the next n PATCHes with 409
	deployBad int    // fail the next n deploys with 502
	patchResp string // override the PATCH answer
	bodies    map[string]string
	srv       *httptest.Server
}

func newFake(t *testing.T, agent, endpoints string) (*fake, *Client) {
	f := &fake{agent: agent, endpoints: endpoints, bodies: map[string]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		key := r.Method + " " + r.URL.Path
		f.reqs = append(f.reqs, key)
		f.bodies[key] = string(b)
		if r.Header.Get("Authorization") != "Bearer sk_test_key" {
			http.Error(w, `{"detail":"no"}`, 401)
			return
		}
		switch key {
		case "GET /v1/agents/12":
			io.WriteString(w, f.agent)
		case "PATCH /v1/agents/12":
			if f.patch409 > 0 {
				f.patch409--
				http.Error(w, `{"detail":"changed"}`, 409)
				return
			}
			if f.patchResp != "" {
				io.WriteString(w, f.patchResp)
				return
			}
			io.WriteString(w, `{"id":12,"name":"Helper","has_draft":true,"updated_at":"T2"}`)
		case "POST /v1/agents/12/deploy":
			if f.deployBad > 0 {
				f.deployBad--
				http.Error(w, `{"detail":"later"}`, 502)
				return
			}
			io.WriteString(w, `{"id":12,"name":"Helper","has_draft":false,"updated_at":"T3"}`)
		case "GET /v1/sip-endpoints":
			io.WriteString(w, `{"results":`+f.endpoints+`}`)
		case "POST /v1/sip-endpoints/7/rotate-password":
			io.WriteString(w, `{"id":7,"name":"SipDeck","agent_id":12,"username":"u7","password":"newpass","sip_uri":"sip:agent-12-abc@sip.thunderphone.com"}`)
		case "POST /v1/sip-endpoints":
			io.WriteString(w, `{"id":9,"name":"SipDeck","agent_id":12,"username":"u9","password":"firstpass","sip_uri":"sip:agent-12-abc@sip.thunderphone.com"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f, &Client{BaseURL: f.srv.URL + "/v1", Key: "sk_test_key", HTTP: f.srv.Client()}
}

func (f *fake) wrote() bool {
	for _, r := range f.reqs {
		if strings.HasPrefix(r, "PATCH") || strings.HasSuffix(r, "/deploy") {
			return true
		}
	}
	return false
}

const kitchen = `{"name":"Kitchen","number":"sip:201@sipdeck.home.arpa"}`

func TestSyncRefusesDraft(t *testing.T) {
	f, c := newFake(t, `{"id":12,"name":"Helper","has_draft":true,"updated_at":"T1","transfer_destinations":[]}`, `[]`)
	_, err := Sync(context.Background(), c, 12, []Transfer{{"Kitchen", "sip:201@sipdeck.home.arpa"}})
	if !errors.Is(err, ErrDraft) {
		t.Fatalf("want ErrDraft, got %v", err)
	}
	if f.wrote() {
		t.Errorf("must not change or deploy anything: %v", f.reqs)
	}
}

func TestSyncKeepsOtherEntries(t *testing.T) {
	cell := `{"name":"Cell","number":"+14155552671","warm_only":true}`
	f, c := newFake(t, `{"id":12,"name":"Helper","has_draft":false,"updated_at":"T1","transfer_destinations":[`+cell+`,{"name":"Old","number":"sip:999@sipdeck.home.arpa"}]}`, `[]`)
	changed, err := Sync(context.Background(), c, 12, []Transfer{{"Kitchen", "sip:201@sipdeck.home.arpa"}})
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	var patch struct {
		List []json.RawMessage `json:"transfer_destinations"`
		If   string            `json:"if_updated_at"`
	}
	if err := json.Unmarshal([]byte(f.bodies["PATCH /v1/agents/12"]), &patch); err != nil {
		t.Fatal(err)
	}
	if len(patch.List) != 2 || string(patch.List[0]) != cell || string(patch.List[1]) != kitchen || patch.If != "T1" {
		t.Errorf("patch: %s", f.bodies["PATCH /v1/agents/12"])
	}
	if strings.Contains(f.bodies["PATCH /v1/agents/12"], "999") {
		t.Error("the old managed entry must go")
	}
	if !strings.Contains(f.bodies["POST /v1/agents/12/deploy"], `"updated_at":"T2"`) {
		t.Errorf("deploy must use the updated_at from the PATCH: %s", f.bodies["POST /v1/agents/12/deploy"])
	}
}

func TestSyncNameClash(t *testing.T) {
	f, c := newFake(t, `{"id":12,"has_draft":false,"updated_at":"T1","transfer_destinations":[{"name":"kitchen","number":"+14155552671"}]}`, `[]`)
	if _, err := Sync(context.Background(), c, 12, []Transfer{{"Kitchen", "sip:201@sipdeck.home.arpa"}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.bodies["PATCH /v1/agents/12"], `"name":"Kitchen (SipDeck)"`) {
		t.Errorf("patch: %s", f.bodies["PATCH /v1/agents/12"])
	}
}

func TestSyncNoChangeNoWrite(t *testing.T) {
	f, c := newFake(t, `{"id":12,"has_draft":false,"updated_at":"T1","transfer_destinations":[{"name":"Cell","number":"+14155552671"},{"name":"Kitchen","number":"sip:201@sipdeck.home.arpa","platform_ok":false}]}`, `[]`)
	changed, err := Sync(context.Background(), c, 12, []Transfer{{"Kitchen", "sip:201@sipdeck.home.arpa"}})
	if err != nil || changed || f.wrote() {
		t.Errorf("changed=%v err=%v reqs=%v", changed, err, f.reqs)
	}
}

func TestSetupReusesSipDeckEndpoint(t *testing.T) {
	f, c := newFake(t, `{}`, `[{"id":8,"name":"Main PBX","agent_id":12,"auth":"digest","status":"active"},{"id":7,"name":"SipDeck","agent_id":12,"auth":"digest","status":"active"}]`)
	ep, err := Setup(context.Background(), c, 12)
	if err != nil || ep.ID != 7 || ep.Password != "newpass" {
		t.Fatalf("ep=%+v err=%v", ep, err)
	}
	for _, r := range f.reqs {
		if strings.Contains(r, "/8") || r == "POST /v1/sip-endpoints" {
			t.Errorf("must touch only endpoint 7: %v", f.reqs)
		}
	}
}

func TestSetupCreatesWhenMissing(t *testing.T) {
	f, c := newFake(t, `{}`, `[{"id":8,"name":"Main PBX","agent_id":12}]`)
	ep, err := Setup(context.Background(), c, 12)
	if err != nil || ep.ID != 9 {
		t.Fatalf("ep=%+v err=%v", ep, err)
	}
	if !strings.Contains(f.bodies["POST /v1/sip-endpoints"], `"name":"SipDeck"`) {
		t.Errorf("body: %s", f.bodies["POST /v1/sip-endpoints"])
	}
}

func TestAuthRefused(t *testing.T) {
	_, c := newFake(t, `{}`, `[]`)
	c.Key = "wrong"
	if _, err := c.Agents(context.Background()); !errors.Is(err, ErrAuth) {
		t.Errorf("want ErrAuth, got %v", err)
	}
}

func TestSetupReusesOnlyActiveDigestSipDeck(t *testing.T) {
	// A SipDeck endpoint that is disabled, or has no password, is not reused.
	f, c := newFake(t, `{}`, `[{"id":7,"name":"SipDeck","agent_id":12,"auth":"digest","status":"disabled"},{"id":6,"name":"SipDeck","agent_id":12,"auth":"ip_allowlist","status":"active"}]`)
	ep, err := Setup(context.Background(), c, 12)
	if err != nil || ep.ID != 9 {
		t.Fatalf("ep=%+v err=%v reqs=%v", ep, err, f.reqs)
	}
}

func TestEndpointsFollowsNextPage(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			io.WriteString(w, `{"results":[{"id":2,"name":"SipDeck","agent_id":12,"auth":"digest","status":"active"}]}`)
			return
		}
		io.WriteString(w, `{"results":[{"id":1,"name":"Other","agent_id":3}],"next":"`+srv.URL+`/v1/sip-endpoints?page=2"}`)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL + "/v1", Key: "k", HTTP: srv.Client()}
	eps, err := c.Endpoints(context.Background())
	if err != nil || len(eps) != 2 || eps[1].ID != 2 {
		t.Fatalf("eps=%+v err=%v", eps, err)
	}
}

func TestSyncRetriesOnConflict(t *testing.T) {
	f, c := newFake(t, `{"id":12,"has_draft":false,"updated_at":"T1","transfer_destinations":[]}`, `[]`)
	f.patch409 = 1
	changed, err := Sync(context.Background(), c, 12, []Transfer{{"Kitchen", "sip:201@sipdeck.home.arpa"}})
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	reads := 0
	for _, r := range f.reqs {
		if r == "GET /v1/agents/12" {
			reads++
		}
	}
	if reads != 2 {
		t.Errorf("want the agent read again after the 409, reqs=%v", f.reqs)
	}
	f.patch409 = 2
	if _, err := Sync(context.Background(), c, 12, []Transfer{{"Den", "sip:202@sipdeck.home.arpa"}}); err == nil {
		t.Error("a second conflict must be reported, not retried forever")
	}
}

func TestDeployRetriesThenGivesUp(t *testing.T) {
	DeployRetryDelay = 0
	f, c := newFake(t, `{"id":12,"has_draft":false,"updated_at":"T1","transfer_destinations":[]}`, `[]`)
	f.deployBad = 2
	if _, err := Sync(context.Background(), c, 12, []Transfer{{"Kitchen", "sip:201@sipdeck.home.arpa"}}); err != nil {
		t.Fatalf("two failed deploys then a good one must succeed: %v", err)
	}
	n := 0
	for _, r := range f.reqs {
		if strings.HasSuffix(r, "/deploy") {
			n++
		}
	}
	if n != 3 {
		t.Errorf("want 3 deploy attempts, got %d", n)
	}
	f.deployBad = 5
	if _, err := Sync(context.Background(), c, 12, []Transfer{{"Den", "sip:202@sipdeck.home.arpa"}}); !errors.Is(err, ErrNotPublished) {
		t.Errorf("a deploy that keeps failing must be ErrNotPublished, got %v", err)
	}
}

func TestNoDeployWithoutUpdatedAt(t *testing.T) {
	f, c := newFake(t, `{"id":12,"has_draft":false,"updated_at":"T1","transfer_destinations":[]}`, `[]`)
	f.patchResp = `{"id":12,"has_draft":true}`
	if _, err := Sync(context.Background(), c, 12, []Transfer{{"Kitchen", "sip:201@sipdeck.home.arpa"}}); !errors.Is(err, ErrNotPublished) {
		t.Fatalf("must refuse with ErrNotPublished, got %v", err)
	}
	for _, r := range f.reqs {
		if strings.HasSuffix(r, "/deploy") {
			t.Errorf("must not deploy without updated_at: %v", f.reqs)
		}
	}
}

func TestDeployNotRetriedOn4xx(t *testing.T) {
	DeployRetryDelay = 0
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/agents/12":
			io.WriteString(w, `{"id":12,"has_draft":false,"updated_at":"T1","transfer_destinations":[]}`)
		case "PATCH /v1/agents/12":
			io.WriteString(w, `{"id":12,"updated_at":"T2"}`)
		default:
			n++
			http.Error(w, `{"detail":"no"}`, 422)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL + "/v1", Key: "k", HTTP: srv.Client()}
	_, err := Sync(context.Background(), c, 12, []Transfer{{"Kitchen", "sip:201@sipdeck.home.arpa"}})
	if !errors.Is(err, ErrNotPublished) || n != 1 {
		t.Errorf("err=%v deploys=%d, want ErrNotPublished after one try", err, n)
	}
}
