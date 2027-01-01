package cardigann

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/manuwazhere/eminenza/internal/solver"
)

// The logins of an indexer are few, on every road (message 516): a site can
// block the account of who tries too often. In any 60 minutes a search or a
// download makes at most MaxLogins of them; the user, with «Prova» or adding
// the indexer, can go on to MaxLoginsByHand, all counted together.
const (
	MaxLogins       = 3
	MaxLoginsByHand = 5
)

// loginWaits is how long the engine waits after a login that failed for a
// trouble of the site, by how many failed one after the other.
var loginWaits = []time.Duration{15 * time.Minute, time.Hour, 6 * time.Hour}

// LoginState is what is remembered of the logins of an indexer. It outlives
// the engine, and the process when Options.LoginState keeps it.
type LoginState struct {
	Logins  []time.Time `json:"logins,omitempty"`  // of the last hour
	Refused string      `json:"refused,omitempty"` // the site refused the credentials: no login until Reset
	Fails   int         `json:"fails,omitempty"`   // troubles of the site, one after the other
	Why     string      `json:"why,omitempty"`     // the last of them
	Until   time.Time   `json:"until,omitzero"`    // no login before
	// Bare is the mark (Engine.bareMark) of a login that worked and left no
	// cookie, as those by GET with a key in a header: nothing else says to
	// the next engine that the session is open.
	Bare string `json:"bare,omitempty"`
}

// Reset forgets the refusal and the wait; the logins of the last hour and
// the session without cookies stay.
func (s *LoginState) Reset() { *s = LoginState{Logins: s.Logins, Bare: s.Bare} }

// Restart is Reset from nothing: the next engine logs in again.
func (s *LoginState) Restart() { *s = LoginState{Logins: s.Logins} }

// bareMark is what a login without cookies was made with: the definition,
// the domain and the settings, as a digest with a salt of its own (never a
// value). With "" it takes a new salt, else the one of the mark given.
func (e *Engine) bareMark(mark string) string {
	salt, _, _ := strings.Cut(mark, ".")
	if mark == "" {
		salt = rand.Text()
	}
	b, err := json.Marshal([]any{e.def.ID, e.base.String(), e.config}) // the keys of a map are sorted
	if err != nil {
		return ""
	}
	m := hmac.New(sha256.New, []byte(salt))
	m.Write(b)
	return salt + "." + hex.EncodeToString(m.Sum(nil))
}

// bareSession tells whether the last login worked without leaving cookies,
// with the same settings: the session is as open as with cookies kept.
func (e *Engine) bareSession() bool {
	if e.def.Login == nil {
		return false
	}
	var mark string
	e.state(func(s *LoginState) { mark = s.Bare })
	return mark != "" && hmac.Equal([]byte(mark), []byte(e.bareMark(mark)))
}

// full says when a login is possible again, with limit logins an hour; the
// zero time is now.
func (s *LoginState) full(now time.Time, limit int) time.Time {
	s.Logins = slices.DeleteFunc(s.Logins, func(t time.Time) bool {
		return now.Sub(t) >= time.Hour || t.After(now.Add(time.Minute)) // the clock went back
	})
	if len(s.Logins) < limit {
		return time.Time{}
	}
	return s.Logins[len(s.Logins)-limit].Add(time.Hour)
}

// ByHand is an error when the user made too many logins in the last hour to
// make one more now.
func (s *LoginState) ByHand(now time.Time) error {
	if t := s.full(now, MaxLoginsByHand); !t.IsZero() {
		return s.tooMany(t)
	}
	return nil
}

func (s *LoginState) tooMany(until time.Time) error {
	msg := fmt.Sprintf("già %d login nell'ultima ora, per non far bloccare l'account", len(s.Logins))
	if s.Why != "" {
		msg += " (l'ultimo: " + s.Why + ")"
	}
	return &LoginWaitError{Message: msg, Until: until}
}

// begin counts a login that is about to start, or says why it does not.
func (s *LoginState) begin(now time.Time, limit int) error {
	if s.Refused != "" {
		return &LoginError{Message: s.Refused}
	}
	if s.Until.After(now) && s.Until.Sub(now) <= loginWaits[len(loginWaits)-1] {
		return &LoginWaitError{Message: s.Why, Until: s.Until}
	}
	if t := s.full(now, limit); !t.IsZero() {
		return s.tooMany(t)
	}
	s.Logins = append(s.Logins, now)
	s.Bare = "" // the session is not open: this login says of the new one
	return nil
}

