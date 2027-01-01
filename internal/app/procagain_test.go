package app

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// The hour a restart leaves counts once, for the process it was left to, and
// goes from the environment at once whatever it says. To the kernel the
// process is the one of before.
func TestTheHourOfARestart(t *testing.T) {
	now := time.Now()
	kernel := ProcessStart(now)
	near := func(a, b time.Time) bool { return a.Sub(b).Abs() < 20*time.Millisecond }
	left := func(at time.Time) string { return strings.TrimPrefix(AgainEnv(at), restartedEnv+"=") }
	for _, c := range []struct {
		name, value string
		want        time.Time
	}{
		{"a restart", left(now.Add(-300 * time.Millisecond)), now.Add(-300 * time.Millisecond)},
		{"the clock went back", left(now.Add(time.Hour)), now},
		{"the clock went ahead", left(now.Add(-time.Hour)), now},
		{"of another process", fmt.Sprintf("%d %d", os.Getpid()+1, now.Add(-300*time.Millisecond).UnixNano()), kernel},
		{"nonsense", "x", kernel},
	} {
		t.Setenv(restartedEnv, c.value)
		if got := Started(now); !near(got, c.want) {
			t.Errorf("%s: %v from now, want %v", c.name, got.Sub(now), c.want.Sub(now))
		}
		if v, ok := os.LookupEnv(restartedEnv); ok {
			t.Errorf("%s: left in the environment: %q", c.name, v)
		}
		if got := Started(now); !near(got, kernel) {
			t.Errorf("%s: used twice", c.name)
		}
	}
}
