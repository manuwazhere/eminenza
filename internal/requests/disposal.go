package requests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"

	"github.com/manuwazhere/eminenza/internal/download"
)

// The one decision for a torrent of ours that goes: a deletion of its
// request (Deleter), a replacement by an adoption with «sostituisci», the
// replacement of a blocked download by the monitor. With a downloader that
// seeds to a minimum ratio (Retirer: the embedded engine), a complete
// torrent below the minimum is left to seed to it (Retire: the engine then
// removes it with its files), unless a person chose explicitly to remove it
// now (RemoveNow); the monitor, with no one in front of it, never chooses
// that. One not complete goes at once, with its files; one at the minimum or
// over it too. With qBittorrent (no Retirer) nothing of this applies. The
// files are decided apart, in one place for all of them: filesVerdict.

// SeedState is what a downloader that seeds to a minimum ratio says of a
// torrent that goes, and the decision for it.
type SeedState struct {
	Seeding  bool // the downloader seeds to a minimum ratio (Retirer)
	Complete bool
	// Ratio is the ratio when read: shown and logged, never part of what is
	// confirmed (it changes all the time); the decision (Retire) is.
	Ratio    float64
	MinRatio float64
	// Retire: complete and below the minimum, left to seed to it.
	Retire bool
	// Checking: the engine is checking its pieces (download.Torrent.Checking,
	// paused or not), so whether it is complete is not known yet: nothing
	// is decided for it (Complete and Retire false) and nothing is done
	// (ErrTorrentChecking) until the check is over.
	Checking bool
	// WithFiles: it goes with its files, as decided; a torrent planned as
	// not complete that completes meanwhile is decided again with it
	// (completedMeanwhile).
	WithFiles bool
}

// seedDecision is the decision for a torrent t of torrents that goes, its
// files with it (withFiles: a deletion that keeps the files removes the
// torrent at once), with the choice below for a complete one below the
// minimum.
func seedDecision(torrents any, t download.Torrent, withFiles bool, below BelowMinimum) SeedState {
	r, ok := torrents.(Retirer)
	if !ok {
		return SeedState{}
	}
	s := SeedState{Seeding: true, Ratio: t.Ratio, WithFiles: withFiles}
	s.MinRatio, _ = r.SeedRatios()
	if t.Checking {
		s.Checking = true
		return s
	}
	s.Complete = t.Progress >= 1
	s.Retire = retires(withFiles, below, s.Complete, s.Ratio, s.MinRatio)
	return s
}

// BelowMinimumNow reports whether a torrent that goes is complete and below
// the minimum ratio, where a choice between retiring and removing it now
// applies.
func (s SeedState) BelowMinimumNow() bool {
	return s.Seeding && s.Complete && s.Ratio < s.MinRatio
}

// seedText says, in Italian, the state of a torrent that goes as to the
// ratio: "completo, rapporto 0,42, minimo 1" and the like; "" without a
// downloader that seeds to a minimum.
func (s SeedState) seedText(progress float64) string {
	switch {
	case !s.Seeding:
		return ""
	case s.Checking:
		return fmt.Sprintf("in controllo (%s%%): non si sa ancora se è completo", strings.Replace(strconv.FormatFloat(math.Floor(progress*1000)/10, 'f', -1, 64), ".", ",", 1))
	case !s.Complete:
		return fmt.Sprintf("non completo (%s%%)", strings.Replace(strconv.FormatFloat(math.Floor(progress*1000)/10, 'f', -1, 64), ".", ",", 1))
	case s.Ratio < s.MinRatio:
		return fmt.Sprintf("completo, rapporto %s, sotto il minimo %s", ratioText(s.Ratio), ratioText(s.MinRatio))
	}
	return fmt.Sprintf("completo, rapporto %s (minimo %s raggiunto)", ratioText(s.Ratio), ratioText(s.MinRatio))
}

// ratioText is a ratio with two decimals at most, cut, with the comma.
func ratioText(r float64) string {
	return strings.Replace(strconv.FormatFloat(math.Floor(r*100)/100, 'f', -1, 64), ".", ",", 1)
}

// seedAttrs are the attributes of the log of a torrent that goes: its ratio
// and the minimum, so that a removal can be told afterwards.
func (s SeedState) seedAttrs() []any {
	if !s.Seeding {
		return nil
	}
	return []any{"complete", s.Complete, "checking", s.Checking, "ratio", s.Ratio, "minimum", s.MinRatio}
}

