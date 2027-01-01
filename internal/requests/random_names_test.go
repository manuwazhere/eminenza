package requests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/download/downloadtest"
	"github.com/manuwazhere/eminenza/internal/indexer"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Weeks of a season at random with the names there are around (message 548,
// 3). The test knows the truth, which is what each file says inside: the
// service sees the names only. After every step no episode of the library is
// lost, the file of an episode has that episode, what was chosen by hand is
// not replaced and nothing is sent twice; at the end the rounds stop sending, and
// every aired episode that is not in the library and in no download on its way,
// as its files really are, is still to be searched.

// namedFile is a file of a torrent of the test: its name, and the episodes it
// really has (none: an extra, or a file of another season).
type namedFile struct {
	name string
	eps  []int
	gib  float64
}

// truth is what is written in the file.
func (f namedFile) truth() string {
	return "TRUE " + episodeRanges(f.eps) + "; " + f.name + strings.Repeat(".", int(f.gib*1000))
}

// trueEpisodes reads truth; ok is false for a file the test did not write so.
func trueEpisodes(content string) (eps []int, ok bool) {
	s, ok := strings.CutPrefix(content, "TRUE ")
	if !ok {
		return nil, false
	}
	s, _, _ = strings.Cut(s, ";")
	if s == "" {
		return nil, true
	}
	eps, err := ParseEpisodes(strings.ReplaceAll(s, " ", ""))
	return eps, err == nil
}

// The titles of the episodes of the test, with those that begin with a number
// or are one, or say a word of the names of episodes.
var episodeTitles = []string{"Il ritorno", "La prima volta", "24 ore", "7", "1992", "Stanza 101", "2 novembre", "Parte 2", "Capitolo 3", "Ore 10", "007", "S.O.S.",
	"E se domani", "Episodio perduto", "La stagione dei venti", "10 piccoli indiani", "Uno", "Il 5 maggio", "3 e 4", "13"}

// namer writes the names of the files of one torrent: all in one style, as the
// real ones are.
type namer struct {
	rnd    *rand.Rand
	style  int
	tail   string
	ext    string
	titles map[int]string // of the episodes; none in some torrents
	folder string         // a folder in the torrent, or ""
	real   map[int]int    // of a release in another order: the episode a number really is
}

const nameStyles = 14

func newNamer(rnd *rand.Rand) *namer {
	n := &namer{rnd: rnd, style: rnd.IntN(nameStyles), ext: []string{".mkv", ".mkv", ".avi", ".mp4"}[rnd.IntN(4)],
		tail: []string{"", "", " [1080p]", " ITA 720p", ".1080p.WEB-DL.x264-GRP", "-GRP", " x264"}[rnd.IntN(7)]}
	if rnd.IntN(3) > 0 {
		n.titles = map[int]string{}
		for i, k := range rnd.Perm(len(episodeTitles)) {
			n.titles[i+1] = episodeTitles[k] // two alike would be one file
		}
	}
	if rnd.IntN(3) == 0 {
		n.folder = "Stagione 1/"
	}
	return n
}

// file is the name of the file of the episodes first to last of a season.
func (n *namer) file(season, first, last int) string {
	two := func(a, b string, sep ...string) string { // "a" alone, or a double
		if first == last {
			return a
		}
		return a + sep[n.rnd.IntN(len(sep))] + b
	}
	f := fmt.Sprintf
	s, a, b := f("S%02dE%02d", season, first), first, last
	sxe := two(s, f("E%02d", b), "", "-")
	again := two(s, f("S%02dE%02d", season, b), "-", " - ")
	cross := two(f("%dx%02d", season, a), []string{f("%02d", b), f("%dx%02d", season, b)}[n.rnd.IntN(2)], "-")
	word := []string{"Ep. ", "Episodio ", "Ep", "E"}[n.style%4] + two(f("%02d", a), f("%02d", b), "-")
	title := ""
	if t := n.titles[n.really(first)]; t != "" {
		title = " - " + t
	}
	var out string
	switch n.style {
	case 0:
		out = "Serie.Finta." + sxe + strings.ReplaceAll(title, " - ", ".")
	case 1:
		out = "Serie Finta - " + cross + title
	case 2:
		out = "Serie Finta " + again + title
	case 3:
		out = sxe + title
	case 4:
		out = cross + strings.ReplaceAll(title, " - ", " ")
	case 5:
		out = again + title
	case 6, 7, 8:
		out = word + title
	case 9:
		out = two(f("%02d", a), f("%02d", b), "-") + title
	case 10:
		out = f("%d%02d", season, a) + title
	case 11:
		out = f("Serie Finta %03d", a) + title // absolute: the season is the first
	case 12:
		out = "Serie Finta " + word + title
	default:
		out = n.titles[n.really(first)] // the title only
		if out == "" {
			out = f("Serie Finta %d%02d", season, a)
		}
	}
	return n.folder + out + n.tail + n.ext
}

// asTMDB gives the files the titles TMDB has, and now and then the numbers of
// another order, two of them at least (message 556, 3): of the next episode
// of the show when there is one only. Or one alone is out of place (message 560).
func (n *namer) asTMDB(rnd *rand.Rand, eps []int, last int) {
	if rnd.IntN(3) > 0 || last < 2 {
		return
	}
	n.titles = map[int]string{}
	for i, title := range tmdbTitles {
		n.titles[i+1] = title
	}
	if rnd.IntN(2) == 0 || n.style == nameStyles-1 { // with no number the title says it all
		return
	}
	n.real = map[int]int{}
	for i, e := range eps {
		n.real[e] = eps[(i+1)%len(eps)]
	}
	if len(eps) == 1 {
		n.real[eps[0]] = 1 + eps[0]%last
	}
	if out := 1 + rnd.IntN(last); len(eps) > 1 && !slices.Contains(eps, out) && rnd.IntN(2) == 0 {
		n.real = map[int]int{eps[rnd.IntN(len(eps))]: out} // one alone, which is an episode the others are not
	}
}

// really is the episode that the number of a file is.
func (n *namer) really(e int) int {
	if r, ok := n.real[e]; ok {
		return r
	}
	return e
}

// files are those of a torrent with the episodes eps, some of them two in a
// file, and now and then something that is no episode of the season.
func (n *namer) files(eps []int, one bool) []namedFile {
	var out []namedFile
	add := func(f namedFile) {
		if !slices.ContainsFunc(out, func(o namedFile) bool { return o.name == f.name }) {
			out = append(out, f)
		}
	}
	for i := 0; i < len(eps); i++ {
		j := i
		if n.real != nil {
			// one file each: the title of a double is the one of the first
		} else if one {
			j = len(eps) - 1
		} else if i+1 < len(eps) && eps[i+1] == eps[i]+1 && n.rnd.IntN(8) == 0 {
			j = i + 1
		}
		have := eps[i : j+1]
		if n.real != nil {
			have = []int{n.really(eps[i])}
		}
		add(namedFile{n.file(1, eps[i], eps[j]), have, float64(j - i + 1)})
		i = j
	}
	if len(out) > 2 && n.rnd.IntN(10) == 0 { // the last one has its title only
		out[len(out)-1].name = n.folder + "Serie Finta - Il finale" + n.tail + n.ext
	}
	last := eps[len(eps)-1]
	extra := func(name string) { add(namedFile{name + n.ext, nil, 0.1}) }
	switch n.rnd.IntN(12) {
	case 0:
		extra("Extra/Dietro le quinte")
	case 1:
		extra("Extra/Intervista " + fmt.Sprint(last))
	case 2:
		extra(n.folder + "Trailer")
	case 3:
		extra(fmt.Sprintf("Extra/S01E%02d - Anteprima", last+1))
	case 5:
		extra(fmt.Sprintf("%sS01E%02d - Anteprima", n.folder, last+1))
	case 6:
		extra(fmt.Sprintf("%sS01E%02d - Dietro le quinte", n.folder, last))
	case 4:
		// A file of another season, in its folder when the name does not say it.
		other := strings.TrimPrefix(n.file(2, 1, 1), n.folder)
		if n.style >= 6 && n.style != 10 {
			other = "Stagione 2/" + other
		}
		add(namedFile{other, nil, 1})
	}
	return out
}

// namedWorld is a world whose releases have files with such names.
type namedWorld struct {
	*world
	files map[string][]namedFile // by hash: a choice by hand may change the title
	mute  map[string]bool        // the magnets, by hash, whose metadata never come
	held  map[int64][]int64      // by download: the packs that were held when it was sent (watched)
}

func newNamedWorld(t *testing.T, n, aired int) *namedWorld {
	t.Helper()
	return &namedWorld{newWorld(t, n, aired), map[string][]namedFile{}, map[string]bool{}, map[int64][]int64{}}
}

// watched writes in w.held, at each download sent, the packs held at that moment.
func (w *namedWorld) watched(t *testing.T) {
	w.qbt.beforeAdd = func() {
		grabs, err := w.st.Grabs(ctx, w.req.ID)
		if err != nil {
			t.Error(err)
		}
		var held []int64
		for _, g := range grabs {
			if g.State == store.GrabHeld {
				held = append(held, g.ID)
			}
		}
		for _, g := range grabs {
			if g.State == store.GrabReserved {
				w.held[g.ID] = held
			}
		}
	}
}

// torrentOfFiles is a .torrent of the folder name with files, one in a folder
// too.
func torrentOfFiles(name string, files []namedFile) []byte {
	var b strings.Builder
	b.WriteString("d8:announce3:foo4:infod5:filesl")
	for _, f := range files {
		fmt.Fprintf(&b, "d6:lengthi%de4:pathl", int64(f.gib*float64(gib)))
		for _, part := range strings.Split(f.name, "/") {
			fmt.Fprintf(&b, "%d:%s", len(part), part)
		}
		b.WriteString("ee")
	}
	fmt.Fprintf(&b, "e4:name%d:%see", len(name), name)
	return []byte(b.String())
}

// specialTitles are the titles of the specials of the test.
var specialTitles = []string{"Speciale di Natale", "Le interviste", "24 ore dopo", "Il pilota mai visto", "Anteprima", "Parte 1"}

// withSpecials puts one to three specials beside files, named as they are, and
// half of the times in the folder of season 0 (message 566): they have no episode
// inside, and their names say S00 or that folder does.
func (n *namer) withSpecials(rnd *rand.Rand, files []namedFile) []namedFile {
	sp := *n
	sp.rnd, sp.real, sp.titles = rnd, nil, nil
	if rnd.IntN(3) > 0 {
		sp.titles = map[int]string{}
		for i, k := range rnd.Perm(len(specialTitles)) {
			sp.titles[i+1] = specialTitles[k]
		}
	}
	inFolder := rnd.IntN(2) == 0
	if inFolder {
		sp.folder = []string{"Season 00/", "Stagione 0/"}[rnd.IntN(2)]
	}
	if sp.style > 5 && (!inFolder || rnd.IntN(2) == 0) {
		sp.style = rnd.IntN(6) // the others do not say the season
	}
	first := 1 + rnd.IntN(4)
	out := slices.Clone(files)
	for e := first; e <= first+rnd.IntN(3); e++ {
		f := namedFile{sp.file(0, e, e), nil, []float64{0.1, 0.5, 1, 6}[rnd.IntN(4)]}
		if !slices.ContainsFunc(out, func(o namedFile) bool { return o.name == f.name }) {
			out = append(out, f)
		}
	}
	rnd.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

// put is a release on the site with these files.
func (w *namedWorld) put(t *testing.T, title string, files []namedFile, magnet bool) indexer.Release {
	t.Helper()
	size := 0.0
	for _, f := range files {
		size += f.gib
	}
	r := rel(title, int64(size*float64(gib)), 10)
	data := torrentOfFiles(title, files)
	h, err := indexer.TorrentInfoHash(data)
	if err != nil {
		t.Fatal(err)
	}
	r.InfoHash, w.files[h], w.ix.payloads[title] = h, files, indexer.Payload{Torrent: data}
	if magnet {
		w.ix.payloads[title] = indexer.Payload{Magnet: "magnet:?xt=urn:btih:" + h}
	}
	w.site = append(w.site, r)
	return r
}

// folderOf is the folder of the torrent of a download: the title it has on the
// site.
func (w *namedWorld) folderOf(g store.Grab) string {
	for _, r := range w.site {
		if r.InfoHash == g.InfoHash {
			return r.Title
		}
	}
	return g.Title
}

// known gives the torrents on their way the list of their files: those of a
// .torrent at once, those of a magnet when its metadata come.
func (w *namedWorld) known(t *testing.T, metadata bool) {
	t.Helper()
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grabs {
		if !w.mute[g.InfoHash] && g.State.Active() && len(w.qbt.files[g.InfoHash]) == 0 && (metadata || g.Method != "magnet") {
			var names []string
			var sizes []int64
			for _, f := range w.files[g.InfoHash] {
				names, sizes = append(names, w.folderOf(g)+"/"+f.name), append(sizes, int64(f.gib*float64(gib)))
			}
			w.knows(g.InfoHash, names...)
			for i := range w.qbt.Entries {
				if w.qbt.Entries[i].Hash == g.InfoHash {
					w.qbt.Entries[i].SavePath = w.downloads()
					if len(names) > 0 { // as the engine and qBittorrent say it; never of a magnet with no metadata
						w.qbt.Entries[i].ContentPath = filepath.Join(w.downloads(), w.folderOf(g))
					}
				}
			}
			for i := range sizes {
				w.qbt.files[g.InfoHash][i].Size = sizes[i]
			}
		}
	}
}

// filesHook calls hook once, after the files of a torrent are read.
type filesHook struct {
	Torrents
	hook func()
}

func (f *filesHook) Files(ctx context.Context, hash string) ([]download.File, error) {
	fs, err := f.Torrents.Files(ctx, hash)
	if h := f.hook; h != nil && len(fs) > 0 {
		f.hook = nil
		h()
	}
	return fs, err
}

// interrupted is a round of the monitor that stops after the files of a torrent
// are read and before anything is saved, and a restart.
func (w *swapEnv) interrupted() {
	all := w.svc.Torrents
	stop, cancel := context.WithCancel(ctx)
	defer cancel()
	w.svc.Torrents = &filesHook{all, cancel}
	w.svc.Check(stop, false) // its error is that it was stopped
	w.svc.Torrents = all
	w.svc.seenMu.Lock()
	w.svc.inside = nil
	w.svc.seenMu.Unlock()
}

// arrive completes every torrent on its way, and lets the monitor see it.
func (w *namedWorld) arrive(t *testing.T) {
	t.Helper()
	w.known(t, true) // a magnet says its files first
	w.check(t)
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grabs {
		if g.State != store.GrabDownloading && g.State != store.GrabStalled || w.mute[g.InfoHash] {
			continue
		}
		folder := w.folderOf(g)
		files := map[string]string{}
		for _, f := range w.files[g.InfoHash] {
			files[folder+"/"+f.name] = f.truth()
		}
		for i := range w.qbt.Entries {
			if w.qbt.Entries[i].Hash == g.InfoHash {
				w.qbt.Entries[i].SavePath = w.downloads()
				w.qbt.Entries[i].ContentPath = filepath.Join(w.downloads(), folder)
			}
		}
		w.complete(t, g.InfoHash, files)
	}
	w.check(t)
	w.check(t)
	w.weigh(t)
}

// weigh gives what is in the library the size its torrent says: the files of the
// tests hold a few bytes.
func (w *namedWorld) weigh(t *testing.T) {
	t.Helper()
	imports, err := w.st.Imports(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, im := range imports {
		i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ID == im.GrabID })
		if i < 0 {
			continue
		}
		for _, f := range w.files[grabs[i].InfoHash] {
			if size := int64(f.gib * float64(gib)); size > 0 && size != im.Size && filepath.Base(f.name) == filepath.Base(im.Source) {
				w.exec(t, `UPDATE imports SET size = ? WHERE id = ?`, size, im.ID)
			}
		}
	}
}

// match is the step of the scheduler that matches the files with a number only.
func (w *namedWorld) match() {
	w.serve(func(ctx context.Context) error {
		w.svc.MatchPending(ctx)
		return nil
	})
}

// better is a round of the library rows (D48): the items below 1080p.
func (w *namedWorld) better(t *testing.T) {
	t.Helper()
	grabs, err := w.st.LibraryGrabs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grabs {
		if !strings.Contains(g.Title, "720p") {
			continue
		}
		e, ok, err := LibraryEpisode(ctx, w.st, g)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			continue
		}
		if err, _ := w.serves(true, func(ctx context.Context) error {
			_, err := w.svc.UpgradeItem(ctx, w.req.ID, 1, e)
			return err
		}); err != nil {
			t.Fatalf("UpgradeItem(1, %d): %v", e, err)
		}
	}
}

