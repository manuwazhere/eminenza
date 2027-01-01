package view

// The bar of the pieces of a torrent, as in a torrent client: where the
// pieces are complete or not. A stretch is green in proportion to its
// complete pieces and the track (grey) when none is complete; a piece that
// is partly there or being checked counts as not complete, as in qBittorrent
// (no blue). It is read only for the torrent of the detail, and sent compressed: at most
// PieceSegments slots, joined where they are alike.

// PieceState is the state of a run of pieces.
type PieceState int

const (
	PieceMissing PieceState = iota
	// PiecePartial: some of its data there, or being checked: not complete,
	// and the bar counts it as missing.
	PiecePartial
	PieceDone
)

// PieceRun is a run of pieces in the same state, in the order of the torrent.
type PieceRun struct {
	State  PieceState
	Length int
}

// PieceSegments is the most slots the bar has.
const PieceSegments = 300

// PieceSeg is a part of the bar, in percent of its width.
type PieceSeg struct {
	X, W  float64
	Class string // "done" or "part" (green in proportion); what is missing is the track
	Level int    // "part" only: 1..PieceLevels-1 eighths of its pieces complete
}

// PieceLevels is how many steps the green of a partial stretch has.
const PieceLevels = 8

// PieceBar compresses the runs to at most PieceSegments slots. A slot is
// done when all its pieces are complete; green in proportion ("part", with a
// Level) when some but not all of its pieces are complete; missing, so the
// track, when none is. A partial piece is not complete: it counts as missing.
// So a missing file, however small, shows as a gap in a complete torrent,
// and the holes of a torrent downloaded in scattered pieces stay visible.
// Neighbouring slots alike (same class and level) are joined. Nil without
// pieces.
func PieceBar(runs []PieceRun) []PieceSeg {
	total := 0
	for _, r := range runs {
		if r.Length > 0 {
			total += r.Length
		}
	}
	if total == 0 {
		return nil
	}
	slots := min(total, PieceSegments)
	segs := []PieceSeg{} // not nil: all missing is still a bar
	ri, used := 0, 0     // the run, and how much of it the slots before took
	prev, start := PieceSeg{Class: "?"}, 0
	flush := func(end int) {
		if prev.Class != "" && prev.Class != "?" {
			prev.X, prev.W = pct(start, total), pct(end-start, total)
			segs = append(segs, prev)
		}
	}
	for i := 0; i < slots; i++ {
		from, to := i*total/slots, (i+1)*total/slots
		var done int
		for left := to - from; left > 0 && ri < len(runs); {
			r := runs[ri]
			n := min(left, r.Length-used)
			if r.State == PieceDone {
				done += n
			}
			left -= n
			used += n
			if used >= r.Length {
				ri, used = ri+1, 0
			}
		}
		st := PieceSeg{} // missing: the track
		switch {
		case done == to-from:
			st.Class = "done"
		case done > 0:
			lv := (done*PieceLevels + (to-from)/2) / (to - from)
			st.Class, st.Level = "part", min(max(lv, 1), PieceLevels-1)
		}
		if st != prev {
			flush(from)
			prev, start = st, from
		}
	}
	flush(total)
	return segs
}

func pct(n, total int) float64 {
	return float64(int(float64(n)*100000/float64(total))) / 1000
}
