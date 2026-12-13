package pbx

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/gen"
	"github.com/gorick1/Sip/internal/store"
)

// staleBox is a PBX with a few extensions and the generated files written the
// way Apply writes them, from the same renderer.
func staleBox(t *testing.T, applied bool) *PBX {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	err = st.Update(false, func(s *store.State) error {
		s.Extensions = []store.Extension{
			{ID: store.NewID(), Number: "100", Name: "Alex", Secret: "s1s1s1s1s1s1s1s1", Codecs: []string{"ulaw"}, MaxContacts: 1, Voicemail: true, VMPin: "1234"},
			{ID: store.NewID(), Number: "101", Name: "Kitchen", Secret: "s2s2s2s2s2s2s2s2", Codecs: []string{"ulaw"}, MaxContacts: 1},
		}
		if applied {
			now := time.Now()
			s.AppliedAt = &now
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	p := &PBX{Store: st, AsteriskDir: t.TempDir(), Paths: gen.Paths{SoundsDir: "/sounds", AGIAddr: "127.0.0.1:4573", AudioAddr: "127.0.0.1:4574"}}
	if applied {
		files, err := gen.Render(st.Snapshot(), p.Paths)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range gen.Owned {
			if err := os.WriteFile(filepath.Join(p.AsteriskDir, f.Name), []byte(files[f.Name]), 0o640); err != nil {
				t.Fatal(err)
			}
		}
	}
	return p
}

func dirty(p *PBX) (d bool) {
	p.Store.Read(func(s *store.State) { d = s.Dirty })
	return
}

func TestRenderIsRepeatable(t *testing.T) {
	p := staleBox(t, false)
	a, err := gen.Render(p.Store.Snapshot(), p.Paths)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		b, err := gen.Render(p.Store.Snapshot(), p.Paths)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(a, b) {
			t.Fatal("rendering the same state twice gave different files")
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestMarkStale(t *testing.T) {
	// Files match what would be rendered now: nothing to do.
	p := staleBox(t, true)
	if err := p.MarkStale(); err != nil || dirty(p) {
		t.Fatalf("matching files: err=%v dirty=%v", err, dirty(p))
	}

	// A file changed on disk (an update changed what SipDeck generates).
	must(t, os.WriteFile(filepath.Join(p.AsteriskDir, "sipdeck_extensions.conf"), []byte("; old\n"), 0o640))
	if err := p.MarkStale(); err != nil || !dirty(p) {
		t.Fatalf("changed file: err=%v dirty=%v", err, dirty(p))
	}

	// A file Apply would write but that is missing (res_parking.conf after an update).
	p = staleBox(t, true)
	must(t, os.Remove(filepath.Join(p.AsteriskDir, "res_parking.conf")))
	if err := p.MarkStale(); err != nil || !dirty(p) {
		t.Fatalf("missing file: err=%v dirty=%v", err, dirty(p))
	}

	// One file is stale and a later one can't be read: still marked, and the
	// error is reported.
	p = staleBox(t, true)
	must(t, os.Remove(filepath.Join(p.AsteriskDir, "sipdeck_pjsip.conf")))
	bad := filepath.Join(p.AsteriskDir, "res_parking.conf")
	must(t, os.Remove(bad))
	must(t, os.Mkdir(bad, 0o750))
	if err := p.MarkStale(); err == nil || !dirty(p) {
		t.Fatalf("stale, then unreadable: err=%v dirty=%v", err, dirty(p))
	}

	// Never applied: nothing is expected to be on disk yet.
	p = staleBox(t, false)
	if err := p.MarkStale(); err != nil || dirty(p) {
		t.Fatalf("never applied: err=%v dirty=%v", err, dirty(p))
	}

	// Already waiting: left alone (no needless save).
	p = staleBox(t, true)
	must(t, p.Store.Update(true, func(*store.State) error { return nil }))
	must(t, os.Remove(filepath.Join(p.AsteriskDir, "res_parking.conf")))
	saves := 0
	p.Store.OnChange = func() { saves++ }
	if err := p.MarkStale(); err != nil || !dirty(p) || saves != 0 {
		t.Fatalf("already dirty: err=%v dirty=%v saves=%d", err, dirty(p), saves)
	}
}
