package store

import (
	"context"
	"fmt"
)

// The folders the database remembers whole paths in: what is in them must not
// be left behind by a change of the folders (package firstrun).

// LibraryPaths are the files of the library: the ones imported and the ones a
// replacement is putting in place, of the movies and of the shows.
func (s *Store) LibraryPaths(ctx context.Context) (movies, shows []string, err error) {
	rows, err := s.q().QueryContext(ctx, `SELECT r.kind, i.dest FROM imports i JOIN requests r ON r.id = i.request_id
		UNION SELECT r.kind, f.dest FROM library_swap_files f JOIN library_swaps w ON w.id = f.swap_id JOIN requests r ON r.id = w.request_id
		ORDER BY 2`)
	if err != nil {
		return nil, nil, fmt.Errorf("read the files of the library: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind, dest string
		if err := rows.Scan(&kind, &dest); err != nil {
			return nil, nil, fmt.Errorf("read the files of the library: %w", err)
		}
		if kind == "movie" {
			movies = append(movies, dest)
		} else {
			shows = append(shows, dest)
		}
	}
	return movies, shows, rows.Err()
}

// EngineContents are where the contents of the torrents of the embedded engine
// are: "" for one whose metadata are not known yet, which has no file.
func (s *Store) EngineContents(ctx context.Context) ([]string, error) {
	rows, err := s.q().QueryContext(ctx, `SELECT content_path FROM engine_torrents ORDER BY added_at, hash`)
	if err != nil {
		return nil, fmt.Errorf("read the folders of the engine torrents: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, fmt.Errorf("read the folders of the engine torrents: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
