# Don't read or write through a cached classic writer whose file was moved, deleted or replaced

## Symptom

With the classic file IO, a file of a torrent that something else moves away, deletes or replaces while the torrent is open is still read and written through the handle the storage opened before:

- a check of the torrent (`VerifyData`) reads the moved or deleted file, finds its pieces intact, and the torrent stays complete although the file is gone from its name;
- a piece downloaded again is written to the moved file, or to the deleted one, and the file never comes back at its name;
- with the file replaced by another of the same name, the check reads the old file, and the writes go to it.

With `UsePartFiles: false`, the handles stay open for the whole life of the torrent.

## Cause

Since #1087 (`9a5bc9f3`), `classicFileIo` keeps the files it opens for writing in `writers`, by name. `openForWrite` (`storage/file-io-classic.go:91` in v1.66.0) returns the cached handle, `openForRead` (`:78`) lends it to the reads of the piece checks, and `flush` (`:57`) syncs it. Nothing checks that the file at the name is still the one the handle has open. The cache is emptied only by the storage's own `rename`, by `CloseWriters`, or when the torrent is closed.

## Fix

Before a cached handle is used, compare the file at the name with the open one (`os.Stat` of the name, `File.Stat` of the handle, `os.SameFile`). If the name has another file, or none, close the handle, drop it from the cache, and open the name as on a first open: a write creates the file again, a read gets the error of a missing file. It costs a `stat` for every use of a cached handle. Since v1.66 (#1330) `openForWrite` also truncates a file longer than the torrent's file to its length; the check comes first, so that cut applies only to the handle opened again at the right name.

```diff
diff --git a/storage/file-io-classic.go b/storage/file-io-classic.go
--- a/storage/file-io-classic.go
+++ b/storage/file-io-classic.go
@@ -60,7 +60,7 @@ func (me *classicFileIo) flush(name string, offset, nbytes int64) error {
 	if err := me.closedErr(); err != nil {
 		return err
 	}
-	if f, ok := me.writers[name]; ok {
+	if f, ok := me.cachedWriterLocked(name); ok {
 		return f.Sync()
 	}
 	return fsync(name)
@@ -81,7 +81,7 @@ func (me *classicFileIo) openForRead(name string) (fileReader, error) {
 	if err := me.closedErr(); err != nil {
 		return nil, err
 	}
-	if writer, ok := me.writers[name]; ok {
+	if writer, ok := me.cachedWriterLocked(name); ok {
 		return &classicBorrowedFileReader{f: writer}, nil
 	}
 	f, err := os.Open(name)
@@ -94,7 +94,7 @@ func (me *classicFileIo) openForWrite(p string, size int64) (f fileWriter, err e
 	if err := me.closedErr(); err != nil {
 		return nil, err
 	}
-	if cached, ok := me.writers[p]; ok {
+	if cached, ok := me.cachedWriterLocked(p); ok {
 		return classicFileWriter{cached}, nil
 	}
 	cached, err := openFileExtra(p, os.O_RDWR, me.modes)
@@ -113,6 +113,30 @@ func (me *classicFileIo) openForWrite(p string, size int64) (f fileWriter, err e
 	return classicFileWriter{cached}, nil
 }
 
+// cachedWriterLocked returns the cached writer of name if the file at name is
+// still the one it has open. Something else may have moved, deleted or
+// replaced the file since: the handle would then read and write the old file
+// (moved away, or deleted and kept only by the handle), never the one at the
+// name. Such a handle is closed and dropped from the cache, and the caller
+// opens what is at the name now, as on a first open. Costs a stat for every
+// use of a cached handle.
+func (me *classicFileIo) cachedWriterLocked(name string) (*os.File, bool) {
+	f, ok := me.writers[name]
+	if !ok {
+		return nil, false
+	}
+	if now, err := os.Stat(name); err == nil {
+		if have, err := f.Stat(); err == nil && os.SameFile(now, have) {
+			return f, true
+		}
+	}
+	delete(me.writers, name)
+	// What it wrote went to a file that is no longer at the name: an error
+	// closing it changes nothing for the file there now.
+	_ = f.Close()
+	return nil, false
+}
+
 func (me *classicFileIo) closeWriterLocked(name string) error {
 	if me.writers == nil {
 		return nil
```

## Test

`storage/file-io-classic-stale_test.go`: a file written through a classic file IO, so its handle is cached, is then moved away, deleted, or replaced by another file of the same name (a rename over it). In the three cases a read at the name must find what is there now (no file, or the new one), a write must go to the file at the name, and the old file (moved, or kept by a hard link) must not change. A fourth case checks that the cached handle of a file still in place is used as before.

- **v1.66.0:** the three cases fail: the read finds the old data and the write goes to the old file.
- **With the fix:** the four cases pass, and the storage tests pass.

In the application using the library, two loopback tests (a check of a torrent whose file was moved away, and a download again of that file) fail on v1.66.0 and pass with the fix.