// keptMeanwhile is why files stay that the embedded engine kept at the
// removal itself (download.ErrFilesKept): a torrent with files in the same
// place came after the decision.
const keptMeanwhile = "li usa un torrent aggiunto nel frattempo"

// deleteTorrent is Delete with the files decided: files tells whether they
// went. The engine looks again at the moment of the removal and may keep
// them (ErrFilesKept): the torrent went, which is no failure.
func deleteTorrent(ctx context.Context, torrents TorrentRemover, hash string, files bool) (bool, error) {
	err := torrents.Delete(ctx, hash, files)
	if errors.Is(err, download.ErrFilesKept) {
		return false, nil
	}
	return files && err == nil, err
}

// removal is what was done to a torrent that goes (removeDecided, dispose).
type removal struct {
	retired bool // left to seed to the minimum ratio (Retire)
	gone    bool // its files went
	kept    bool // its files were to go and stayed (keptMeanwhile)
	// completed: planned as not complete, it completed before the removal
	// and was decided again (completedMeanwhile); ratio is the one then.
	completed bool
	ratio     float64
}

// removeDecided removes now a torrent decided to go now (not Retire), its
// files with it as decided (files). One being checked is not touched
// (ErrTorrentChecking). One planned as not complete goes with
// DeleteIncomplete, with which the engine looks again at the moment of the
// removal: complete by now, it is decided again (completedMeanwhile); being
// checked by now, it is not touched (ErrTorrentChecking). Any other goes
// with Delete.
func removeDecided(ctx context.Context, torrents TorrentRemover, hash string, s SeedState, files bool, log *slog.Logger) (removal, error) {
	if s.Checking {
		return removal{}, ErrTorrentChecking
	}
	inc, ok := torrents.(incompleteDeleter)
	if !ok || !s.Seeding || s.Complete {
		gone, err := deleteTorrent(ctx, torrents, hash, files)
		return removal{gone: gone, kept: err == nil && files && !gone}, err
	}
	err := inc.DeleteIncomplete(ctx, hash, files)
	switch {
	case errors.Is(err, download.ErrChecking):
		return removal{}, ErrTorrentChecking
	case errors.Is(err, download.ErrBecameComplete):
		return completedMeanwhile(ctx, torrents, hash, s, files, log)
	case errors.Is(err, download.ErrFilesKept):
		return removal{kept: files}, nil
	case err != nil:
		return removal{}, err
	}
	return removal{gone: files}, nil
}

// completedMeanwhile decides again for a torrent planned as not complete
// that completed before its removal: with the default choice, never a
// forced removal. Below the minimum, with its files, it is left to seed to
// it; at the minimum or over it (or with the files kept) it goes now, as
// any complete torrent would.
func completedMeanwhile(ctx context.Context, torrents TorrentRemover, hash string, s SeedState, files bool, log *slog.Logger) (removal, error) {
	r := removal{completed: true}
	t, err := torrents.Get(ctx, hash)
	if err != nil {
		return r, err
	}
	r.ratio = t.Ratio
	if t.Checking {
		return r, ErrTorrentChecking
	}
	ret, ok := torrents.(Retirer)
	if !ok {
		return r, fmt.Errorf("decide again for torrent %s: no minimum ratio", hash)
	}
	minimum, _ := ret.SeedRatios()
	if retires(s.WithFiles, RetireInBackground, true, t.Ratio, minimum) {
		if err := ret.Retire(ctx, t.Hash); err != nil {
			return r, err
		}
		r.retired = true
		log.Info("torrent completed since the plan: left to seed to the minimum ratio", "hash", t.Hash, "ratio", t.Ratio, "minimum", minimum)
		return r, nil
	}
	gone, err := deleteTorrent(ctx, torrents, t.Hash, files)
	if err != nil {
		return r, err
	}
	r.gone, r.kept = gone, files && !gone
	log.Info("torrent completed since the plan, at the minimum ratio: removed", "hash", t.Hash, "delete_files", gone, "ratio", t.Ratio, "minimum", minimum)
	return r, nil
}

