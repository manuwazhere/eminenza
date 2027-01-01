// Package tmdb is a minimal client for The Movie Database (TMDB) API v3,
// authenticated with a Read Access Token (Bearer).
//
// Requests are made in Italian (it-IT) by default. The token is only ever sent
// in the Authorization header and never appears in errors.
package tmdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/manuwazhere/eminenza/internal/dnscache"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

const (
	defaultBaseURL          = "https://api.themoviedb.org/3"
	defaultLanguage         = "it-IT"
	defaultFallbackLanguage = "en-US"
	defaultRegion           = "IT"
	maxConcurrent           = 8 // requests in flight at once: well below the limits of TMDB
	defaultTimeout          = 10 * time.Second
	maxBodySize             = 8 << 20
	maxRetryAfter           = 5 * time.Second
)

var (
	// ErrNoToken is returned, without any network call, when no token is configured.
	ErrNoToken = errors.New("tmdb read access token not configured (set TMDB_READ_TOKEN)")
	// ErrUnauthorized is returned when TMDB rejects the configured token.
	ErrUnauthorized = errors.New("tmdb rejected the read access token (invalid or expired)")
	// ErrNotFound is returned when the requested resource does not exist.
	ErrNotFound = errors.New("tmdb resource not found")
)

// APIError is returned for any other unsuccessful TMDB response.
type APIError struct {
	Status  int    // HTTP status code
	Code    int    // TMDB status_code, if any
	Message string // TMDB status_message, if any
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	return fmt.Sprintf("tmdb api error: status %d: %s", e.Status, msg)
}

// Options configures a Client.
type Options struct {
	Token            string // Read Access Token; empty makes every call fail with ErrNoToken
	BaseURL          string // optional, defaults to the public TMDB API
	Language         string // optional, defaults to it-IT
	FallbackLanguage string // optional, defaults to en-US
	Region           string // optional, defaults to IT: release dates and lists where TMDB supports it

	HTTPClient *http.Client // optional; defaults to a client with a 10s timeout
}

// Client talks to TMDB. It is safe for concurrent use.
type Client struct {
	base     *url.URL
	token    string
	language string
	fallback string
	region   string
	http     *http.Client
	slots    chan struct{} // limits the requests in flight

	// wait sleeps for d or until ctx is done; tests replace it.
	wait func(ctx context.Context, d time.Duration) error
	// clock is the time of "released by now"; tests replace it.
	clock func() time.Time
}

func (c *Client) now() time.Time {
	if c.clock != nil {
		return c.clock()
	}
	return time.Now()
}

// transport is the default one, but when the DNS refuses or is mute it dials
// the last addresses TMDB had: the host and the check of the certificate stay.
func transport(lookup func(ctx context.Context, network, host string) ([]net.IP, error), times dnscache.Times) *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	// Somebody is waiting for a page: a DNS that failed is asked again soon.
	times.Retry, times.Missing = 3*time.Second, 3*time.Second
	names := dnscache.New(lookup, "ip", nil, times)
	tr.DialContext = names.DialContext(&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second})
	return tr
}

// New returns a Client. It does not contact TMDB.
func New(opts Options) (*Client, error) {
	baseURL := opts.BaseURL
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	base, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("parse tmdb url: %w", err)
	}
	if base.Scheme == "" || base.Host == "" {
		return nil, fmt.Errorf("invalid tmdb url %q", baseURL)
	}

	hc := &http.Client{Timeout: defaultTimeout, Transport: transport(net.DefaultResolver.LookupIP, dnscache.Times{})}
	if opts.HTTPClient != nil {
		hc = opts.HTTPClient
	}
	c := &Client{
		base:     base,
		token:    opts.Token,
		language: opts.Language,
		fallback: opts.FallbackLanguage,
		region:   opts.Region,
		http:     hc,
		slots:    make(chan struct{}, maxConcurrent),
		wait:     sleep,
	}
	if c.language == "" {
		c.language = defaultLanguage
	}
	if c.fallback == "" {
		c.fallback = defaultFallbackLanguage
	}
	if c.region == "" {
		c.region = defaultRegion
	}
	return c, nil
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Check verifies connectivity and the token by fetching the API configuration.
func (c *Client) Check(ctx context.Context) error {
	var out struct{}
	if err := c.get(ctx, "configuration", nil, "", &out); err != nil {
		return fmt.Errorf("check tmdb: %w", err)
	}
	return nil
}

// get performs a GET request and decodes the JSON response into out. lang
// overrides the client language when not empty. A 429 response is retried
// once if TMDB asks for a short wait.
func (c *Client) get(ctx context.Context, path string, query url.Values, lang string, out any) error {
	if c.token == "" {
		return ErrNoToken
	}
	if lang == "" {
		lang = c.language
	}
	q := url.Values{}
	for k, v := range query {
		q[k] = v
	}
	q.Set("language", lang)
	u := c.base.JoinPath(path)
	u.RawQuery = q.Encode()

	for attempt := 0; ; attempt++ {
		status, header, body, err := c.send(ctx, u.String())
		if err != nil {
			return err
		}
		if status == http.StatusTooManyRequests && attempt == 0 {
			d, ok := retryAfter(header)
			if !ok {
				return apiError(status, body)
			}
			if err := c.wait(ctx, d); err != nil {
				return fmt.Errorf("wait for tmdb rate limit: %w", err)
			}
			continue
		}
		switch {
		case status == http.StatusUnauthorized:
			return svcerr.New("TMDB", svcerr.Rejected, ErrUnauthorized)
		case status == http.StatusNotFound:
			return ErrNotFound
		case status < 200 || status > 299:
			if status >= 500 {
				return svcerr.New("TMDB", svcerr.Unreachable, apiError(status, body))
			}
			return apiError(status, body)
		}
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("decode tmdb response: %w", err)
		}
		return nil
	}
}

func (c *Client) send(ctx context.Context, rawURL string) (int, http.Header, []byte, error) {
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	case <-ctx.Done():
		return 0, nil, nil, ctx.Err()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("create tmdb request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, svcerr.New("TMDB", svcerr.Unreachable, fmt.Errorf("tmdb request: %w", err))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize+1))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("read tmdb response: %w", err)
	}
	if len(body) > maxBodySize {
		return 0, nil, nil, fmt.Errorf("tmdb response larger than %d bytes", maxBodySize)
	}
	return resp.StatusCode, resp.Header, body, nil
}

// retryAfter parses a Retry-After header in seconds. It reports false when the
// header is missing, malformed or asks for more than maxRetryAfter.
func retryAfter(h http.Header) (time.Duration, bool) {
	secs, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After")))
	if err != nil || secs < 0 {
		return 0, false
	}
	d := time.Duration(secs) * time.Second
	return d, d <= maxRetryAfter
}

func apiError(status int, body []byte) *APIError {
	var e struct {
		Code    int    `json:"status_code"`
		Message string `json:"status_message"`
	}
	_ = json.Unmarshal(body, &e) // body may not be JSON; the status is enough then
	return &APIError{Status: status, Code: e.Code, Message: e.Message}
}
