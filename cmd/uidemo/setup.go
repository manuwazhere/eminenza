package main

import (
	"context"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/manuwazhere/eminenza/internal/config"
	"github.com/manuwazhere/eminenza/internal/firstrun"
)

// fakeSetup is the key and the folders of the prototype: a disk that is not
// there, on which nothing is written. A key with «no» in it is refused; under
// /altro there is another disk.
type fakeSetup struct {
	mu    sync.Mutex
	first bool
	state firstrun.State
	dirs  []string
}

func newFakeSetup(first bool) *fakeSetup {
	f := &fakeSetup{first: first, dirs: []string{"/", "/altro", "/dati", "/dati/download", "/dati/film", "/dati/foto", "/dati/serie", "/home"}}
	f.state = firstrun.State{KeySet: !first, UPnP: true, Embedded: true, New: first, DataDir: "/var/lib/eminenza", Folders: map[string]string{}}
	if !first {
		f.state.Folders = map[string]string{config.DownloadDirKey: "/dati/download", config.MoviesDirKey: "/dati/film", config.TVDirKey: "/dati/serie"}
	}
	return f
}

type noRestart struct{}

func (noRestart) Ready() error { return nil }
func (noRestart) Restart()     {}

func (f *fakeSetup) State(context.Context) (firstrun.State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state, nil
}

func (f *fakeSetup) TryKey(_ context.Context, key string) firstrun.Answer {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case key == "" && !f.state.KeySet:
		return firstrun.Answer{Text: "Scrivi prima la chiave."}
	case strings.Contains(key, "no"):
		return firstrun.Answer{Text: "TMDB non accetta questa chiave.", Refused: true}
	}
	return firstrun.Answer{OK: true, Text: "La chiave funziona"}
}

func (f *fakeSetup) CheckFolders(_ context.Context, sent map[string]string) firstrun.FoldersAnswer {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := firstrun.FoldersAnswer{OK: true, Text: "Stesso disco, si può scrivere, 190 GiB liberi", Fields: map[string]string{}, Warnings: []string{}, ToMake: []string{}}
	for k, v := range sent {
		switch {
		case !strings.HasSuffix(k, "_DIR"), v == "":
		case !slices.Contains(f.dirs, path.Clean(v)):
			a.Fields[k], a.ToMake = "Questa cartella non c'è: si può creare.", append(a.ToMake, k)
		case strings.HasPrefix(v, "/altro"):
			a.Text, a.Warnings = "Si può scrivere, 190 GiB liberi in «Download»", []string{"Le cartelle non sono sullo stesso disco: finché il torrent resta, un film occupa il doppio."}
		}
	}
	if len(a.Fields) > 0 {
		a.OK, a.Text = false, ""
	}
	return a
}

func (f *fakeSetup) Make(_ context.Context, p string) firstrun.Answer {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.HasPrefix(p, "/") {
		return firstrun.Answer{Text: "Serve il percorso completo di una cartella, che comincia con «/»."}
	}
	for p = path.Clean(p); !slices.Contains(f.dirs, p); p = path.Dir(p) {
		f.dirs = append(f.dirs, p)
	}
	slices.Sort(f.dirs)
	return firstrun.Answer{OK: true, Text: "Cartella creata"}
}

func (f *fakeSetup) Browse(_ context.Context, p string) firstrun.Listing {
	f.mu.Lock()
	defer f.mu.Unlock()
	for p = path.Clean("/" + p); !slices.Contains(f.dirs, p); {
		p = path.Dir(p)
	}
	l := firstrun.Listing{Path: p, Dirs: []firstrun.Dir{}}
	if p != "/" {
		l.Up = path.Dir(p)
	}
	for _, d := range f.dirs {
		if d != "/" && path.Dir(d) == p {
			l.Dirs = append(l.Dirs, firstrun.Dir{Name: path.Base(d), Path: d})
		}
	}
	return l
}

func (f *fakeSetup) Keep(sent map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.first {
		return
	}
	for k, v := range sent {
		switch k {
		case config.TMDBKey:
			f.state.KeySet = f.state.KeySet || v != ""
		case firstrun.UPnPKey:
			f.state.UPnP = v == "true"
		default:
			folders := map[string]string{k: v}
			for o, ov := range f.state.Folders {
				if o != k {
					folders[o] = ov
				}
			}
			f.state.Folders = folders // the one given out is not changed
		}
	}
}

func (f *fakeSetup) Save(ctx context.Context, sent map[string]string) (firstrun.Saved, error) {
	a := f.CheckFolders(ctx, sent)
	for k, v := range sent {
		if f.first && v == "" && strings.HasSuffix(k, "_DIR") && k != config.BackupDirKey {
			a.Fields[k] = "Scegli una cartella."
		}
	}
	if len(a.Fields) > 0 {
		return firstrun.Saved{Fields: a.Fields}, nil
	}
	if a := f.TryKey(ctx, sent[config.TMDBKey]); !a.OK {
		return firstrun.Saved{Fields: map[string]string{config.TMDBKey: a.Text}}, nil
	}
	return firstrun.Saved{Changed: []string{}}, nil
}
