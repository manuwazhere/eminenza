package heapdump

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"
)

type held struct {
	pad  [200]byte
	name string
}

var global *held

// heldByGlobal and heldByTimer return only the address: no pointer to the
// objects stays in the test's frames.
//
//go:noinline
func heldByGlobal() uint64 {
	x := &held{name: "global"}
	global = x
	return uint64(uintptr(unsafe.Pointer(x)))
}

//go:noinline
func heldByTimer() (uint64, *time.Timer) {
	x := &held{name: "timer"}
	tm := time.AfterFunc(time.Hour, func() { global.name = x.name })
	return uint64(uintptr(unsafe.Pointer(x))), tm
}

func TestAnalyzeFindsTheHolders(t *testing.T) {
	ga := heldByGlobal()
	ta, tm := heldByTimer()
	defer tm.Stop()
	tm = nil // only the runtime's timer heap holds the timer now
	runtime.GC()
	path := filepath.Join(t.TempDir(), "dump")
	if err := Write(path, []Target{{Addr: ga, Label: "by a global"}, {Addr: ta, Label: "by a timer"}}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Analyze(path, &out, 4); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	t.Log(s)
	byGlobal, byTimer, _ := strings.Cut(s, "by a timer (")
	// go test runs a binary without the symbol table: the global is named
	// only in a binary of go build (go test -c too).
	if !strings.Contains(byGlobal, "root: global") || !strings.Contains(byGlobal, "(bss)") {
		t.Errorf("the global holder is not found:\n%s", byGlobal)
	}
	if strings.Contains(byGlobal, "global at 0x") {
		t.Log("the binary has no symbol table: globals by address")
	}
	// The closure given to AfterFunc, which captured the object.
	if !strings.Contains(byTimer, "heapdump.heldByTimer.func1") {
		t.Errorf("the timer's closure is not named:\n%s", byTimer)
	}
}

// A dump cut short (a full disk) gives an error.
func TestAnalyzeTruncated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dump")
	if err := Write(path, []Target{{Addr: heldByGlobal(), Label: "by a global"}}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, fi.Size()/2); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Analyze(path, &out, 4); err == nil {
		t.Errorf("no error on a truncated dump:\n%s", out.String())
	}
}
