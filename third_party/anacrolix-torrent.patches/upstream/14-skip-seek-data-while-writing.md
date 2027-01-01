> PR aperta il 12 dicembre 2026: **anacrolix/torrent#1342**, dal ramo `skip-seek-data-while-writing` del fork `manuwazhere/torrent`; testo finale nell'esito 363.

# Hash a piece of a file being written without SEEK_DATA, when asked

## Symptom

On ZFS the hashing of the pieces falls far behind the download while the files are receiving data, with the CPU nearly idle. Every hash of a piece goes through `filePieceImpl.writeFileTo`, which first seeks to the next data of the file (`seekDataOrEof`, `lseek(SEEK_DATA)`). With the classic file IO the hash of a file still being written reads through the handle kept open for writing (`classicBorrowedFileReader`). On ZFS with `zfs_dmu_offset_next_sync=1` (the default of recent OpenZFS) `lseek(SEEK_DATA)` on a file with data not yet written out waits for the transaction group to be synced (`dmu_offset_next`, `txg_wait_synced`), and a file receiving data is always in that state: every hash of a piece waits for a txg.

Measured with 3 torrents of 512 MiB, pieces of 256 KiB, 2 CPUs, data arriving from seeders on loopback, storage on ZFS, 16 hashers: the hashes go at 49-66 MiB/s and the backlog of pieces waiting for their hash reaches 682 MiB, with the CPU at 0.5 of 2 and the ZFS ARC without misses (the data are read from the cache); a dump of the goroutines shows 13 hashers of 16 inside `unix.Seek`. With this option on, on the same ZFS and the same CPUs: 715-725 MiB/s, the same as the data arriving, backlog at most 15 MiB, no `SEEK_DATA`. On tmpfs the hashes keep up either way.

## Fix

A `NewFileClientOpts.SkipSeekDataWhileWriting`, off by default, so nothing changes for a client that does not set it. When it is on, the hash of a piece through a borrowed writer handle does not seek the data: it takes the length of the file (`fstat`, which does not wait for the txg) to tell a file too short, as the end of the data does today, and reads the extent whole. A hole reads as zeroes, which hash the same as the zeroes written for a hole skipped; on ZFS, ext4 and xfs reading a hole does no I/O. The only thing lost is the skip of the holes, which saves reading zeroes: skipping them is an optimisation, not needed for correctness, and the Windows and wasm build (`sys-lame.go`) never uses `SEEK_DATA` anyway (`seekData` there is a plain `Seek`).

The option is narrow on purpose: a file read with a handle of its own (`classicFileReader`: a file found on the disk, a file complete) still uses `SEEK_DATA`, and the memory mapped file IO ignores the option. The option is read in `writeFileTo`, so `openForRead` is unchanged. Two counters in the `torrentStorage` expvar map, `seekDataWhileWriting` and `seekDataOwnHandle`, count the `SEEK_DATA` of each path.

