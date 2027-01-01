package view

import (
	"testing"
	"time"
)

func TestTookText(t *testing.T) {
	for d, want := range map[time.Duration]string{0: "—", 400 * time.Millisecond: "0,4 s", 12300 * time.Millisecond: "12 s", 90 * time.Second: "90 s"} {
		if got := TookText(d); got != want {
			t.Errorf("TookText(%v) = %q, want %q", d, got, want)
		}
	}
}
