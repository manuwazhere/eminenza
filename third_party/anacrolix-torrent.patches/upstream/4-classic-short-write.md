# Don't ban peers when a piece's file is missing or shorter than the piece

## Symptom

A file of a torrent that is deleted, or cut short, by the user while the torrent downloads makes the hash of its pieces fail with no error, and the peers that gave those pieces are banned. Their data were right: the storage lost them.

## Cause

`filePieceImpl.WriteTo` (`storage/file-piece.go:464` in v1.66.0) returns with no error when a file gives fewer bytes than the extent of the piece needs (`if n1 < extent.Length { return }`). The hash then fails as for bad data, and `pieceHashed` blames the peers, since `hashIoErr == nil` (`torrent.go:2969` in v1.66.0). Since v1.64 `hashPiece` also tells that the piece was `short`, which only counts it as missing: it still blames the peers when the storage gave no error.

Before #1132 this was hidden: the classic file IO reported `io.ErrShortWrite` for almost every read of a piece, so no hash failure ever banned anyone with it, right data or wrong. Now that the short write is gone, a storage fault shows as bad data.

## Fix

`filePieceImpl.WriteTo` returns `io.ErrUnexpectedEOF` when a file gives fewer bytes than the piece needs: a fault of the storage, not data a peer got wrong. `finishHash` does not log it at WARN: the first check of a torrent with no files gives one for every piece, and `countPieceHashed` keeps counting it as missing, not as an error.

```diff
 		panicif.GreaterThan(n1, extent.Length)
 		if n1 < extent.Length {
+			err = fmt.Errorf("file %d: %d of %d bytes: %w", fileIndex, n1, extent.Length, io.ErrUnexpectedEOF)
 			return
 		}
 ...
-	switch copyErr {
-	case nil, io.EOF, errTorrentClosed:
+	switch {
+	case copyErr == nil, copyErr == io.EOF, copyErr == errTorrentClosed:
+	case errors.Is(copyErr, io.ErrUnexpectedEOF):
 	default:
 		level = slog.LevelWarn
 	}
 ...
-		case ioErr != nil:
+		case ioErr != nil && !errors.Is(ioErr, io.ErrUnexpectedEOF):
 			c.PiecesHashedErrors.Add(1)
```

## Tests

- **Storage test** (`storage/file-io-classic_test.go`), `TestPieceWriteToMissingOrShortFile`: a piece whose file is missing, or shorter than the piece, gives `io.ErrUnexpectedEOF`; a whole file gives no error. On v1.66.0 it fails: the missing and the short file give no error.
- **Ban test in package `torrent`** (`storage_fault_ban_test.go`), `TestPieceHashedOnStorageFaultBansNoOne`: a piece filled by one peer, hashed with its file missing, cut short, or full of wrong data. Only the wrong data ban the peer. On v1.66.0 the missing and the short file ban it too (the test holds the domain of the torrent, as `finishHash` does).
- **Loopback ban test** (in the application using the library, on v1.61.0 with the classic file IO, where the short write still hid the ban): a seeder whose first piece goes bad on its disk after its check was never banned on v1.61.0 (`err="short write"`), and banned at once with the fix of both.