```diff
diff --git a/storage/file-client.go b/storage/file-client.go
index 1e13957..52b9ac5 100644
--- a/storage/file-client.go
+++ b/storage/file-client.go
@@ -51,7 +51,17 @@ type NewFileClientOpts struct {
 	// symlink that resolves outside the torrent's directory. Set this to follow such symlinks, for
 	// example where directories under the download directory are symlinks to other disks.
 	FollowSymlinksOutOfTorrentDir bool
-	Logger                        *slog.Logger
+	// SkipSeekDataWhileWriting stops the classic file IO from seeking to the next data
+	// (lseek(SEEK_DATA)) when it hashes a piece through the handle it keeps open for writing,
+	// that is, a file that is still receiving data. The length of the file (fstat) still tells a
+	// file too short for the piece, and the holes are read as zeroes, which hash the same, as on
+	// Windows, where SEEK_DATA is never used. On ZFS, with zfs_dmu_offset_next_sync=1 (the
+	// default), SEEK_DATA on a file with data not yet written out waits for the transaction group
+	// to be synced, and a file receiving data is always in that state: every hash of a piece waits
+	// for a txg. Files read without a writer open (a file found on the disk, a file complete)
+	// still use SEEK_DATA. The memory mapped file IO ignores this.
+	SkipSeekDataWhileWriting bool
+	Logger                   *slog.Logger
 }
 
 // The specific part-files option or the default.
diff --git a/storage/file-io-classic.go b/storage/file-io-classic.go
index 5096947..15d1234 100644
--- a/storage/file-io-classic.go
+++ b/storage/file-io-classic.go
@@ -199,6 +199,7 @@ func (c classicFileReader) writeToN(w io.Writer, n int64) (written int64, err er
 }
 
 func (c classicFileReader) seekDataOrEof(offset int64) (ret int64, err error) {
+	packageExpvarMap.Add("seekDataOwnHandle", 1)
 	ret, err = seekData(c.File, offset)
 	if err == io.EOF {
 		ret, err = c.File.Seek(0, io.SeekEnd)
@@ -212,6 +213,9 @@ func (c classicFileReader) seekDataOrEof(offset int64) (ret int64, err error) {
 type classicBorrowedFileReader struct {
 	f   *os.File
 	pos int64
+	// Don't seek to the next data: set by the hash of a piece with
+	// NewFileClientOpts.SkipSeekDataWhileWriting.
+	skipSeekData bool
 }
 
 func (c *classicBorrowedFileReader) Close() error {
@@ -234,6 +238,18 @@ func (c *classicBorrowedFileReader) writeToN(w io.Writer, n int64) (written int6
 }
 
 func (c *classicBorrowedFileReader) seekDataOrEof(offset int64) (ret int64, err error) {
+	if c.skipSeekData {
+		// The data are taken to start at offset, holes included (they read as zeroes); past the
+		// end of the file, the end, as when SEEK_DATA finds no more data.
+		var fi os.FileInfo
+		fi, err = c.f.Stat()
+		if err != nil {
+			return c.pos, err
+		}
+		c.pos = min(offset, fi.Size())
+		return c.pos, nil
+	}
+	packageExpvarMap.Add("seekDataWhileWriting", 1)
 	ret, err = seekData(c.f, offset)
 	if err == io.EOF {
 		var fi os.FileInfo
diff --git a/storage/file-piece.go b/storage/file-piece.go
index a4c3c6c..6c9e8e7 100644
--- a/storage/file-piece.go
+++ b/storage/file-piece.go
@@ -522,6 +522,10 @@ func (me *filePieceImpl) writeFileTo(w io.Writer, fileIndex int, extent segments
 		return
 	}
 	defer f.Close()
+	if b, ok := f.(*classicBorrowedFileReader); ok && me.t.client.opts.SkipSeekDataWhileWriting {
+		// The file is being written through this handle.
+		b.skipSeekData = true
+	}
 	panicif.GreaterThan(extent.End(), file.FileInfo.Length)
 	extentRemaining := extent.Length
 	var dataOffset int64
```

## Test

`storage/file-io-classic-seekdata_test.go`: a torrent of one file of two pieces of 16 KiB, written through the storage (so its writer handle is open), then piece 0 hashed as a piece check does (`WriteTo`), with the option off and on.

- `TestSkipSeekDataWhileWritingReadsTheSame`: for a piece complete, a file that ends inside the piece, a file that ends where the piece starts, a piece that is a hole before the data of the next one, a piece that starts with a hole, and an absent file, the option on reads the same bytes, with the same error, as the option off, and with no `SEEK_DATA` through the writer handle. The short cases read short, the hole reads zeroes.
- `TestSeekDataWhileWritingByDefault`: with the option off, the same hash goes through `SEEK_DATA` on the writer handle, as before.
- `TestSkipSeekDataWhileWritingKeepsItForFilesReadAlone`: a file found on the disk, with no writer open, still goes through `SEEK_DATA` with the option on.

Results:
- **v1.66.0:** the tests do not build (no such option). With the option and the counters added but the option not read by `writeFileTo`, `TestSkipSeekDataWhileWritingReadsTheSame` fails for the piece complete, the short file and the two holes (the hash seeks the data through the writer handle).
- **With the fix:** the tests pass. The tests of every package of the module but `storage/possum` (which does not build without its C library, in the clean v1.66.0 too) pass, with this patch alone on the clean v1.66.0 and with it after the other local patches.
