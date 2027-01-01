package backup

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/store"
)

// After a restore nothing starts by itself: no look at the downloads, no
// search, no replacement, until the person has seen how many files are not there
// and says to go on (Resume, and a restart).

// IsRestored reports whether the data of st come from a copy and nobody has said
// yet to go on.
func IsRestored(ctx context.Context, st *store.Store) (bool, error) {
	v, err := st.Settings(ctx)
	return v[config.RestoredMark] != "", err
}

// ErrRestored refuses a command that would search or replace by itself.
var ErrRestored = errors.New("i dati vengono da una copia di sicurezza: prima apri Eminenza nel browser e premi «Riprendi»")

// Waits is what the person sees before going on.
type Waits struct {
	Waiting bool
	Taken   time.Time // when the copy was made; zero: not known
	Files   int       // that the database says are there: library and complete torrents
	Missing int
	Example string // one of the missing
	Halfway int    // torrents not complete, all paused by the restore
	// Retiring are the torrents of deleted requests, that go by themselves at
	// the minimum ratio once the person goes on.
	Retiring int
}

// Waits looks for the files on the disk: ErrStuck when it does not answer.
func (s *Service) Waits(ctx context.Context) (Waits, error) {
	var w Waits
	v, err := s.Store.Settings(ctx)
	w.Waiting = v[config.RestoredMark] != ""
	if err != nil || !w.Waiting {
		return w, err
	}
	w.Taken, _ = time.Parse(time.RFC3339, v[config.RestoredMark])
	c, err := s.Store.Contents(ctx)
	if err != nil {
		return w, err
	}
	missing, err := gone(ctx, c.Files)
	if err != nil {
		return w, err
	}
	w.Files, w.Missing, w.Halfway, w.Retiring = len(c.Files), len(missing), c.Halfway, c.Retiring
	if len(missing) > 0 {
		w.Example = missing[0]
	}
	return w, nil
}

// Resume takes the wait away: from the next start everything runs. missing is
// the number that the person saw; another now is ErrPlanChanged.
//
// What was asked with ResumeAnd in a start that ended halfway is forgotten: here
// the person goes on without it.
func (s *Service) Resume(ctx context.Context, missing int) error {
	return s.ResumeAnd(ctx, missing, func(ctx context.Context) error { return s.Store.UnsetSetting(ctx, config.RefillMark) })
}

// ResumeAnd is Resume with something else that the person asked together («Riprendi
// e riscarica quello che manca»): also runs after the check of missing and before
// the wait goes; its error stops everything, and the data wait still. also runs
// only while they wait.
func (s *Service) ResumeAnd(ctx context.Context, missing int, also func(context.Context) error) error {
	w, err := s.Waits(ctx)
	if err != nil || !w.Waiting {
		return err
	}
	if w.Missing != missing {
		return ErrPlanChanged
	}
	if err := also(ctx); err != nil {
		return err
	}
	s.Log.Info("restore: the person says to go on", "files", w.Files, "missing", w.Missing)
	return s.Store.UnsetSetting(ctx, config.RestoredMark)
}

// gone are the files that are not there.
func gone(ctx context.Context, files []string) ([]string, error) {
	return within(ctx, "the files of the database", filesWait, func(ctx context.Context) ([]string, error) {
		var out []string
		for _, f := range files {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if _, err := os.Stat(f); err != nil {
				out = append(out, f)
			}
		}
		return out, nil
	})
}

// Pending reports whether a restore was confirmed and is not done yet: until
// serve does it (Apply), the database of dataDir is not one to open.
func Pending(dataDir string) bool {
	return there(filepath.Join(dataDir, restoreDir, journalName))
}

// Failure is what the last restore, not done, said; "" when there is none.
func Failure(dataDir string) string {
	b, err := os.ReadFile(filepath.Join(dataDir, restoreDir, failedName))
	if err != nil {
		return ""
	}
	return string(b)
}

// ForgetFailure takes that message away with what was prepared, once the
// program starts without the copy.
func ForgetFailure(dataDir string, log *slog.Logger) {
	if Failure(dataDir) == "" || Pending(dataDir) {
		return
	}
	if err := discard(dataDir, ""); err != nil {
		log.Warn("restore: what a failed one left stays", "err", err)
	}
}

// discard removes what a restore prepared, which nobody wants any more. After
// one that failed, files that are not those of its journal may be the only ones
// left of before: they go among what was put aside, never away. keep, a name in
// there, stays.
func discard(dataDir, keep string) error {
	dir := filepath.Join(dataDir, restoreDir)
	ready := filepath.Join(dir, readyDir)
	if there(ready) && (there(filepath.Join(dir, failedName)) || there(filepath.Join(dir, pastName))) {
		known := map[string]string{}
		if b, err := os.ReadFile(filepath.Join(dir, pastName)); err == nil {
			var j journal
			if json.Unmarshal(b, &j) == nil {
				for _, f := range j.Files {
					known[f.Name] = f.SHA256
				}
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		other := false
		if err := filepath.WalkDir(ready, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || other {
				return err
			}
			n, err := filepath.Rel(ready, p)
			if err != nil {
				return err
			}
			if !d.Type().IsRegular() {
				other = true
				return nil
			}
			sum, _, err := hashOf(p)
			other = err != nil || known[filepath.ToSlash(n)] != sum
			return nil
		}); err != nil {
			return err
		}
		if other {
			if err := shift(ready, filepath.Join(dataDir, asideDir, time.Now().Format(asideTime)+"-ripristino")); err != nil {
				return err
			}
		}
	}
	if keep == "" {
		return os.RemoveAll(dir)
	}
	es, err := os.ReadDir(dir)
	for _, e := range es {
		if e.Name() != keep {
			err = errors.Join(err, os.RemoveAll(filepath.Join(dir, e.Name())))
		}
	}
	return err
}

// stateElsewhere is ErrState when the engine keeps its state out of the data
// folder and something is there: it is of other torrents, and a restore puts
// aside only what is in the data folder.
func (r *Restore) stateElsewhere() error {
	if r.StateDir == "" {
		return nil
	}
	a, err := filepath.Abs(r.StateDir)
	if err != nil {
		return err
	}
	if b, err := filepath.Abs(filepath.Join(r.DataDir, "torrent")); err != nil || a == b {
		return err
	}
	es, err := os.ReadDir(a)
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(es) == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	return ErrState
}

// Failure is what the last restore of this data folder, not done, said.
func (r *Restore) Failure() string { return Failure(r.DataDir) }
