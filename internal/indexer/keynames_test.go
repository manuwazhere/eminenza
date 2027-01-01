package indexer

import (
	"strings"
	"testing"
)

// The keys that some sites call otherwise, and those after an "&amp;" written
// twice (the ";" stays in the address): the GUID, the page and the link of a
// release go without them, as with a passkey (review of message 548, 6).
func TestKeysOfOtherNamesAreKeys(t *testing.T) {
	const secret = "SEGRETO0123456789"
	for _, address := range []string{
		"https://t.example/torrents.php?id=1&torrent_pass=" + secret,
		"https://t.example/torrents.php?id=1&authkey=" + secret,
		"https://t.example/torrents.php?id=1&AuthKey=" + secret,
		"https://t.example/details.php?id=1&amp;passkey=" + secret,
		"https://t.example/details.php?id=1;passkey=" + secret,
		"https://t.example/details.php?id=1&pass%6Bey=" + secret,
	} {
		r := Clean(Release{Indexer: "Tracker", Title: "Film", GUID: address, Details: address, DownloadURL: address}, nil, nil)
		for name, v := range textFields(r) {
			if strings.Contains(v, secret) {
				t.Errorf("%s: %s = %q", address, name, v)
			}
		}
		if r.ID() != "title:Tracker/Film" {
			t.Errorf("%s: id %q", address, r.ID())
		}
	}
	const page = "https://t.example/details.php?id=1;lang=it&author=x"
	if r := Clean(Release{Title: "Film", GUID: page, Details: page, DownloadURL: page}, nil, nil); r.GUID != page || r.Details != page || r.DownloadURL != page {
		t.Errorf("a page with no key: %+v", r)
	}
}
