// Package mobile sets up phone apps (Linphone on iPhone/Android) as an
// extension by scanning a QR code. The QR holds a one-time link on the
// provisioning server; the link returns the account as Linphone XML once,
// within 15 minutes, and then stops working.
package mobile

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

const TTL = 15 * time.Minute

type ticket struct {
	extID     string
	host      string
	transport string
	expires   time.Time
}

// Tokens holds outstanding one-time links in memory (a restart cancels them).
type Tokens struct {
	mu sync.Mutex
	m  map[string]ticket
}

func NewTokens() *Tokens { return &Tokens{m: map[string]ticket{}} }

// Issue makes a new link token for an extension. host is the address the
// app should register to; transport is udp or tcp.
func (t *Tokens) Issue(extID, host, transport string) (string, time.Time, error) {
	if !store.ValidID(extID) || !store.ValidHost(host) || (transport != "udp" && transport != "tcp") {
		return "", time.Time{}, fmt.Errorf("bad request")
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", time.Time{}, err
	}
	tok := base64.RawURLEncoding.EncodeToString(b) // 32 chars
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	for k, v := range t.m {
		if now.After(v.expires) || v.extID == extID {
			delete(t.m, k) // one live link per extension
		}
	}
	if len(t.m) >= 50 {
		return "", time.Time{}, fmt.Errorf("too many setup links open")
	}
	exp := now.Add(TTL)
	t.m[tok] = ticket{extID: extID, host: host, transport: transport, expires: exp}
	return tok, exp, nil
}

// Take uses up a token.
func (t *Tokens) Take(tok string) (extID, host, transport string, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	v, found := t.m[tok]
	if !found {
		return "", "", "", false
	}
	delete(t.m, tok)
	if time.Now().After(v.expires) {
		return "", "", "", false
	}
	return v.extID, v.host, v.transport, true
}

// Cancel removes any open link for an extension.
func (t *Tokens) Cancel(extID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, v := range t.m {
		if v.extID == extID {
			delete(t.m, k)
		}
	}
}

func esc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// LinphoneXML is the remote-provisioning file for one account. It also
// clears the provisioning link in the app so it doesn't try the used-up
// link again on every start.
func LinphoneXML(e store.Extension, host string, port int, transport string) string {
	hp := host
	if strings.Contains(host, ":") {
		hp = "[" + host + "]"
	}
	if port != 5060 {
		hp = fmt.Sprintf("%s:%d", hp, port)
	}
	entry := func(name, val string) string {
		return fmt.Sprintf("    <entry name=%q overwrite=\"true\">%s</entry>\n", name, esc(val))
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<config xmlns="http://www.linphone.org/xsds/lpconfig.xsd" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:schemaLocation="http://www.linphone.org/xsds/lpconfig.xsd lpconfig.xsd">
  <section name="sip">
`)
	b.WriteString(entry("default_proxy", "0"))
	b.WriteString("  </section>\n  <section name=\"proxy_0\">\n")
	b.WriteString(entry("reg_proxy", "<sip:"+hp+";transport="+transport+">"))
	b.WriteString(entry("reg_route", "<sip:"+hp+";transport="+transport+";lr>"))
	b.WriteString(entry("reg_identity", fmt.Sprintf("\"%s\" <sip:%s@%s>", e.Name, e.Number, hp)))
	b.WriteString(entry("reg_expires", "600"))
	b.WriteString(entry("reg_sendregister", "1"))
	b.WriteString(entry("publish", "0"))
	b.WriteString(entry("dial_escape_plus", "0"))
	b.WriteString("  </section>\n  <section name=\"auth_info_0\">\n")
	b.WriteString(entry("username", e.Number))
	b.WriteString(entry("userid", e.Number))
	b.WriteString(entry("passwd", e.Secret))
	b.WriteString(entry("domain", hp))
	b.WriteString("  </section>\n  <section name=\"misc\">\n")
	b.WriteString(entry("config-uri", ""))
	b.WriteString("  </section>\n</config>\n")
	return b.String()
}
