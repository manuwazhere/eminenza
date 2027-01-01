package requests

import (
	"context"
	"errors"

	"github.com/manuwazhere/eminenza/internal/download"
)

// What the page of the orphans does with one of them, besides linking it
// to a request: remove it (with its plan, as the Download section).

var (
	// ErrNotOrphan: a request has the torrent by now (linked meanwhile):
	// nothing is done; it is removed from its request.
	ErrNotOrphan = &UserError{errors.New("il torrent non è più orfano: nel frattempo è stato collegato a una richiesta, niente è stato fatto")}
	// ErrOrphanChanged: the plan made again at the confirmation is not the
	// one confirmed (it completed, its files moved, the minimum changed):
	// nothing is done, and the new plan is shown.
	ErrOrphanChanged = &UserError{errors.New("il torrent è cambiato dopo il piano: niente è stato tolto, ecco il piano di adesso")}
)

// OrphanRemovePlan is what removing an orphan torrent does: the decision of
// disposal.go for it (below the minimum ratio of the engine, with its files:
// left to seed by default, or removed now by choice) and its files, decided
// by filesVerdict.
type OrphanRemovePlan struct {
	Hash        string
	Name        string
	ContentPath string
	Progress    float64
	WithFiles   bool // the files asked to go with it
	Below       BelowMinimum
	Seed        SeedState
	Files       bool   // its files go (WithFiles, and filesVerdict lets them)
	FilesWhy    string // why they stay, when WithFiles and they do
}

// same reports whether two plans decide the same: what is confirmed (the
// ratio, which changes all the time, is not).
func (p OrphanRemovePlan) same(q OrphanRemovePlan) bool {
	return p.Hash == q.Hash && p.WithFiles == q.WithFiles && p.Below == q.Below && p.Files == q.Files &&
		p.Seed.Seeding == q.Seed.Seeding && p.Seed.Complete == q.Seed.Complete && p.Seed.Retire == q.Seed.Retire && p.Seed.Checking == q.Seed.Checking &&
		p.Seed.BelowMinimumNow() == q.Seed.BelowMinimumNow()
}

// orphan returns the torrent with the hash if no request has it.
func (s *Service) orphan(ctx context.Context, hash string) (download.Torrent, error) {
	t, err := s.Torrents.Get(ctx, hash)
	if err != nil {
		return download.Torrent{}, err
	}
	ids, err := s.Store.RequestsWithHashes(ctx, t.IDs()...)
	if err != nil {
		return download.Torrent{}, err
	}
	if len(ids) > 0 {
		return download.Torrent{}, ErrNotOrphan
	}
	return t, nil
}

// PlanOrphanRemove is the plan of the removal of an orphan torrent: with
// its files or not, and for a complete one below the minimum ratio of the
// engine, the choice (left to seed by default). Nothing is changed.
func (s *Service) PlanOrphanRemove(ctx context.Context, hash string, withFiles bool, below BelowMinimum) (OrphanRemovePlan, error) {
	t, err := s.orphan(ctx, hash)
	if err != nil {
		return OrphanRemovePlan{}, err
	}
	p := OrphanRemovePlan{Hash: t.Hash, Name: t.Name, ContentPath: t.ContentPath, Progress: t.Progress, WithFiles: withFiles, Below: below,
		Seed: seedDecision(s.Torrents, t, withFiles, below)}
	if p.Seed.Checking {
		// Nothing decided for it until the check is over (RemoveOrphan
		// refuses): no files, no choice.
		return p, nil
	}
	if withFiles && !p.Seed.Retire {
		p.Files, p.FilesWhy = filesVerdict(ctx, s.Torrents, s.SavePath, t, nil, s.log())
	}
	if p.Seed.Retire {
		// The engine removes it at the minimum, with its files as its
		// guard lets it.
		p.Files = withFiles
	}
	return p, nil
}

// OrphanOutcome is what the removal of an orphan did.
type OrphanOutcome struct {
	Removed      bool
	Retired      bool // left to seed to the minimum ratio, then removed by the engine
	FilesDeleted bool
	FilesWhy     string // why the files stayed, when asked to go
}

// RemoveOrphan carries out a plan confirmed: the plan is made again, and
// only if the torrent is still an orphan and the plan is the same is it
// removed (ErrNotOrphan, ErrOrphanChanged and nothing done otherwise).
func (s *Service) RemoveOrphan(ctx context.Context, confirmed OrphanRemovePlan) (OrphanOutcome, error) {
	plan, err := s.PlanOrphanRemove(ctx, confirmed.Hash, confirmed.WithFiles, confirmed.Below)
	if err != nil {
		return OrphanOutcome{}, err
	}
	if !plan.same(confirmed) {
		return OrphanOutcome{}, ErrOrphanChanged
	}
	if plan.Seed.Checking {
		// Whether it is complete is not known yet: nothing is decided for
		// it until the check is over.
		return OrphanOutcome{}, ErrTorrentChecking
	}
	log := s.log().With("hash", plan.Hash, "name", plan.Name)
	done, err := dispose(ctx, s.Torrents, plan.Hash, plan.Seed, plan.Files, log, "orphan torrent removed by hand",
		"content_path", plan.ContentPath, "save_path", s.SavePath, "files_asked", plan.WithFiles)
	if err != nil {
		return OrphanOutcome{}, err
	}
	out := OrphanOutcome{Removed: !done.retired, Retired: done.retired, FilesDeleted: done.gone, FilesWhy: plan.FilesWhy}
	if done.kept {
		out.FilesWhy = keptMeanwhile
	}
	return out, nil
}