// trouble keeps a failure of the site and gives the error with the time of
// the next login.
func (s *LoginState) trouble(now time.Time, why string) error {
	s.Fails++
	s.Why = why
	s.Until = now.Add(loginWaits[min(s.Fails, len(loginWaits))-1])
	return &LoginWaitError{Message: why, Until: s.Until}
}

// LoginWaitError is a login that did not work for a trouble of the site
// (a 403, a page of maintenance, no session after it), or one not tried
// because it is too early: the engine tries again after Until.
type LoginWaitError struct {
	Message string
	Until   time.Time
}

func (e *LoginWaitError) Error() string {
	return fmt.Sprintf("login non riuscito, per ora: %s; nuovo tentativo dopo le %s", e.Message, e.Until.Local().Format("15:04 del 02/01"))
}

// siteTrouble is an answer of the site during the login that is not a
// refusal of the credentials.
type siteTrouble struct{ msg string }

func (e *siteTrouble) Error() string { return e.msg }

type byHandKey struct{}

// ByHand marks the searches of ctx as asked by the user for the login
// itself («Prova»): they can use the logins kept for it.
func ByHand(ctx context.Context) context.Context { return context.WithValue(ctx, byHandKey{}, true) }

// memoryState is a LoginState that lives with the engine.
func memoryState() func(func(*LoginState)) {
	var mu sync.Mutex
	var s LoginState
	return func(change func(*LoginState)) {
		mu.Lock()
		defer mu.Unlock()
		change(&s)
	}
}

// guardedLogin is login within the limits of LoginState. putOff says that it
// did not start, for the wait or the most logins in an hour.
func (e *Engine) guardedLogin(ctx context.Context) (putOff bool, err error) {
	limit := MaxLogins
	if by, _ := ctx.Value(byHandKey{}).(bool); by {
		limit = MaxLoginsByHand
	}
	e.state(func(s *LoginState) { err = s.begin(e.now(), limit) })
	if err != nil {
		var wait *LoginWaitError
		return errors.As(err, &wait), err
	}
	e.failing.Store(true)
	e.loginReached = false
	err = e.login(ctx)
	var refused *LoginError
	var trouble *siteTrouble
	var op *net.OpError
	e.state(func(s *LoginState) {
		switch {
		case err == nil:
			s.Refused, s.Why, s.Until = "", "", time.Time{}
			if e.jar.empty() {
				s.Bare = e.bareMark("")
			}
		case errors.As(err, &refused):
			s.Refused = refused.Message
		case !e.loginReached && (errors.Is(err, solver.ErrChallenge) || errors.As(err, &op) && op.Op == "dial"):
			// The site never saw the credentials: not a login.
			if n := len(s.Logins); n > 0 {
				s.Logins = s.Logins[:n-1]
			}
		case errors.Is(err, context.Canceled):
			// Who asked went away: counted, no wait.
		case errors.As(err, &trouble):
			err = s.trouble(e.now(), trouble.msg)
		default:
			err = s.trouble(e.now(), err.Error())
		}
	})
	return false, err
}

// closedAgain keeps that the session of generation gen, a new login, did not
// hold. The searches and the downloads that find it at once count one trouble
// for that login, and all give its wait.
func (e *Engine) closedAgain(cause error, gen int) error {
	why := "la sessione del sito si chiude subito dopo il login"
	var se *StatusError
	if errors.As(cause, &se) {
		why = fmt.Sprintf("il sito risponde %d anche dopo un nuovo login", se.Code)
	}
	var err error
	e.failing.Store(true)
	e.state(func(s *LoginState) {
		if e.counted == gen && s.Until.After(e.now()) {
			err = &LoginWaitError{Message: s.Why, Until: s.Until}
			return
		}
		e.counted = gen
		err = s.trouble(e.now(), why)
	})
	return err
}

// worked forgets the troubles of before, once a search got its page.
func (e *Engine) worked() {
	if e.failing.CompareAndSwap(true, false) {
		e.state(func(s *LoginState) { s.Reset() })
	}
}
