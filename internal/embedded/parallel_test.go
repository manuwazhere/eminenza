package embedded

import (
	"flag"
	"os"
	"strconv"
	"testing"
)

// maxParallel caps how many of the parallel tests run at once: each one has an
// engine and a swarm on loopback (tens of MiB), and a plain go test would
// start GOMAXPROCS of them. -parallel on the command line wins.
const maxParallel = 6

func TestMain(m *testing.M) {
	flag.Parse()
	set := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "test.parallel" {
			set = true
		}
	})
	if !set {
		flag.Set("test.parallel", strconv.Itoa(maxParallel))
	}
	os.Exit(m.Run())
}
