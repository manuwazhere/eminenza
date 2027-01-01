package search

import (
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/manuwazhere/eminenza/internal/release"
)

// Copies of the same release (message 470): the same name, as letters and
// digits, and the same size within 1%, or within what the rounding of a size
// written with one decimal hides (message 494). The pages show them as one row
// (view.GroupCopies); a copy with no info hash of a blocked download is
// that download again (message 477, Options.Blocked).

// CopyName is the name of a release as copies are compared: without its final
// extension (release.TrimExtension, message 492: «….mkv» and «…» are the
// same), only its letters and digits, in lower case («Man  A … (2025)» and
// «Man A … 2025» are the same).
func CopyName(title string) string {
	return letters(release.TrimExtension(title))
}

// letters is a name as its letters and digits, in lower case.
func letters(title string) string {
	var b strings.Builder
	for _, r := range title {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// SameCopy reports whether two releases are copies of the same one: the same
// CopyName, or the same letters and digits as they are written, and sizes,
// both known, within 1% of the larger, or one of them the other as a page
// writes it with one decimal (roundsTo). The names as written keep the copies
// of today together where one side writes the extension in a way the parser
// does not read: «… RECODED mkv» of LagoTorrents and «… RECODED.mkv».
func SameCopy(titleA string, sizeA int64, titleB string, sizeB int64) bool {
	return sameSize(sizeA, sizeB) && namesOf(titleA).same(namesOf(titleB))
}

// Named is a release ready to be compared with many others: its names are
// computed once, by NewNamed, and not again for each comparison.
type Named struct {
	names names
	size  int64
}

// NewNamed is a release by its name and size, to be compared.
func NewNamed(title string, size int64) Named { return Named{namesOf(title), size} }

// Same is SameCopy.
func (a Named) Same(b Named) bool { return a.names.same(b.names) && sameSize(a.size, b.size) }

// Near is Same with the 1% alone, without the rounded sizes: the closer
// copies, which the groups of the pages keep together first.
func (a Named) Near(b Named) bool { return a.names.same(b.names) && nearSize(a.size, b.size) }

// SameSize reports whether two sizes, both known, may be of the same
// release: within 1%, or one the other as written with one decimal.
func SameSize(a, b int64) bool { return sameSize(a, b) }

// sameSize reports whether two sizes may be of the same release (SameCopy).
func sameSize(a, b int64) bool { return nearSize(a, b) || roundsTo(a, b) || roundsTo(b, a) }

// nearSize reports whether two sizes, both known, are within 1% of the larger.
func nearSize(a, b int64) bool {
	if a <= 0 || b <= 0 {
		return false
	}
	diff, larger := a-b, max(a, b)
	if diff < 0 {
		diff = -diff
	}
	return diff*100 <= larger
}

const (
	bytesPerGiB = 1 << 30
	// sizeSlack is what the conversions of a written size to bytes cut off.
	sizeSlack = 2
)

// roundsTo reports whether written is a size a page wrote in GiB with one
// decimal and size is one that rounds to it, half a tenth on either side:
// «3.2 GB» may be from 3.15 to 3.25, 1.6% away. On the saved searches every
// exact twin of the sizes written so is within that, above and below
// (message 494: they are rounded, not truncated). Under 1 GiB the pages
// write MB, and the 1% is enough.
func roundsTo(written, size int64) bool {
	t, ok := writtenTenth(written)
	return ok && math.Abs(float64(size)-t) <= bytesPerGiB/20+sizeSlack
}

// writtenTenth is the size, in bytes, that a page wrote in GiB with one
// decimal, read from the shape of the number alone. The number of bytes is
// exactly a tenth of GiB, or has from three to five exact decimals: Prowlarr
// reads «3.2 GB» followed by the 193 seeders of the same cell as 3.2193, and
// the tenth is what the page wrote. No size in bytes looks like that but by
// a chance of one in thousands. Two decimals say nothing (3.25 is what other
// pages write, or 3.2 with 5 seeders) and are not taken. The sizes from
// three to five decimals are of rows saved before message 496, which takes
// the seeders away where the answer of Prowlarr is read: when none of those
// rows is left, that part goes.
func writtenTenth(size int64) (float64, bool) {
	if size < bytesPerGiB {
		return 0, false
	}
	for decimals := range 6 {
		scale := math.Pow10(decimals)
		n := math.Round(float64(size) / bytesPerGiB * scale)
		if math.Abs(n/scale*bytesPerGiB-float64(size)) > sizeSlack {
			continue
		}
		if decimals == 2 {
			return 0, false
		}
		if decimals > 2 {
			n, scale = math.Floor(n/(scale/10)), 10
		}
		return n / scale * bytesPerGiB, true
	}
	return 0, false
}

// names are the two names a release is compared by: its CopyName and its
// letters and digits as they are written.
type names struct{ copy, written string }

func namesOf(title string) names { return names{CopyName(title), letters(title)} }

// same reports whether two names are the same name of a release: the same
// CopyName, or the same letters and digits as they are written.
func (a names) same(b names) bool {
	return a.copy != "" && a.copy == b.copy || a.written != "" && a.written == b.written
}

// Copy is a release by its name and size.
type Copy struct {
	Title string
	Size  int64
}

// BlockedTwin reports whether a release is a copy of one of the blocked
// downloads: one with no info hash, as a twin from another indexer arrives,
// with the name and size of one of them. With an info hash the hash
// decides (Excluded): another hash is another torrent, a real alternative.
func BlockedTwin(title, infoHash string, size int64, blocked []Copy) bool {
	if infoHash != "" {
		return false
	}
	for _, b := range blocked {
		if SameCopy(b.Title, b.Size, title, size) {
			return true
		}
	}
	return false
}

// GroupCopies groups the releases 0…n-1, given in the order of the page:
// each group holds the indexes of the copies of one release in that order,
// the first one (the best) leading it, and the groups are in the order of
// their first ones. A release is in the group of the first leader within 1%
// of it (Near with the leader, not with any member: no chain of
// 1% steps grows a group). Then a group joins the first one before it when
// every release of the two is a copy of every one of the other (SameCopy,
// message 494): a size written with one decimal joins the copies that round
// to it, and never parts two that are together by the 1% (2.70 and 2.701 of
// one torrent, with a 2.73 of another before them). The names are computed
// once for each release (Named): the pages group hundreds of them.
//
// Last, two groups with an info hash in common are one, whatever the names
// (message 500): hash gives the one of a release, "" when it is not known.
func GroupCopies(n int, title func(i int) string, size func(i int) int64, hash func(i int) string) [][]int {
	rels := make([]Named, n)
	for i := range n {
		rels[i] = NewNamed(title(i), size(i))
	}
	var groups [][]int
	for i := range n {
		placed := false
		for g, members := range groups {
			if rels[members[0]].Near(rels[i]) {
				groups[g] = append(groups[g], i)
				placed = true
				break
			}
		}
		if !placed {
			groups = append(groups, []int{i})
		}
	}
	var out [][]int
	for _, members := range groups {
		g := slices.IndexFunc(out, func(before []int) bool {
			return !slices.ContainsFunc(before, func(i int) bool {
				return slices.ContainsFunc(members, func(j int) bool { return !rels[i].Same(rels[j]) })
			})
		})
		if g < 0 {
			out = append(out, members)
			continue
		}
		out[g] = append(out[g], members...)
		slices.Sort(out[g])
	}
	return joinByHash(out, hash)
}

// joinByHash joins the groups that have an info hash in common into the
// first of them.
func joinByHash(groups [][]int, hash func(i int) string) [][]int {
	var out [][]int
	of := map[string]int{} // hash -> its group in out
	for _, g := range groups {
		// The groups before it that have a hash of this one: with more than
		// one, this one joins them all.
		var with []int
		for _, i := range g {
			if n, ok := of[strings.ToLower(hash(i))]; ok && !slices.Contains(with, n) {
				with = append(with, n)
			}
		}
		to := len(out)
		if len(with) == 0 {
			out = append(out, nil)
		} else {
			slices.Sort(with)
			to = with[0]
			for _, n := range with[1:] {
				out[to] = append(out[to], out[n]...)
				out[n] = nil
			}
		}
		out[to] = append(out[to], g...)
		slices.Sort(out[to])
		for _, i := range out[to] {
			if h := strings.ToLower(hash(i)); h != "" {
				of[h] = to
			}
		}
	}
	return slices.DeleteFunc(out, func(g []int) bool { return g == nil })
}
