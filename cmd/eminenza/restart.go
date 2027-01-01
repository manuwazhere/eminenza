package main

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
)

// closeLimit is how long the stop of a restart may take. A stop asked by
// systemd ends anyway (TimeoutStopSec, then SIGKILL); nobody watches one that
// comes from the page, and a close that never ends would leave the app off and
// the unit «active». Past the limit the process ends with an error, and systemd
// starts it again. It is more than the longest wait there is a reason for: 10 s
// for the requests in progress, then up to 90 s for the confirmation of a link.
var closeLimit = 2 * time.Minute

// restarter is the restart asked from the Settings page: the same stop as a
// SIGTERM, and then, with everything closed, this process runs its program
// again (again). The unit needs nothing: an exit with 0 would not start again
// (Restart=on-failure), one with an error would wait for RestartSec.
type restarter struct {
	exe   string // where the program is, read at the start: replaced meanwhile, it is the new one that runs
	err   error
	limit time.Duration

	mu    sync.Mutex
	stop  context.CancelFunc // ends run as a signal does; nil: not running yet
	asked bool
	timer *time.Timer
}

func newRestarter() *restarter {
	r := &restarter{limit: closeLimit}
	r.exe, r.err = os.Executable()
	return r
}

// onStop gives the restarter the end of run.
func (r *restarter) onStop(stop context.CancelFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stop = stop
}

// Ready is why the program would not start again, before anything stops.
func (r *restarter) Ready() error {
	if r.err != nil {
		return fmt.Errorf("restart: where the program is: %w", r.err)
	}
	fi, err := os.Stat(r.exe)
	if err != nil {
		return fmt.Errorf("restart: %w", err)
	}
	if !fi.Mode().IsRegular() || fi.Mode()&0o111 == 0 {
		return fmt.Errorf("restart: %s: %w", r.exe, fs.ErrPermission)
	}
	return nil
}

// Restart begins the stop and returns at once; asked again it does nothing.
func (r *restarter) Restart() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.asked || r.stop == nil {
		return
	}
	r.asked = true
	slog.Info("restart asked from the page: closing")
	r.timer = time.AfterFunc(r.limit, func() {
		slog.Error("restart: the close did not end in time: the process ends here", "after", r.limit)
		os.Exit(1)
	})
	r.stop()
}

// again runs the program in the place of this process, with the same arguments
// and environment. It returns only when it cannot.
func (r *restarter) again() error {
	if r.err != nil {
		return fmt.Errorf("restart: where the program is: %w", r.err)
	}
	slog.Info("restart: everything is closed, starting again", "program", r.exe)
	err := syscall.Exec(r.exe, os.Args, append(os.Environ(), app.AgainEnv(time.Now())))
	return fmt.Errorf("restart: run %s: %w", r.exe, err)
}

// serve runs the server, again and again in the same process for each restart
// asked from the page, and returns the exit code. started is app.Started.
func serve(started time.Time) int {
	r := newRestarter()
	// The context of run comes first: a signal that is in term, and that the
	// restart looks at days later, has always stopped run too.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A signal of its own, besides that one: a stop asked while the restart
	// closes wins, and the program does not start again.
	term := make(chan os.Signal, 1)
	signal.Notify(term, os.Interrupt, syscall.SIGTERM)
	if err := run(ctx, started, r); err != nil {
		// Also when a restart was asked: systemd tries again in a while, as
		// for any other error. What did not close well is no error of run: it
		// starts again, and the next start says that the stop was not clean.
		slog.Error("fatal", "err", err)
		return 1
	}
	r.mu.Lock()
	asked := r.asked
	r.mu.Unlock()
	if !asked {
		return 0
	}
	// After Stop every signal that came is in term, and the next ones end the
	// process by themselves, before or after the program runs again.
	stop()
	signal.Stop(term)
	select {
	case <-term:
		slog.Info("restart: a stop was asked meanwhile, not starting again")
		return 0
	default:
	}
	slog.Error("fatal", "err", r.again())
	return 1
}
