package requests

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/library"
	"github.com/manuwazhere/eminenza/internal/store"
)

// Data that come from a copy (message 687, 4; package backup) may say of a file
// what was true then: since, it may have gone, or another may have its name.
// Nothing here changes for an installation that was never restored, nor for what
// was imported after the restore.

// copyAt is when the data were restored from a copy; zero when never.
func (s *Service) copyAt(ctx context.Context) (time.Time, error) {
	v, err := s.Store.Settings(ctx)
	if err != nil || v[config.FromCopyMark] == "" {
		return time.Time{}, err
	}
	n, err := strconv.ParseInt(v[config.FromCopyMark], 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("when the data were restored: %w", err)
	}
	return time.Unix(n, 0), nil
}

// goneSinceCopy reports whether g is of a copy and none of its files is in the
// library: the title is not fetched again by itself. One that cannot be looked
// at is not gone.
func (s *Service) goneSinceCopy(ctx context.Context, g store.Grab) (bool, error) {
	at, err := s.copyAt(ctx)
	if err != nil || at.IsZero() {
		return false, err
	}
	imports, err := s.Store.Imports(ctx, g.RequestID)
	if err != nil {
		return false, err
	}
	any := false
	for _, im := range imports {
		if im.GrabID != g.ID {
			continue
		}
		if im.At.After(at) {
			return false, nil
		}
		if _, err := os.Lstat(im.Dest); !errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		any = true
	}
	return any, nil
}

// errOtherFile: a file that a swap would take away is not the one imported.
var errOtherFile = errors.New("in libreria c'è un file diverso da quello ricordato dalla copia")

// stillThoseOfTheCopy refuses a swap that would take away, by its name alone, a
// file of the library that is not the one the copy knows: another size. Not when
// a person chose g after the restore, with the files of now in front, nor for the
// file of items itself, which was imported between the copy and the restore.
func (s *Service) stillThoseOfTheCopy(ctx context.Context, g store.Grab, items []library.Item, imports []store.Import, going []string) error {
	at, err := s.copyAt(ctx)
	if err != nil || at.IsZero() || byHand(g) && g.SentAt.After(at) {
		return err
	}
	for _, im := range imports {
		if im.At.After(at) || im.Size <= 0 || !slices.Contains(going, im.Dest) {
			continue
		}
		if fi, err := os.Lstat(im.Dest); err == nil && fi.Size() != im.Size &&
			!slices.ContainsFunc(items, func(it library.Item) bool { return it.Dest == im.Dest && it.Size == fi.Size() }) {
			return fmt.Errorf("%s: %w", im.Dest, errOtherFile)
		}
	}
	return nil
}
