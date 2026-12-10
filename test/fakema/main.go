// Command fakema is a test Music Assistant: its WebSocket API and Slimproto
// server. GET /state shows the players and commands it has seen.
package main

import (
	"flag"
	"log"
	"os"
	"os/signal"

	"github.com/gorick1/Sip/internal/music/matest"
)

func main() {
	httpAddr := flag.String("http", "127.0.0.1:18095", "API address")
	slimAddr := flag.String("slim", "127.0.0.1:13483", "Slimproto address")
	token := flag.String("token", "", "require this token")
	flag.Parse()
	s := &matest.Server{Token: *token,
		Playlists: []matest.Playlist{{Name: "Hold Music", URI: "library://playlist/1"}, {Name: "Jazz Evenings", URI: "library://playlist/2"},
			{Name: "Kitchen Radio", URI: "library://playlist/3"}},
		Tracks: []matest.Track{{Name: "Morning Bells", URI: "library://track/11", Artist: "The Ringers"},
			{Name: "Blue Train", URI: "library://track/12", Artist: "John Coltrane"}}}
	if err := s.Start(*httpAddr, *slimAddr); err != nil {
		log.Fatal(err)
	}
	log.Printf("fake Music Assistant on %s (Slimproto %s)", s.URL, s.SlimAddr)
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt)
	<-c
}
