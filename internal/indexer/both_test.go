package indexer

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"testing"
)

// stub is a source with fixed releases.
type stub struct {
	name string
	rels []Release
	sts  []Status
	err  error
	got  []Release // releases given to Download
}

func (s *stub) Name() string { return s.name }
func (s *stub) Search(context.Context, Query) ([]Release, []Status, error) {
	return s.rels, s.sts, s.err
}
func (s *stub) Download(_ context.Context, r Release) (Payload, error) {
	s.got = append(s.got, r)
	return Payload{Magnet: "magnet:?xt=urn:btih:" + r.InfoHash}, nil
}

const hashA = "00112233445566778899aabbccddeeff00112233"

func TestBothMergesTheSameReleaseOfTheTwoSources(t *testing.T) {
	px := &stub{name: "prowlarr",
		rels: []Release{
			{Indexer: "Finto", AlsoOn: []string{"Altro"}, Title: "Il Film 2024 ITA", InfoHash: hashA, GUID: "https://finto.example/t/1/il-film/", Seeders: 50},
			{Indexer: "Terzo", Title: "Solo su Prowlarr", InfoHash: "ff112233445566778899aabbccddeeff00112233", Seeders: 5},
		},
		sts: []Status{{Indexer: "Finto"}, {Indexer: "Altro"}, {Indexer: "Terzo"}}}
	em := &stub{name: "integrato",
		rels: []Release{
			// The same page on another domain of the site, no info hash.
			{Indexer: "Finto" + EmbeddedSuffix, Title: "Il Film 2024 ITA", GUID: "https://specchio-finto.example/t/1/il-film", Details: "https://specchio-finto.example/t/1/il-film", DownloadURL: "https://specchio-finto.example/t/1/il-film", Seeders: 60},
			{Indexer: "Finto" + EmbeddedSuffix, Title: "Solo integrato", GUID: "https://specchio-finto.example/t/2/", Seeders: 1},
		},
		sts: []Status{{Indexer: "Finto" + EmbeddedSuffix}}}
	b := &Both{Prowlarr: px, Embedded: em}
	var calls []string
	rels, sts, err := b.SearchEach(context.Background(), Query{Titles: []string{"Il Film"}}, func(rs []Release, st Status) { calls = append(calls, st.Indexer) })
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(calls)
	if want := []string{"Altro", "Finto", "Finto · integrato", "Terzo"}; !reflect.DeepEqual(calls, want) {
		t.Errorf("each called for %v, want %v", calls, want)
	}
	if len(rels) != 3 {
		t.Fatalf("%d releases, want 3: %+v", len(rels), rels)
	}
	merged := rels[0]
	// The copy kept has the most seeders; every indexer is listed, Altro
	// (from the AlsoOn of Prowlarr) included.
	if merged.Indexer != "Finto"+EmbeddedSuffix || merged.InfoHash != hashA {
		t.Errorf("kept %+v", merged)
	}
	also := append([]string(nil), merged.AlsoOn...)
	sort.Strings(also)
	if !reflect.DeepEqual(also, []string{"Altro", "Finto"}) {
		t.Errorf("AlsoOn %v", merged.AlsoOn)
	}
	var dropped []Dropped
	for _, st := range sts {
		if st.Indexer == "Finto" {
			dropped = st.Dropped
		}
	}
	if len(dropped) != 1 || dropped[0].Reason != DropDuplicate || dropped[0].KeptBy != "Il Film 2024 ITA [Finto · integrato]" {
		t.Errorf("dropped of Finto: %+v", dropped)
	}
	// Each release goes back to its own source.
	b.Download(context.Background(), merged)
	b.Download(context.Background(), rels[1])
	if len(em.got) != 1 || len(px.got) != 1 || px.got[0].Title != "Solo su Prowlarr" {
		t.Errorf("downloads: embedded %v, prowlarr %v", em.got, px.got)
	}
}

// How many indexers are asked is told by each source, never by the two together:
// one that fails counts as one, and the number would be wrong (message 616).
func TestBothDoesNotSayHowManyItAsks(t *testing.T) {
	told := 0
	ctx := WithAsked(context.Background(), func(n int) { told = n })
	TellAsked(ctx, 3)
	TellAsked(context.Background(), 9)
	if told != 3 {
		t.Fatalf("told %d, want 3", told)
	}
	px, em := &asking{stub{name: "prowlarr"}}, &asking{stub{name: "integrato"}}
	if _, _, err := (&Both{Prowlarr: px, Embedded: em}).SearchEach(ctx, Query{}, nil); err != nil || told != 3 {
		t.Errorf("told %d, %v", told, err)
	}
}

type asking struct{ stub }

