> PR aperta il 22 dicembre 2026: **anacrolix/torrent#1352**, dal ramo `release-empty-maps` del fork `manuwazhere/torrent`, su `717d17b1` (v1.66.2); testo finale nell'esito 493.

# The smart ban keeps memory after a download, until the torrent is dropped

## Symptom

After a download, a client keeps memory that only dropping the torrent (or a restart) gives back. On a container with 1 GiB, nine Debian live images (about 3 GiB each, pieces of 256 KiB) downloaded together on a disk slower than the network, heap profiles (`inuse_space`) 20 minutes after the last piece was complete showed:
- 44 MiB in `smartban.(*Cache).RecordBlock`, at `me.blocks[key] = peers`;
- 14.5 MiB in `(*Peer).onDirtiedPiece`, about 180,000 objects (the empty maps of the dirtiers: dropped upstream since, `0377c2a1`).

Those were measured on v1.61.0; the smart ban code below is the same in v1.66.0.

A restart of the process gave both back. With the same disk and the download held under its speed (no backlog of hashes), seven torrents of about 8 GiB left 1 MiB in the smart ban map, 1.5 MiB of smart ban entries (`RecordBlock`, at `append`) and 5 MiB in `onDirtiedPiece`.

## Cause

A Go map keeps the memory of its peak when its entries are deleted.

- **The smart ban cache.** `RecordBlock` adds an entry for every block received, and `finishHash` deletes the entries of a piece once it hashes correctly (`ForgetBlockSeq`). The map grows with the blocks waiting for their piece's hash. When hashing falls behind (a slow disk under the writes), that is many thousands of blocks. After the backlog is gone, the map keeps the size of its peak.
- **Blocks of a piece already complete.** `PeerConn.receiveChunkPrologue` records a redundant block (`acceptChunk` returns nothing for it) for the smart ban too. When its piece is already complete, no hash of the piece comes again, and `ForgetBlockSeq` is only called from `finishHash` for a correct hash: the entry stays.

## Fix

- In `smartban.Cache.ForgetBlockSeq`, when the map is empty after the deletes, replace it with a new one.
- In `PeerConn.receiveChunkPrologue`, do not record a redundant block when its piece is already complete, or being marked after its hash: `finishHash` forgot the blocks of the piece already, and `MarkComplete` runs with the client lock released (with a storage that flushes the file a piece completes, for as long as the flush). A block of a piece only waiting for its hash is still recorded: the smart ban needs it, and the hash forgets it.

```diff
 	for key := range seq {
 		delete(me.blocks, key)
 	}
+	if len(me.blocks) == 0 {
+		me.blocks = make(map[BlockKey][]peerAndHash[Peer, Hash])
+	}
 ...
 	w := c.t.acceptChunk(c, msg, intended)
 	if w == nil {
-		c.recordBlockForSmartBan(req, msg.Piece)
+		// A redundant chunk: not recorded for a piece complete or being marked.
+		if !c.t.pieceComplete(pieceIndex(ppReq.Index)) && c.t.pieces[ppReq.Index].check != pieceCheckMarking {
+			c.recordBlockForSmartBan(req, msg.Piece)
+		}
 		return nil, nil
 	}
```

During a download the smart ban map still grows with the backlog of hashes. Only its memory after the backlog is gone comes back. Keeping the backlog down is the application's job: it can stop requesting pieces.

## Test

Two tests in package `torrent` (`release_test.go`):
- `TestSmartBanForgetAllGivesTheMapBack`: records 200,000 blocks, forgets them all, and compares the heap after two collections.
- `TestSmartBanSkipsRedundantBlockOfCompletePiece`: a connection receives one block of a complete piece, one of a piece whose blocks are all in, waiting for its hash, and one of a piece being marked. The first and the third must leave no smart ban entry; the second must leave one. Without the check of `marking`, the third stays. The test holds the domain of the torrent and tells the connection what it expects (`wireState.ExpectChunk`).

Results:
- **v1.66.0:** the heap stays at 10.8 MiB after forgetting every block, against 0.8 MiB before recording them and 16.9 MiB at the peak. The blocks of the complete piece and of the piece being marked stay in the smart ban.
- **With the fix:** the two tests pass, with the heap back to 0.8 MiB. The tests of the root package and of `storage` pass.
