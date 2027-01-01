// Package qbt is a minimal client for the qBittorrent WebUI API v2.
//
// The client is bound to a single category: every torrent it adds gets that
// category, and listings only ever return torrents in it. Torrents in other
// categories are never touched.
package qbt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

const (
	defaultTimeout = 10 * time.Second
	maxBodySize    = 32 << 20
)

// ErrLoginFailed is returned when qBittorrent rejects the configured credentials.
var ErrLoginFailed = errors.New("qbittorrent login failed")

// ErrForbidden is returned when qBittorrent denies access and no credentials
// are configured to log in with.
var ErrForbidden = errors.New("qbittorrent denied access (is this host whitelisted in the WebUI settings?)")

// Options configures a Client.
type Options struct {
	URL      string // base WebUI URL, e.g. http://127.0.0.1:8080
	User     string // empty disables authentication
	Pass     string
	Category string // the only category the client manages
	SavePath string // optional save path for the category and added torrents

	HTTPClient *http.Client // optional; its Jar is replaced with a fresh cookie jar
}

// Client talks to qBittorrent. It is safe for concurrent use.
type Client struct {
	base     *url.URL
	origin   string
	user     string
	pass     string
	category string
	savePath string
	http     *http.Client

	loginMu sync.Mutex
}

// New returns a Client. It does not contact qBittorrent.
func New(opts Options) (*Client, error) {
	base, err := url.Parse(strings.TrimRight(opts.URL, "/"))
	if err != nil {
		return nil, fmt.Errorf("parse qbittorrent url: %w", err)
	}
	if base.Scheme == "" || base.Host == "" {
		return nil, fmt.Errorf("invalid qbittorrent url %q", opts.URL)
	}
	if opts.Category == "" {
		return nil, errors.New("qbittorrent category must not be empty")
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, fmt.Errorf("create cookie jar: %w", err)
	}
	hc := &http.Client{Timeout: defaultTimeout}
	if opts.HTTPClient != nil {
		c := *opts.HTTPClient
		hc = &c
	}
	hc.Jar = jar

	return &Client{
		base:     base,
		origin:   base.Scheme + "://" + base.Host,
		user:     opts.User,
		pass:     opts.Pass,
		category: opts.Category,
		savePath: opts.SavePath,
		http:     hc,
	}, nil
}

// Category returns the category managed by the client.
func (c *Client) Category() string { return c.category }

// Login authenticates with the configured credentials. It is a no-op when
// authentication is disabled. Other methods log in automatically when needed.
func (c *Client) Login(ctx context.Context) error {
	if c.user == "" {
		return nil
	}
	c.loginMu.Lock()
	defer c.loginMu.Unlock()

	form := url.Values{"username": {c.user}, "password": {c.pass}}
	req, err := c.newRequest(ctx, http.MethodPost, "auth/login",
		strings.NewReader(form.Encode()), "application/x-www-form-urlencoded")
	if err != nil {
		return err
	}
	status, body, err := c.send(req)
	if err != nil {
		return fmt.Errorf("qbittorrent login: %w", err)
	}
	switch {
	case status == http.StatusForbidden:
		return svcerr.New("qBittorrent", svcerr.Rejected, fmt.Errorf("%w: IP temporarily banned after too many failed attempts", ErrLoginFailed))
	case status == http.StatusUnauthorized, strings.TrimSpace(string(body)) == "Fails.":
		return svcerr.New("qBittorrent", svcerr.Rejected, fmt.Errorf("%w: wrong username or password", ErrLoginFailed))
	case status < 200 || status > 299:
		return fmt.Errorf("qbittorrent login: unexpected status %d", status)
	}
	return nil
}

// Version returns the qBittorrent application version (e.g. "v5.0.4").
func (c *Client) Version(ctx context.Context) (string, error) {
	body, err := c.do(ctx, http.MethodGet, "app/version", nil, nil)
	if err != nil {
		return "", fmt.Errorf("get qbittorrent version: %w", err)
	}
	return strings.TrimSpace(string(body)), nil
}

// CategoryResult describes what EnsureCategory did.
type CategoryResult int

const (
	CategoryUnchanged CategoryResult = iota
	CategoryCreated
	CategoryUpdated
)

func (r CategoryResult) String() string {
	switch r {
	case CategoryCreated:
		return "created"
	case CategoryUpdated:
		return "updated"
	}
	return "unchanged"
}

type category struct {
	Name     string `json:"name"`
	SavePath string `json:"savePath"`
}

