package embedded

import (
	"slices"
	"sync/atomic"
)

// The data of a torrent, in and out, are allowed or disallowed in the
// library in one place, syncData, from the flags of the torrent (c, R1.5
// of the review of 15 November): whoever changes a flag (Pause, Resume, a
// missing file, a write that failed, a check again, the queue, the brake,
// the maximum ratio, an invalid torrent or one in conflict) calls it after.
// syncData runs under budgetMu and reads the flags under mu right before it
// calls the library, so the last call is always made on the last flags: a
// decision taken on flags read earlier never lands after another one. The
// only other calls are at the add, before the torrent is shown (addSpecs:
// paused, nothing in or out; queued, nothing in; to be judged, nothing
// out), which match its flags.
// The library is told every time, not only when the state changes (D1,
// message 029): Allow returns at once when it allows already, and Disallow
// with nothing asked for costs nothing.

// wantDown reports whether the data of a torrent should come in: not
// paused, no file missing nor its disk (diskHeld), not waiting in the queue
// nor held by it or by the brake, not invalid nor in conflict, not held by a check again of a
// torrent stopped. Being checked again does not matter: a check again
// changes no data (Redownload fetches). Under mu.
func (en *entry) wantDown() bool {
	return !en.paused && en.missing == "" && !en.queued && !en.queueHeld && !en.brakeHeld &&
		!en.invalid && !en.conflict && !en.checkFailed && !en.checkHeld && !en.diskHeld
}

// wantUp reports whether the data of a torrent should go out: not paused,
// no file missing, not at the maximum ratio (unless resumed there by the
// person: ignoreMax), not invalid nor in conflict, not held by a check
// again of a torrent stopped, its files on the disk judged (judging: none
// of them goes out before the judgement, not even pieces kept complete
// from an earlier run; message 075, finding 2). Under mu.
func (en *entry) wantUp() bool {
	return !en.paused && en.missing == "" && !(en.seedStopped && !en.ignoreMax) &&
		!en.invalid && !en.conflict && !en.checkFailed && !en.checkHeld && !en.judging && !en.diskHeld
}

// fetching reports whether a torrent has its data let in to fetch what it
// lacks: not paused, no file missing, not waiting in the queue, not
// complete now, not invalid nor in conflict, not held by a check again.
// The brake holds every one (R1.2 of the review of 15 November): also one
// being checked again, and one complete before that downloads again, which
// do not count for the queue. Under mu.
func (en *entry) fetching() bool {
	return en.t != nil && !en.paused && en.missing == "" && !en.queued && !en.full &&
		!en.invalid && !en.conflict && !en.checkFailed && !en.checkHeld && !en.diskHeld
}

// syncData tells the library the data the torrent should have now. why
// names the caller, for testHookBeforeLibrary. Not under mu nor budgetMu.
func (e *Engine) syncData(en *entry, why string) {
	e.budgetMu.Lock()
	defer e.budgetMu.Unlock()
	e.syncDataLocked(en, why)
}

// syncDataLocked is syncData under budgetMu (not under mu). Nothing for a
// torrent being added (no torrent of the library yet), removed, or once
// the engine is closed.
func (e *Engine) syncDataLocked(en *entry, why string) {
	e.mu.Lock()
	t := en.t
	if t == nil || e.closed || !slices.Contains(e.entries, en) {
		e.mu.Unlock()
		return
	}
	down, up := en.wantDown(), en.wantUp()
	e.mu.Unlock()
	if h := testHookBeforeLibrary.Load(); h != nil {
		(*h)(why)
	}
	if down {
		t.AllowDataDownload()
	} else {
		t.DisallowDataDownload()
	}
	if up {
		t.AllowDataUpload()
	} else {
		t.DisallowDataUpload()
	}
}

// release lets the data of a torrent through again (Resume, the end of a
// check again, Redownload), unless it waits in the queue or the brake is
// on: then the brake holds it, and gives it back when it lets go. Not under
// mu nor budgetMu.
func (e *Engine) release(en *entry, why string) {
	e.budgetMu.Lock()
	defer e.budgetMu.Unlock()
	e.mu.Lock()
	if !en.queued {
		en.queueHeld = false
		if e.braked {
			en.brakeHeld = true
		}
	}
	e.mu.Unlock()
	e.syncDataLocked(en, why)
}

// testHookBeforeLibrary runs in syncData between the decision and the calls
// to the library, with the name of the caller. Nil in production.
var testHookBeforeLibrary atomic.Pointer[func(why string)]
