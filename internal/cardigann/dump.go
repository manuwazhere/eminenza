package cardigann

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Dump wraps a client so that every answer is also written to dir, one
// file per request, to understand a definition that does not work
// (indexer try -dump): the request, the address of the answer after the
// redirects, the status and the headers, then the body as it came, up to
// MaxBody. The values of cookies and of the parameters that look like keys
// are hidden; the body of a request is not written.
func Dump(dir string, next Doer) Doer {
	return &dumper{dir: dir, next: next}
}

type dumper struct {
	dir  string
	next Doer

	mu sync.Mutex
	n  int
}

// readErr is a body that ends with the error of the first read.
type readErr struct{ err error }

func (r readErr) Read([]byte) (int, error) { return 0, r.err }

func (d *dumper) Do(req *http.Request) (*http.Response, error) {
	resp, err := d.next.Do(req)
	d.mu.Lock()
	d.n++
	n := d.n
	d.mu.Unlock()

	var b bytes.Buffer
	fmt.Fprintf(&b, "%s %s\n", req.Method, hideKeys(req.URL))
	if err != nil {
		fmt.Fprintf(&b, "errore: %v\n", err)
		return resp, d.write(n, req.URL.Host, b.Bytes(), err)
	}
	if resp.Request != nil && resp.Request.URL != nil && resp.Request.URL.String() != req.URL.String() {
		fmt.Fprintf(&b, "risposta da %s\n", hideKeys(resp.Request.URL))
	}
	fmt.Fprintf(&b, "%s %s\n", resp.Proto, resp.Status)
	for _, k := range slices.Sorted(maps.Keys(resp.Header)) {
		for _, v := range resp.Header[k] {
			if k == "Set-Cookie" {
				name, _, _ := strings.Cut(v, "=")
				v = name + "=(nascosto)"
			}
			fmt.Fprintf(&b, "%s: %s\n", k, v)
		}
	}
	b.WriteString("\n")
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, MaxBody+1))
	resp.Body.Close()
	b.Write(body)
	var rest io.Reader = bytes.NewReader(body)
	if rerr != nil {
		rest = io.MultiReader(rest, readErr{rerr})
	}
	resp.Body = io.NopCloser(rest)
	if werr := d.write(n, req.URL.Host, b.Bytes(), nil); werr != nil {
		return nil, werr
	}
	return resp, nil
}

// write writes the file of request n; an error of the request stays the
// error, one of the file is said with it.
func (d *dumper) write(n int, host string, data []byte, reqErr error) error {
	host = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' {
			return r
		}
		return '_'
	}, host)
	name := filepath.Join(d.dir, fmt.Sprintf("%03d-%s.txt", n, host))
	werr := os.WriteFile(name, data, 0o600)
	switch {
	case werr != nil && reqErr != nil:
		return fmt.Errorf("%w (and the answer not dumped: %v)", reqErr, werr)
	case werr != nil:
		return fmt.Errorf("dump: %w", werr)
	}
	return reqErr
}

// hideKeys gives an address without its user and with the values of the
// parameters whose name looks like a key hidden.
func hideKeys(u *url.URL) string {
	c := *u
	c.User = nil
	if c.RawQuery == "" {
		return c.String()
	}
	parts := strings.Split(c.RawQuery, "&")
	for i, p := range parts {
		name, _, ok := strings.Cut(p, "=")
		n, _ := url.QueryUnescape(name)
		n = strings.ToLower(n)
		if ok && (strings.Contains(n, "key") || strings.Contains(n, "pass") || strings.Contains(n, "token") ||
			strings.Contains(n, "secret") || strings.Contains(n, "auth") || n == "sid" || n == "uid") {
			parts[i] = name + "=(nascosto)"
		}
	}
	c.RawQuery = strings.Join(parts, "&")
	return c.String()
}
