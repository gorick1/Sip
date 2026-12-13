package telnyxline

import (
	"context"
	"net/http"
	"regexp"
	"testing"

	"github.com/gorick1/Sip/internal/telnyxline/fake"
)

func TestClientWritesOnlyWhatItMust(t *testing.T) {
	f := fake.New()
	defer f.Close()
	f.APIKeys["K-test-key"] = true
	c := &Client{BaseURL: f.URL, token: func(context.Context) (string, error) { return "K-test-key", nil }}
	ctx := context.Background()
	for _, bad := range []struct{ m, p string }{
		{http.MethodDelete, "/v2/phone_numbers/n1"},
		{http.MethodPatch, "/v2/credential_connections/c1"},
		{http.MethodPatch, "/v2/phone_numbers/n1/voice"},
		{http.MethodPost, "/v2/messaging_profiles"},
		{http.MethodPost, "/v2/number_orders"},
		{http.MethodPatch, "/v2/phone_numbers/../connections/x"},
	} {
		if _, err := c.write(ctx, bad.m, bad.p, map[string]string{}); err == nil {
			t.Errorf("%s %s was allowed", bad.m, bad.p)
		}
	}
	if len(f.Writes()) != 0 {
		t.Fatalf("a refused write reached Telnyx: %v", f.Writes())
	}
	if err := c.SetNumberConnection(ctx, "n1/../x", "c1"); err == nil {
		t.Fatal("an odd number id was sent")
	}
}

func TestCredentialsFitTelnyx(t *testing.T) {
	user, pw := NewCredentials()
	if !regexp.MustCompile(`^sipdeck[a-z0-9]{10}$`).MatchString(user) || !regexp.MustCompile(`^[A-Za-z0-9]{32}$`).MatchString(pw) {
		t.Fatalf("%q %q", user, pw)
	}
	if u2, p2 := NewCredentials(); u2 == user || p2 == pw {
		t.Fatal("credentials repeat")
	}
}
