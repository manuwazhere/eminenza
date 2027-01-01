> PR aperta il 22 dicembre 2026: **anacrolix/torrent#1351**, dal ramo `ban-unmapped` del fork `manuwazhere/torrent`, su `717d17b1` (v1.66.2); testo finale nell'esito 493.

# A banned IPv4 peer can connect again from the other direction

## Symptom

A peer banned for bad data (`PeerConn.providedBadData`) can still connect in: it is accepted, sends its bad piece again, and is banned and dropped again. A peer banned by the smart ban can still be dialed. Each ban stops one direction only.

## Cause

`Client.badPeerIPs` is a `map[netip.Addr]struct{}`, and its keys are made with `netip.AddrFromSlice`. That gives two different keys for the same IPv4 address: `a.b.c.d` from a 4-byte `net.IP`, and `::ffff:a.b.c.d` from a 16-byte one.

The ban and the checks get the address in different forms:
- `PeerConn.providedBadData` bans `cn.remoteIp()`. That comes from `net.ParseIP`, so it is 16 bytes: the key is `::ffff:a.b.c.d`.
- The smart ban (`Torrent.finishHash`) bans `peer.AsSlice()` of a `bannableAddr`. That comes from `netip.ParseAddrPort`, so it is 4 bytes: the key is `a.b.c.d`.
- `Client.rejectAccepted` checks the IP of the accepted `*net.TCPAddr`. For an IPv4 socket it is 4 bytes.
- `Torrent.addPeer` and `initiateConn` check the IP of `tryIpPortFromNetAddr`. That uses `net.ParseIP`, so it is 16 bytes.
- `Torrent.dropBannedPeers` looks up `netip.MustParseAddr(remoteIp.String())`. That is always the short form, so it never finds a ban made by `providedBadData`.

## Fix

Keep the keys unmapped, in `banPeerIP`, and look them up unmapped, in `badPeerIPPort`:

```diff
 	ipAddr, ok := netip.AddrFromSlice(ip)
 	if !ok {
 		panic(ip)
 	}
-	if _, ok := cl.badPeerIPs[ipAddr]; ok {
+	if _, ok := cl.badPeerIPs[ipAddr.Unmap()]; ok {
 ...
 	ipAddr, ok := netip.AddrFromSlice(ip)
 	panicif.False(ok)
 	g.MakeMapIfNil(&cl.badPeerIPs)
-	cl.badPeerIPs[ipAddr] = struct{}{}
+	cl.badPeerIPs[ipAddr.Unmap()] = struct{}{}
```

With unmapped keys, `dropBannedPeers` finds the bans too, because it already looks up the short form. `BadPeerIPs()` then lists an IPv4 address once, in its short form.

## Test

A loopback test in the application using the library, over IPv4 on 127.0.0.1:
- A seeder sends a piece with bad data and the leecher bans it (`providedBadData`).
- A tracker gives the seeder's address to the leecher again.
- Then the seeder dials in to the leecher. As a control, it also dials in to a second leecher that banned nobody, which must hear from it.
- A peer that gets in again shows as a new piece refused for bad data: it is banned and dropped within milliseconds, too fast to see its connection.

Results:
- **v1.61.0, v1.63.0 and v1.66.0:** the leecher does not dial the seeder again. When the seeder dials in, it is accepted (`rejectAccepted` checks the 4-byte form against the `::ffff:` key), and the pieces refused go from 1 to 2.
- **With the fix:** the seeder stays out both ways, and the control leecher still hears from it.

The library's own `TestBadPeerIpPort` ("in bad peer IPs") wrote a 16-byte key straight into `badPeerIPs`, the form the fix no longer stores. It now records the ban through `banPeerIP` (with the Client lock held, as `banPeerIP` asserts since the lock was split), and passes with and without the fix.

`TestBanPeerIpHoldsForBothIpv4Forms` (`peer-ban_test.go`) bans `10.0.0.1` with `banPeerIP` and asks `badPeerIPPort`, in the four combinations of its 4 and 16-byte forms. **Without the fix** (v1.66.0 and `717d17b`, v1.66.2) the two mixed ones fail: ban in 4 bytes and check in 16, and the other way round. **With the fix** the four pass, with one key in the map.