// dispose carries out the decision for a torrent that goes: Retire, or the
// removal now (removeDecided), with its files or not. A torrent that cannot
// be retired (no longer complete) is an error: never a forced removal in
// its place; one being checked is not touched (ErrTorrentChecking).
func dispose(ctx context.Context, torrents TorrentRemover, hash string, s SeedState, files bool, log *slog.Logger, msg string, attrs ...any) (removal, error) {
	return disposeAt(ctx, torrents, hash, s, files, log, slog.LevelWarn, msg, attrs...)
}

// disposeAt is dispose with the level of its line in the log: INFO for
// the normal end of a replacement that waited for the new torrent (D38),
// WARN for the rest.
func disposeAt(ctx context.Context, torrents TorrentRemover, hash string, s SeedState, files bool, log *slog.Logger, level slog.Level, msg string, attrs ...any) (removal, error) {
	var r removal
	var err error
	if s.Retire {
		err = torrents.(Retirer).Retire(ctx, hash)
		r.retired = err == nil
	} else {
		r, err = removeDecided(ctx, torrents, hash, s, files, log)
	}
	if err != nil {
		return r, err
	}
	all := append([]any{"retired", r.retired, "delete_files", r.gone, "files_kept_meanwhile", r.kept, "completed_meanwhile", r.completed}, s.seedAttrs()...)
	log.Log(ctx, level, msg, append(all, attrs...)...)
	return r, nil
}

// Why the files of a torrent that goes stay (filesVerdict), in Italian,
// after "file tenuti: " or "perché".
const (
	keptNoPath  = "il torrent non ha ancora ricevuto i metadati: non c'è nessun file da togliere"
	keptOutside = "non sono dentro la cartella dei download"
	keptUnread  = "non è stato possibile controllare se altri torrent li usano"
	// keptForeign: a torrent in conflict (download.Torrent.Conflict): what is
	// in its place on the disk was there before it.
	keptForeign = "non sono suoi"
)

// filesVerdict is the one decision for the files of a torrent of ours that
// goes, whoever removes it (a deletion of its request, the monitor, a
// replacement and its plan): they go with it only when they are strictly
// inside the folder of the downloads (download.FilesRemovable) and no other
// torrent of the client has files in the same place (samePlace: the same
// path, or one inside the other). With the embedded engine every torrent is
// looked at, whatever its role; with qBittorrent those of our category. Of
// the others only those whose files are inside the folder of the downloads
// count: one whose path is the folder itself, or outside it, has files no
// removal ever takes, and would otherwise hold every file of the folder. If
// the others cannot be read, the files stay: deleting cannot be undone. Those
// of a torrent in conflict or not valid (Conflict, Invalid) are never its own.
//
// replacing is the content path of the torrent that takes its place in a
// replacement, nil otherwise: its files stay, and so do they all when its
// path is not known yet ("": no metadata, they might be its own). why says,
// when the files stay, why.
func filesVerdict(ctx context.Context, torrents any, savePath string, t download.Torrent, replacing *string, log *slog.Logger) (files bool, why string) {
	switch {
	case t.Conflict:
		return false, keptForeign
	case t.Invalid:
		return false, invalidNote
	case strings.TrimSpace(t.ContentPath) == "":
		return false, keptNoPath
	case !download.FilesRemovable(savePath, t.ContentPath):
		return false, keptOutside
	case replacing != nil && strings.TrimSpace(*replacing) == "":
		return false, keptUnknown
	case replacing != nil && samePlace(t.ContentPath, *replacing):
		return false, keptShared
	}
	var all []download.Torrent
	var err error
	switch c := torrents.(type) {
	case interface {
		ListAll(context.Context) ([]download.Torrent, error)
	}:
		all, err = c.ListAll(ctx)
	case interface {
		List(context.Context) ([]download.Torrent, error)
	}:
		all, err = c.List(ctx)
	default:
		return true, ""
	}
	if err != nil {
		log.Warn("the other torrents not read: the files stay", "hash", t.Hash, "err", err)
		return false, keptUnread
	}
	for _, o := range all {
		if o.Has(t.IDs()...) || !download.FilesRemovable(savePath, o.ContentPath) {
			continue
		}
		if samePlace(o.ContentPath, t.ContentPath) {
			return false, "li usa anche il torrent «" + o.Name + "»"
		}
	}
	return true, ""
}

// keptForOthers reports whether files stay for another torrent of the client
// or for the others not read: a reason the plan of a replacement tells even
// without a downloader that seeds to a minimum.
func keptForOthers(why string) bool {
	return why == keptUnread || strings.HasPrefix(why, "li usa anche il torrent")
}
