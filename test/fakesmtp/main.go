// Command fakesmtp is a test SMTP server: each message received is written
// to -dir as N.eml (and N.json with envelope details).
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"

	"github.com/gorick1/Sip/internal/mail/mailtest"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:2525", "listen address")
	mode := flag.String("mode", "none", "starttls, tls or none")
	user := flag.String("user", "", "require AUTH with this user")
	pass := flag.String("pass", "", "password for -user")
	dir := flag.String("dir", ".", "where messages are written")
	flag.Parse()
	var n atomic.Int64
	srv := &mailtest.Server{Mode: *mode, User: *user, Pass: *pass, OnMail: func(r mailtest.Received) {
		i := n.Add(1)
		os.WriteFile(filepath.Join(*dir, fmt.Sprintf("%d.eml", i)), []byte(r.Data), 0o600)
		b, _ := json.Marshal(map[string]any{"from": r.From, "to": r.To, "tls": r.TLS, "user": r.User})
		os.WriteFile(filepath.Join(*dir, fmt.Sprintf("%d.json", i)), b, 0o600)
	}}
	if err := srv.Start(*addr); err != nil {
		log.Fatal(err)
	}
	log.Printf("fake SMTP on %s (%s)", srv.Addr, *mode)
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt)
	<-c
}
