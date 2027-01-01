# Count the failures of a piece the storage does not keep

## Symptom

When `PieceImpl.MarkComplete` returns an error, `Torrent.pieceHashed` (since v1.65) asks the storage whether it has the piece (`setPieceCompletionFromStorage`) instead of counting it complete, so a piece the storage does not keep is fetched and checked again. That is the right behaviour. But a storage that keeps failing (a file whose flush always fails) fetches the same piece without end: in a test on loopback with the earlier code that counted nothing, 9.3 GB for a torrent of 8 MB in 30 seconds. Nothing tells the application that the same piece failed again and again.

## Fix

The failures of `MarkComplete` after which the storage does not have the piece complete are counted for each piece (`markCompleteFailures`, a piece leaving it once it is kept or the storage has it, so the pieces kept in between never start the count of the failing one again). `Torrent.MarkCompleteFailures` returns the piece with the most failures in a row and how many, for the caller to stop the torrent; `ForgetMarkCompleteFailures` starts the count again for another try. A piece that the storage has complete despite the error is not fetched again, so it is not a failure to count.

A piece the storage does not have complete may also be unknown to it (its `Completion` is not `Ok` after the error, as for a storage that keeps no record of the pieces it does not have). A piece of unknown completion is not asked for when the initial piece check is off (`DisableInitialPieceCheck`, a client that judges its files itself), so the torrent would stay at the last piece with no error. Such a piece is made not complete as when its hash is wrong: `MarkNotComplete` with the domain unlocked, `onIncompletePiece`, `setPieceCompletion(piece, g.Some(false))`.

```diff
 		t.pendAllChunkSpecs(piece)
 		if markErr != nil {
 			// Storage can refuse data that hashed correctly, so ask it rather than assume.
 			t.setPieceCompletionFromStorage(piece)
 		} else {
 			t.setPieceCompletion(piece, g.Some(true))
 		}
+		if markErr != nil && !t.pieceComplete(piece) {
+			// The piece is fetched and checked again. Counted for this piece only: a file that
+			// cannot be written fails the same piece again and again, while the other pieces
+			// complete, and their successes must not hide it.
+			g.MakeMapIfNil(&t.markCompleteFailures)
+			t.markCompleteFailures[piece]++
+			// A storage that does not have the piece may not know it either: its completion is
+			// then unknown, and a piece of unknown completion is not asked for again (a torrent
+			// that skips the initial check would stall at the last piece, without an error). The
+			// piece is made not complete as when the hash is wrong.
+			t.unlockDomain()
+			s.race++
+			err := storagePiece.MarkNotComplete()
+			if err != nil {
+				t.slogger().Error("error marking piece not complete", "piece", piece, "err", err)
+			}
+			t.lockDomain()
+			if t.closed.IsSet() {
+				return
+			}
+			t.onIncompletePiece(piece)
+			t.setPieceCompletion(piece, g.Some(false))
+		} else {
+			delete(t.markCompleteFailures, piece)
+			if len(t.markCompleteFailures) == 0 {
+				t.markCompleteFailures = nil // no empty map kept for the life of the torrent
+			}
+		}
```

plus the field `markCompleteFailures map[pieceIndex]int` and the two methods `MarkCompleteFailures() (piece, worst int)` and `ForgetMarkCompleteFailures()`, which take the domain of the torrent.

## Test

`TestMarkCompleteFailuresPerPiece` (package `torrent`): a storage whose `MarkComplete` always fails for piece 2 and succeeds for the others, and that does not have piece 2 complete; three rounds of pieces 0, 2 and 1 hashed right give 1, 2 and 3 failures of piece 2, with piece 2 not complete; `ForgetMarkCompleteFailures` gives none. `TestMarkCompleteFailureKeptByTheStorageIsNotCounted`: the same storage, but it has piece 2 complete: no failure is counted and the piece is complete. `TestMarkCompleteFailureOfAPieceUnknownToTheStorageMakesItIncomplete`: the storage does not know piece 2 after the error (`Completion` not `Ok`): the piece is known not complete (`Ok` and not `Complete`) and the failure is counted; it fails without the `MarkNotComplete` step. In the application, a loopback test with a storage like the first stops the torrent after three failures, and downloads it once the storage works again.
