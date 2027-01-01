package embedded

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/manuwazhere/eminenza/internal/store"
)

// The files of the complete torrents are looked at when the engine starts,
// before the library has any of them (messages 510 §4 and 512 §2, outcome
// 509 finding 1). A piece whose file is gone is "known incomplete" for the
// library, which would fetch it again: a file deleted on purpose came back
// at every restart, and with the disk of the downloads not mounted every
// torrent would be fetched again on the disk under it. So:
//
//   - a complete torrent (complete_at) judged its own (owned_at) with a file
//     missing or of another length starts stopped, in «missing files», until
//     Recheck finds all of its data or Redownload asks for them
//     (addOpts.missing);
//   - one with its files there but with pieces the completion does not have
//     (a disk that is back) is checked from the disk before anything is
//     asked for (addOpts.startCheck): with a piece wrong it stops, as at the
//     end of a Recheck of a stopped torrent;
//   - one whose Redownload was cut by the stop goes on (engine_torrents.refetch);
//   - with the disk away (diskSurvey.gone) every torrent stays as it is: the
//     complete ones in «missing files», the others held (entry.diskHeld),
//     and none leaves the database for having no file.

// diskSurvey is what a start saw of the files of the complete torrents.
type diskSurvey struct {
	// noFolder: the folder of the downloads is not there, and the database
	// has complete torrents: it is not made.
	noFolder bool
	// gone: the disk of the downloads is taken as away: noFolder, or no file
	// of any of two or more complete torrents and none of the others: one not
	// complete with a file there says that the disk is there, one with none
	// says nothing (it may have none yet).
	gone  bool
	looks map[string]filesLook // by hash, of the complete torrents looked at
}

// filesLook is what is on the disk of the files of a torrent, the empty
// ones and the padding left out.
type filesLook struct {
	first   string // its first file, "" when it has none with data
	missing string // its first file not there, not regular or of another length
	any     bool   // some file of it is there
}

// lookFiles looks at the files of a torrent under the folder root.
func lookFiles(root string, info *metainfo.Info) filesLook {
	var l filesLook
	for _, fi := range info.UpvertedFiles() {
		if fi.Length == 0 || strings.Contains(fi.Attr, "p") {
			continue
		}
		p := storagePath(storage.FilePathMakerOpts{Info: info, File: &fi})
		if l.first == "" {
			l.first = p
		}
		st, err := os.Stat(filepath.Join(root, p))
		if err == nil {
			l.any = true
		}
		if l.missing == "" && (err != nil || !st.Mode().IsRegular() || st.Size() != fi.Length) {
			l.missing = p
		}
	}
	return l
}

// surveyDisk looks at the files of the torrents of the database: of the
// complete ones for how each starts (apply), of all for the disk. It
// runs at the start, before the library and with no lock.
func (e *Engine) surveyDisk(ctx context.Context) (diskSurvey, error) {
	began := time.Now()
	s := diskSurvey{looks: map[string]filesLook{}}
	rows, err := e.cfg.DB.EngineTorrents(ctx)
	if err != nil {
		return s, err
	}
	complete, there := 0, 0
	for _, r := range rows {
		if r.Removing > 0 {
			continue
		}
		whole := !r.CompleteAt.IsZero()
		if whole {
			complete++
		}
		if r.Invalid || r.Metainfo == nil || whole && r.OwnedAt.IsZero() {
			continue
		}
		whole = whole && !r.Refetch // one being fetched again is not
		sp, err := fileSpec(r.Metainfo)
		if err != nil {
			continue // restore tells
		}
		info := specInfo(sp)
		if info == nil {
			continue
		}
		l := lookFiles(e.cfg.DownloadDir, info)
		if l.first == "" {
			continue
		}
		if whole {
			s.looks[r.Hash] = l
		}
		if l.any {
			there++
		}
	}
	if _, err := os.Stat(e.cfg.DownloadDir); err != nil && complete > 0 {
		s.noFolder = true
	}
	s.gone = s.noFolder || len(s.looks) >= 2 && there == 0
	if s.gone {
		e.log().Warn("embedded: the disk of the downloads is not there: no torrent moves any data and none is removed until a start finds it",
			"folder", e.cfg.DownloadDir, "folder_there", !s.noFolder, "complete_torrents", complete)
	}
	e.log().Info("embedded: files of the complete torrents looked at", "torrents", len(s.looks), "took_ms", time.Since(began).Milliseconds())
	return s, nil
}

// apply decides how a torrent of the database starts, from what the survey
// saw of its files.
func (s diskSurvey) apply(r store.EngineTorrent, o *addOpts) {
	l, looked := s.looks[r.Hash]
	switch {
	case o.invalid:
	case looked && l.missing != "":
		o.missing = l.missing
	case s.gone:
		o.diskHeld = true
	}
}

// DiskGone reports whether the disk of the downloads was not there at the
// start and nothing says it is back: a complete torrent whose data are there
// again (Recheck, Redownload), or no torrent left stopped for it.
func (e *Engine) DiskGone() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.diskAway()
}

// diskAway is DiskGone, under mu.
func (e *Engine) diskAway() bool {
	if !e.diskGone {
		return false
	}
	stopped := false
	for _, en := range e.entries {
		switch {
		case en.diskHeld || en.missing != "":
			stopped = true
		case !en.complete.IsZero() && !en.verifying && !en.refetch && !en.invalid && !en.conflict:
			return false
		}
	}
	return stopped
}

// folderGone reports whether a torrent added now would make the folder of a
// disk that is not there. Not under mu.
func (e *Engine) folderGone() bool {
	if !e.DiskGone() {
		return false
	}
	_, err := os.Stat(e.cfg.DownloadDir)
	return err != nil
}
