package config

import "testing"

func TestPublicListenMustBeLoopback(t *testing.T) {
	t.Setenv("SIPDECK_PUBLIC_LISTEN", "0.0.0.0:8099")
	if _, err := Load(); err == nil {
		t.Fatal("a public door on 0.0.0.0 should not load")
	}
	t.Setenv("SIPDECK_PUBLIC_LISTEN", "127.0.0.1:8099")
	c, err := Load()
	if err != nil || c.PublicListenAddr != "127.0.0.1:8099" {
		t.Fatalf("loopback: %v %v", c, err)
	}
	t.Setenv("SIPDECK_PUBLIC_LISTEN", "")
	if c, err := Load(); err != nil || c.PublicListenAddr != "127.0.0.1:8099" {
		t.Fatalf("default: %v", err)
	}
}

func TestTelnyxURLMustBeSafe(t *testing.T) {
	for _, bad := range []string{"http://telnyx.example.invalid", "http://192.0.2.1:80", "ftp://127.0.0.1", "api.telnyx.com"} {
		t.Setenv("SIPDECK_TELNYX_URL", bad)
		if _, err := Load(); err == nil {
			t.Errorf("%q should not load", bad)
		}
	}
	for _, good := range []string{"", "https://api.telnyx.com", "http://127.0.0.1:19097", "http://localhost:1"} {
		t.Setenv("SIPDECK_TELNYX_URL", good)
		if _, err := Load(); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
}
