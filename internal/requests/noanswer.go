package requests

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
)

// undoTime is how long undoing a send may take, whatever became of the context
// of the send: a stop of the service waits for it (message 626).
const undoTime = 10 * time.Second

// undoing is the context of what undoes a send. That the service is stopping, or
// the page was closed, does not end it: nobody else knows of that torrent.
func undoing(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), undoTime)
}

// noAnswer reports whether a send failed with no answer from the downloader: the
// torrent may be there. A refusal is an answer, even with the service stopping.
func noAnswer(ctx context.Context, err error) bool {
	if errors.Is(err, download.ErrRejected) || errors.Is(err, download.ErrBusy) || errors.Is(err, download.ErrFilesTaken) {
		return false
	}
	return ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

// notOfTheSend says why t is not surely the torrent of a send begun at since, ""
// when it is. When the downloader took it (answered) one added before is not of
// it, to the second of qBittorrent, and one with no date is. With no answer only
// the date tells, so any doubt leaves it: no date, the second of the send with a
// downloader that says no more than the second, complete or not known to be.
func notOfTheSend(t download.Torrent, since time.Time, answered bool) string {
	switch {
	case answered && (t.AddedAt.IsZero() || !t.AddedAt.Before(since.Truncate(time.Second))):
		return ""
	case t.AddedAt.IsZero():
		return "when it was added is not known"
	case t.AddedAt.Before(since):
		return "it was there before the send"
	case t.Checking:
		return "it is being checked"
	case t.Progress >= 1 || !t.CompletedAt.IsZero():
		return "it is complete"
	}
	return ""
}

// takeBack removes a torrent just sent, at since, that could not be recorded, or
// whose send had no answer (answered false), when it is surely of that send
// (notOfTheSend) and no grab uses any of its hashes: a search, of this process
// or of another, may have sent the same torrent meanwhile, and it is theirs now.
// No call to qBittorrent is made inside a transaction: the database has one
// connection, and a slow qBittorrent would stop every page, the monitor and
// the pace of the searches. The check is a single read made right before the
// removal, so the window left is that one call. Its files are never
// deleted: it has a few seconds of data at most, and qBittorrent may have
// put it in the folder of another torrent (the same release from another
// tracker, still active): when in doubt the files stay, partial ones to
// remove by hand.
func (s *Service) takeBack(ctx context.Context, hashes []string, since time.Time, answered bool, log *slog.Logger) {
	ctx, cancel := undoing(ctx)
	defer cancel()
	var sent download.Torrent
	var err error
	if answered {
		sent, err = getTorrent(ctx, s.Torrents, hashes...)
	} else {
		sent, err = s.waitTorrent(ctx, hashes...) // it may show a moment later
	}
	if errors.Is(err, download.ErrNoTorrent) {
		return
	}
	if err == nil {
		if why := notOfTheSend(sent, since, answered); why != "" {
			log.Warn("torrent of a send that failed is not surely of it: left in place", "reason", why, "answered", answered, "added", sent.AddedAt)
			return
		}
		var users []int64
		if users, err = s.Store.RequestsHolding(ctx, hashes...); err == nil && len(users) > 0 {
			log.Warn("torrent sent for an adoption that failed is used by a grab: left in place", "requests", users)
			return
		}
	}
	if err == nil {
		remove := s.Torrents.Delete
		if inc, ok := s.Torrents.(incompleteDeleter); ok && !answered {
			remove = inc.DeleteIncomplete // the engine looks again that it is not complete
		}
		if err = remove(ctx, sent.Hash, false); err == nil {
			log.Info("torrent sent for an adoption that failed removed, its files kept", "content_path", sent.ContentPath, "answered", answered)
			return
		}
	}
	if !errors.Is(err, download.ErrNoTorrent) {
		log.Warn("torrent sent for an adoption that failed could not be removed", "err", err)
	}
}
