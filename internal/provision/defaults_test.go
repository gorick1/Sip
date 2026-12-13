package provision

import (
	"strings"
	"testing"

	"github.com/gorick1/Sip/internal/store"
)

// The Phone settings page shows SettingDef.Default as the value in use, so it
// has to match what a phone with no settings is really sent.
func TestSettingDefaultsMatchConfig(t *testing.T) {
	cfg, _ := Render(input("yealink"))
	for _, d := range store.SettingDefs {
		if d.Default == "" {
			continue
		}
		line := "features.intercom." + strings.TrimPrefix(d.Key, "intercom_") + " = " + d.Default
		if !strings.Contains(cfg, line) {
			t.Errorf("%s: config has no %q", d.Key, line)
		}
	}
}
