package app

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/download"
	"github.com/manuwazhere/eminenza/internal/embedded"
	"github.com/manuwazhere/eminenza/internal/requests"
	"github.com/manuwazhere/eminenza/internal/svcerr"
)

// The two ways the engine is down have each a text, found through the
// service error that wraps them; any other error has none, and a closed
// engine (which ReadDownloaderStatus also answers with ErrEngineNotListening)
// keeps the usual text of the service.
func TestEngineDownMessage(t *testing.T) {
	t.Parallel()
	wrap := func(cause error) error {
		return fmt.Errorf("list torrents: %w", svcerr.New("Motore torrent", svcerr.Unreachable, fmt.Errorf("list: %w", cause)))
	}
	for _, c := range []struct {
		name string
		err  error
		want string
		ok   bool
	}{
		{"bind not there", wrap(fmt.Errorf("bind eth9: %w", embedded.ErrBindUnavailable)), EngineNotListeningText, true},
		{"not started", wrap(fmt.Errorf("%w: %w", embedded.ErrNotStarted, errors.New("port taken"))), EngineNotStartedText, true},
		{"port taken", wrap(&embedded.PortError{Port: 36001, Err: syscall.EADDRINUSE}), "Motore torrent non avviato: la porta 36001 è già occupata da un altro programma. Riprova da solo ogni mezzo minuto; se non basta, cambiala in Impostazioni e riavvia.", true},
		{"port not allowed", wrap(fmt.Errorf("%w: %w", embedded.ErrNotStarted, &embedded.PortError{Port: 80, Err: syscall.EACCES})), "Motore torrent non avviato: il sistema non permette di usare la porta 80 (sotto 1024 serve un permesso apposta). Cambiala in Impostazioni e riavvia.", true},
		{"port of the web interface", wrap(fmt.Errorf("%w: %w", embedded.ErrNotStarted, &embedded.PortError{Port: 8787, Err: embedded.ErrWebPort})), "Motore torrent non avviato: la porta 8787 è la stessa della pagina web. Cambiala in Impostazioni e riavvia.", true},
		{"no port", wrap(fmt.Errorf("%w: %w", embedded.ErrNotStarted, &embedded.PortError{Err: syscall.EADDRINUSE})), "Motore torrent non avviato: nessuna porta libera trovata. Scegline una in Impostazioni e riavvia.", true},
		{"sentinel of the app, not started", fmt.Errorf("%w: %w", ErrEngineNotListening, ErrEngineNotStarted), EngineNotStartedText, true},
		{"timeout", wrap(context.DeadlineExceeded), "", false},
		{"any error", errors.New("boom"), "", false},
		{"nil", nil, "", false},
		{"only the sentinel of listening", fmt.Errorf("%w: %w", ErrEngineNotListening, errors.New("engine closed")), "", false},
	} {
		got, ok := EngineDownMessage(c.err)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: (%q, %t), want (%q, %t)", c.name, got, ok, c.want, c.ok)
		}
	}
}

// With a real engine down, the error of ReadDownloaderStatus and that of its
// calls give the text of their cause, never the address of the bind.
func TestEngineDownMessageOfTheRealEngine(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, bind, want string }{
		{"bind not there", "nessuna-interfaccia0", EngineNotListeningText},
		{"not IPv4", "::1", EngineNotStartedText},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := embeddedConfig(t)
			cfg.TorrentBind = c.bind
			dl, closeDL, err := OpenDownloader(cfg, openStore(t))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { closeDL() })
			_, err = ReadDownloaderStatus(context.Background(), dl)
			if msg, ok := EngineDownMessage(err); !ok || msg != c.want {
				t.Errorf("status: (%q, %t), want %q (%v)", msg, ok, c.want, err)
			}
			_, err = dl.List(context.Background())
			if msg, ok := EngineDownMessage(err); !ok || msg != c.want {
				t.Errorf("List: (%q, %t), want %q (%v)", msg, ok, c.want, err)
			}
		})
	}
}

// A closed engine has no text of its own.
func TestEngineDownMessageOfAClosedEngine(t *testing.T) {
	t.Parallel()
	cfg := embeddedConfig(t)
	dl, closeDL, err := OpenDownloader(cfg, openStore(t))
	if err != nil {
		t.Fatal(err)
	}
	closeDL()
	_, err = ReadDownloaderStatus(context.Background(), dl)
	if !errors.Is(err, ErrEngineNotListening) {
		t.Fatalf("status of the closed engine = %v, want ErrEngineNotListening", err)
	}
	if msg, ok := EngineDownMessage(err); ok {
		t.Errorf("closed engine: text %q, want none", msg)
	}
}

type notAnEngine struct{ download.Downloader }

// WakeOnEngineUp with a downloader that is not the engine does nothing; with
// the engine it hands it a function that wakes the service (the engine calls
// it when it comes up: internal/embedded tests that), and the service is not
// woken while the engine is down.
func TestWakeOnEngineUp(t *testing.T) {
	var got func()
	calls := 0
	old := setOnUp
	setOnUp = func(_ *embedded.Engine, f func()) { got = f; calls++ }
	t.Cleanup(func() { setOnUp = old })

	svc := &requests.Service{}
	WakeOnEngineUp(notAnEngine{}, svc.Wake)
	WakeOnEngineUp(nil, svc.Wake)
	if calls != 0 {
		t.Fatalf("setOnUp called %d times for a downloader that is not the engine", calls)
	}

	cfg := embeddedConfig(t)
	cfg.TorrentBind = "nessuna-interfaccia0"
	dl, closeDL, err := OpenDownloader(cfg, openStore(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeDL() })
	WakeOnEngineUp(dl, svc.Wake)
	if calls != 1 || got == nil {
		t.Fatalf("setOnUp called %d times, want 1 with the function", calls)
	}
	select {
	case <-svc.Woken():
		t.Fatal("woken before the engine came back")
	default:
	}
	got() // what the engine does when its bind is back
	select {
	case <-svc.Woken():
	case <-time.After(5 * time.Second):
		t.Error("the engine coming up did not wake the service")
	}
}

// WakeOnTorrentComplete hands the engine the function that wakes the service;
// with any other downloader it does nothing. Two finishes close together
// leave one signal in the channel of the monitor.
func TestWakeOnTorrentComplete(t *testing.T) {
	var got func()
	calls := 0
	old := setOnComplete
	setOnComplete = func(_ *embedded.Engine, f func()) { got = f; calls++ }
	t.Cleanup(func() { setOnComplete = old })

	svc := &requests.Service{}
	WakeOnTorrentComplete(notAnEngine{}, svc.Wake)
	WakeOnTorrentComplete(nil, svc.Wake)
	if calls != 0 {
		t.Fatalf("setOnComplete called %d times for a downloader that is not the engine", calls)
	}

	cfg := embeddedConfig(t)
	dl, closeDL, err := OpenDownloader(cfg, openStore(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeDL() })
	WakeOnTorrentComplete(dl, svc.Wake)
	if calls != 1 || got == nil {
		t.Fatalf("setOnComplete called %d times, want 1 with the function", calls)
	}
	select {
	case <-svc.Woken():
		t.Fatal("woken before a torrent completed")
	default:
	}
	got()
	got()
	select {
	case <-svc.Woken():
	case <-time.After(5 * time.Second):
		t.Fatal("a torrent completing did not wake the service")
	}
	select {
	case <-svc.Woken():
		t.Error("two close finishes left two signals, want one")
	default:
	}
}
