// Command fakephone is a pretend Yealink desk phone for trying SipDeck's
// phone setup without hardware. It listens on 127.0.0.1 only.
//
//	fakephone -listen 127.0.0.1:18081 -password Fake-Phone-Pw1
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"

	"github.com/gorick1/Sip/internal/phones/phonestest"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:18081", "address to listen on (loopback only)")
	pw := flag.String("password", "Fake-Phone-Pw1", "web password the phone accepts")
	flag.Parse()
	y := phonestest.NewYealink(*pw)
	fmt.Println("fake phone on", *listen)
	log.Fatal(http.ListenAndServe(*listen, y.Handler()))
}
