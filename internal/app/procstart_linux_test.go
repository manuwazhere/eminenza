package app

import (
	"strings"
	"testing"
	"time"
)

func TestStartAfterBoot(t *testing.T) {
	stat := func(name string) string {
		return "42 (" + name + ") S " + strings.Repeat("1 ", 18) + "12345 6 7\n"
	}
	for _, name := range []string{"eminenza", "a) S (b", "x y"} {
		if d, err := startAfterBoot([]byte(stat(name))); err != nil || d != 123450*time.Millisecond {
			t.Errorf("%q: %v, %v", name, d, err)
		}
	}
	for _, s := range []string{"", "42 eminenza S", "42 (x) S 1 2", strings.Replace(stat("x"), "12345", "ieri", 1)} {
		if _, err := startAfterBoot([]byte(s)); err == nil {
			t.Errorf("%q: no error", s)
		}
	}
}

func TestStartBefore(t *testing.T) {
	now := time.Now()
	for age, want := range map[time.Duration]time.Duration{time.Second: time.Second, -time.Second: 0, time.Hour: 0} {
		if got := now.Sub(startBefore(now, age)); got != want {
			t.Errorf("age %v: %v, want %v", age, got, want)
		}
	}
	// This very process: it started a little ago, not after now.
	if age := now.Sub(ProcessStart(now)); age < 0 || age > time.Minute {
		t.Errorf("this process: %v", age)
	}
}
