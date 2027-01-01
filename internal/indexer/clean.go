package indexer

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// SecretNames are the names that say a key: the settings of an integrated
// indexer kept as a password (integrated.Secret, messages 473 and 475) and
// the parameters of a link that carry one, with apikey. One list for both.
var SecretNames = []string{"apikey", "passkey", "rsskey", "cookie", "token",
	"torrent_pass", "authkey", "pin", "staffpass", "passan", "alt2fatoken", "csrf_token", "2facode", "2fa_code"}

// minSecret is the shortest value of a setting looked for in the links: a
// shorter one (a pin) would match by chance.
const minSecret = 6

// MaxSize is the largest size of a release taken as true: 1 PiB.
const MaxSize = 1 << 50

// Clean is the boundary between an indexer and the rest of the program
// (message 488): every release an indexer gives goes through it before it
// leaves the indexer, and what it returns is what can be saved, shown and
// logged.
//
//   - Details and GUID: one that is a download link (an address with a
//     "download" or "dl" step in its path) or a magnet (its trackers can have a
//     key in their path; its hash is the one of the release), or that carries
//     a key in its query or a value of secrets, never stays. Details becomes
//     "", the GUID becomes Details (after the same check), so the ID is the
//     info hash, else the page, else title and indexer (ID).
//
//   - DownloadURL and MagnetURL: with seal (an integrated indexer, whose
//     links can carry a key the site puts anywhere, not only one of our
//     settings) both are sealed whole, and only Download opens them; without
//     (Prowlarr, whose links are its own) the parameters named in
//     SecretNames go (StorableLink): Prowlarr.Download puts its apikey back.
//     Its magnets are sealed by Prowlarr itself, after Clean.
//
//   - Size: below zero or over MaxSize is 0, not known.
//
//   - Twin and Others: an indexer gives none, only a merge does, from
//     releases already cleaned.
//
// secrets are the values of the secret settings of the indexer of the
// release (none for Prowlarr: its keys are not ours).
func Clean(r Release, secrets []string, seal func(string) string) Release {
	if r.InfoHash == "" && isMagnet(r.GUID) {
		if h, err := MagnetInfoHash(strings.TrimSpace(r.GUID)); err == nil {
			r.InfoHash = h
		}
	}
	unsafe := func(v string) bool { return unsafeText(v, secrets) || downloadLink(v) || isMagnet(v) }
	if r.Details != "" && unsafe(r.Details) {
		r.Details = ""
	}
	if r.GUID != "" && unsafe(r.GUID) {
		r.GUID = r.Details
	}
	if r.Size < 0 || r.Size > MaxSize {
		r.Size = 0
	}
	r.Twin, r.Others = nil, nil
	if seal != nil {
		r.DownloadURL, r.MagnetURL = seal(r.DownloadURL), seal(r.MagnetURL)
	} else {
		r.DownloadURL = StorableLink(r.DownloadURL)
	}
	return r
}

func isMagnet(v string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(v)), "magnet:")
}

// unsafeText reports whether a text of a release carries a key: a value of
// secrets anywhere (also in a path), or, for an address, a parameter named
// as a key or a user.
func unsafeText(v string, secrets []string) bool {
	for _, s := range secrets {
		if len(s) >= minSecret && (strings.Contains(v, s) || strings.Contains(v, url.QueryEscape(s)) || strings.Contains(v, url.PathEscape(s))) {
			return true
		}
	}
	u, err := url.Parse(strings.TrimSpace(v))
	if err != nil {
		return false
	}
	return u.User != nil || hasKey(u)
}

// downloadLink reports whether a GUID or a page is a download link: an
// http address with a step of its path "download", "download.…" or "dl"
// (the GUID of some sites, through Prowlarr, is the link of the .torrent
// with the key of the user in its path). A word with "download" inside, as
// in the name of a page, is not; nor is the download link of the release
// itself as such: for many definitions it is the page of the release, from
// which the engine reads the magnet (LagoTorrents, MagnetoDue, Alfa).
func downloadLink(v string) bool {
	u, err := url.Parse(strings.TrimSpace(v))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	for _, seg := range strings.Split(strings.ToLower(u.Path), "/") {
		if seg == "download" || seg == "dl" || strings.HasPrefix(seg, "download.") {
			return true
		}
	}
	return false
}

// hasKey reports whether an address carries a key in its query (an API key,
// a passkey): never a link of the pages, never in the database.
func hasKey(u *url.URL) bool {
	// By hand: url.Query leaves out what has a ";", as "&amp;passkey=…" written
	// twice by a site.
	for _, part := range strings.FieldsFunc(u.RawQuery, func(r rune) bool { return r == '&' || r == ';' }) {
		k, _, _ := strings.Cut(part, "=")
		if name, err := url.QueryUnescape(k); err == nil {
			k = name
		}
		if keyName(k) {
			return true
		}
	}
	return false
}

// keyName reports whether a parameter is named as a key.
func keyName(k string) bool {
	k = strings.ToLower(k)
	return slices.Contains(SecretNames, k) || k == "key" || strings.Contains(k, "apikey") || strings.Contains(k, "passkey") || strings.Contains(k, "rsskey")
}

// StorableLink returns a download link without the parameters named as a
// key (keyName), so it can be saved. Prowlarr.Download puts its apikey back
// into its own links.
func StorableLink(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Scheme == "magnet" || !hasKey(u) {
		return link
	}
	q := u.Query()
	for k := range q {
		if keyName(k) {
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// addressRE finds the http addresses in a text; the first group is scheme
// and host, without the user.
var addressRE = regexp.MustCompile(`(?i)\b(https?://)(?:[^\s/?#"'<>@]*@)?([^\s/?#"'<>@]*)[^\s"'<>]*`)

// HideSecrets is a text of an error of an indexer that can be saved, shown
// and logged: every address cut to its host, and every value of secrets
// (those of the settings of the indexer) hidden, also as it is written in an
// address. A second net: the engine says no address by itself.
func HideSecrets(text string, secrets []string) string {
	text = addressRE.ReplaceAllString(text, "$1$2")
	for _, s := range secrets {
		if len(s) < minSecret {
			continue
		}
		for _, v := range []string{s, url.QueryEscape(s), url.PathEscape(s)} {
			text = strings.ReplaceAll(text, v, "(nascosto)")
		}
	}
	return text
}
