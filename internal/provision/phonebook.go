package provision

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"sort"
	"strings"

	"github.com/gorick1/Sip/internal/store"
)

// PhonebookKey is the secret path segment of the phone-book URLs. Some
// phones can't send a password for the phone book, so the URL itself is
// unguessable; rotating the provisioning password changes it.
func PhonebookKey(p store.Provisioning) string {
	m := hmac.New(sha256.New, []byte(p.Password))
	m.Write([]byte("sipdeck-phonebook:" + p.Username))
	return hex.EncodeToString(m.Sum(nil))[:24]
}

// Entry is one name with its numbers.
type Entry struct {
	Name     string
	Numbers  []store.ContactNumber
	Internal bool
	Favorite bool
}

// Phonebook lists extensions first, then favourites, then other contacts.
func Phonebook(st *store.State) []Entry {
	var out []Entry
	for _, e := range st.Extensions {
		out = append(out, Entry{Name: e.Name, Internal: true, Numbers: []store.ContactNumber{{Label: "work", Number: e.Number}}})
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	var cs []Entry
	for _, c := range st.Contacts {
		name := c.Name
		if c.Company != "" {
			name += " (" + c.Company + ")"
		}
		cs = append(cs, Entry{Name: name, Numbers: c.Numbers, Favorite: c.Favorite})
	}
	sort.SliceStable(cs, func(i, j int) bool {
		if cs[i].Favorite != cs[j].Favorite {
			return cs[i].Favorite
		}
		return strings.ToLower(cs[i].Name) < strings.ToLower(cs[j].Name)
	})
	return append(out, cs...)
}

func x(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

var labelNames = map[string]string{"mobile": "Mobile", "home": "Home", "work": "Work", "other": "Other"}

// YealinkPhonebook renders a Yealink remote phone book.
func YealinkPhonebook(es []Entry) string {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<YealinkIPPhoneDirectory>\n")
	for _, e := range es {
		fmt.Fprintf(&b, "<DirectoryEntry><Name>%s</Name>", x(e.Name))
		for _, n := range e.Numbers {
			l := labelNames[n.Label]
			if e.Internal {
				l = "Extension"
			}
			fmt.Fprintf(&b, "<Telephone label=\"%s\">%s</Telephone>", x(l), x(n.Number))
		}
		b.WriteString("</DirectoryEntry>\n")
	}
	b.WriteString("</YealinkIPPhoneDirectory>\n")
	return b.String()
}

// GrandstreamPhonebook renders phonebook.xml for Grandstream phones.
func GrandstreamPhonebook(es []Entry) string {
	gsType := map[string]string{"mobile": "Cell", "home": "Home", "work": "Work", "other": "Work"}
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<AddressBook>\n")
	for _, e := range es {
		fmt.Fprintf(&b, "<Contact><LastName></LastName><FirstName>%s</FirstName>", x(e.Name))
		for _, n := range e.Numbers {
			fmt.Fprintf(&b, "<Phone type=\"%s\"><phonenumber>%s</phonenumber><accountindex>1</accountindex></Phone>", gsType[n.Label], x(n.Number))
		}
		if e.Favorite {
			b.WriteString("<Frequent>1</Frequent>")
		}
		b.WriteString("</Contact>\n")
	}
	b.WriteString("</AddressBook>\n")
	return b.String()
}

// PolyDirectory renders <mac>-directory.xml (Poly's local contact directory).
// Poly allows one number per item, so a contact with several numbers gets
// one line per number.
func PolyDirectory(es []Entry) string {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<directory>\n<item_list>\n")
	for _, e := range es {
		for _, n := range e.Numbers {
			name := e.Name
			if len(e.Numbers) > 1 {
				name += " " + labelNames[n.Label]
			}
			fav := ""
			if e.Favorite {
				fav = "<bw>1</bw>"
			}
			fmt.Fprintf(&b, "<item><ln></ln><fn>%s</fn><ct>%s</ct>%s</item>\n", x(name), x(n.Number), fav)
		}
	}
	b.WriteString("</item_list>\n</directory>\n")
	return b.String()
}
