package view

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/manuwazhere/eminenza/internal/requests"
)

// OrphanRemoveText is the plan of the removal of an orphan torrent in
// Italian, and the hash of what is confirmed (the page sends it back; a
// plan made again with another hash changed).
type OrphanRemoveText struct {
	Lines []string
	// BelowMinimum: complete and below the minimum ratio of the engine,
	// with its files: the choice between seeding to it and going now.
	BelowMinimum bool
	Hash         string
}

// OrphanRemovePlanText writes the plan of the removal of an orphan.
func OrphanRemovePlanText(p requests.OrphanRemovePlan) OrphanRemoveText {
	var t OrphanRemoveText
	s := p.Seed
	switch {
	case !s.Seeding:
	case s.Checking:
		t.Lines = append(t.Lines, fmt.Sprintf("in controllo (%s): non si sa ancora se è completo, quindi niente si decide; riprova a controllo finito", ProgressText(p.Progress)))
	case !s.Complete:
		t.Lines = append(t.Lines, fmt.Sprintf("non completo (%s): si toglie subito", ProgressText(p.Progress)))
	case s.Retire:
		t.Lines = append(t.Lines, fmt.Sprintf("completo, sotto il minimo di rapporto (%s, minimo %s): resta a seminare fino al minimo, poi il motore lo toglie con i file",
			RatioText(s.Ratio), RatioText(s.MinRatio)))
	case s.BelowMinimumNow() && p.WithFiles:
		t.Lines = append(t.Lines, fmt.Sprintf("completo, sotto il minimo di rapporto (%s, minimo %s): tolto subito, come scelto", RatioText(s.Ratio), RatioText(s.MinRatio)))
	case s.BelowMinimumNow():
		t.Lines = append(t.Lines, fmt.Sprintf("completo, sotto il minimo di rapporto (%s, minimo %s): tolto subito, i file restano", RatioText(s.Ratio), RatioText(s.MinRatio)))
	default:
		t.Lines = append(t.Lines, fmt.Sprintf("completo, rapporto %s (minimo %s raggiunto): tolto subito", RatioText(s.Ratio), RatioText(s.MinRatio)))
	}
	t.BelowMinimum = s.Seeding && s.Complete && s.Ratio < s.MinRatio && p.WithFiles
	switch {
	case s.Retire, s.Checking:
	case !p.WithFiles:
		t.Lines = append(t.Lines, "solo il torrent: i file restano")
	case p.Files:
		t.Lines = append(t.Lines, "con i file: "+p.ContentPath)
	default:
		t.Lines = append(t.Lines, "i file restano: "+p.FilesWhy)
	}
	key := strings.Join([]string{p.Hash, fmt.Sprint(p.WithFiles, p.Below, p.Files, s.Seeding, s.Complete, s.Retire, s.BelowMinimumNow(), s.Checking)}, "|")
	sum := sha256.Sum256([]byte(key))
	t.Hash = hex.EncodeToString(sum[:12])
	return t
}
