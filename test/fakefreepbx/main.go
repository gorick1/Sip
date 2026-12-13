// fakefreepbx writes the made-up FreePBX backup used by the browser suite.
// Usage: go run ./test/fakefreepbx <path>
package main

import (
	"fmt"
	"os"

	"github.com/gorick1/Sip/internal/freepbx"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: fakefreepbx <output path>")
		os.Exit(2)
	}
	if err := os.WriteFile(os.Args[1], freepbx.BuildFixture(freepbx.FixtureOpts{}), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
