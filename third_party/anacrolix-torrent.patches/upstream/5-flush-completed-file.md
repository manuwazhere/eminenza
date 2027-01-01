# Flush a file when a piece completes it, not for every piece

## Symptom

With the file storage, a persistent piece completion and a disk slower than the network, the downloads run at the speed of the flushes, far below both the network and the disk. On a SATA SSD that writes about 55 MB/s sustained, a 3.8 GiB torrent from a 90 MB/s swarm went at about 17 MB/s for long stretches (v1.61.0; the code in v1.66.0 is the same for a completion without a checkpoint).

## Cause

`filePieceImpl.MarkComplete` (`storage/file-piece.go:256` in v1.66.0, after the too-large check of #1330) calls `Flush` for every piece when the completion is persistent and has no checkpoint (#1103). With the classic file IO, `flush` ignores the offset and length and runs `fsync` on the whole file (`file-io-classic.go:51`). So each piece writes back every dirty page of the file at that moment. A failed flush is only logged at WARN, after the piece is recorded.

`MarkComplete` runs in the piece hasher goroutine (`pieceHasher` → `finishHash` → `pieceHashed`). There are 2 hashers per torrent by default, and two `fsync`s of the same file wait for each other. While a hasher waits on its `fsync`, it checks nothing.

The request strategy asks for no more than `MaxUnverifiedBytes` (64 MiB) of data not yet verified, and it counts the pieces that are queued, hashing or marking (`CountUnverified`). So when the checks slow down, the downloads slow down with them, to the rate of the `fsync`s.

## Fix

Without a checkpoint, `MarkComplete` flushes a file only when the piece completes it: the whole file, before the piece is recorded. If that flush fails, the piece is not recorded, and `MarkComplete` returns the error. The torrent honours that error: since v1.65 `pieceHashed` asks the storage whether the piece is complete after a `MarkComplete` error (`setPieceCompletionFromStorage`), so the piece is fetched and checked again. The companion PR ("Count the failures of a piece the storage does not keep") counts the failures for each piece, so that the caller can stop a torrent whose file never flushes instead of fetching the same piece without end. The other pieces are not flushed here. Their data reach the disk through the kernel's writeback, or through a flush that the user of the storage runs in the background. A piece recorded complete whose data were lost in a crash is found when the torrent is checked again. With a checkpoint nothing changes: the checkpoint makes the records durable, in batches.

The check "is the file complete, this piece aside" (the scan with a hint of #1155, taught to skip that piece), the flush and the record are one step for the torrent, under a mutex in `fileTorrentImpl` that only `MarkComplete` takes. The hashers mark pieces concurrently, outside the client lock. Without that step, the last two pieces of a file marked at once would each see the other not recorded yet, and the file would be complete with no flush at all.

A note on the marking window: a piece stays in marking (in `pieceHashed`, with the client lock released) while `MarkComplete` runs. Before this change that included an `fsync` for every piece. Now only the piece that completes a file waits for one, but that `fsync` writes back whatever of the file is still dirty, seconds on a slow disk. Code that looks at a piece in that window sees it neither complete nor being hashed. We met two such windows, each with its own fix: a redundant block of a piece being marked was recorded in the smart ban cache after the hash had already forgotten the piece's blocks, and stayed there; and `VerifyData` could return before the completion was recorded (fixed upstream in #1221).

The guarantee changes from "each piece recorded complete is on the disk" to "each file whose last piece is recorded complete is on the disk". The completion is still recorded before the data are on the disk for the pieces in between. That already happens today: the record is made before the flush, and the bolt completion commits without sync.

The change, without the tests:

```diff
diff --git a/storage/file-client.go b/storage/file-client.go
--- a/storage/file-client.go
+++ b/storage/file-client.go
@@ -6,6 +6,7 @@ import (
 	"log/slog"
 	"os"
 	"path/filepath"
+	"sync"
 
 	g "github.com/anacrolix/generics"
 
@@ -173,6 +174,7 @@ func (fs *fileClientImpl) OpenTorrent(
 		fs.opts.fileIo(),
 		nil,
 		fs,
+		sync.Mutex{},
 	}
 	if checkpointer, ok := fs.opts.PieceCompletion.(PieceCompletionCheckpointer); ok {
 		t.checkpoint = newTorrentCheckpointBuffer(t, checkpointer)
diff --git a/storage/file-piece.go b/storage/file-piece.go
--- a/storage/file-piece.go
+++ b/storage/file-piece.go
@@ -238,11 +238,44 @@ func (me *filePieceImpl) checkNotTooLarge() error {
 	return nil
 }
 
+// MarkComplete records the piece complete. With a persistent completion and
+// no checkpoint, a file that this piece completes is flushed first, whole,
+// and the piece is recorded only if the flush succeeds: a complete file is on
+// the disk before it counts. The other pieces are not flushed here: a flush
+// of the whole file for every piece makes the checks wait for the disk (each
+// one writes back everything written so far), and the downloads with them.
+// Their data reach the disk with the kernel's writeback, or a flush the user
+// of the storage runs in the background; a piece recorded complete whose data
+// were lost in a crash is found by checking the torrent again. With a
+// checkpoint, the checkpoint makes the records durable, as before.
+//
+// The check of the files, their flush and the record are one step for the
+// torrent (markComplete): the hashers mark pieces at once, and the last two
+// pieces of a file marked together must not each leave the flush to the
+// other.
 func (me *filePieceImpl) MarkComplete() (err error) {
 	err = me.checkNotTooLarge()
 	if err != nil {
 		return errors.Join(err, me.MarkNotComplete())
 	}
+	me.t.markComplete.Lock()
+	defer me.t.markComplete.Unlock()
+	flushFiles := me.t.checkpoint == nil && pieceCompletionIsPersistent(me.pieceCompletion())
+	if flushFiles {
+		for f := range me.pieceFiles() {
+			res := me.allFilePiecesComplete(f, me.p.Index())
+			if res.Err != nil {
+				return res.Err
+			}
+			if !res.Ok {
+				continue
+			}
+			err = me.t.io.flush(me.t.pathForWrite(&f), 0, f.length())
+			if err != nil {
+				return fmt.Errorf("flushing completed file %q: %w", f.safeOsPath, err)
+			}
+		}
+	}
 	err = me.pieceCompletion().Set(me.pieceKey(), g.Some(true))
 	if err != nil {
 		return
@@ -252,11 +285,6 @@ func (me *filePieceImpl) MarkComplete() (err error) {
 		if err != nil {
 			me.logger().Warn("error checkpointing completed piece", "piece", me.p.Index(), "err", err)
 		}
-	} else if pieceCompletionIsPersistent(me.pieceCompletion()) {
-		err := me.Flush()
-		if err != nil {
-			me.logger().Warn("error flushing completed piece", "piece", me.p.Index(), "err", err)
-		}
 	}
 	for f := range me.pieceFiles() {
 		// Checking the file is complete costs a completion lookup per piece in it. Skip that when
@@ -264,7 +292,7 @@ func (me *filePieceImpl) MarkComplete() (err error) {
 		if !me.mightPromotePartFile(f) {
 			continue
 		}
-		res := me.allFilePiecesComplete(f)
+		res := me.allFilePiecesComplete(f, -1)
 		if res.Err != nil {
 			err = res.Err
 			return
@@ -285,8 +313,9 @@ func (me *filePieceImpl) MarkComplete() (err error) {
 // incomplete last time: it's usually still incomplete, or when pieces complete in order, the next
 // incomplete piece follows it. Scanning from the file's first piece instead made completing a file
 // of N pieces in order cost O(N²) completion lookups. The hint only changes the order pieces are
-// checked in, a true result still requires every piece to be complete.
-func (me *filePieceImpl) allFilePiecesComplete(f file) (ret g.Result[bool]) {
+// checked in, a true result still requires every piece to be complete. The piece complete is
+// taken as complete whatever its record (-1: none).
+func (me *filePieceImpl) allFilePiecesComplete(f file, complete int) (ret g.Result[bool]) {
 	begin, end := f.beginPieceIndex(), f.endPieceIndex()
 	start := int(f.incompleteHint.Load())
 	if start < begin || start >= end {
@@ -295,6 +324,10 @@ func (me *filePieceImpl) allFilePiecesComplete(f file) (ret g.Result[bool]) {
 	for _, r := range [...][2]int{{start, end}, {begin, start}} {
 		p := r[0]
 		for cmpl := range GetPieceCompletionRange(me.t.pieceCompletion(), me.t.infoHash, r[0], r[1]) {
+			if p == complete {
+				p++
+				continue
+			}
 			if cmpl.Err != nil {
 				ret.Err = fmt.Errorf("error getting completion for piece %d: %w", p, cmpl.Err)
 				return
diff --git a/storage/file-torrent.go b/storage/file-torrent.go
--- a/storage/file-torrent.go
+++ b/storage/file-torrent.go
@@ -7,6 +7,7 @@ import (
 	"io/fs"
 	"log/slog"
 	"os"
+	"sync"
 
 	g "github.com/anacrolix/generics"
 	"github.com/anacrolix/missinggo/v2"
@@ -25,6 +26,11 @@ type fileTorrentImpl struct {
 	checkpoint        *torrentCheckpointBuffer
 	// Save memory by pointing to the other data.
 	client *fileClientImpl
+	// markComplete is held by MarkComplete around "is the file complete,
+	// this piece aside", its flush and the record of the piece: two pieces
+	// that complete a file together, marked at once by two hashers, would
+	// each see the other not recorded yet, and neither would flush.
+	markComplete sync.Mutex
 }
 
 func (me *fileTorrentImpl) logger() *slog.Logger {
```

## Tests and measurements

- **Storage test** (`storage/file-flush-completed_test.go`). A torrent of two files, a persistent completion, and a file IO that records the flushes.
  - The first piece of `a` is recorded without a flush.
  - The last piece of `a` flushes `a` once, then the piece is recorded.
  - A failing flush of `b` returns the error and leaves the piece not recorded; once the flush works again, the piece is recorded.

  On v1.66.0 the test fails: the first piece is already flushed.
- **Concurrency test** (`TestMarkCompleteTwoLastPiecesAtOnce`). The last two pieces of a file are marked from two goroutines, with a completion whose `Set` waits until both checks of the file are done (or 300 ms). With the mutex the file is flushed once. Without it, on v1.61.0, it was never flushed: 5 failures in 5 runs. On v1.66.0 without the patch the test fails too (a flush for every piece).
- **Model of the disk**, in the application using the library (v1.61.0): writeback at 54.7 MB/s, writers throttled over 256 MiB dirty, `fsync` at 9 ms plus the wait for the dirty data. A 512 MiB torrent from a 90 MB/s seeder, with 256 KiB pieces:
  - v1.61.0: download and checks at 18.3 MB/s;
  - with the fix, plus a flush in the background every 5 s or 256 MiB: download at 89.1 MB/s, and 100% after 10 s (53.5 MB/s, the disk's speed). The last seconds are the final flush.
