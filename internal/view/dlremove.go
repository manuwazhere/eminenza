package view

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/library"
)

// The removal of torrents from the Download section. A torrent of a request
// is never removed here: it goes with its request, through the plan of the
// request (forced now, in the background at the minimum, or cancel). A
// retiring torrent (its request deleted, seeding to the minimum) is removed
// at once, by force, with its files when download.FilesRemovable allows it.
// One added by hand goes with or without its files, as the person chooses,
// with a second yes below the minimum ratio. Files that another torrent has
// too (the same content path, as the engine checks for a retiring torrent
// at its minimum) always stay. The confirmation runs only the plan shown.

// RemoveInput is what the plan is built from.
type RemoveInput struct {
	Hashes   []string       // asked to remove, in the order of the selection
	Items    []DownloadItem // every torrent now
	SaveRoot string         // the folder whose files may be deleted
	MinRatio float64
}

// RemovePlan is what the removal will do.
type RemovePlan struct {
	// Requests are the torrents of the requests, by request: they go with
	// the request, from its own page.
	Requests []RemoveRequest
	// Retiring are removed by force, their files decided by
	// download.FilesRemovable.
	Retiring []RemoveTorrent
	// Torrents are those added by hand: with or without their files.
	Torrents []RemoveTorrent
	// Orphans are torrents of the requests without a request: they are
	// removed from the page of the orphans, with its plan (DownloadItem.
	// Orphan), never from a request.
	Orphans []RemoveOrphan
	// Gone are the hashes asked that are not there any more.
	Gone int
	// BelowMinimum: some complete torrent is below the minimum ratio, and
	// the removal needs a second, explicit yes.
	BelowMinimum bool
	// Checking: some torrent of the plan is being checked: nothing is
	// removed until the check is over.
	Checking bool
	// Hash is the hash of the decisions of the plan, compared at the
	// confirmation with a plan made again then.
	Hash string
}

// RemoveRequest is a request whose torrents were selected.
type RemoveRequest struct {
	ID    int64
	Title string
	Names []string
}

// RemoveOrphan is an orphan selected: its removal is the page of the
// orphans (Href).
type RemoveOrphan struct {
	Hash string
	Name string
	Href string
}

// RemoveTorrent is a torrent removed by the plan.
type RemoveTorrent struct {
	Hash string
	Name string
	Role download.Role // as planned: the removal is refused if it changed
	// Lines say what happens to it, with and without the files.
	Lines []string
	// FilesRemovable: its files may go with it (inside the folder of the
	// downloads). When false, "torrent and files" keeps its files.
	FilesRemovable bool
	BelowMinimum   bool
	// Checking: its pieces are being checked (download.Torrent.Checking):
	// whether it is complete is not known yet, and it is not removed until
	// the check is over (the engine refuses too).
	Checking bool
	// Incomplete: added by hand, not complete, and not being checked; the
	// removal is refused if it completed since (download.ErrBecameComplete),
	// so that a torrent below the minimum never goes without the second
	// yes. Never for a retiring torrent: it goes at once, complete or not.
	Incomplete bool
}

