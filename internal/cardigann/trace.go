package cardigann

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

// Trace is what a search did, to be logged when a test search finds
// nothing. It holds no address beyond the host, no query, no header and no
// value of a field, only the shape of a value that could not be read
// (Shape): none of them can carry a key or a passkey.
type Trace struct {
	mu       sync.Mutex
	Requests []TraceRequest
	Rows     int            // rows read from the answers
	Kept     int            // rows that became a release
	Dropped  map[string]int // rows dropped, by the first field that failed ("title" when it is empty, "andmatch")
	Unread   map[string]int // rows kept without a field, by its name (mayMiss)
	// Shapes are, by field, up to maxShapes different shapes of the values
	// that failed (message 480).
	Shapes map[string][]string
}

// maxShapes is how many shapes of one field a trace keeps.
const maxShapes = 3

// maxShapeLen is how many characters of a value its shape keeps.
const maxShapeLen = 24

// Shape is the form of a value that could not be read, quoted: at most 24
// characters, every digit a 9 and every letter an a, the rest as it is
// (`"---"`, `"9 aaaa"`). Cells of numbers, but so that not even a real text
// comes out by chance.
func Shape(val string) string {
	var b strings.Builder
	n := 0
	for _, r := range val {
		if n == maxShapeLen {
			b.WriteString("…")
			break
		}
		switch {
		case unicode.IsDigit(r):
			r = '9'
		case unicode.IsLetter(r):
			r = 'a'
		}
		b.WriteRune(r)
		n++
	}
	return strconv.Quote(b.String())
}

// TraceRequest is one request: the status is 0 when no answer came.
type TraceRequest struct {
	Method string
	Host   string
	Status int
	Bytes  int
}

type traceKey struct{}

// WithTrace makes the searches run with ctx fill t.
func WithTrace(ctx context.Context, t *Trace) context.Context {
	return context.WithValue(ctx, traceKey{}, t)
}

func traceOf(ctx context.Context) *Trace {
	t, _ := ctx.Value(traceKey{}).(*Trace)
	return t
}

func (t *Trace) request(method, host string, status, n int) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.Requests = append(t.Requests, TraceRequest{Method: method, Host: host, Status: status, Bytes: n})
}

func (t *Trace) rows(read, kept int, dropped, unread map[string]int, shapes map[string][]string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.Rows += read
	t.Kept += kept
	for k, n := range dropped {
		if t.Dropped == nil {
			t.Dropped = map[string]int{}
		}
		t.Dropped[k] += n
	}
	for k, n := range unread {
		if t.Unread == nil {
			t.Unread = map[string]int{}
		}
		t.Unread[k] += n
	}
	for k, ss := range shapes {
		if t.Shapes == nil {
			t.Shapes = map[string][]string{}
		}
		for _, sh := range ss {
			if len(t.Shapes[k]) < maxShapes && !slices.Contains(t.Shapes[k], sh) {
				t.Shapes[k] = append(t.Shapes[k], sh)
			}
		}
	}
}

// String is the trace on one line: "GET host 200 1234B; rows 2 kept 0
// dropped date=1 _internal=1".
func (t *Trace) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var b strings.Builder
	for i, r := range t.Requests {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(r.Method + " " + r.Host + " " + strconv.Itoa(r.Status) + " " + strconv.Itoa(r.Bytes) + "B")
	}
	if len(t.Requests) > 0 {
		b.WriteString("; ")
	}
	b.WriteString("rows " + strconv.Itoa(t.Rows) + " kept " + strconv.Itoa(t.Kept))
	if len(t.Dropped) > 0 {
		b.WriteString(" dropped " + counts(t.Dropped))
	}
	if len(t.Unread) > 0 {
		b.WriteString(" unread " + counts(t.Unread))
	}
	if len(t.Shapes) > 0 {
		first := true
		for _, k := range slices.Sorted(maps.Keys(t.Shapes)) {
			for _, sh := range t.Shapes[k] {
				if first {
					b.WriteString(" shapes")
					first = false
				}
				b.WriteString(" " + k + "=" + sh)
			}
		}
	}
	return b.String()
}

// counts writes the counts by name, "date=1 size=3".
func counts(m map[string]int) string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		out = append(out, k+"="+strconv.Itoa(m[k]))
	}
	return strings.Join(out, " ")
}

// RowCount is how many rows of a search lacked something, by the name of the
// field: never a value.
type RowCount struct {
	Unread  map[string]int `json:"unread,omitempty"`  // kept without the field
	Dropped map[string]int `json:"dropped,omitempty"` // dropped for the field
}

// Zero reports whether every row was whole.
func (c RowCount) Zero() bool { return len(c.Unread) == 0 && len(c.Dropped) == 0 }

// String is the count for the log.
func (c RowCount) String() string {
	return strings.TrimSpace("unread " + counts(c.Unread) + "; dropped " + counts(c.Dropped))
}

// notFields are the reasons of Trace.Dropped that are not a field.
var notFields = []string{"andmatch", "not read in time", fmt.Sprintf("over %d rows", maxRows)}

// RowsRead is how many rows the searches traced have read so far.
func (t *Trace) RowsRead() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Rows
}

// RowCount is the count of the rows of the searches traced.
func (t *Trace) RowCount() RowCount {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := RowCount{Unread: maps.Clone(t.Unread), Dropped: maps.Clone(t.Dropped)}
	for _, k := range notFields {
		delete(c.Dropped, k)
	}
	return c
}
