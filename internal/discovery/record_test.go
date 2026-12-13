package discovery

import (
	"testing"

	"github.com/gorick1/Sip/internal/store"
)

// A request nobody vouched for (a phone asking for /<mac>.cfg) must not move
// a known MAC to another address, in the phone's entry or the found list.
func TestRecordNeverMovesKnownMAC(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const mac = "805ec0112233"
	st.Update(false, func(s *store.State) error {
		s.Phones = append(s.Phones, store.Phone{ID: store.NewID(), MAC: mac, Vendor: "yealink", IP: "192.0.2.10"})
		s.Discovered = append(s.Discovered, store.Discovered{ID: store.NewID(), MAC: "805ec0aabbcc", IP: "192.0.2.20", Vendor: "yealink"})
		return nil
	})
	arp := map[string]string{}
	ARP = func(ip string) string { return arp[ip] }
	defer func() { ARP = LookupMAC }()

	Record(st, "provisioning", "192.0.2.99", mac, "Yealink SIP-T48S 66.86.0.15")
	Record(st, "provisioning", "192.0.2.98", "805ec0aabbcc", "Yealink SIP-T48S 66.86.0.15")
	st.Read(func(s *store.State) {
		if s.Phones[0].IP != "192.0.2.10" {
			t.Fatalf("the adopted phone moved to %s", s.Phones[0].IP)
		}
		for _, d := range s.Discovered {
			if d.MAC == "805ec0aabbcc" && d.IP == "192.0.2.98" && len(s.Discovered) == 1 {
				t.Fatal("a found phone was moved on someone's word")
			}
		}
		if s.Discovered[0].IP != "192.0.2.20" {
			t.Fatalf("the found phone moved to %s", s.Discovered[0].IP)
		}
	})
	// When ARP ties the new address to that MAC, the found entry follows it.
	arp["192.0.2.97"] = "805ec0aabbcc"
	Record(st, "provisioning", "192.0.2.97", "805ec0aabbcc", "Yealink SIP-T48S 66.86.0.15")
	st.Read(func(s *store.State) {
		if s.Discovered[0].IP != "192.0.2.97" {
			t.Fatalf("ARP-tied move not followed: %s", s.Discovered[0].IP)
		}
	})
}