// BuildRemovePlan writes the plan of a removal.
func BuildRemovePlan(in RemoveInput) RemovePlan {
	var p RemovePlan
	byHash := map[string]DownloadItem{}
	for _, it := range in.Items {
		for _, id := range it.T.IDs() {
			byHash[id] = it
		}
	}
	reqs := map[int64]int{}
	var seen []string
	var keys []string
	for _, h := range in.Hashes {
		it, ok := byHash[strings.ToLower(strings.TrimSpace(h))]
		if !ok {
			p.Gone++
			continue
		}
		t := it.T
		if slices.Contains(seen, t.Hash) {
			continue
		}
		seen = append(seen, t.Hash)
		if it.Orphan() {
			p.Orphans = append(p.Orphans, RemoveOrphan{Hash: t.Hash, Name: t.Name, Href: OrphanRemoveHref(t.Hash)})
			keys = append(keys, "o|"+t.Hash)
			continue
		}
		if t.Role == download.RoleManaged {
			i, ok := reqs[it.RequestID]
			if !ok {
				i = len(p.Requests)
				reqs[it.RequestID] = i
				title := it.RequestTitle
				if title == "" {
					title = fmt.Sprintf("richiesta %d", it.RequestID)
				}
				p.Requests = append(p.Requests, RemoveRequest{ID: it.RequestID, Title: title})
			}
			p.Requests[i].Names = append(p.Requests[i].Names, t.Name)
			keys = append(keys, fmt.Sprintf("r|%d|%s", it.RequestID, t.Hash))
			continue
		}
		rt := RemoveTorrent{Hash: t.Hash, Name: t.Name, Role: t.Role, FilesRemovable: download.FilesRemovable(in.SaveRoot, t.ContentPath)}
		shared := sharedWith(in.Items, t, in.SaveRoot)
		// In conflict or not valid, the files in its place are not its own
		// (requests.filesVerdict says the same).
		foreign := t.Conflict || t.Invalid
		if shared != "" || foreign {
			rt.FilesRemovable = false
		}
		complete := t.Progress >= 1 && !t.Checking
		rt.BelowMinimum = complete && t.Ratio < in.MinRatio
		// Not for a retiring torrent: it goes at once, complete or not, with
		// no yes below the minimum (fourth review of 21 November, note 4).
		rt.Incomplete = !complete && !t.Checking && t.Role != download.RoleRetiring
		if t.Checking {
			rt.Checking, p.Checking = true, true
			rt.Lines = append(rt.Lines, fmt.Sprintf("in controllo (%s): non si sa ancora se è completo, quindi non si toglie finché il controllo non finisce", ProgressText(t.Progress)))
		}
		if t.Role == download.RoleRetiring {
			rt.Lines = append(rt.Lines, fmt.Sprintf("in semina fino al minimo: rapporto %s, minimo %s", RatioText(t.Ratio), RatioText(in.MinRatio)))
			switch {
			case t.Checking:
			case t.ContentPath == "":
				rt.Lines = append(rt.Lines, "nessun file da togliere")
			case foreign:
				rt.Lines = append(rt.Lines, "si toglie subito; i file in "+t.ContentPath+" non sono suoi e restano")
			case !download.FilesRemovable(in.SaveRoot, t.ContentPath):
				rt.Lines = append(rt.Lines, "smette di seminare e si toglie subito; "+notInFolder(in.SaveRoot, t.ContentPath)+" e restano")
			case shared != "":
				rt.Lines = append(rt.Lines, "smette di seminare e si toglie subito; i file restano: li usa anche «"+shared+"» ("+t.ContentPath+")")
			default:
				rt.Lines = append(rt.Lines, "smette di seminare e si toglie subito, con i file: "+t.ContentPath)
			}
			p.Retiring = append(p.Retiring, rt)
			keys = append(keys, fmt.Sprintf("x|%s|%t|%t", t.Hash, rt.FilesRemovable, rt.Checking))
			continue
		}
		switch {
		case t.Checking:
		case !complete:
			rt.Lines = append(rt.Lines, fmt.Sprintf("non completo (%s): il download si ferma", ProgressText(t.Progress)))
		case rt.BelowMinimum:
			rt.Lines = append(rt.Lines, fmt.Sprintf("sotto il minimo: rapporto attuale %s, minimo %s; toglierlo ora interrompe la semina", RatioText(t.Ratio), RatioText(in.MinRatio)))
		default:
			rt.Lines = append(rt.Lines, fmt.Sprintf("completo, rapporto %s (minimo %s raggiunto)", RatioText(t.Ratio), RatioText(in.MinRatio)))
		}
		switch {
		case t.ContentPath == "":
			rt.Lines = append(rt.Lines, "nessun file ancora: senza metadati non ha scaricato niente")
		case foreign:
			rt.Lines = append(rt.Lines, "i file in "+t.ContentPath+" non sono suoi: restano in ogni caso")
		case !download.FilesRemovable(in.SaveRoot, t.ContentPath):
			rt.Lines = append(rt.Lines, notInFolder(in.SaveRoot, t.ContentPath)+": restano in ogni caso")
		case shared != "":
			rt.Lines = append(rt.Lines, "i file li usa anche «"+shared+"» ("+t.ContentPath+"): restano in ogni caso")
		default:
			rt.Lines = append(rt.Lines, "file: "+t.ContentPath)
		}
		if rt.BelowMinimum {
			p.BelowMinimum = true
		}
		p.Torrents = append(p.Torrents, rt)
		keys = append(keys, fmt.Sprintf("t|%s|%s|%t|%t|%t|%t", t.Hash, t.Role, rt.FilesRemovable, rt.BelowMinimum, rt.Checking, rt.Incomplete))
	}
	sum := sha256.Sum256([]byte(strings.Join(keys, "\n")))
	p.Hash = hex.EncodeToString(sum[:12])
	return p
}

// sharedWith is the name of another torrent whose content is in the same
// place as t's (the same path, or one inside the other, as for a torrent
// replaced by an adoption), "" when none: its files are not t's alone. Only
// the others with their files inside the folder of the downloads count, as
// for the deletion of a request (Deleter.sharedVerdict): one whose path is
// the folder itself, or outside it, would otherwise hold every file.
func sharedWith(items []DownloadItem, t download.Torrent, root string) string {
	if strings.TrimSpace(t.ContentPath) == "" {
		return ""
	}
	mine := filepath.Clean(t.ContentPath)
	for _, it := range items {
		o := it.T
		if o.Hash == t.Hash || !download.FilesRemovable(root, o.ContentPath) {
			continue
		}
		other := filepath.Clean(o.ContentPath)
		if other == mine || library.Inside(mine, other) || library.Inside(other, mine) {
			return o.Name
		}
	}
	return ""
}

// notInFolder says why the files of a torrent are not taken: its path is
// the folder of the downloads itself (a torrent of several files added
// without a folder of its own: its files are among those of every other),
// or it is outside the folder.
func notInFolder(root, contentPath string) string {
	if root != "" && filepath.Clean(contentPath) == filepath.Clean(root) {
		return "il percorso è la cartella dei download stessa (" + contentPath + "): i suoi file non si distinguono da quelli degli altri, quindi nessun file viene tolto"
	}
	return "i file stanno fuori dalla cartella dei download (" + contentPath + ")"
}
