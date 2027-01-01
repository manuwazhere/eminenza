package hls

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Serve answers for one file of a session: index.m3u8, init.mp4, 12.m4s. Who
// calls it has already checked the Host. The error has been answered already;
// it is given back because a browser hides from the page what was wrong with a
// piece, and somebody has to remember it (Text).
func (m *Manager) Serve(w http.ResponseWriter, r *http.Request, id, name string) error {
	w = Steady(w, r.Context())
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	switch number, isPiece := strings.CutSuffix(name, suffix); {
	case name == "index.m3u8":
		list, err := m.Playlist(id)
		if err != nil {
			return fail(w, r, err)
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(list))
	case name == "init.mp4":
		head, err := m.Head(r.Context(), id)
		if err != nil {
			return fail(w, r, err)
		}
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, "", time.Time{}, strings.NewReader(string(head)))
	case isPiece:
		n, err := strconv.Atoi(number)
		if err != nil {
			return fail(w, r, ErrUnknown)
		}
		f, err := m.Piece(r.Context(), id, n)
		if err != nil {
			return fail(w, r, err)
		}
		defer f.Close()
		w.Header().Set("Content-Type", "video/iso.segment")
		var piece io.ReadSeeker = f
		if first, ok := m.treat(id, n); ok {
			if piece, err = afterJump(f, first); err != nil {
				return fail(w, r, err)
			}
		}

		http.ServeContent(w, r, "", time.Time{}, piece)
	default:
		return fail(w, r, ErrUnknown)
	}
	return nil
}

func fail(w http.ResponseWriter, r *http.Request, err error) error {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, context.Canceled):
		return err // the browser changed its mind: nobody reads the answer
	case errors.Is(err, ErrUnknown):
		status = http.StatusNotFound
	case errors.As(err, new(*Refusal)), errors.Is(err, ErrClosed):
		status = http.StatusServiceUnavailable
		w.Header().Set("Retry-After", "20")
	}
	http.Error(w, Text(err), status)
	return err
}

const changedText = "È arrivata una versione nuova di questo film, o il file è stato tolto: ricarica la pagina."

// Text says an error to the person who watches.
func Text(err error) string {
	var no *Refusal
	switch {
	case errors.As(err, &no):
		return no.Text
	case errors.Is(err, ErrClosed):
		return "Eminenza si sta spegnendo."
	case errors.Is(err, ErrUnknown):
		return "Questo film non è più aperto: ricarica la pagina."
	case errors.Is(err, ErrChanged):
		return changedText
	case errors.Is(err, ErrNoIndex):
		return "In questo film non si trovano i punti in cui tagliarlo: non si può preparare per il browser."
	}
	return "Questo punto del film non si riesce a preparare."
}

// patience is how long a browser may take to accept some bytes.
const patience = time.Minute

// Steady gives w a time limit that begins again at every write, and ends the
// answer as soon as ctx does. The server of Eminenza cuts every answer after
// two minutes, which is right for a page and wrong for a film; without any
// limit a browser that vanished would keep the film open for ever; and when
// Eminenza closes it waits for who is writing.
func Steady(w http.ResponseWriter, ctx context.Context) http.ResponseWriter {
	s := &steady{ResponseWriter: w, limit: http.NewResponseController(w), ctx: ctx}
	context.AfterFunc(ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.writing {
			_ = s.limit.SetWriteDeadline(time.Unix(1, 0)) // wakes a write that waits
		}
	})
	return s
}

type steady struct {
	http.ResponseWriter
	limit *http.ResponseController
	ctx   context.Context

	mu      sync.Mutex
	writing bool // ctx also ends after the answer, when w is no longer ours
}

func (s *steady) Write(p []byte) (int, error) {
	if err := s.begin(); err != nil {
		return 0, err
	}
	defer func() {
		s.mu.Lock()
		s.writing = false
		s.mu.Unlock()
	}()
	return s.ResponseWriter.Write(p)
}

func (s *steady) begin() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	// Not every ResponseWriter has a limit to move: the ones of the tests.
	if err := s.limit.SetWriteDeadline(time.Now().Add(patience)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return fmt.Errorf("move the time limit: %w", err)
	}
	s.writing = true
	return nil
}

func (s *steady) Unwrap() http.ResponseWriter { return s.ResponseWriter }