func (a *asking) SearchEach(ctx context.Context, q Query, _ func([]Release, Status)) ([]Release, []Status, error) {
	TellAsked(ctx, 7)
	return a.Search(ctx, q)
}

// A source that fails as a whole is a status with its error; the other's
// releases are kept. Both failing is an error.
func TestBothWithOneSourceDown(t *testing.T) {
	px := &stub{name: "prowlarr", err: errors.New("prowlarr giù")}
	em := &stub{name: "integrato", rels: []Release{{Indexer: "Finto" + EmbeddedSuffix, Title: "Il Film", GUID: "https://finto.example/t/1"}}, sts: []Status{{Indexer: "Finto" + EmbeddedSuffix}}}
	rels, sts, err := (&Both{Prowlarr: px, Embedded: em}).Search(context.Background(), Query{Titles: []string{"Il Film"}})
	if err != nil || len(rels) != 1 {
		t.Fatalf("%d releases, %v", len(rels), err)
	}
	if len(sts) != 2 || sts[0].Indexer != "prowlarr" || len(sts[0].Errors) != 1 || sts[0].OK() {
		t.Errorf("statuses with Prowlarr down: %+v", sts)
	}
	em.err = errors.New("integrato giù")
	if _, _, err := (&Both{Prowlarr: px, Embedded: em}).Search(context.Background(), Query{Titles: []string{"Il Film"}}); err == nil {
		t.Error("both down: no error")
	}
}

func TestTextQueriesAreTheTextSearchesOfProwlarr(t *testing.T) {
	got := TextQueries(Query{Titles: []string{"Il Film", "The Movie"}, Year: 2024, IMDbID: "tt1"})
	want := []string{"Il Film 2024", "The Movie 2024", "Il Film", "The Movie"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("TextQueries = %q, want %q", got, want)
	}
}

// Marker is what the text searches have after the title, and only that.
func TestMarkerIsTheEndOfTheTextSearches(t *testing.T) {
	for want, q := range map[string]Query{
		"S02":    {TV: true, Titles: []string{"Serie"}, Season: 2},
		"S02E05": {TV: true, Titles: []string{"Serie"}, Season: 2, Episode: 5},
		"S00E03": {TV: true, Titles: []string{"Serie"}, Episode: 3},
	} {
		if got := Marker(q); got != want || TextQueries(q)[0] != "Serie "+want {
			t.Errorf("Marker = %q, searches %q, want %q", got, TextQueries(q), want)
		}
	}
	for _, q := range []Query{
		{Titles: []string{"Film"}, Year: 2024},
		{TV: true, Titles: []string{"Serie"}},
		{TV: true, Titles: []string{"Serie"}, Season: 2, Text: "serie S02"}, // typed by hand
	} {
		if got := Marker(q); got != "" {
			t.Errorf("%+v: Marker = %q, want none", q, got)
		}
	}
}

// Unite is the union of SearchEach for releases that arrive one indexer at a
// time (the page «Cerca torrent»): the embedded copy without an info hash
// takes the one of Prowlarr from the same page, on another domain too, and
// the two are one; what it is given is not changed.
func TestUniteGivesTheHashOfProwlarrAndMerges(t *testing.T) {
	in := []Release{
		{Indexer: "Finto" + EmbeddedSuffix, Title: "Il Film 2024 ITA", GUID: "https://specchio-finto.example/t/1/il-film", Details: "https://specchio-finto.example/t/1/il-film", Seeders: 60},
		{Indexer: "Finto" + EmbeddedSuffix, Title: "Solo integrato", GUID: "https://specchio-finto.example/t/2/", Seeders: 1},
		{Indexer: "Finto", Title: "Il Film 2024 ITA", InfoHash: hashA, GUID: "https://finto.example/t/1/il-film/", Seeders: 50},
	}
	before := append([]Release(nil), in...)
	out := Unite(in)
	if !reflect.DeepEqual(in, before) {
		t.Errorf("Unite changed what it was given: %+v", in)
	}
	if len(out) != 2 {
		t.Fatalf("%d releases, want 2: %+v", len(out), out)
	}
	var merged Release
	for _, r := range out {
		if r.Title == "Il Film 2024 ITA" {
			merged = r
		}
	}
	if merged.Indexer != "Finto"+EmbeddedSuffix || merged.InfoHash != hashA || !reflect.DeepEqual(merged.AlsoOn, []string{"Finto"}) {
		t.Errorf("kept %+v", merged)
	}
}

