package view

import (
	"slices"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/integrated"
)

// The page of an update never says that the domain stays when the new
// definition sends requests to another host.
func TestUpdatePageSaysTheNewHosts(t *testing.T) {
	u := integrated.Update{Kind: integrated.UpdateCatalog, OldBase: "https://finto.example/", NewBase: "https://finto.example/"}
	if p := IndexerUpdatePage(u); p.Domain != "Il dominio resta finto.example." {
		t.Errorf("same hosts: %q", p.Domain)
	}
	u.NewHosts = []string{"altrove.example"}
	if p := IndexerUpdatePage(u); strings.Contains(p.Domain, "resta") || !slices.Equal(p.NewHosts, u.NewHosts) {
		t.Errorf("a new host: %q, %v", p.Domain, p.NewHosts)
	}
}