// EnsureCategory creates the managed category if it does not exist. When a
// save path is configured, it is set on the category, updating an existing
// category whose save path differs.
func (c *Client) EnsureCategory(ctx context.Context) (CategoryResult, error) {
	body, err := c.do(ctx, http.MethodGet, "torrents/categories", nil, nil)
	if err != nil {
		return CategoryUnchanged, fmt.Errorf("list qbittorrent categories: %w", err)
	}
	var cats map[string]category
	if err := json.Unmarshal(body, &cats); err != nil {
		return CategoryUnchanged, fmt.Errorf("decode qbittorrent categories: %w", err)
	}

	form := url.Values{"category": {c.category}, "savePath": {c.savePath}}
	existing, ok := cats[c.category]
	switch {
	case !ok:
		if _, err := c.do(ctx, http.MethodPost, "torrents/createCategory", nil, form); err != nil {
			return CategoryUnchanged, fmt.Errorf("create qbittorrent category %q: %w", c.category, err)
		}
		return CategoryCreated, nil
	case c.savePath != "" && existing.SavePath != c.savePath:
		if _, err := c.do(ctx, http.MethodPost, "torrents/editCategory", nil, form); err != nil {
			return CategoryUnchanged, fmt.Errorf("update qbittorrent category %q: %w", c.category, err)
		}
		return CategoryUpdated, nil
	}
	return CategoryUnchanged, nil
}

// TorrentFile is the content of a .torrent file to upload.
type TorrentFile struct {
	Name string // file name shown to qBittorrent; "release.torrent" when empty
	Data []byte
}

// AddOptions describes torrents to add.
type AddOptions struct {
	URLs   []string      // magnet links or http(s) URLs of .torrent files
	Files  []TorrentFile // .torrent files uploaded with the request
	Paused bool
}

