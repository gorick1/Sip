// Package freepbx reads a FreePBX backup file into a plain list of what is in
// it, and works out what SipDeck can bring over. It knows nothing about the
// web server. Reading never writes anything to disk: the archive is parsed
// while it streams in.
package freepbx

import "strings"

// How much of an archive is read. They are variables so tests can lower them;
// the checks run the same either way.
var (
	maxTotal = int64(4) << 30   // decompressed bytes read before stopping
	maxJSON  = int64(32) << 20  // one modulejson file
	maxSQL   = int64(256) << 20 // one SQL dump
)

// UploadLimit is the largest archive SipDeck accepts.
const UploadLimit = int64(2) << 30

// Caps on how much of each list is read. Over a cap, the extras are listed
// as things that can't come over.
const (
	CapExtensions = 1000
	CapMailboxes  = 1000
	CapRingGroups = 500
	CapPageGroups = 200
	CapDIDs       = 1000
	CapRoutes     = 200
	CapTrunks     = 50
	CapContacts   = 5000
	CapFeatures   = 200
)

// testedVersions lists the FreePBX versions SipDeck has been checked against
// using a real backup. None yet.
var testedVersions []string

// Found is what a backup holds, as plain lists.
type Found struct {
	Version     string
	Legacy      bool
	Users       []User
	SharedBoxes []Box
	RingGroups  []RingGroup
	PageGroups  []PageGroup
	Features    []Feature
	DIDs        []DID
	Routes      []Route
	Trunks      []Trunk
	Contacts    []Contact
	Other       []Part
	Problems    []string
	Dropped     []Item
	MoreDropped map[string]int // kinds of rows left unlisted after maxDropped
}

type User struct {
	Number, Name string
	Voicemail    bool
	PIN, Email   string
}

type Box struct{ Number, Name, PIN, Email string }

type RingGroup struct {
	Number, Name string
	// Members are extension numbers; an outside number ends in "#".
	Members     []string
	RingSeconds int
	Failover    string // a FreePBX destination
	Strategy    string // how FreePBX rang the members (ringall, hunt, ...)
}

type PageGroup struct {
	Number, Name string
	Members      []string
}

type Feature struct {
	Name, Code string
	Enabled    bool
}

type DID struct{ Number, CIDNum, Name, Dest string }

type Pattern struct{ Prepend, Prefix, Pass, CID string }

type Route struct {
	Name     string
	Patterns []Pattern
	Trunks   []string // FreePBX trunk ids
}

type Trunk struct {
	ID, Name, Host                                string
	Port                                          int
	Transport, User, Secret, CallerID, FromDomain string
	Register                                      string // send|receive|none, as FreePBX says
	Disabled                                      bool
}

type Contact struct {
	Name, Company string
	Numbers       []Number
}

type Number struct{ Number, Type string }

// Part is a part of the backup SipDeck doesn't read, by module name.
type Part struct {
	Module string `json:"module"`
	Count  int    `json:"count"`
}

// Item is one line on the check screen. Ids are stable for one backup, for
// example "user:201".
type Item struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Number string `json:"number,omitempty"`
	Name   string `json:"name,omitempty"`
	Detail string `json:"detail,omitempty"`
	// State is add, same, clash, needs or cant.
	State   string `json:"state"`
	Why     string `json:"why,omitempty"`
	Suggest string `json:"suggest,omitempty"` // a free number to use instead
	Ticked  bool   `json:"ticked,omitempty"`
	// Use is the number a clashing item will take, when the person chose one.
	Use string `json:"use,omitempty"`
	// NoRenumber is set on clashes that can only be skipped.
	NoRenumber bool `json:"no_renumber,omitempty"`
	// NeedsSecret is set on a phone line that wants its password typed in.
	NeedsSecret bool `json:"needs_secret,omitempty"`
}

// Dest is a FreePBX destination, read.
type Dest struct {
	// Kind is extension, voicemail, ringgroup, page, hangup or other.
	Kind   string
	Target string
	Raw    string
}

// ParseDest reads a FreePBX destination, "context,exten,priority".
func ParseDest(s string) Dest {
	s = strings.TrimSpace(s)
	d := Dest{Kind: "other", Raw: s}
	parts := strings.Split(s, ",")
	if len(parts) < 2 {
		return d
	}
	ctx, ext := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	if len(parts) >= 3 && strings.TrimSpace(parts[2]) != "1" {
		return d
	}
	switch {
	case ctx == "from-did-direct" || ctx == "ext-local":
		for _, p := range []string{"vmu", "vmb", "vms", "vmi"} {
			if n, ok := strings.CutPrefix(ext, p); ok && isDigits(n) {
				d.Kind, d.Target = "voicemail", n
				return d
			}
		}
		if isDigits(ext) {
			d.Kind, d.Target = "extension", ext
		}
	case ctx == "ext-group" && isDigits(ext):
		d.Kind, d.Target = "ringgroup", ext
	case ctx == "ext-paging" && isDigits(ext):
		d.Kind, d.Target = "page", ext
	case ctx == "app-blackhole" && ext == "hangup":
		d.Kind = "hangup"
	}
	return d
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
