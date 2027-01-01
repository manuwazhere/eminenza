package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// returnField is the field (form or query) with the page a plan was opened
// from: «Indietro» of the plan leads there. It is written by the page that
// opens the plan, never taken from the browser history.
const returnField = "ritorno"

// returnPrefixes are the pages a plan can lead back to.
var returnPrefixes = []string{"richieste", "titolo", "download", "orfani"}

// safeReturn reports whether p is an address «Indietro» may lead to: a path
// of this site relative to its root (as every link of the pages is, through
// their <base>), under one of returnPrefixes, with no scheme, host, fragment,
// dot segment or backslash.
func safeReturn(p string) bool {
	if p == "" || len(p) > 512 || strings.ContainsAny(p, "\\#\x00\r\n\t ") || strings.HasPrefix(p, "/") {
		return false
	}
	u, err := url.Parse(p)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || u.Opaque != "" || u.Path == "" {
		return false
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	if strings.Contains(u.Path, "//") || strings.Contains(u.Path, ":") {
		return false
	}
	for _, pre := range returnPrefixes {
		if u.Path == pre || strings.HasPrefix(u.Path, pre+"/") {
			return true
		}
	}
	return false
}

// returnTo is the page «Indietro» of a plan leads to: the one the request
// names in returnField when it is safe, fallback otherwise. The form must be
// parsed already when the request has one.
func returnTo(r *http.Request, fallback string) string {
	if p := r.FormValue(returnField); safeReturn(p) {
		return p
	}
	return fallback
}

// resolvePath is the address of the page of «Risolvi…» of a failed import.
func resolvePath(id, grab int64) string {
	return "richieste/" + strconv.FormatInt(id, 10) + "/import/risolvi?grab=" + strconv.FormatInt(grab, 10)
}
