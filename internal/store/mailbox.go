package store

// Mailbox is a voicemail box several people share, with its own number, PIN
// and e-mail address.
type Mailbox struct {
	ID     string `json:"id"`
	Number string `json:"number"`
	Name   string `json:"name"`
	PIN    string `json:"pin"`
	Email  string `json:"email"`
}

func (m *Mailbox) GetID() string   { return m.ID }
func (m *Mailbox) SetID(id string) { m.ID = id }

// Box is one voicemail box as Asterisk sees it.
type Box struct {
	Number, Name, PIN, Email string
	Shared                   bool
}

// Boxes lists every extension with voicemail on, then every shared mailbox.
// A person who uses a shared box keeps their own box here too, so their old
// messages stay reachable.
func (s *State) Boxes() []Box {
	var out []Box
	for _, e := range s.Extensions {
		if e.Voicemail {
			out = append(out, Box{Number: e.Number, Name: e.Name, PIN: e.VMPin, Email: e.Email})
		}
	}
	for _, m := range s.Mailboxes {
		out = append(out, Box{Number: m.Number, Name: m.Name, PIN: m.PIN, Email: m.Email, Shared: true})
	}
	return out
}

// BoxFor is the box number this person's calls use, or "" when their
// voicemail is off.
func (s *State) BoxFor(e *Extension) string {
	if !e.Voicemail {
		return ""
	}
	if e.MailboxID != "" {
		for _, m := range s.Mailboxes {
			if m.ID == e.MailboxID {
				return m.Number
			}
		}
	}
	return e.Number
}