// Two pages with the same path are told apart by their query (message 498:
// «/description.php?id=…» is every page of a site), whatever the order of
// the parameters and the domain; a key is never in it. The hash of a page
// goes to that page only.
func TestSamePageWithTheQuery(t *testing.T) {
	rel := func(ix, page string) Release { return Release{Indexer: ix, Title: "Film 2026", Details: page} }
	a := rel("Uno", "https://uno.example/description.php?id=1")
	for _, c := range []struct {
		name string
		b    Release
		want bool
	}{
		{"another id", rel("Uno", "https://uno.example/description.php?id=2"), false},
		{"no id", rel("Uno", "https://uno.example/description.php"), false},
		{"the other source, another domain", rel("Uno"+EmbeddedSuffix, "https://specchio.example/description.php?id=1"), true},
		{"a key", rel("Uno", "https://uno.example/description.php?PassKey=SEGRETO&id=1"), true},
		{"another indexer", rel("Due", "https://uno.example/description.php?id=1"), false},
	} {
		if got := SamePage(a, c.b); got != c.want {
			t.Errorf("%s: SamePage = %v, want %v", c.name, got, c.want)
		}
	}
	if !SamePage(rel("Uno", "https://uno.example/p?id=1&t=film"), rel("Uno", "https://uno.example/p/?t=film&id=1")) {
		t.Error("the order of the parameters parts a page")
	}
	for _, name := range append([]string{"key"}, SecretNames...) {
		if k := pageKey(rel("Uno", "https://uno.example/p?id=1&"+name+"=SEGRETO")); k != "uno|/p?id=1" {
			t.Errorf("%s: page key %q", name, k)
		}
	}

	px := a
	px.InfoHash = hashA
	em := []Release{rel("Uno"+EmbeddedSuffix, "https://uno.example/description.php?id=2"), rel("Uno"+EmbeddedSuffix, "https://uno.example/description.php?id=1")}
	fillHashes(em, []Release{px})
	if em[0].InfoHash != "" || em[1].InfoHash != hashA {
		t.Errorf("hashes %q and %q: want none for another page, the one of Prowlarr for the same", em[0].InfoHash, em[1].InfoHash)
	}
}

// The release of Prowlarr kept by a merge carries the integrated one left
// out (message 496): the first that has a link, for the hash, and the size
// of the one of its own indexer. Its links stay its own, and Download still
// asks Prowlarr. The twin survives a second merge.
func TestMergeKeepsTheIntegratedTwin(t *testing.T) {
	const written, glued = 3435973836, 3456696844 // 3.2 GiB; with 193 seeders attached
	page := "https://finto.example/t/1"
	px := Release{Indexer: "Finto", Title: "Il Film", GUID: page, Details: page, DownloadURL: "http://prowlarr.example/1", Size: glued, Seeders: 193}
	bare := Release{Indexer: "Finto" + EmbeddedSuffix, Title: "Il Film", GUID: page, Details: page, Size: written, Seeders: 193}
	in := bare
	in.DownloadURL = "sigillato"
	check := func(name string, r Release, wantSize int64) {
		t.Helper()
		if r.Indexer != "Finto" || r.DownloadURL != px.DownloadURL || IsEmbedded(r) {
			t.Errorf("%s: kept %+v, want the one of Prowlarr with its link", name, r)
		}
		if r.Size != wantSize {
			t.Errorf("%s: size %d, want %d", name, r.Size, wantSize)
		}
		if src := r.HashSource(); src.DownloadURL != "sigillato" || !IsEmbedded(src) || src.Twin != nil {
			t.Errorf("%s: hash source %+v, want the integrated one", name, src)
		}
	}
	one := Merge([]Release{px, bare, in}, nil)
	if len(one) != 1 {
		t.Fatalf("%d releases, want 1", len(one))
	}
	check("merge", one[0], written)
	check("merge again", Merge(one, nil)[0], written)
	check("unite", Unite([]Release{in, px})[0], written)

	// Of another indexer: a twin for the hash, the size stays.
	other, pxHash := in, px
	other.Indexer, other.InfoHash, pxHash.InfoHash = "Altro"+EmbeddedSuffix, hashA, hashA
	check("another indexer", Merge([]Release{pxHash, other}, nil)[0], glued)
	// Its own size when the integrated one has none.
	unknown := in
	unknown.Size = 0
	check("no size", Merge([]Release{px, unknown}, nil)[0], glued)

	// The integrated one kept, or a release alone: read as it is.
	more := in
	more.Seeders = 200
	if r := Merge([]Release{px, more}, nil)[0]; r.Twin != nil || r.HashSource().Indexer != more.Indexer || r.Size != written {
		t.Errorf("integrated kept: %+v", r)
	}
	if r := Merge([]Release{px}, nil)[0]; r.Twin != nil || r.Size != glued {
		t.Errorf("alone: %+v", r)
	}
}
