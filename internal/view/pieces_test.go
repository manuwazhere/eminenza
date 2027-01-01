package view

import "testing"

func TestPieceBarCompleteIsOneFullSegment(t *testing.T) {
	t.Parallel()
	got := PieceBar([]PieceRun{{PieceDone, 5000}})
	if len(got) != 1 || got[0].X != 0 || got[0].W != 100 || got[0].Class != "done" {
		t.Fatalf("complete torrent: %+v", got)
	}
}

func TestPieceBarShowsASmallMissingFile(t *testing.T) {
	t.Parallel()
	// 100000 pieces, 3 missing in the middle: far less than a slot, still a gap
	got := PieceBar([]PieceRun{{PieceDone, 50000}, {PieceMissing, 3}, {PieceDone, 49997}})
	if len(got) != 3 || got[1].Class != "part" || got[0].Class != "done" || got[2].Class != "done" {
		t.Fatalf("small missing file: %+v", got)
	}
	if got[1].X < 49 || got[1].X > 50 {
		t.Errorf("gap at %v%%, want near 50%%", got[1].X)
	}
}

func TestPieceBarIsCompressedAndJoined(t *testing.T) {
	t.Parallel()
	var runs []PieceRun
	for i := 0; i < 20000; i++ {
		st := PieceMissing
		if i%2 == 0 {
			st = PieceDone
		}
		runs = append(runs, PieceRun{st, 1})
	}
	runs = append(runs, PieceRun{PieceMissing, 20000})
	got := PieceBar(runs)
	if len(got) > PieceSegments {
		t.Fatalf("%d segments, want at most %d", len(got), PieceSegments)
	}
	// the alternating half is one partial segment, the missing half the track
	if len(got) != 1 || got[0].Class != "part" || got[0].W != 50 {
		t.Fatalf("alternating then missing: %+v", got)
	}
	if b := PieceBar([]PieceRun{{PieceMissing, 10}}); b == nil || len(b) != 0 {
		t.Errorf("all missing: want an empty bar, not none: %+v", b)
	}
	if PieceBar(nil) != nil {
		t.Error("no pieces: want no bar")
	}
}

func TestPieceBarPartialStretchIsGreenInProportion(t *testing.T) {
	t.Parallel()
	// 300 pieces, 300 slots of one piece would be all or nothing: use 3000
	// pieces, so each slot holds ten, and four of ten complete in each
	var runs []PieceRun
	for i := 0; i < 300; i++ {
		runs = append(runs, PieceRun{PieceDone, 4}, PieceRun{PieceMissing, 6})
	}
	got := PieceBar(runs)
	if len(got) != 1 || got[0].Class != "part" || got[0].W != 100 {
		t.Fatalf("scattered 40%%: want one proportional segment, not blue: %+v", got)
	}
	if want := 3; got[0].Level != want { // 0.4 * 8 = 3.2
		t.Errorf("level = %d, want %d", got[0].Level, want)
	}
	// more complete pieces, more intense
	var more []PieceRun
	for i := 0; i < 300; i++ {
		more = append(more, PieceRun{PieceDone, 8}, PieceRun{PieceMissing, 2})
	}
	if m := PieceBar(more); len(m) != 1 || m[0].Class != "part" || m[0].Level <= got[0].Level || m[0].Level >= PieceLevels {
		t.Errorf("80%%: want a higher level below the full one: %+v", m)
	}
	// almost complete never reads as complete
	if a := PieceBar([]PieceRun{{PieceDone, 29999}, {PieceMissing, 1}}); a[len(a)-1].Class != "part" || a[len(a)-1].Level != PieceLevels-1 {
		t.Errorf("one missing piece in a slot: %+v", a)
	}
}

func TestPieceBarHolesStayGrey(t *testing.T) {
	t.Parallel()
	// the first third has no complete piece: no segment there, so the track shows
	got := PieceBar([]PieceRun{{PieceMissing, 1000}, {PieceDone, 2000}})
	if len(got) != 1 || got[0].Class != "done" || got[0].X < 33 || got[0].X > 34 {
		t.Fatalf("hole at the start: %+v", got)
	}
	// a stretch with no complete piece between scattered ones is a hole too
	got = PieceBar([]PieceRun{{PieceDone, 1000}, {PieceMissing, 1000}, {PieceDone, 1000}})
	if len(got) != 2 || got[0].Class != "done" || got[1].Class != "done" {
		t.Fatalf("hole in the middle: %+v", got)
	}
}

func TestPieceBarPartialPiecesAreNeverBlueAndCountAsNotComplete(t *testing.T) {
	t.Parallel()
	// A stretch of partial pieces only is the track, like a missing one.
	got := PieceBar([]PieceRun{{PieceDone, 1000}, {PiecePartial, 1000}, {PieceMissing, 1000}})
	if len(got) != 1 || got[0].Class != "done" {
		t.Fatalf("partial stretch: %+v", got)
	}
	// One partial piece among complete ones leaves its stretch green in
	// proportion to the complete pieces: it is not blue, and not full.
	got = PieceBar([]PieceRun{{PieceDone, 29999}, {PiecePartial, 1}})
	if last := got[len(got)-1]; last.Class != "part" || last.Level != PieceLevels-1 {
		t.Fatalf("one partial piece in the last stretch: %+v", got)
	}
	for _, runs := range [][]PieceRun{
		{{PieceDone, 10}, {PiecePartial, 10}, {PieceDone, 10}},
		{{PiecePartial, 3000}, {PieceDone, 3}},
		{{PiecePartial, 1}},
	} {
		for _, s := range PieceBar(runs) {
			if s.Class != "done" && s.Class != "part" {
				t.Errorf("%v: class %q", runs, s.Class)
			}
		}
	}
}