// wrongFiles are the episodes whose file in the library is not theirs.
func (w *namedWorld) wrongFiles(t *testing.T) []string {
	t.Helper()
	imports, err := w.st.Imports(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, im := range imports {
		if library.IsSubtitle(im.Dest) {
			continue
		}
		b, err := os.ReadFile(im.Dest)
		if err != nil {
			out = append(out, "no file: "+filepath.Base(im.Dest))
			continue
		}
		eps, ok := trueEpisodes(string(b))
		if !ok {
			continue
		}
		for _, e := range ImportedEpisodes(im) {
			if !slices.Contains(eps, e) {
				out = append(out, fmt.Sprintf("E%02d is %q (really %v)", e, filepath.Base(im.Source), eps))
			}
		}
	}
	return out
}

// early is an episode of the library that has not come out, of a download no
// person chose; "" when there is none.
func (w *namedWorld) early(t *testing.T) string {
	t.Helper()
	imports, err := w.st.Imports(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	grabs, _ := w.st.Grabs(ctx, w.req.ID)
	out := w.aired(t)
	for _, im := range imports {
		i := slices.IndexFunc(grabs, func(g store.Grab) bool { return g.ID == im.GrabID })
		if i >= 0 && byHand(grabs[i]) {
			continue
		}
		for _, e := range ImportedEpisodes(im) {
			if !slices.Contains(out, e) {
				return fmt.Sprintf("E%02d, %s", e, filepath.Base(im.Source))
			}
		}
	}
	return ""
}

// doubles are the episodes with two files in the library.
func (w *namedWorld) doubles(t *testing.T) (out []string) {
	t.Helper()
	imports, err := w.st.Imports(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	n := map[int]map[string]bool{}
	for _, im := range imports {
		if library.IsSubtitle(im.Dest) {
			continue
		}
		for _, e := range ImportedEpisodes(im) {
			if n[e] == nil {
				n[e] = map[string]bool{}
			}
			n[e][im.Dest] = true
		}
	}
	for e, files := range n {
		if len(files) > 1 {
			out = append(out, fmt.Sprintf("E%02d", e))
		}
	}
	slices.Sort(out)
	return out
}

// titleTag says the episodes first to last (0: the season) as titles do.
func titleTag(rnd *rand.Rand, first, last int) string {
	f := fmt.Sprintf
	if first == 0 {
		return []string{"S01", "Stagione.1", "S01.COMPLETA", "S01.[COMPLETA]", "Season.1"}[rnd.IntN(5)]
	}
	if first == last {
		return []string{f("S01E%02d", first), f("S01E%02d", first), f("1x%02d", first), f("S01.Ep.%02d", first), f("Stagione.1.Episodio.%d", first)}[rnd.IntN(5)]
	}
	return []string{f("S01E%02d-E%02d", first, last), f("S01E%02d-%02d", first, last), f("1x%02d-%02d", first, last), f("S01E%02d-S01E%02d", first, last),
		f("S01.Episodi.%d-%d", first, last)}[rnd.IntN(5)]
}

// partTag says the part k of the season, and not which episodes.
func partTag(rnd *rand.Rand, k, of int) string {
	f := fmt.Sprintf
	tags := []string{f("S01.Parte.%d", k), f("S01.Part.%d", k), f("S01.Vol.%d", k), f("S01.Pt.%d", k), f("S01P%02d", k)}
	if k == 1 {
		tags = append(tags, "S01.[IN.CORSO]", f("S01.(%d/%d)", of/2, of), "S01.INCOMPLETA")
	}
	return tags[rnd.IntN(len(tags))]
}

// chosen sends by hand a release of the last search of an episode, in place of
// what is there, and returns the downloads it replaces; ok is false when it
// cannot be, which is as good.
func (w *namedWorld) chosen(t *testing.T, rnd *rand.Rand, episode int) (title string, olds []ReplacePlan, ok bool) {
	t.Helper()
	found, err := w.st.Found(ctx, w.req.ID, 1, episode)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) == 0 {
		return "", nil, false
	}
	f := found[rnd.IntN(len(found))]
	for _, r := range w.site {
		whole := slices.DeleteFunc(slices.Clone(w.files[r.InfoHash]), func(f namedFile) bool { return f.gib < 1 || len(f.eps) == 0 })
		if r.Title == f.Title && len(whole) == 1 && !slices.Contains(whole[0].eps, episode) {
			return f.Title + ": not what it is", nil, false // one file, linked to an episode it is not: the word of the person
		}
	}
	plan, err := w.svc.PlanChoose(ctx, ChooseRequest{RequestID: w.req.ID, Season: 1, Episode: episode, ReleaseID: f.ReleaseID, Replace: true})
	if err == nil {
		err, _ = w.serves(true, func(ctx context.Context) error {
			_, err := w.svc.Adopt(ctx, plan)
			return err
		})
	}
	if err != nil {
		if !IsUserError(err) {
			t.Fatalf("by hand %s: %v", f.Title, err)
		}
		return f.Title + ": " + err.Error(), nil, false
	}
	return f.Title, plan.Replaces, true
}

// linked links by hand («Collega») a torrent on its way as the pack of the
// season, with files, and returns the downloads it replaces.
func (w *namedWorld) linked(t *testing.T, title string, files []namedFile) (olds []ReplacePlan, ok bool) {
	t.Helper()
	plan, err := w.adoptPlan(t, title, nil)
	if err == nil {
		w.files[plan.InfoHash] = files
		var fell bool
		if err, fell = w.serve(func(ctx context.Context) error {
			_, err := w.svc.Adopt(ctx, plan)
			return err
		}); fell && !w.follows(t, plan.InfoHash) {
			return nil, false
		}
	}
	if err != nil {
		if !IsUserError(err) {
			t.Fatalf("linked %s: %v", title, err)
		}
		return nil, false
	}
	return plan.Replaces, true
}

// muted makes the torrent of a title a magnet whose metadata never come.
func (w *namedWorld) muted(t *testing.T, title string) {
	t.Helper()
	for i, x := range w.qbt.Entries {
		if strings.Contains(x.Name, title) {
			w.qbt.Entries[i].State, w.mute[x.Hash] = download.StateMeta, true
			return
		}
	}
	t.Fatalf("the dead magnet %s is not in the client", title)
}

// waited reports whether an episode is one nobody has to search for: it is in
// the library, in a download on its way that really has it, or in one that a
// person has to decide about (its import failed, or its torrent is gone), which
// holds what its title says until then.
func (w *namedWorld) waited(t *testing.T, episode int) bool {
	t.Helper()
	if slices.Contains(w.shown(t, 1), episode) {
		return true
	}
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(grabs, func(g store.Grab) bool {
		switch g.State {
		case store.GrabImportFailed, store.GrabMissing:
			return covers(g, targetOf(true, 1, []int{episode}))
		case store.GrabReserved, store.GrabDownloading, store.GrabStalled, store.GrabCompleted:
			if len(g.Gives) == 0 { // nothing sure is known of its files
				return covers(g, targetOf(true, 1, []int{episode}))
			}
			return slices.ContainsFunc(w.files[g.InfoHash], func(f namedFile) bool { return slices.Contains(f.eps, episode) })
		}
		return false
	})
}

// upgradeAsks is an automatic replacement whose import failed, which waits for a
// person that never asked for it; "" when there is none. Here every reason is in
// the files of the torrent: the disk and the downloader never fail.
func (w *namedWorld) upgradeAsks(t *testing.T) string {
	t.Helper()
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grabs {
		if g.Method != MethodUpgrade || g.State != store.GrabImportFailed && !UpgradeStopped(g) {
			continue
		}
		if theirs, err := w.svc.againByHand(ctx, g); err != nil {
			t.Fatal(err)
		} else if theirs {
			continue // chosen again by a person while it was still there
		}
		why := g.Note
		events, _ := w.st.Events(ctx, w.req.ID)
		for _, e := range events {
			if e.GrabID == g.ID && e.Kind == EventImportErr {
				why = e.Message
			}
		}
		return g.Title + ": " + why
	}
	return ""
}

// packsTogether are two packs on their way at once, both sent by the service,
// that have an episode in common, "" when there are none. With one of them held
// the rule is of the moment the second was sent (message 583): beside a pack held
// already it had to wait; one held later is as it should be.
func (w *namedWorld) packsTogether(t *testing.T) string {
	t.Helper()
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	heldLater := func(a, b store.Grab) bool {
		return (a.State == store.GrabHeld || b.State == store.GrabHeld) && !slices.Contains(w.held[a.ID], b.ID) && !slices.Contains(w.held[b.ID], a.ID)
	}
	by := map[int][]store.Grab{}
	for _, g := range grabs {
		if g.Episode != 0 || byHand(g) || !g.State.Active() || len(w.qbt.files[g.InfoHash]) == 0 { // a magnet is judged when it says its files
			continue
		}
		for _, f := range w.files[g.InfoHash] {
			for _, e := range f.eps {
				for _, o := range by[e] {
					if o.Title != g.Title && !heldLater(o, g) {
						return fmt.Sprintf("E%02d in %s and %s", e, o.Title, g.Title)
					}
				}
				by[e] = append(by[e], g)
			}
		}
	}
	return ""
}

// magnetLeft is how many times the magnet of a hash went for what its files are: it
// may be sent once more each.
func (w *namedWorld) magnetLeft(t *testing.T, hash string) (n int) {
	t.Helper()
	events, err := w.st.Events(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	grabs, _ := w.st.Grabs(ctx, w.req.ID)
	for _, e := range events {
		if e.Kind == EventMagnetLeft && slices.ContainsFunc(grabs, func(g store.Grab) bool { return g.ID == e.GrabID && g.InfoHash == hash }) {
			n++
		}
	}
	return n
}

// left counts the aired episodes that some release of the site has and the
// library does not, at the end.
func (w *namedWorld) left(t *testing.T) (n int) {
	t.Helper()
	there := w.shown(t, 1)
	for _, e := range w.owed(t) {
		if !slices.Contains(there, e) && slices.ContainsFunc(w.site, func(r indexer.Release) bool {
			return slices.ContainsFunc(w.files[r.InfoHash], func(f namedFile) bool { return slices.Contains(f.eps, e) })
		}) {
			n++
		}
	}
	return n
}

// What follows is of message 579: the downloads that go, and the two rules of
// the episodes that nobody has.

// owed are the episodes the request asks for: those out, or, of a show not
// followed, those that were when it was made.
func (w *namedWorld) owed(t *testing.T) []int {
	t.Helper()
	r, err := w.st.Request(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	eps, err := w.st.Episodes(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, e := range eps {
		if EpisodeAired(e, AiredCutoff(r, w.now)) {
			out = append(out, e.Episode)
		}
	}
	return out
}

// due is a round of the scheduler for a request that may be completed, or not
// followed: nothing is searched of the first (scheduler.wants), and of the
// second only what it owes. Then the request is completed or opened again.
func (w *namedWorld) due(t *testing.T) {
	t.Helper()
	if w.settled(t) {
		return
	}
	if owed := w.owed(t); len(owed) == len(w.aired(t)) {
		w.search(t)
	} else { // the season is never all out for a request that does not ask for the rest
		for _, e := range owed {
			if st := w.states(t); st[0] == store.StateSent || st[e] == store.StateSent {
				continue
			}
			if err, _ := w.serve(func(ctx context.Context) error {
				_, err := w.svc.ProcessItem(ctx, w.req.ID, 1, e, false)
				return err
			}); err != nil && !errors.Is(err, ErrAlreadySent) && !errors.Is(err, ErrNotPackable) {
				t.Fatalf("search of %d: %v", e, err)
			}
		}
	}
	w.settled(t)
}

// settled completes the request or opens it again, as every round of the
// scheduler does (Scheduler.Complete), and reports whether it is completed.
func (w *namedWorld) settled(t *testing.T) bool {
	t.Helper()
	r, err := w.st.Request(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	done, err := SettleCompleted(ctx, w.st, w.svc.Log, r, w.now)
	if err != nil {
		t.Fatal(err)
	}
	return done
}

// blockedRound searches again for the blocked downloads, as the scheduler does.
func (w *namedWorld) blockedRound(t *testing.T) {
	t.Helper()
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grabs {
		if !BlockedSearchable(g) {
			continue
		}
		if err, _ := w.serve(func(ctx context.Context) error {
			_, err := w.svc.RefreshBlocked(ctx, w.req.ID, g.ID)
			return err
		}); err != nil && !errors.Is(err, ErrNotBlocked) {
			t.Fatal(err)
		}
	}
	w.known(t, false)
	w.check(t)
}

// oneOf is a download at random among those that is says, ok false when there
// are none.
func (w *namedWorld) oneOf(t *testing.T, rnd *rand.Rand, is func(store.Grab) bool) (g store.Grab, ok bool) {
	t.Helper()
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	grabs = slices.DeleteFunc(grabs, func(g store.Grab) bool { return !is(g) })
	if len(grabs) == 0 {
		return g, false
	}
	return grabs[rnd.IntN(len(grabs))], true
}

// lose is a download that goes, or stops, in one of the ways there are, and what
// was told of it; "" when there was none.
func (w *namedWorld) lose(t *testing.T, rnd *rand.Rand) string {
	t.Helper()
	onTheWay := func(g store.Grab) bool {
		return (g.State == store.GrabDownloading || g.State == store.GrabStalled) && w.has(g.InfoHash) && !w.mute[g.InfoHash]
	}
	way := rnd.IntN(5)
	if _, held := w.oneOf(t, rnd, func(g store.Grab) bool { return g.State == store.GrabHeld }); way == 2 && !held {
		way = 1
	}
	switch way {
	case 0: // its torrent vanishes from the client
		g, ok := w.oneOf(t, rnd, func(g store.Grab) bool { return onTheWay(g) || g.State == store.GrabHeld })
		if !ok {
			return ""
		}
		w.qbt.Entries = slices.DeleteFunc(w.qbt.Entries, func(x downloadtest.Entry) bool { return x.Hash == g.InfoHash })
		for range 3 {
			w.check(t)
		}
		return "vanished: " + g.Title
	case 1: // it has no seeds: three searches, and a pack with no other is held
		g, ok := w.oneOf(t, rnd, onTheWay)
		if !ok {
			return ""
		}
		for i := range w.qbt.Entries {
			if w.qbt.Entries[i].Hash == g.InfoHash {
				w.qbt.Entries[i].State, w.qbt.Entries[i].Availability = download.StateStalled, 0.2
			}
		}
		w.now = w.now.Add(7 * time.Hour)
		w.check(t)
		for range 3 {
			w.blockedRound(t)
		}
		return "blocked: " + g.Title + ", now " + string(w.grabNow(t, g.ID).State)
	case 2: // a held pack arrives after all
		g, ok := w.oneOf(t, rnd, func(g store.Grab) bool { return g.State == store.GrabHeld && w.has(g.InfoHash) })
		if !ok {
			return ""
		}
		w.lands(t, g)
		return "held and arrived: " + g.Title
	case 3: // «Scarta», of an import that failed: for its files, or for the disk
		failed := func(g store.Grab) bool { return g.State == store.GrabImportFailed }
		g, ok := w.oneOf(t, rnd, failed)
		if !ok {
			// Not with a replacement of the rounds (D48), which would ask for what
			// the files of the torrent have no part in (upgradeAsks).
			if _, d48 := w.oneOf(t, rnd, func(g store.Grab) bool { return g.Method == MethodUpgrade && g.State.Active() }); d48 {
				return ""
			}
			if g, ok = w.oneOf(t, rnd, onTheWay); !ok {
				return ""
			}
			w.im.Link = func(string, string) error { return errors.New("input/output error") }
			w.lands(t, g)
			w.im.Link = nil
			if g = w.grabNow(t, g.ID); !failed(g) {
				return "arrived with the disk broken: " + g.Title + ", now " + string(g.State)
			}
		}
		plan, err := w.svc.PlanFailed(ctx, w.req.ID, g.ID, FailedDiscard)
		if err == nil {
			_, err = w.svc.DoFailed(ctx, plan)
		}
		if err != nil && !IsFailedUserError(err) {
			t.Fatalf("discard of %s: %v", g.Title, err)
		}
		return fmt.Sprintf("discarded: %s: %v", g.Title, err)
	default: // a choice by hand is cancelled
		g, ok := w.oneOf(t, rnd, func(g store.Grab) bool { return byHand(g) && (g.State.Active() || g.State == store.GrabImportFailed) })
		if !ok {
			return ""
		}
		plan, err := w.svc.PlanCancel(ctx, w.req.ID, g.ID)
		if err == nil {
			_, err = w.svc.CancelReplacement(ctx, w.req.ID, g.ID, plan)
		}
		if err != nil && !IsUserError(err) {
			t.Fatalf("cancel of %s: %v", g.Title, err)
		}
		return fmt.Sprintf("cancelled: %s: %v", g.Title, err)
	}
}

// meets is something that comes while an old download of the library waits for the
// one in its place, or beside a blocked choice by hand (message 587, 5), and what was
// told of it, "" when there was nothing to meet: an episode chosen by hand over a
// replacement on its way; a held pack that arrives then, or before a round that
// sends one; the alternative of a blocked choice by hand, which has the episodes of
// other downloads too. title is of the release chosen by hand, olds what it replaces.
func (w *namedWorld) meets(t *testing.T, rnd *rand.Rand, group int) (told, title string, olds []ReplacePlan) {
	t.Helper()
	imports, err := w.st.Imports(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	ext := []string{".mkv", ".mp4"}[rnd.IntN(2)]
	named := func(eps []int) (out []namedFile) {
		for _, e := range eps {
			out = append(out, namedFile{fmt.Sprintf("Serie.Finta.S01E%02d%s", e, ext), []int{e}, 1})
		}
		return out
	}
	byHandNow := func(tag, quality string, eps []int, magnet bool) (string, error) {
		title = fmt.Sprintf("Serie.Finta.S01%s.%s.WEB-DL.x264.ITA-C%d", tag, quality, group)
		r := w.put(t, title, named(eps), magnet)
		if magnet {
			w.mute[r.InfoHash] = true // until it is judged blocked: its metadata do not come
			defer delete(w.mute, r.InfoHash)
		}
		if err := w.st.ReplaceFound(ctx, w.req.ID, 1, eps[0], []store.FoundRelease{{ReleaseID: r.ID(), InfoHash: r.InfoHash, Title: title, Size: r.Size, Quality: "WEBDL-" + quality, Status: store.FoundAccepted}}); err != nil {
			t.Fatal(err)
		}
		plan, err := w.svc.PlanChoose(ctx, ChooseRequest{RequestID: w.req.ID, Season: 1, Episode: eps[0], ReleaseID: r.ID(), Replace: true, Target: &AdoptTarget{Season: 1, Episodes: eps}})
		if err == nil {
			_, err = w.svc.Adopt(ctx, plan)
		}
		if err != nil {
			if !IsUserError(err) {
				t.Fatalf("by hand %s: %v", title, err)
			}
			return title, err
		}
		olds = plan.Replaces
		return r.InfoHash, nil
	}
	waits := func(g store.Grab) bool {
		return g.State == store.GrabReplaced && g.RemovePending && len(rowsOf(g, imports)) > 0
	}
	held := func(g store.Grab) bool { return g.State == store.GrabHeld && w.has(g.InfoHash) }
	switch rnd.IntN(3) {
	case 0:
		o, ok := w.oneOf(t, rnd, waits)
		if !ok {
			return "", "", nil
		}
		h, _ := oldHolding(o, imports)
		if len(h.eps) == 0 {
			return "", "", nil
		}
		e := h.eps[rnd.IntN(len(h.eps))]
		_, err := byHandNow(fmt.Sprintf("E%02d", e), "1080p", []int{e}, false)
		return fmt.Sprintf("by hand %d%s over %s, which waits: %v", e, ext, o.Title, err), title, olds
	case 1:
		if _, ok := w.oneOf(t, rnd, held); !ok {
			return "", "", nil
		}
		if _, ok := w.oneOf(t, rnd, waits); !ok {
			w.better(t)
			w.check(t)
			if _, ok := w.oneOf(t, rnd, waits); !ok {
				return "", "", nil
			}
		}
		if g, ok := w.oneOf(t, rnd, held); ok {
			w.lands(t, g)
			return "held and arrived while another waits: " + g.Title, "", nil
		}
		return "", "", nil
	default:
		aired := w.aired(t)
		if len(aired) < 3 {
			return "", "", nil
		}
		eps := aired[:2+rnd.IntN(len(aired)-2)]
		hash, err := byHandNow(fmt.Sprintf("E01-E%02d", len(eps)), "1080p", eps, true)
		if err != nil {
			return fmt.Sprintf("by hand 1-%d: %v", len(eps), err), title, nil
		}
		w.put(t, fmt.Sprintf("Serie.Finta.S01.1080p.WEB-DL.x264.ITA-D%d", group), named(aired), false)
		for i := range w.qbt.Entries {
			if w.qbt.Entries[i].Hash == hash {
				w.qbt.Entries[i].State, w.qbt.Entries[i].Availability = download.StateStalled, 0.2
			}
		}
		w.now = w.now.Add(7 * time.Hour)
		for range 2 {
			w.check(t)
			w.blockedRound(t)
		}
		return fmt.Sprintf("by hand 1-%d, blocked, over %d, with a pack%s of all beside", len(eps), len(olds), ext), title, olds
	}
}

// stillToGo are the old downloads still marked to go, though every download on its
// way has ended: none, unless a dead magnet is still there to be waited for, or the
// old one waits for the person, who is told so (saysItWaits).
func (w *namedWorld) stillToGo(t *testing.T) (out []string) {
	t.Helper()
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grabs {
		if g.State != store.GrabReplaced && w.mute[g.InfoHash] && w.has(g.InfoHash) {
			return nil
		}
		if g.RemovePending && !w.saysItWaits(t, g, grabs) {
			out = append(out, fmt.Sprintf("%d %s %s %q", g.ID, g.Title, g.State, g.Note))
		}
	}
	return out
}

// saysItWaits reports whether old waits for a person on purpose (message 599): the
// torrent of the one in its place, chosen or sent by itself, vanished from the client,
// so the old file stays in the library until somebody decides. Only when the page says
// so (the note is one of those the panel of the request shows) and has the way out:
// «Annulla scelta» on the new one, whose plan brings back this very one.
func (w *namedWorld) saysItWaits(t *testing.T, old store.Grab, grabs []store.Grab) bool {
	t.Helper()
	if !isWaitingNote(old.Note) || !IsReplacementNote(old.Note) {
		return false
	}
	return slices.ContainsFunc(grabs, func(n store.Grab) bool {
		if n.State != store.GrabMissing {
			return false
		}
		plan, err := w.svc.PlanCancel(ctx, w.req.ID, n.ID)
		return err == nil && slices.ContainsFunc(plan.Olds, func(o CancelOld) bool { return o.Grab.ID == old.ID && o.How == CancelOldImported })
	})
}

// knownDefects are the seeds that break a rule for a defect that is known and has
// its plan written in docs/note, with what they say; none since message 601 (it
// was the 1381): anything else they say is a failure, and so is one that says nothing any more.
var knownDefects = map[uint64]string{}

// lands completes the torrent of one download, and lets the monitor see it.
func (w *namedWorld) lands(t *testing.T, g store.Grab) {
	t.Helper()
	w.known(t, true)
	folder, files := w.folderOf(g), map[string]string{}
	for _, f := range w.files[g.InfoHash] {
		files[folder+"/"+f.name] = f.truth()
	}
	for i := range w.qbt.Entries {
		if w.qbt.Entries[i].Hash == g.InfoHash {
			w.qbt.Entries[i].SavePath, w.qbt.Entries[i].ContentPath = w.downloads(), filepath.Join(w.downloads(), folder)
		}
	}
	w.complete(t, g.InfoHash, files)
	for range 3 {
		w.check(t)
	}
}

// netCaught is what the safety net of the monitor (reopenLost) had to find, "" when
// nothing: the episodes nobody has are searched by whoever leaves them.
func (w *namedWorld) netCaught(t *testing.T) string {
	t.Helper()
	events, err := w.st.Events(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Kind == EventItemLost {
			return e.Message
		}
	}
	return ""
}

// searchedThere are the episodes to search that the library has.
func (w *namedWorld) searchedThere(t *testing.T) (out []int) {
	t.Helper()
	there, items := w.shown(t, 1), w.states(t)
	if items[0] == store.StateSent {
		return nil
	}
	for _, e := range w.owed(t) {
		if items[e] != store.StateSent && slices.Contains(there, e) {
			out = append(out, e)
		}
	}
	return out
}

// TestRandomNamesKeepTheRules runs few seasons; NAMES_SEEDS=from-to,seed,... runs those,
// and NAMES_LOG=1 prints what the service logs.
func TestRandomNamesKeepTheRules(t *testing.T) {
	t.Parallel()
	// After the first ones, the stories of message 591, 1: the season that stayed
	// partial (190, 541, 683) and the pack whose alternative was covered (2182).
	which := "0-24,190,541,683,2182" // 5000 on December 25, 2026: all green (outcome 602)
	if v := os.Getenv("NAMES_SEEDS"); v != "" {
		which = v
	}
	for _, r := range strings.Split(which, ",") {
		a, b, many := strings.Cut(r, "-")
		from, _ := strconv.Atoi(a)
		to := from + 1
		if many {
			to, _ = strconv.Atoi(b)
		}
		for seed := from; seed < to; seed++ {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				randomNames(t, uint64(seed), 0)
			})
		}
	}
}

// TestRandomFallsKeepTheRules runs the same seasons with a service that falls at
// any point (fall_test.go) and starts again, with links and with copies;
// FALL_SEEDS=from-to runs those.
func TestRandomFallsKeepTheRules(t *testing.T) {
	t.Parallel()
	from, to := 0, 16
	if v := os.Getenv("FALL_SEEDS"); v != "" {
		a, b, _ := strings.Cut(v, "-")
		from, _ = strconv.Atoi(a)
		to, _ = strconv.Atoi(b)
	}
	for seed := from; seed < to; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			randomNames(t, uint64(seed), 15)
		})
	}
}

// randomNames is the story of a seed; with mean the service falls, once every so
// many points.
func randomNames(t *testing.T, seed uint64, mean int) {
	rnd := rand.New(rand.NewPCG(seed, 548))
	n := 4 + rnd.IntN(5)
	aired := n
	if rnd.IntN(3) == 0 {
		aired = 1 + rnd.IntN(n)
	}
	w := newNamedWorld(t, n, aired)
	if os.Getenv("NAMES_LOG") != "" {
		w.svc.Log = slog.New(slog.NewTextHandler(os.Stdout, nil))
	}
	w.tmdbTitled(t, true) // files with a number and no season are matched too
	w.watched(t)
	// Drawn apart, so that the rest of each story stays the one it was.
	titles := rand.New(rand.NewPCG(seed, 558))
	specials := rand.New(rand.NewPCG(seed, 566))
	mutes := rand.New(rand.NewPCG(seed, 574))
	losses := rand.New(rand.NewPCG(seed, 579))
	meetings := rand.New(rand.NewPCG(seed, 589))
	// On some seasons the most taken by itself is 1080p (message 593, 5).
	capped := rand.New(rand.NewPCG(seed, 593)).IntN(2) == 0
	if capped {
		w.svc.MaxResolution = func(context.Context, bool) (int, error) { return 1080, nil }
	}
	followed, over := losses.IntN(4) > 0, losses.IntN(2) == 0
	if !followed {
		if err := w.st.SetFollowing(ctx, w.req.ID, false, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.st.SetMeta(ctx, w.req.ID, map[bool]string{true: "Ended", false: "Returning Series"}[over], time.Time{}, w.now); err != nil {
		t.Fatal(err)
	}
	var told []string
	step := func(format string, args ...any) { told = append(told, fmt.Sprintf(format, args...)) }
	story := func() string { return strings.Join(told, "\n") }
	step("%d episodes, %d out; followed %v, over %v; at most 1080p %v", n, aired, followed, over, capped)
	steady := func() func() { return func() {} } // no falls until its function is called
	own := map[string]bool{}                     // the torrents a person put in the client, and of no download
	sentIn := map[string]int{}
	settle := func() {}
	if mean > 0 {
		f := w.falling(t, false, seed%2 == 1)
		w.qbt.clock = func() time.Time { return w.now.Add(2 * time.Second) }
		f.rnd, f.mean = rand.New(rand.NewPCG(seed, 626)), mean
		f.told = func(how string) { step("FALL: %s", how) }
		f.restart()
		steady, sentIn = f.steady, f.sentIn
		seen := 0
		settle = func() {
			t.Helper()
			if len(f.at) == seen {
				return
			}
			seen = len(f.at)
			f.settled(t)
			w.noJournal(t, "after a fall")
			w.noLeftovers(t, "after a fall")
			if lost := f.adrift(t, own); len(lost) > 0 {
				t.Fatalf("ADRIFT: %s\n%s", strings.Join(lost, "; "), story())
			}
			if mute := f.noteless(t); len(mute) > 0 {
				t.Fatalf("NO NOTE: %s\n%s", strings.Join(mute, "; "), story())
			}
			if t.Failed() {
				t.Fatal(story())
			}
		}
		defer func() {
			t.Logf("FALLS %d of %d points, orphans of a choice %d, net %q", len(f.at), f.points, len(f.byHand), w.netCaught(t))
		}()
	}
	// The episodes in the library chosen by hand, of 1080p or more, and by whom:
	// those below are searched again by the rounds (D48) as any other.
	hand := map[int]int64{}
	again := map[string]int{} // the releases chosen by hand may be sent once more
	var have []int
	group := 0
	offer := func() {
		out := len(w.aired(t))
		group++
		q := []string{"720p", "720p", "1080p", "1080p", "2160p"}[rnd.IntN(5)]
		first := 1 + rnd.IntN(out)
		last := first
		switch rnd.IntN(5) {
		case 0, 1:
			first, last = 0, 0
		case 2, 3:
			last = first + rnd.IntN(out-first+1)
		}
		lo, hi := max(first, 1), last
		if first == 0 { // of a season on the air what came out, and now and then one more
			hi = min(n, out+rnd.IntN(8)/7)
		}
		var eps []int
		for e := lo; e <= hi; e++ {
			eps = append(eps, e)
		}
		if len(eps) > 2 && rnd.IntN(8) == 0 { // it lacks one, of more than two: a title of two with one file lies
			k := rnd.IntN(len(eps))
			eps = slices.Delete(eps, k, k+1)
		}
		tag := titleTag(rnd, first, last)
		if first == 0 && rnd.IntN(2) == 0 && len(eps) > 1 { // a part: the first, or the second, which may begin with the last of the first
			k, at := 1+rnd.IntN(2), len(eps)/2
			tag = partTag(rnd, k, n)
			if k == 1 {
				eps = eps[:at]
			} else {
				eps = eps[at-rnd.IntN(2):]
			}
		}
		nm := newNamer(rnd)
		nm.asTMDB(titles, eps, n)
		files := nm.files(eps, first > 0 && hi-lo == 1 && rnd.IntN(3) == 0)
		if len(eps) > 1 && specials.IntN(4) == 0 {
			files = nm.withSpecials(specials, files)
		}
		title := fmt.Sprintf("Serie.Finta.%s.%s.WEB-DL.x264.ITA-G%d", tag, q, group)
		magnet := rnd.IntN(4) == 0
		w.put(t, title, files, magnet)
		var names []string
		for _, f := range files {
			names = append(names, fmt.Sprintf("%s=%s", f.name, episodeRanges(f.eps)))
		}
		step("offer %s (magnet %v): %s", title, magnet, strings.Join(names, " | "))
	}
	check := func() {
		t.Helper()
		settle()
		now := w.shown(t, 1)
		for _, e := range have {
			if !slices.Contains(now, e) {
				t.Fatalf("LOST: episode %d left the library\n%s", e, story())
			}
		}
		have = now
		if wrong := w.wrongFiles(t); len(wrong) > 0 {
			t.Fatalf("WRONG FILE: %s\n%s", strings.Join(wrong, "; "), story())
		}
		if early := w.early(t); early != "" {
			t.Fatalf("EARLY: an episode still to come is in the library, and nobody chose it: %s\n%s", early, story())
		}
		if d := w.doubles(t); len(d) > 0 {
			grabs, _ := w.st.Grabs(ctx, w.req.ID)
			for _, g := range grabs {
				step("  %d %s %s %s pending %v %q", g.ID, g.Title, g.Method, g.State, g.RemovePending, g.Note)
			}
			what := fmt.Sprintf("DOUBLE: two files of the episodes %v", d)
			if knownDefects[seed] == what {
				t.Skip("known, with a plan: " + what)
			}
			t.Fatalf("%s in the library: %s\n%s", what, w.owners(t), story())
		}
		if q := w.upgradeAsks(t); q != "" {
			t.Fatalf("AN AUTOMATIC REPLACEMENT ASKS: %s\n%s", q, story())
		}
		if net := w.netCaught(t); net != "" && mean == 0 { // a fall may need it: told at the end
			t.Fatalf("NET: only the safety net found it: %s\n%s", net, story())
		}
		if again := w.searchedThere(t); len(again) > 0 {
			t.Fatalf("SEARCHED: the library has the episodes %v, still to be searched: %v; the library is %s\n%s", again, w.states(t), w.owners(t), story())
		}
		if two := w.packsTogether(t); two != "" {
			t.Fatalf("TOGETHER: two packs on their way have the same episode: %s\n%s", two, story())
		}
		sent := map[string]int{}
		for _, h := range w.qbt.added {
			if sent[h]++; sent[h] > 1+again[h]+w.magnetLeft(t, h)+sentIn[h] {
				t.Fatalf("TWICE: a release was sent twice\n%s", story())
			}
		}
		grabs, _ := w.st.Grabs(ctx, w.req.ID)
		for _, g := range grabs {
			if capped && strings.Contains(g.Title, "2160p") && !byHand(g) {
				t.Fatalf("OVER THE MAXIMUM: taken by itself: %d %s %s %s\n%s", g.ID, g.Title, g.Method, g.State, story())
			}
		}
		owners := " " + w.owners(t)
		for e, id := range hand {
			if !strings.Contains(owners, fmt.Sprintf(" %02d:%d", e, id)) {
				t.Fatalf("HAND: episode %d, chosen by hand (%d), was replaced: %s\n%s", e, id, owners, story())
			}
		}
		imports, _ := w.st.Imports(ctx, w.req.ID)
		for _, g := range grabs {
			if g.Method == MethodManual && inTheLibrary(g) && !strings.Contains(g.Title, "720p") {
				for _, im := range rowsOf(g, imports) {
					for _, e := range ImportedEpisodes(im) {
						hand[e] = g.ID
					}
				}
			}
		}
	}
	taken := func(olds []ReplacePlan) { // by hand, over others by hand
		for _, o := range olds {
			for e, id := range hand {
				if id == o.Grab.ID {
					delete(hand, e)
				}
			}
		}
	}
	// Every aired episode is somewhere, as the files really are, or searched.
	forgotten := func(when string) {
		t.Helper()
		if why := w.asideRules(t); why != "" {
			t.Fatalf("SET ASIDE %s: %s\n%s", when, why, story())
		}
		items := w.states(t)
		completed := w.settled(t)
		for _, e := range w.owed(t) {
			if !w.waited(t, e) && (items[0] == store.StateSent || items[e] == store.StateSent || completed) {
				var state []string
				grabs, _ := w.st.Grabs(ctx, w.req.ID)
				for _, g := range grabs {
					state = append(state, fmt.Sprintf("%d %s %s %s %v %q", g.ID, g.Title, g.Method, g.State, g.Gives, g.Note))
				}
				t.Fatalf("FORGOTTEN %s: no download has the episode %d and nobody searches it: %v, completed %v; the library is %s\n%s\n%s", when, e, items, completed, w.owners(t), strings.Join(state, "\n"), story())
			}
		}
	}
	// A person takes what «Risolvi…» recommends for a download stopped because
	// the numbers and the titles of its files are of different episodes.
	resolve := func() {
		t.Helper()
		grabs, _ := w.st.Grabs(ctx, w.req.ID)
		for _, g := range grabs {
			if g.State != store.GrabImportFailed || !TitlesApart(g.Note) {
				continue
			}
			plan, err := w.svc.PlanFailed(ctx, w.req.ID, g.ID, FailedTitles)
			if err == nil && plan.Problem != "" {
				step("titles of %s: %s", g.Title, plan.Problem)
				if plan, err = w.svc.PlanFailed(ctx, w.req.ID, g.ID, FailedDiscard); errors.Is(err, ErrFailedInLibrary) {
					continue
				}
			}
			if err == nil {
				step("resolved %s: %s", g.Title, plan.Action)
				saved, _ := w.st.Replacements(ctx, g.ID) // what it was confirmed to replace goes now
				for e, id := range hand {
					if _, ok := saved[id]; ok {
						delete(hand, e)
					}
				}
				err, _ = w.serve(func(ctx context.Context) error {
					_, err := w.svc.DoFailed(ctx, plan)
					return err
				})
			}
			if err != nil && !IsFailedUserError(err) {
				t.Fatalf("resolve %s: %v\n%s", g.Title, err, story())
			}
		}
	}
	var lost []string // what lose did
	for range 14 {
		if len(w.mute) == 0 && mutes.IntN(8) == 0 { // a dead magnet, the pack of the season chosen by hand
			group++
			title := fmt.Sprintf("Serie.Finta.S01.1080p.WEB-DL.x264.ITA-M%d", group)
			olds, ok := w.linked(t, title, nil)
			for _, x := range w.qbt.Entries {
				own[x.Hash] = own[x.Hash] || strings.Contains(x.Name, title) && !w.follows(t, x.Hash)
			}
			step("linked the dead magnet %s: %v", title, ok)
			if ok {
				w.muted(t, title)
			}
			taken(olds)
		}
		if titles.IntN(3) == 0 {
			resolve()
			w.check(t)
			check()
			forgotten("after a choice")
		}
		if losses.IntN(3) == 0 {
			if what := w.lose(t, losses); what != "" {
				step("%s", what)
				lost = append(lost, what)
				check()
				forgotten("after a loss")
			}
		}
		if meetings.IntN(3) == 0 {
			group++
			if what, title, olds := w.meets(t, meetings, group); what != "" {
				step("%s", what)
				lost = append(lost, "met: "+what)
				for _, r := range w.site {
					if r.Title == title {
						again[r.InfoHash]++
					}
				}
				taken(olds)
				check()
				forgotten("after a meeting")
			}
		}
		switch k := rnd.IntN(12); {
		case k < 5:
			offer()
		case k == 5:
			w.now = w.now.AddDate(0, 0, 7)
			step("a week")
		case k == 6: // one by hand, of an episode nobody has
			for _, e := range w.aired(t) {
				grabs, _ := w.st.Grabs(ctx, w.req.ID)
				imports, _ := w.st.Imports(ctx, w.req.ID)
				// Nor one the library has still, of a download that waits for another.
				if len(coveringGrabs(grabs, imports, targetOf(true, 1, []int{e}), "")) == 0 && !slices.Contains(w.shown(t, 1), e) {
					group++
					step("by hand %d", e)
					again := steady()
					w.thereAs(t, e, e, "1080p", fmt.Sprint("H", group), MethodManual)
					again()
					break
				}
			}
		case k == 7:
			e := 1 + rnd.IntN(len(w.aired(t)))
			title, olds, ok := w.chosen(t, rnd, e)
			step("chosen for %d: %v %s", e, ok, title)
			for _, r := range w.site {
				if ok && r.Title == title {
					again[r.InfoHash]++
				}
			}
			taken(olds)
		case k == 8: // a pack by hand that lacks some, of a season on the air too
			group++
			eps := []int{}
			for _, e := range w.aired(t) {
				if rnd.IntN(4) > 0 {
					eps = append(eps, e)
				}
			}
			if len(eps) < 2 { // one file named "Ep. 01 - 13" for the season is the word of the person
				break
			}
			title := fmt.Sprintf("Serie.Finta.S01.%s.WEB-DL.x264.ITA-L%d", []string{"720p", "1080p"}[rnd.IntN(2)], group)
			nm := newNamer(rnd)
			nm.asTMDB(titles, eps, n)
			files := nm.files(eps, false)
			if specials.IntN(4) == 0 {
				files = nm.withSpecials(specials, files)
			}
			olds, ok := w.linked(t, title, files)
			for _, x := range w.qbt.Entries { // refused, or the service fell before
				own[x.Hash] = own[x.Hash] || strings.Contains(x.Name, title) && !w.follows(t, x.Hash)
			}
			step("linked %s: %v, with %v: %+v", title, ok, eps, files)
			taken(olds)
		default:
			step("arrive")
			w.arrive(t)
		}
		w.due(t)
		w.known(t, rnd.IntN(2) == 0)
		if rnd.IntN(4) == 0 {
			step("interrupted")
			w.interrupted()
		}
		w.match()
		w.check(t)
		check()
		forgotten("under way")
		if rnd.IntN(3) == 0 {
			step("better")
			w.better(t)
			w.check(t)
		}
		check()
		forgotten("after the library")
	}
	step("the site stands still")
	weeks := func(n int) {
		for range n {
			w.now = w.now.Add(25 * time.Hour)
			w.due(t)
			w.blockedRound(t)
			w.better(t)
			w.match()
			w.arrive(t)
			w.match()
			w.check(t)
			check()
		}
	}
	weeks(5)
	steady()
	weeks(9)
	if aired < n { // what is sent for one that comes out now is no loop
		for len(w.aired(t)) < n {
			weeks(1)
		}
		weeks(9)
	}
	before := len(w.qbt.added)
	weeks(4)
	if got := len(w.qbt.added); got != before {
		events, _ := w.st.Events(ctx, w.req.ID)
		var last []string
		for _, e := range events[max(0, len(events)-6):] {
			last = append(last, fmt.Sprintf("%d %s %s", e.GrabID, e.Kind, e.Message))
		}
		grabs, _ := w.st.Grabs(ctx, w.req.ID)
		for _, g := range grabs {
			last = append(last, fmt.Sprintf("%d %s %s %s %v %q", g.ID, g.Title, g.Method, g.State, g.Gives, g.Note))
		}
		t.Errorf("NEVER STOPS: still sending: %d, was %d; %v\n%s\n%s", got, before, w.states(t), strings.Join(last, "\n"), story())
	}
	forgotten("at the end")
	if left := w.stillToGo(t); len(left) > 0 {
		t.Errorf("STILL TO GO: %s\n%s", strings.Join(left, "\n"), story())
	}
	if what := knownDefects[seed]; what != "" {
		t.Errorf("the known defect of this seed is gone (%s): take it off knownDefects", what)
	}
	t.Logf("LEFT %d of %d; dead magnets by hand %d", w.left(t), len(w.owed(t)), len(w.mute))
	ep, gib, stuck := w.totals(t)
	t.Logf("TOTALS %d %.1f %d", ep, gib, stuck)
	for _, what := range lost {
		t.Logf("LOSS %s", what)
	}
	if r, _ := w.st.Request(ctx, w.req.ID); !followed || !r.CompletedAt.IsZero() {
		t.Logf("REQUEST followed %v, completed %v", followed, !r.CompletedAt.IsZero())
	}
	w.noJournal(t, "at the end")
	w.noLeftovers(t, "at the end")
}

// totals are the episodes of the library, the GiB of the torrents that were
// complete, and the imports that failed and wait for a person.
func (w *namedWorld) totals(t *testing.T) (episodes int, gib float64, stuck int) {
	t.Helper()
	for _, e := range w.owed(t) {
		if slices.Contains(w.shown(t, 1), e) {
			episodes++
		}
	}
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grabs {
		if g.State == store.GrabImportFailed {
			stuck++
		}
		if g.Progress >= 1 {
			for _, f := range w.files[g.InfoHash] {
				gib += f.gib
			}
		}
	}
	return episodes, gib, stuck
}

// asideRules is what is wrong with the downloads set aside (message 614), "" for
// nothing: never more than two packs, nor two downloads of an episode (message
// 616), and none by hand, also when chosen again, or automatic replacement. That
// their episodes are searched is for the caller (waited).
func (w *namedWorld) asideRules(t *testing.T) string {
	t.Helper()
	grabs, err := w.st.Grabs(ctx, w.req.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n := setAsidePacks(grabs, 1); n > 2 {
		return fmt.Sprintf("%d packs of the season", n)
	}
	of := map[int]int{}
	for _, g := range grabs {
		if !g.SetAside {
			continue
		}
		for _, e := range GrabEpisodes(g) {
			if of[e]++; of[e] > 2 {
				return fmt.Sprintf("%d downloads of the episode %d", of[e], e)
			}
		}
		if again, err := w.svc.againByHand(ctx, g); err != nil || again {
			return fmt.Sprintf("chosen again by a person: %s, %v", g.Title, err)
		}
		if byHand(g) || g.Method == MethodUpgrade {
			return "a download of a person, or a replacement: " + g.Title
		}
	}
	return ""
}
