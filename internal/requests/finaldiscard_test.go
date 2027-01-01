package requests

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
)

// FinalDiscard tells the reasons of a discard for a torrent no one can use
// from every other (message 426 point 4): the ones the monitor and the
// sending write for it, and not the blocked, cancelled or replaced ones.
func TestFinalDiscard(t *testing.T) {
	for _, why := range []string{invalidNote, refusedNote(download.ErrUnsafePaths), refusedNote(download.ErrUnsupported)} {
		if !FinalDiscard(why) {
			t.Errorf("%q: not final", why)
		}
	}
	for _, why := range []string{"", "download bloccato: fermo da 9 ore", cancelDiscardReason, failedDiscardReason, "sostituito dal pacchetto della stagione"} {
		if FinalDiscard(why) {
			t.Errorf("%q: final", why)
		}
	}
}
