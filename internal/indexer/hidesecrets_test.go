package indexer

import "testing"

// Addresses are cut to their host and the values of the secret settings go,
// as they are and as an address writes them; a value too short to be a key
// and the rest of the text stay.
func TestHideSecrets(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		`Get "https://sito.example/dl/1.TOKEN?x=1": dial tcp 10.0.0.1:443: refused`: `Get "https://sito.example": dial tcp 10.0.0.1:443: refused`,
		"HTTP://utente:pw@sito.example:8443/a, https://b.example?k=1 e altro":       "HTTP://sito.example:8443 https://b.example e altro",
		"refused for chiave/uno due":                "refused for (nascosto)",
		"as chiave%2Funo+due or chiave%2Funo%20due": "as (nascosto) or (nascosto)",
		"site answered 503 abc":                     "site answered 503 abc",
	} {
		if got := HideSecrets(in, []string{"chiave/uno due", "abc", ""}); got != want {
			t.Errorf("HideSecrets(%q) = %q, want %q", in, got, want)
		}
	}
}
