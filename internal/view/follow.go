package view

import (
	"github.com/manuwazhere/eminenza/internal/store"
)

// FollowedText says how a followed show is followed, for the command line
// (request show).
func FollowedText(r store.Request) string {
	return "Seguita (le stagioni che usciranno si aggiungono da sole)"
}

// FollowLine is the line of the page of a followed show that says what
// following does; empty for a show not followed.
func FollowLine(r store.Request) string {
	if !r.Followed {
		return ""
	}
	return "Segue le future stagioni: arrivano da sole."
}
