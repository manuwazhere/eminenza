package view

import (
	"testing"

	"github.com/manuwazhere/eminenza/internal/store"
)

// How a show is followed, in the page and on the command line.
func TestFollowTexts(t *testing.T) {
	t.Parallel()
	if got := FollowLine(store.Request{}); got != "" {
		t.Errorf("FollowLine of a show not followed = %q, want none", got)
	}
	if got := FollowLine(store.Request{Followed: true}); got != "Segue le future stagioni: arrivano da sole." {
		t.Errorf("FollowLine = %q", got)
	}
	if got := FollowedText(store.Request{Followed: true}); got != "Seguita (le stagioni che usciranno si aggiungono da sole)" {
		t.Errorf("FollowedText = %q", got)
	}
}
