package requests

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/manuwazhere/eminenza/internal/download"
)

// fakeSeeder is a downloader that seeds to a minimum ratio.
type fakeSeeder struct {
	TorrentRemover
	min     float64
	retired []string
	deleted []string
}

func (f *fakeSeeder) SeedRatios() (float64, float64) { return f.min, 0 }
func (f *fakeSeeder) Retire(_ context.Context, h string) error {
	f.retired = append(f.retired, h)
	return nil
}
func (f *fakeSeeder) Delete(_ context.Context, h string, files bool) error {
	f.deleted = append(f.deleted, h)
	return nil
}

// The one decision for a torrent that goes: only a complete one below the
// minimum, going with its files, by default, is left to seed; the explicit
// choice removes it now; not complete, or at the minimum, or keeping its
// files, it goes at once; with qBittorrent nothing of this.
func TestSeedDecision(t *testing.T) {
	t.Parallel()
	seeder := &fakeSeeder{min: 1}
	for _, c := range []struct {
		name      string
		torrents  any
		t         download.Torrent
		withFiles bool
		below     BelowMinimum
		retire    bool
		belowNow  bool
	}{
		{"complete below the minimum", seeder, download.Torrent{Progress: 1, Ratio: .4}, true, RetireInBackground, true, true},
		{"chosen to remove now", seeder, download.Torrent{Progress: 1, Ratio: .4}, true, RemoveNow, false, true},
		{"at the minimum", seeder, download.Torrent{Progress: 1, Ratio: 1}, true, RetireInBackground, false, false},
		{"not complete", seeder, download.Torrent{Progress: .5, Ratio: .1}, true, RetireInBackground, false, false},
		{"files kept", seeder, download.Torrent{Progress: 1, Ratio: .4}, false, RetireInBackground, false, true},
		{"qBittorrent", &fakeTorrents{}, download.Torrent{Progress: 1, Ratio: .4}, true, RetireInBackground, false, false},
	} {
		s := seedDecision(c.torrents, c.t, c.withFiles, c.below)
		if s.Retire != c.retire || s.BelowMinimumNow() != c.belowNow {
			t.Errorf("%s: %+v, want retire %v, below the minimum %v", c.name, s, c.retire, c.belowNow)
		}
	}
}

// What the plan says of a replaced torrent: its ratio and the minimum, what
// happens to it, its files.
func TestReplaceNote(t *testing.T) {
	t.Parallel()
	seed := func(complete bool, ratio float64, retire bool) SeedState {
		return SeedState{Seeding: true, Complete: complete, Ratio: ratio, MinRatio: 1, Retire: retire}
	}
	old := download.Torrent{ContentPath: "/dl/Live", Progress: 1}
	for _, c := range []struct {
		name    string
		rp      ReplacePlan
		old     download.Torrent
		newPath string
		want    []string
	}{
		{"seeds on", ReplacePlan{Seed: seed(true, .42, true)}, old, "/dl/Netinst",
			[]string{"completo, rapporto 0,42, sotto il minimo 1: resta a seminare fino al minimo", "poi il motore lo toglie con i file (/dl/Live)"}},
		{"removed by choice", ReplacePlan{Seed: seed(true, .42, false)}, old, "/dl/Netinst",
			[]string{"tolto subito, come scelto", "con i file (/dl/Live)"}},
		{"over the minimum", ReplacePlan{Seed: seed(true, 1.3, false)}, old, "/dl/Netinst",
			[]string{"completo, rapporto 1,3 (minimo 1 raggiunto): tolto subito; con i file"}},
		{"not complete", ReplacePlan{Seed: seed(false, 0, false)}, download.Torrent{ContentPath: "/dl/Live", Progress: .425}, "/dl/Netinst",
			[]string{"non completo (42,5%): tolto subito; con i file parziali"}},
		{"the same files as the new", ReplacePlan{Seed: seed(true, .4, true)}, old, "/dl/Live",
			[]string{"resta a seminare fino al minimo; i file restano: coincidono con quelli del torrent nuovo"}},
		{"outside the folder", ReplacePlan{Seed: seed(true, .4, true)}, download.Torrent{ContentPath: "/mnt/backup/Live", Progress: 1}, "/dl/Netinst",
			[]string{"i file restano: sono fuori dalla cartella dei download"}},
		{"the folder itself", ReplacePlan{Seed: seed(true, 1.5, false)}, download.Torrent{ContentPath: "/dl", Progress: 1}, "/dl/Netinst",
			[]string{"tolto subito; i file restano: il percorso è la cartella dei download stessa (/dl)"}},
	} {
		got := replaceNote(c.rp, c.old, c.newPath, "/dl")
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q lacks %q", c.name, got, w)
			}
		}
	}
}

// The monitor replaces with no one in front: a torrent complete and below
// the minimum is left to seed to it, never removed by force (the monitor
// only replaces downloads it finds blocked, which are not complete; this is
// the rule should one ever be).
func TestMonitorNeverForcesAReplacement(t *testing.T) {
	t.Parallel()
	e := newMonitorEnv(t, alt720)
	seeder := &fakeSeeder{TorrentRemover: e.svc.Torrents, min: 1}
	e.svc.Torrents = seedingClient{Torrents: e.svc.Torrents, s: seeder}
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	alts, _, err := e.svc.alternatives(ctx, e.grab, log)
	if err != nil || len(alts) == 0 {
		t.Fatalf("alternatives = %v, %v", alts, err)
	}
	tor := download.Torrent{Hash: e.grab.InfoHash, Progress: 1, Ratio: .3, ContentPath: "/downloads/" + blockedName}
	c, done, err := e.svc.replace(ctx, e.grab, &tor, e.grab.State, alts, "fermo", true, log, false, inHand(t, e.svc, alts))
	if err != nil || !done {
		t.Fatalf("replace = %v, %v", done, err)
	}
	if len(seeder.retired) != 1 || len(seeder.deleted) != 0 || len(e.qbt.deletes) != 0 {
		t.Errorf("retired %v, deleted %v, qBittorrent deletes %v; want retired only", seeder.retired, seeder.deleted, e.qbt.deletes)
	}
	if !strings.Contains(c.Grab.Note, "lasciato a seminare fino al minimo di rapporto") {
		t.Errorf("note = %q", c.Grab.Note)
	}
}

// seedingClient is a client of the monitor that seeds to a minimum ratio:
// removals and retirements go to the fakeSeeder.
type seedingClient struct {
	Torrents
	s *fakeSeeder
}

func (c seedingClient) SeedRatios() (float64, float64)             { return c.s.SeedRatios() }
func (c seedingClient) Retire(ctx context.Context, h string) error { return c.s.Retire(ctx, h) }
func (c seedingClient) Delete(ctx context.Context, h string, f bool) error {
	return c.s.Delete(ctx, h, f)
}
