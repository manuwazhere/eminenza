//go:build unix

package main

import (
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
	"github.com/manuwazhere/eminenza/internal/backup"
)

// serveChildEnv makes this test binary be the server instead (TestMain).
const serveChildEnv = "EMINENZA_TEST_SERVE"

// closeLimitEnv is closeLimit for that server.
const closeLimitEnv = "EMINENZA_TEST_CLOSE_LIMIT"

// tmdbEnv is tmdbBaseURL for that server.
const tmdbEnv = "EMINENZA_TEST_TMDB"

func serveChild() {
	tmdbBaseURL = os.Getenv(tmdbEnv)
	if d, err := time.ParseDuration(os.Getenv(closeLimitEnv)); err == nil {
		closeLimit = d
	}
	if at := os.Getenv(killAtEnv); at != "" { // a kill -9 after a step of a restore
		backup.StopAt = func(step string) error {
			if step == at {
				syscall.Kill(os.Getpid(), syscall.SIGKILL)
			}
			return nil
		}
	}
	os.Exit(serve(app.Started(time.Now())))
}

// The measure of the restart with the server itself, in processes of their
// own: started, stopped well, killed, not able to start. No service is set up
// and the engine is on loopback, with nothing to reach.
func TestServeMeasuresItsRestart(t *testing.T) {
	dir := t.TempDir()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	start := func(more ...string) *exec.Cmd {
		t.Helper()
		c := exec.Command(os.Args[0])
		c.Env = append([]string{serveChildEnv + "=1", "HOME=" + dir, "TZ=UTC", "LISTEN_ADDR=" + addr, "DATA_DIR=" + filepath.Join(dir, "data"), "DOWNLOADER=embedded",
			"DOWNLOAD_DIR=" + filepath.Join(dir, "downloads"), "TORRENT_BIND=127.0.0.1", "TORRENT_DNS=127.0.0.1:1", "TORRENT_PORT=0", "TORRENT_UPNP=false", "LOG_LEVEL=warn"}, more...)
		c.Stderr = t.Output()
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Process.Kill() })
		return c
	}
	box := regexp.MustCompile(`(?s)<dt>Ultimo riavvio</dt><dd class="stnum">([^<]*)</dd>\s*<dd class="stnote">([^<]*)</dd>`)
	page := func() (value, note string) {
		t.Helper()
		for end := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			resp, err := http.Get("http://" + addr + "/stato")
			if err == nil {
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				m := box.FindStringSubmatch(string(b))
				if m == nil {
					t.Fatalf("Stato (%d) has no last restart", resp.StatusCode)
				}
				text := strings.NewReplacer("&#39;", "'", "\u00a0", " ")
				return text.Replace(m[1]), text.Replace(m[2])
			}
			if time.Now().After(end) {
				t.Fatalf("the server does not answer: %v", err)
			}
		}
	}
	stop := func(c *exec.Cmd, sig syscall.Signal) {
		t.Helper()
		if err := c.Process.Signal(sig); err != nil {
			t.Fatal(err)
		}
		if err := c.Wait(); err != nil && sig == syscall.SIGTERM {
			t.Fatalf("stop: %v", err)
		}
	}
	const secs = `(\d+,\d s|meno di 0,1 s)`
	want := func(step, value, note string) {
		t.Helper()
		v, n := page()
		if !regexp.MustCompile("^"+value+"$").MatchString(v) || !regexp.MustCompile("^"+note+"$").MatchString(n) {
			t.Errorf("%s: %q, %q, want %s, %s", step, v, n, value, note)
		}
	}

	c := start()
	want("the first start", "non si sa", "si misura dal prossimo, pronta in "+secs)
	stop(c, syscall.SIGTERM)

	time.Sleep(300 * time.Millisecond)
	c = start()
	want("after a clean stop", `\d+,\d s`, `ferma \d+,\d s, pronta in `+secs)
	stop(c, syscall.SIGKILL)

	c = start()
	want("after a kill", "non si sa", "l'ultima volta non si è chiusa bene, pronta in "+secs)
	stop(c, syscall.SIGTERM)

	// The port of the page is taken: this start never answers, and takes
	// nothing away from the next one.
	file := filepath.Join(dir, "data", app.RestartFile)
	before, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(before), `"stopped"`) {
		t.Fatalf("after a clean stop: %s, %v", before, err)
	}
	if l, err = net.Listen("tcp", addr); err != nil {
		t.Fatal(err)
	}
	if err := start().Wait(); err == nil {
		t.Fatal("it started with its port taken")
	}
	l.Close()
	if after, _ := os.ReadFile(file); string(after) != string(before) {
		t.Errorf("the start that failed left %s, want %s", after, before)
	}

	// Without the interface of the engine the page is ready and the engine is not, and it says so.
	c = start("TORRENT_BIND=nessuna0")
	want("the engine down", `\d+,\d s`, `ferma \d+,\d s, la pagina pronta in `+secs+`, il motore non è partito`)
	stop(c, syscall.SIGTERM)
}
