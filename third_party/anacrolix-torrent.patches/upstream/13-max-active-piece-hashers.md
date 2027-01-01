> PR aperta il 12 dicembre 2026: **anacrolix/torrent#1341** («Closes #886»), dal ramo `max-active-piece-hashers` del fork `manuwazhere/torrent`; testo finale nell'esito 363.

# Let the ClientConfig set the Client-wide cap of the piece hashers

## Symptom

The pieces hashed at once by a whole Client are capped by `maxActivePieceHashers`, a package variable read once, at init, from the `TORRENT_MAX_ACTIVE_PIECE_HASHERS` environment variable, else `runtime.NumCPU()`. `ClientConfig.PieceHashersPerTorrent` raises the hashers of each torrent, but not over that cap: on a machine with 2 CPUs, `PieceHashersPerTorrent = 8` still hashes 2 pieces at once.

Hashing a piece is not only CPU: it reads the piece back from the storage. When the reads are slow (a filesystem with a fixed latency for each read, a disk shared with the writes), more hashers overlap the latency, and the hashing keeps up with the download where 2 do not. Measured on loopback, with a storage whose reads of 32 KiB each wait 600 µs, 2 CPUs, data arriving at 118 MB/s: with 2 hashers the backlog of pieces waiting for their hash reaches 854 MiB and drains at 53 MiB/s; with 8 it stays under 43 MiB and drains at 172 MiB/s. With the CPU affinity set to 1 CPU (`NumCPU() == 1`) and `PieceHashersPerTorrent = 8`, the backlog reached 1219 MiB, draining at 27 MiB/s; with `TORRENT_MAX_ACTIVE_PIECE_HASHERS=8` on the same setup, 50 MiB.

An application that embeds the library can only change the cap through the environment of its process, before the package is initialised, and for every Client of the process.

## Fix

A `ClientConfig.MaxActivePieceHashers`: when it is above 0, it is the cap of that Client; 0 keeps the default as it is (the environment variable if set, else the number of CPUs), so nothing changes for a Client that does not set it.

```diff
--- a/client.go
+++ b/client.go
@@ -2170,6 +2170,9 @@ func (cl *Client) checkConfig() error {
 var maxActivePieceHashers = initIntFromEnv("TORRENT_MAX_ACTIVE_PIECE_HASHERS", runtime.NumCPU(), 0)
 
 func (cl *Client) maxActivePieceHashers() int {
+	if n := cl.config.MaxActivePieceHashers; n > 0 {
+		return n
+	}
 	return maxActivePieceHashers
 }
 
--- a/config.go
+++ b/config.go
@@ -301,6 +301,11 @@ type ClientConfig struct {
 
 	PieceHashersPerTorrent int // default: 2
 
+	// The most pieces hashed at once by the whole Client. 0: the default, the
+	// TORRENT_MAX_ACTIVE_PIECE_HASHERS environment variable if set, else
+	// runtime.NumCPU().
+	MaxActivePieceHashers int
+
 	// Enable BEP-14 Local Service Discovery by setting this. A nil value
 	// leaves LPD disabled.
 	LocalServiceDiscovery *LocalServiceDiscoveryConfig
```

## Test

`TestMaxActivePieceHashersFromConfig` in package `torrent` (`max-active-piece-hashers_test.go`): with the field set to 1, 3 and the default plus 5, a Client takes exactly that many hasher slots (`tryAcquirePieceHasher`) and has a slot again after releasing them; with the field at 0 the cap is the default.

Results:
- **v1.66.0:** the test does not build (no such field). With the field added but not read, the cap is the default whatever the ClientConfig says, and the test fails: on 10 CPUs it takes 2 hashers for a cap of 1, 4 for 3 (it stops one over), 10 for 15.
- **With the fix:** the test passes. The tests of every package of the module but `storage/possum` (which does not build without its C library, in the clean v1.66.0 too) pass, with this patch alone on the clean v1.66.0 and with it after the other local patches.
