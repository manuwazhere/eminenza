//go:build linux

package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/manuwazhere/eminenza/internal/app"
)

// pageSite is the server in a process of its own, from a copy of this test
// binary that a test may take away or replace.
type pageSite struct {
	t    *testing.T
	exe  string
	addr string
	data string
	log  bytes.Buffer
	cmd  *exec.Cmd
	done chan error
}

func newPageSite(t *testing.T, more ...string) *pageSite {
	t.Helper()
	dir := t.TempDir()
	s := &pageSite{t: t, exe: filepath.Join(dir, "eminenza"), data: filepath.Join(dir, "data"), done: make(chan error, 1)}
	b, err := os.ReadFile(os.Args[0])
	if err == nil {
		err = os.WriteFile(s.exe, b, 0o755)
	}
	if err != nil {
		t.Fatal(err)
	}
	port := func() string {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().String()
	}
	s.addr = port()
	_, peers, _ := net.SplitHostPort(port())
	s.cmd = exec.Command(s.exe, "serve")
	s.cmd.Env = append([]string{serveChildEnv + "=1", "HOME=" + dir, "TZ=UTC", "LISTEN_ADDR=" + s.addr, "DATA_DIR=" + s.data, "DOWNLOADER=embedded",
		"DOWNLOAD_DIR=" + filepath.Join(dir, "downloads"), "TORRENT_BIND=127.0.0.1", "TORRENT_DNS=127.0.0.1:1", "TORRENT_PORT=" + peers, "TORRENT_UPNP=false"}, more...)
	s.cmd.Stderr = &s.log
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { s.done <- s.cmd.Wait() }()
	t.Cleanup(func() { s.cmd.Process.Kill() })
	return s
}

// ended waits for the end of the process, and only then the log can be read.
func (s *pageSite) ended() (code int, log string) {
	s.t.Helper()
	select {
	case <-s.done:
	case <-time.After(30 * time.Second):
		s.t.Fatal("the process did not end")
	}
	return s.cmd.ProcessState.ExitCode(), s.log.String()
}

// fresh is a client that keeps no connection: one that is idle is closed at the stop.
var fresh = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 20 * time.Second}

func (s *pageSite) get(path string) string {
	s.t.Helper()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		resp, err := fresh.Get("http://" + s.addr + path)
		if err == nil {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			return string(b)
		}
		if time.Now().After(end) {
			s.t.Fatalf("GET %s: %v", path, err)
		}
	}
}