// Add adds torrents to qBittorrent in the managed category. The category is
// always set by the client and cannot be overridden.
func (c *Client) Add(ctx context.Context, opts AddOptions) error {
	if len(opts.URLs) == 0 && len(opts.Files) == 0 {
		return errors.New("add torrent: no urls or files")
	}
	for _, u := range opts.URLs {
		if strings.ContainsAny(u, "\r\n") || strings.TrimSpace(u) == "" {
			return fmt.Errorf("add torrent: invalid url %q", u)
		}
	}
	for _, f := range opts.Files {
		if len(f.Data) == 0 {
			return fmt.Errorf("add torrent: empty file %q", f.Name)
		}
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fields := [][2]string{{"category", c.category}}
	if len(opts.URLs) > 0 {
		fields = append(fields, [2]string{"urls", strings.Join(opts.URLs, "\n")})
	}
	if c.savePath != "" {
		fields = append(fields, [2]string{"savepath", c.savePath})
	}
	if opts.Paused {
		// qBittorrent 5.x uses "stopped"; "paused" is kept for 4.x.
		fields = append(fields, [2]string{"stopped", "true"}, [2]string{"paused", "true"})
	}
	for _, f := range fields {
		if err := mw.WriteField(f[0], f[1]); err != nil {
			return fmt.Errorf("add torrent: build form: %w", err)
		}
	}
	for _, f := range opts.Files {
		name := f.Name
		if name == "" {
			name = "release.torrent"
		}
		part, err := mw.CreateFormFile("torrents", name)
		if err == nil {
			_, err = part.Write(f.Data)
		}
		if err != nil {
			return fmt.Errorf("add torrent: build form: %w", err)
		}
	}
	if err := mw.Close(); err != nil {
		return fmt.Errorf("add torrent: build form: %w", err)
	}

	body, err := c.doRaw(ctx, http.MethodPost, "torrents/add", buf.Bytes(), mw.FormDataContentType())
	// qBittorrent 5.x answers 409 Conflict when no torrent was added (a
	// torrent already there, checked on 5.2.3) and 415 Unsupported Media
	// Type for a .torrent that is not valid (in its API): what 4.x says with
	// "Fails.".
	var se *statusError
	if errors.As(err, &se) && (se.code == http.StatusConflict || se.code == http.StatusUnsupportedMediaType) {
		return fmt.Errorf("add torrent: %w: %w", err, download.ErrRejected)
	}
	if err != nil {
		return fmt.Errorf("add torrent: %w", err)
	}
	if err := checkAddResponse(body); err != nil {
		return fmt.Errorf("add torrent: %w", err)
	}
	return nil
}

// checkAddResponse handles both the plain-text ("Ok."/"Fails.") and the JSON
// responses that different qBittorrent versions return.
func checkAddResponse(body []byte) error {
	text := strings.TrimSpace(string(body))
	if text == "Fails." {
		return download.ErrRejected
	}
	if strings.HasPrefix(text, "{") {
		var r struct {
			Success int `json:"success_count"`
			Pending int `json:"pending_count"`
			Failure int `json:"failure_count"`
		}
		if err := json.Unmarshal(body, &r); err == nil && r.Failure > 0 && r.Success == 0 && r.Pending == 0 {
			return download.ErrRejected
		}
	}
	return nil
}

// Torrent is a torrent as reported by torrents/info.
type Torrent struct {
	Hash         string  `json:"hash"`
	InfoHashV1   string  `json:"infohash_v1"` // qBittorrent 4.4+; empty for a v2-only torrent
	InfoHashV2   string  `json:"infohash_v2"` // qBittorrent 4.4+; empty for a v1-only torrent
	Name         string  `json:"name"`
	Category     string  `json:"category"`
	Tags         string  `json:"tags"`
	State        string  `json:"state"`
	Progress     float64 `json:"progress"`
	Size         int64   `json:"size"`
	AmountLeft   int64   `json:"amount_left"`
	DLSpeed      int64   `json:"dlspeed"`
	ETA          int64   `json:"eta"`
	SavePath     string  `json:"save_path"`
	ContentPath  string  `json:"content_path"`
	AddedOn      int64   `json:"added_on"`
	CompletionOn int64   `json:"completion_on"`
	LastActivity int64   `json:"last_activity"` // last time data was sent or received, Unix seconds
	Availability float64 `json:"availability"`  // distributed copies among peers; below 1 some pieces are nowhere; -1 unknown
	NumSeeds     int     `json:"num_seeds"`     // connected seeds
}

// IDs lists every identifier of the torrent, lower-case: the hash qBittorrent
// lists it under, the v1 and v2 info hashes when it tells them, and the v2
// hash cut to 40 digits. A hybrid torrent is listed under its v2 hash cut to
// 40 digits by some versions, so its v1 hash alone would never match the list:
// two torrents are the same when any identifier is the same.
func (t Torrent) IDs() []string {
	return t.Neutral().IDs()
}

// Has reports whether any of the identifiers is one of the torrent's. An
// identifier of 64 digits (v2) also matches by its first 40.
func (t Torrent) Has(ids ...string) bool {
	return t.Neutral().Has(ids...)
}

// List returns the torrents in the managed category only.
func (c *Client) List(ctx context.Context) ([]Torrent, error) {
	q := url.Values{"category": {c.category}}
	body, err := c.do(ctx, http.MethodGet, "torrents/info", q, nil)
	if err != nil {
		return nil, fmt.Errorf("list torrents: %w", err)
	}
	var all []Torrent
	if err := json.Unmarshal(body, &all); err != nil {
		return nil, fmt.Errorf("decode torrent list: %w", err)
	}
	// Defensive filter: never expose torrents from other categories, even if
	// the server ignored the category parameter.
	out := make([]Torrent, 0, len(all))
	for _, t := range all {
		if t.Category == c.category {
			out = append(out, t)
		}
	}
	return out, nil
}

// Get returns the torrent with the given info hash. A torrent in another
// category gives download.ErrNotOurs (and is not returned); a missing one download.ErrNoTorrent.
func (c *Client) Get(ctx context.Context, hash string) (Torrent, error) {
	if !download.ValidHash(hash) {
		return Torrent{}, fmt.Errorf("invalid info hash %q", hash)
	}
	body, err := c.do(ctx, http.MethodGet, "torrents/info", url.Values{"hashes": {hash}}, nil)
	if err != nil {
		return Torrent{}, fmt.Errorf("get torrent %s: %w", hash, err)
	}
	var all []Torrent
	if err := json.Unmarshal(body, &all); err != nil {
		return Torrent{}, fmt.Errorf("decode torrent %s: %w", hash, err)
	}
	if t, ok := c.pick(all, hash); ok {
		if err := c.ours(t, hash); err != nil {
			return Torrent{}, err
		}
		return t, nil
	}
	// qBittorrent filters by the hash it lists the torrent under: a hybrid
	// torrent asked for by its v1 hash (or its full v2 one) is not found
	// that way. Look through the whole list for any of its identifiers.
	body, err = c.do(ctx, http.MethodGet, "torrents/info", nil, nil)
	if err != nil {
		return Torrent{}, fmt.Errorf("get torrent %s: %w", hash, err)
	}
	all = nil
	if err := json.Unmarshal(body, &all); err != nil {
		return Torrent{}, fmt.Errorf("decode torrent %s: %w", hash, err)
	}
	if t, ok := c.pick(all, hash); ok {
		if err := c.ours(t, hash); err != nil {
			return Torrent{}, err
		}
		return t, nil
	}
	return Torrent{}, fmt.Errorf("torrent %s: %w", hash, download.ErrNoTorrent)
}

// pick finds the torrent that has the identifier.
func (c *Client) pick(all []Torrent, id string) (Torrent, bool) {
	for _, t := range all {
		if t.Has(id) {
			return t, true
		}
	}
	return Torrent{}, false
}

// ours returns download.ErrNotOurs for a torrent outside the managed category.
func (c *Client) ours(t Torrent, id string) error {
	if t.Category != c.category {
		return fmt.Errorf("torrent %s (category %q): %w", id, t.Category, download.ErrNotOurs)
	}
	return nil
}

// Delete removes a torrent from qBittorrent, and its files with deleteFiles.
// It first checks that the torrent is in the managed category: any other
// torrent gives download.ErrNotOurs and nothing is sent.
func (c *Client) Delete(ctx context.Context, hash string, deleteFiles bool) error {
	t, err := c.Get(ctx, hash)
	if err != nil {
		return fmt.Errorf("delete torrent: %w", err)
	}
	form := url.Values{"hashes": {t.Hash}, "deleteFiles": {fmt.Sprint(deleteFiles)}}
	if _, err := c.do(ctx, http.MethodPost, "torrents/delete", nil, form); err != nil {
		return fmt.Errorf("delete torrent %s: %w", hash, err)
	}
	return nil
}

// File is a file of a torrent as reported by torrents/files.
type File struct {
	Name     string  `json:"name"` // relative to the torrent's save path
	Size     int64   `json:"size"`
	Progress float64 `json:"progress"`
	Priority int     `json:"priority"` // 0 = not downloaded
}

// Files returns the files of a torrent in the managed category; any other
// torrent gives download.ErrNotOurs.
func (c *Client) Files(ctx context.Context, hash string) ([]File, error) {
	t, err := c.Get(ctx, hash)
	if err != nil {
		return nil, fmt.Errorf("torrent files: %w", err)
	}
	body, err := c.do(ctx, http.MethodGet, "torrents/files", url.Values{"hash": {t.Hash}}, nil)
	if err != nil {
		return nil, fmt.Errorf("torrent files %s: %w", hash, err)
	}
	var files []File
	if err := json.Unmarshal(body, &files); err != nil {
		return nil, fmt.Errorf("decode torrent files %s: %w", hash, err)
	}
	return files, nil
}

// do sends a request with optional query parameters and url-encoded form.
func (c *Client) do(ctx context.Context, method, endpoint string, query, form url.Values) ([]byte, error) {
	if query != nil {
		endpoint += "?" + query.Encode()
	}
	var payload []byte
	contentType := ""
	if form != nil {
		payload = []byte(form.Encode())
		contentType = "application/x-www-form-urlencoded"
	}
	return c.doRaw(ctx, method, endpoint, payload, contentType)
}

// doRaw sends a request, logging in and retrying once if the session is
// missing or expired.
func (c *Client) doRaw(ctx context.Context, method, endpoint string, payload []byte, contentType string) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		var r io.Reader
		if payload != nil {
			r = bytes.NewReader(payload)
		}
		req, err := c.newRequest(ctx, method, endpoint, r, contentType)
		if err != nil {
			return nil, err
		}
		status, body, err := c.send(req)
		if err != nil {
			return nil, err
		}

		if status == http.StatusForbidden || status == http.StatusUnauthorized {
			if c.user == "" {
				return nil, svcerr.New("qBittorrent", svcerr.Rejected, ErrForbidden)
			}
			if attempt > 0 {
				return nil, fmt.Errorf("%s: access denied after login (status %d)", endpoint, status)
			}
			if err := c.Login(ctx); err != nil {
				return nil, err
			}
			continue
		}
		if status < 200 || status > 299 {
			return nil, &statusError{endpoint: endpoint, code: status, body: truncate(body)}
		}
		return body, nil
	}
}

// statusError is an answer of qBittorrent with a status it was not asked
// for.
type statusError struct {
	endpoint string
	code     int
	body     string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("%s: unexpected status %d: %s", e.endpoint, e.code, e.body)
}

func (c *Client) newRequest(ctx context.Context, method, endpoint string, body io.Reader, contentType string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base.String()+"/api/v2/"+endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("build request %s: %w", endpoint, err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	// qBittorrent's CSRF protection checks that Referer/Origin match the host.
	req.Header.Set("Referer", c.origin+"/")
	req.Header.Set("Origin", c.origin)
	return req, nil
}

func (c *Client) send(req *http.Request) (int, []byte, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, svcerr.New("qBittorrent", svcerr.Unreachable, fmt.Errorf("request %s: %w", req.URL.Path, err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize))
	if err != nil {
		return 0, nil, fmt.Errorf("read response %s: %w", req.URL.Path, err)
	}
	return resp.StatusCode, body, nil
}

func truncate(b []byte) string {
	const n = 200
	s := strings.TrimSpace(string(b))
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
