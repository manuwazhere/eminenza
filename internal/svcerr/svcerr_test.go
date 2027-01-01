package svcerr

import (
	"errors"
	"strings"
	"testing"
)

// An error with its own text says that text, and keeps the detail inside for
// the log.
func TestWithText(t *testing.T) {
	inner := errors.New("bind eth0: raw detail")
	err := WithText("Motore torrent", Unreachable, "Motore torrent non raggiungibile: riprova da solo ogni pochi secondi", inner)
	msg, ok := Message(err)
	if !ok || msg != "Motore torrent non raggiungibile: riprova da solo ogni pochi secondi" {
		t.Errorf("Message = %q, %t", msg, ok)
	}
	if !errors.Is(err, inner) || !strings.Contains(err.Error(), "raw detail") {
		t.Errorf("the detail is not kept: %v", err)
	}
}