// ask reads the page of the restart and sends its form, as the browser does.
func (s *pageSite) ask() (status int, page string) {
	s.t.Helper()
	form := url.Values{}
	plan := s.get("/impostazioni/riavvia")
	for _, m := range regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`).FindAllStringSubmatch(plan, -1) {
		form.Set(m[1], m[2])
	}
	if len(form) != 2 {
		s.t.Fatalf("the form of the restart: %v\n%s", form, plan)
	}
	resp, err := fresh.PostForm("http://"+s.addr+"/impostazioni/riavvia", form)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (s *pageSite) boot() string { return s.get("/impostazioni/riavvia/avvio") }

// restarted waits for another start of the program.
func (s *pageSite) restarted(before string) {
	s.t.Helper()
	for end := time.Now().Add(30 * time.Second); s.boot() == before; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatal("it did not start again")
		}
	}
}

func (s *pageSite) proc(name string) string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/%s", s.cmd.Process.Pid, name))
	if err != nil {
		s.t.Fatal(err)
	}
	return string(b)
}

func (s *pageSite) files() int {
	fds, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", s.cmd.Process.Pid))
	if err != nil {
		s.t.Fatal(err)
	}
	return len(fds)
}

var reLastRestart = regexp.MustCompile(`<dt>Ultimo riavvio</dt><dd class="stnum">([^<]*)</dd>\s*<dd class="stnote">([^<]*)</dd>`)

// signals are the signals ignored, caught and blocked. A thread alone may have
// them all blocked for a moment, while the runtime starts another: blocked are
// the ones that no thread takes.
func (s *pageSite) signals() string {
	s.t.Helper()
	tasks, err := os.ReadDir(fmt.Sprintf("/proc/%d/task", s.cmd.Process.Pid))
	if err != nil {
		s.t.Fatal(err)
	}
	blocked := ^uint64(0)
	for _, task := range tasks {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%s/status", s.cmd.Process.Pid, task.Name()))
		if err != nil {
			continue // it ended meanwhile
		}
		var mask uint64
		if m := regexp.MustCompile(`(?m)^SigBlk:\s*(\w+)$`).FindSubmatch(b); m == nil {
			s.t.Fatalf("no SigBlk: %s", b)
		} else if _, err := fmt.Sscanf(string(m[1]), "%x", &mask); err != nil {
			s.t.Fatal(err)
		}
		blocked &= mask
	}
	rest := regexp.MustCompile(`(?m)^Sig(Ign|Cgt):.*$`).FindAllString(s.proc("status"), -1)
	return fmt.Sprintf("blocked %x, %s", blocked, strings.Join(rest, " "))
}

// The restart of the page with the server itself: the same process runs the
// program again, with everything of before closed (the lock, the ports, the
// files), the hours of the new start, and nothing left in its environment. A
// SIGTERM stops it as before.
func TestTheRestartFromThePage(t *testing.T) {
	s := newPageSite(t)
	first := s.boot()
	files, signals := s.files(), s.signals()
	for i := range 3 {
		before := s.boot()
		if code, page := s.ask(); code != http.StatusOK || !strings.Contains(page, `data-window="wait"`) {
			t.Fatalf("%d: %d\n%s", i, code, page)
		}
		s.restarted(before)
		page := strings.NewReplacer("\u00a0", " ").Replace(s.get("/stato"))
		if m := reLastRestart.FindStringSubmatch(page); m == nil || !regexp.MustCompile(`^ferma (meno di 0,1 s|0,\d s), pronta in `).MatchString(m[2]) {
			t.Errorf("%d: last restart: %q", i, m)
		}
		if env := s.proc("environ"); strings.Count(env, "EMINENZA_RESTARTED=") != 1 {
			t.Errorf("%d: the environment given: %q", i, env)
		}
	}
	if s.boot() == first {
		t.Error("the same start answers")
	}
	// The readings of the page may still have a connection open.
	for end := time.Now().Add(5 * time.Second); s.files() > files && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
	}
	if n := s.files(); n > files {
		t.Errorf("%d files open, %d before", n, files)
	}
	if now := s.signals(); now != signals {
		t.Errorf("signals %q, before %q", now, signals)
	}
	s.cmd.Process.Signal(syscall.SIGTERM)
	code, log := s.ended()
	if code != 0 || strings.Count(log, "restart: everything is closed, starting again") != 3 || strings.Contains(log, "msg=fatal") {
		t.Errorf("stop: %d\n%s", code, log)
	}
	if release, err := app.LockServe(s.data); err != nil {
		t.Errorf("the lock: %v", err)
	} else {
		release()
	}
}

// slow holds the close of the server: a request whose body does not end. The
// function it returns lets it go.
func (s *pageSite) slow() func() {
	s.t.Helper()
	c, err := net.Dial("tcp", s.addr)
	if err != nil {
		s.t.Fatal(err)
	}
	fmt.Fprintf(c, "POST /impostazioni HTTP/1.1\r\nHost: %s\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: 100\r\n\r\nx=", s.addr)
	time.Sleep(200 * time.Millisecond) // in its handler
	return func() { c.Close() }
}

// closing waits until the server takes no more connections.
func (s *pageSite) closing() {
	s.t.Helper()
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		c, err := net.Dial("tcp", s.addr)
		if err != nil {
			return
		}
		c.Close()
		if time.Now().After(end) {
			s.t.Fatal("it does not close")
		}
	}
}

// A stop asked while the restart closes wins: the process ends well and does
// not start again.
func TestAStopDuringTheRestartWins(t *testing.T) {
	s := newPageSite(t)
	s.boot()
	free := s.slow()
	s.ask()
	s.closing()
	s.cmd.Process.Signal(syscall.SIGTERM)
	time.Sleep(200 * time.Millisecond)
	free()
	if code, log := s.ended(); code != 0 || strings.Contains(log, "everything is closed") || !strings.Contains(log, "a stop was asked meanwhile") {
		t.Errorf("%d\n%s", code, log)
	}
}

// A close that does not end ends the process with an error: systemd starts it again.
func TestTheRestartDoesNotCloseForEver(t *testing.T) {
	s := newPageSite(t, closeLimitEnv+"=700ms")
	s.boot()
	defer s.slow()()
	s.ask()
	if code, log := s.ended(); code != 1 || !strings.Contains(log, "the close did not end in time") {
		t.Errorf("%d\n%s", code, log)
	}
}

// The program that is no longer there stops nothing; one that is there and
// cannot run ends the process with an error, everything closed; a new one in
// its place is the one that runs.
func TestTheProgramOfTheRestart(t *testing.T) {
	s := newPageSite(t)
	before := s.boot()
	if err := os.Rename(s.exe, s.exe+".prev"); err != nil {
		t.Fatal(err)
	}
	if code, page := s.ask(); code != http.StatusInternalServerError || !strings.Contains(page, "Non si è fermato niente") {
		t.Errorf("with no program: %d\n%s", code, page)
	}
	time.Sleep(200 * time.Millisecond)
	if s.boot() != before {
		t.Error("it restarted with no program")
	}

	// A new file with the same name, as a deploy does.
	b, _ := os.ReadFile(s.exe + ".prev")
	if err := os.WriteFile(s.exe, b, 0o755); err != nil {
		t.Fatal(err)
	}
	s.ask()
	s.restarted(before)
	if to, _ := os.Readlink(fmt.Sprintf("/proc/%d/exe", s.cmd.Process.Pid)); to != s.exe {
		t.Errorf("it runs %s, want %s", to, s.exe)
	}

	if err := os.Rename(s.exe, s.exe+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.exe, []byte("not a program"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.ask()
	if code, log := s.ended(); code != 1 || !strings.Contains(log, "exec format error") {
		t.Errorf("a program that does not run: %d\n%s", code, log)
	}
	if rec, _ := os.ReadFile(filepath.Join(s.data, app.RestartFile)); !strings.Contains(string(rec), `"stopped"`) {
		t.Errorf("the close was not clean: %s", rec)
	}
}
