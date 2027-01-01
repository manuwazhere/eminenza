package embedded

import (
	"context"
	"fmt"

	"github.com/anacrolix/torrent"
)

// Seeding between the minimum and the maximum ratio (NOTES, «Semina e
// rimozione»): a complete torrent seeds until the maximum ratio, then it
// seeds no more ("seeding done", shown as paused) and stays with its files.
// That state is not kept: it comes from the counters and the thresholds in
// force, so a maximum raised or taken away makes the torrent seed again. A
// torrent resumed by the person at the maximum ignores it (ignoreMax, kept
// in its row) until the person pauses it. The thresholds are always the
// ones in force (SetSeedRatios), for every torrent.

// SeedRatios returns the seeding thresholds in force: the minimum, and the
// maximum (0 for none).
func (e *Engine) SeedRatios() (minimum, maximum float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.seedMin, e.seedMax
}

// SetSeedRatios changes the seeding thresholds at once, for every torrent:
// the minimum from 1, the maximum 0 (none) or above the minimum. The
// maximum is applied to every torrent before it returns.
func (e *Engine) SetSeedRatios(_ context.Context, minimum, maximum float64) error {
	if minimum < 1 || (maximum != 0 && maximum <= minimum) {
		return fmt.Errorf("set seed ratios: minimum %g (from 1), maximum %g (0 or above the minimum)", minimum, maximum)
	}
	e.mu.Lock()
	err := e.unreachable("set seed ratios")
	if err == nil {
		e.seedMin, e.seedMax = minimum, maximum
	}
	e.mu.Unlock()
	if err != nil {
		return err
	}
	e.log().Info("embedded: seeding thresholds changed", "minimum", minimum, "maximum", maximum)
	entries, err := e.snapshot("set seed ratios")
	if err != nil {
		return err
	}
	for _, en := range entries {
		info := infoOf(en.t)
		if info == nil {
			continue
		}
		size := en.t.Length()
		complete := verifiedBytes(verifiedRanges(en.t, info), 0, size) == size
		e.applySeedMax(en, e.seedOver(en, complete, en.t.Stats(), size))
	}
	return nil
}

// seedOver reports whether a torrent seeds no more: complete, with a
// maximum in force that it reached, and not resumed there by the person.
func (e *Engine) seedOver(en *entry, complete bool, stats torrent.TorrentStats, size int64) bool {
	if !complete {
		return false
	}
	e.mu.Lock()
	maximum, ignore, up, down := e.seedMax, en.ignoreMax, en.uploadedBase, en.downloadedBase
	e.mu.Unlock()
	if maximum <= 0 || ignore {
		return false
	}
	return seedRatio(up+stats.BytesWrittenData.Int64(), down+stats.BytesReadUsefulData.Int64(), size) >= maximum
}

// applySeedMax stops the upload of a torrent that reached the maximum ratio,
// and lets it go again when it seeds again (maximum raised or taken away,
// resumed by the person), unless something else stops it (syncData). The
// sampler's, every second.
func (e *Engine) applySeedMax(en *entry, over bool) {
	e.mu.Lock()
	was := en.seedStopped
	en.seedStopped = over
	blocked := en.paused || en.missing != "" || en.invalid || en.conflict
	e.mu.Unlock()
	if over == was {
		return
	}
	e.syncData(en, "seed max")
	switch {
	case over:
		e.log().Info("embedded: seeding done at the maximum ratio", "hash", en.hash())
	case !blocked:
		e.log().Info("embedded: seeding again", "hash", en.hash())
	}
	e.applyBudget() // no peers once its seeding is done; its share again when it seeds again
}
