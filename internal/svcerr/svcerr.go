// Package svcerr marks the errors of the external services (TMDB, Prowlarr,
// qBittorrent) that the user can understand without the technical detail,
// and writes them in Italian.
package svcerr

import (
	"errors"
	"fmt"
)

// Kind says what is wrong with a service.
type Kind int

const (
	// Unreachable: no answer, a timeout, a server error. Temporary as far as we know.
	Unreachable Kind = iota
	// Rejected: the service refuses our token, key, credentials or address.
	Rejected
)

// Error is an error of an external service. Err keeps the technical detail
// for the log; Error() shows it, Message() does not.
type Error struct {
	Service string // "TMDB", "Prowlarr", "qBittorrent"
	Kind    Kind
	Err     error
	// Text, when set, is the sentence of Message instead of the one of Kind:
	// for a service that is down in a way the page can say better.
	Text string
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %v", e.Service, e.Err) }
func (e *Error) Unwrap() error { return e.Err }

// Message is the sentence for the user, without URLs or other detail.
func (e *Error) Message() string {
	if e.Text != "" {
		return e.Text
	}
	if e.Kind == Rejected {
		switch e.Service {
		case "TMDB":
			return "TMDB rifiuta il token: TMDB_READ_TOKEN non è valido o è scaduto."
		case "Prowlarr":
			return "Prowlarr rifiuta la chiave API: controlla PROWLARR_API_KEY."
		}
		return e.Service + " rifiuta l'accesso: controlla le credenziali e che l'indirizzo della app sia ammesso."
	}
	return e.Service + " non risponde: riprova più tardi."
}

// New wraps err as an error of a service.
func New(service string, kind Kind, err error) error {
	return &Error{Service: service, Kind: kind, Err: err}
}

// WithText wraps err as an error of a service whose Message is text, written
// in Italian by the caller, with no detail of err in it.
func WithText(service string, kind Kind, text string, err error) error {
	return &Error{Service: service, Kind: kind, Err: err, Text: text}
}

// Message returns the Italian sentence for err when it is an error of a
// service, and false otherwise.
func Message(err error) (string, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e.Message(), true
	}
	return "", false
}
