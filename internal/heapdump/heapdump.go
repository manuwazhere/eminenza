// Package heapdump finds who keeps an object alive: Write takes a heap
// dump of the process (runtime/debug.WriteHeapDump) with the addresses of
// the objects to explain, and Analyze reads it, from another process, and
// prints the paths from the roots (globals, goroutine frames, finalizers)
// to each of them. A diagnosis of the spike; nothing of the app uses it.
//
// The dump has no types: an object on a path is described by its size, the
// symbols its words point to (functions of closures, type descriptors,
// itabs) and, when the process ran with runtime.MemProfileRate = 1, the
// stack that allocated it.
package heapdump

import (
	"bufio"
	"cmp"
	"debug/elf"
	"debug/macho"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Target is an object to explain, by its address in the dumped process.
type Target struct {
	Addr  uint64 `json:"addr"`
	Label string `json:"label"`
}

// meta is written next to the dump (path + ".json"): the binary, to read
// its symbols, and the address of a function in the dumped process, for the
// shift of a position-independent binary.
type meta struct {
	Bin     string   `json:"bin"`
	RefName string   `json:"refName"`
	RefAddr uint64   `json:"refAddr"`
	Targets []Target `json:"targets"`
}

const refName = "runtime.GC"

// Write dumps the heap of this process to path and the targets to
// path+".json". The caller collects first (runtime.GC) and holds no pointer
// to the targets: a pointer in its frame would be a path of its own.
func Write(path string, targets []Target) error {
	bin, err := os.Executable()
	if err != nil {
		return fmt.Errorf("heap dump: %w", err)
	}
	m := meta{Bin: bin, RefName: refName, RefAddr: uint64(reflect.ValueOf(runtime.GC).Pointer()), Targets: targets}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("heap dump: %w", err)
	}
	if err := os.WriteFile(path+".json", b, 0o644); err != nil {
		return fmt.Errorf("heap dump: %w", err)
	}
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("heap dump: %w", err)
	}
	debug.WriteHeapDump(f.Fd())
	if err := f.Close(); err != nil {
		return fmt.Errorf("heap dump: %w", err)
	}
	return nil
}

// The records of the dump (runtime/heapdump.go, "go1.7 heap dump").
const (
	tagEOF             = 0
	tagObject          = 1
	tagOtherRoot       = 2
	tagType            = 3
	tagGoroutine       = 4
	tagStackFrame      = 5
	tagParams          = 6
	tagFinalizer       = 7
	tagItab            = 8
	tagOSThread        = 9
	tagMemStats        = 10
	tagQueuedFinalizer = 11
	tagData            = 12
	tagBSS             = 13
	tagDefer           = 14
	tagPanic           = 15
	tagMemProf         = 16
	tagAllocSample     = 17

	fieldKindEol = 0
)

const header = "go1.7 heap dump\n"

// reader reads the dump; the first error stops it (every read after it
// gives zero) and the loops check it after each record.
type reader struct {
	r   *bufio.Reader
	buf []byte
	err error
}

func (r *reader) int() uint64 {
	if r.err != nil {
		return 0
	}
	v, err := binary.ReadUvarint(r.r)
	if err != nil {
		r.err = err
		return 0
	}
	return v
}

// bytes reads a length and that many bytes, into a buffer reused by the
// next call.
func (r *reader) bytes() []byte {
	n := r.int()
	if r.err != nil {
		return nil
	}
	if n > 1<<32 {
		r.err = fmt.Errorf("a record of %d bytes", n)
		return nil
	}
	if uint64(cap(r.buf)) < n {
		r.buf = make([]byte, n)
	}
	r.buf = r.buf[:n]
	if _, err := io.ReadFull(r.r, r.buf); err != nil {
		r.err = err
		return nil
	}
	return r.buf
}

func (r *reader) str() string { return string(r.bytes()) }

// fields reads the offsets of the pointer fields, up to the end mark.
func (r *reader) fields(dst []uint32) []uint32 {
	for {
		k := r.int()
		if k == fieldKindEol || r.err != nil {
			return dst
		}
		dst = append(dst, uint32(r.int()))
	}
}

// A root edge: a pointer held outside the heap.
type root struct {
	kind  byte   // 'd' data, 'b' bss, 'f' frame, 'z' finalizer, 'o' other, 'r' defer
	where uint64 // address of the word (data, bss, frame)
	frame int32  // index in frames, for 'f'
	label string // for 'z', 'o', 'r'
	to    uint64
}

type frame struct {
	goid   uint64
	wait   string
	name   string
	depth  uint64
	system bool
}

type graph struct {
	addrs   []uint64 // objects, sorted by address
	sizes   []uint32
	edgeLo  []uint32 // edges of object i: edges[edgeLo[i]:edgeHi[i]]
	edgeHi  []uint32
	edges   []uint64
	fieldAt []uint32 // offset in the object of each edge
	roots   []root
	frames  []frame
	dataLo  uint64 // start of the data segment of the dumped process
	bssLo   uint64
}

type rawObj struct {
	addr   uint64
	size   uint32
	lo, hi uint32
}

// read builds the graph of the dump: objects with their pointers, and the
// roots.
func read(path string) (*graph, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := &reader{r: bufio.NewReaderSize(f, 1<<20)}
	h := make([]byte, len(header))
	if _, err := io.ReadFull(r.r, h); err != nil || string(h) != header {
		return nil, fmt.Errorf("heap dump %s: not a %q", path, strings.TrimSpace(header))
	}
	g := &graph{}
	var objs []rawObj
	var fieldBuf []uint32
	var g0 struct {
		goid   uint64
		wait   string
		system bool
	}
	word := func(b []byte, off uint32) uint64 {
		if int(off)+8 > len(b) {
			return 0
		}
		return binary.LittleEndian.Uint64(b[off:])
	}
	for {
		tag := r.int()
		if r.err != nil {
			return nil, fmt.Errorf("heap dump %s: %w", path, r.err)
		}
		switch tag {
		case tagEOF:
			g.build(objs)
			return g, nil
		case tagObject:
			addr := r.int()
			b := r.bytes()
			fieldBuf = r.fields(fieldBuf[:0])
			o := rawObj{addr: addr, size: uint32(len(b)), lo: uint32(len(g.edges))}
			for _, off := range fieldBuf {
				if v := word(b, off); v != 0 {
					g.edges = append(g.edges, v)
					g.fieldAt = append(g.fieldAt, off)
				}
			}
			o.hi = uint32(len(g.edges))
			objs = append(objs, o)
		case tagOtherRoot:
			label := r.str()
			g.roots = append(g.roots, root{kind: 'o', label: label, to: r.int()})
		case tagType:
			r.int()
			r.int()
			r.str()
			r.int()
		case tagGoroutine:
			r.int()
			r.int()
			g0.goid = r.int()
			r.int()
			r.int()
			g0.system = r.int() != 0
			r.int()
			r.int()
			g0.wait = r.str()
			for range 4 {
				r.int()
			}
		case tagStackFrame:
			sp := r.int()
			depth := r.int()
			r.int()
			b := slices.Clone(r.bytes())
			r.int()
			r.int()
			r.int()
			name := r.str()
			fieldBuf = r.fields(fieldBuf[:0])
			g.frames = append(g.frames, frame{goid: g0.goid, wait: g0.wait, name: name, depth: depth, system: g0.system})
			fi := int32(len(g.frames) - 1)
			for _, off := range fieldBuf {
				if v := word(b, off); v != 0 {
					g.roots = append(g.roots, root{kind: 'f', where: sp + uint64(off), frame: fi, to: v})
				}
			}
		case tagParams:
			r.int()
			if ps := r.int(); ps != 8 {
				return nil, fmt.Errorf("heap dump %s: pointers of %d bytes", path, ps)
			}
			r.int()
			r.int()
			r.str()
			r.str()
			r.int()
		case tagFinalizer, tagQueuedFinalizer:
			obj := r.int()
			fn := r.int()
			r.int()
			r.int()
			r.int()
			// The object of a finalizer is not a root, what it points to is,
			// and so is the function.
			g.roots = append(g.roots, root{kind: 'z', label: fmt.Sprintf("finalizer of 0x%x", obj), to: fn})
			g.roots = append(g.roots, root{kind: 'z', label: fmt.Sprintf("object 0x%x with a finalizer", obj), to: obj | 1<<63})
		case tagItab:
			r.int()
			r.int()
		case tagOSThread:
			r.int()
			r.int()
			r.int()
		case tagMemStats:
			for range 24 + 256 + 1 {
				r.int()
			}
		case tagData, tagBSS:
			base := r.int()
			b := slices.Clone(r.bytes())
			fieldBuf = r.fields(fieldBuf[:0])
			kind := byte('d')
			if tag == tagBSS {
				kind = 'b'
				g.bssLo = base
			} else {
				g.dataLo = base
			}
			for _, off := range fieldBuf {
				if v := word(b, off); v != 0 {
					g.roots = append(g.roots, root{kind: kind, where: base + uint64(off), to: v})
				}
			}
		case tagDefer:
			r.int()
			gp := r.int()
			r.int()
			r.int()
			fn := r.int()
			r.int()
			r.int()
			g.roots = append(g.roots, root{kind: 'r', label: fmt.Sprintf("defer of goroutine at 0x%x", gp), to: fn})
		case tagPanic:
			for range 6 {
				r.int()
			}
		case tagMemProf:
			r.int()
			r.int()
			n := r.int()
			for i := uint64(0); i < n && r.err == nil; i++ {
				r.bytes()
				r.bytes()
				r.int()
			}
			r.int()
			r.int()
		case tagAllocSample:
			r.int()
			r.int()
		default:
			return nil, fmt.Errorf("heap dump %s: unknown record %d", path, tag)
		}
	}
}

func (g *graph) build(objs []rawObj) {
	slices.SortFunc(objs, func(a, b rawObj) int { return cmp.Compare(a.addr, b.addr) })
	g.addrs = make([]uint64, len(objs))
	g.sizes = make([]uint32, len(objs))
	g.edgeLo = make([]uint32, len(objs))
	g.edgeHi = make([]uint32, len(objs))
	for i, o := range objs {
		g.addrs[i], g.sizes[i], g.edgeLo[i], g.edgeHi[i] = o.addr, o.size, o.lo, o.hi
	}
}

// find is the object that contains the address, or -1.
func (g *graph) find(a uint64) int {
	i, ok := slices.BinarySearch(g.addrs, a)
	if ok {
		return i
	}
	i--
	if i >= 0 && a < g.addrs[i]+uint64(g.sizes[i]) {
		return i
	}
	return -1
}

// A step of a path: the object reached and the offset, in the object
// before it, of the pointer followed.
type step struct {
	obj   int
	field uint32
}

type search struct {
	g      *graph
	parent []int32  // object it was reached from; -1 none, -2 a root
	field  []uint32 // offset of the pointer in the parent
	via    []int32  // the root, for the objects reached from one
}

// walk visits from the roots, breadth first, without going through the
// blocked objects (the targets): a path found ends on its target without
// passing through another one.
func (g *graph) walk(blocked map[int]bool) *search {
	s := &search{g: g, parent: make([]int32, len(g.addrs)), field: make([]uint32, len(g.addrs)), via: make([]int32, len(g.addrs))}
	for i := range s.parent {
		s.parent[i] = -1
	}
	var queue []int32
	// Globals first, then the frames, then the rest: among paths of the
	// same length the one from a global is printed.
	order := []byte{'d', 'b', 'f', 'z', 'r', 'o'}
	for _, k := range order {
		for ri, rt := range g.roots {
			if rt.kind != k {
				continue
			}
			o := g.find(rt.to &^ (1 << 63))
			if o < 0 || s.parent[o] != -1 {
				continue
			}
			if rt.to&(1<<63) != 0 {
				// The object with a finalizer: what it points to is a root,
				// not itself.
				for e := g.edgeLo[o]; e < g.edgeHi[o]; e++ {
					if c := g.find(g.edges[e]); c >= 0 && s.parent[c] == -1 {
						s.parent[c], s.via[c] = -2, int32(ri)
						if !blocked[c] {
							queue = append(queue, int32(c))
						}
					}
				}
				continue
			}
			s.parent[o], s.via[o] = -2, int32(ri)
			if !blocked[o] {
				queue = append(queue, int32(o))
			}
		}
	}
	for len(queue) > 0 {
		o := queue[0]
		queue = queue[1:]
		for e := g.edgeLo[o]; e < g.edgeHi[o]; e++ {
			c := g.find(g.edges[e])
			if c < 0 || s.parent[c] != -1 {
				continue
			}
			s.parent[c], s.field[c], s.via[c] = o, g.fieldAt[e], s.via[o]
			if !blocked[c] {
				queue = append(queue, int32(c))
			}
		}
	}
	return s
}

// path is the chain of objects from a root to o (o included).
func (s *search) path(o int) []step {
	var p []step
	for o >= 0 {
		p = append(p, step{obj: o})
		if s.parent[o] < 0 {
			break
		}
		p[len(p)-1].field = s.field[o]
		o = int(s.parent[o])
	}
	slices.Reverse(p)
	return p
}

// A referrer of a target from outside it: an object reached from the
// roots without the targets, or a root, with a pointer to the target.
type referrer struct {
	obj   int // -1 for a root
	root  int
	field uint32
}

func (g *graph) referrers(s *search, target int) []referrer {
	var out []referrer
	for ri, rt := range g.roots {
		if rt.to&(1<<63) == 0 && g.find(rt.to) == target {
			out = append(out, referrer{obj: -1, root: ri})
		}
	}
	for o := range g.addrs {
		if o == target || s.parent[o] == -1 {
			continue
		}
		for e := g.edgeLo[o]; e < g.edgeHi[o]; e++ {
			if g.find(g.edges[e]) == target {
				out = append(out, referrer{obj: o, field: g.fieldAt[e]})
				break
			}
		}
	}
	return out
}

// symbols of the binary, shifted to the addresses of the dumped process,
// and its sections, to read the type descriptors.
type symbols struct {
	addrs []uint64
	ends  []uint64
	names []string
	lo    uint64
	hi    uint64
	shift uint64
	// The type descriptors of the binary (runtime.types to runtime.etypes,
	// unshifted): a type is not a symbol of its own.
	types, etypes uint64
	sects         []section
	closer        io.Closer
	// self: the dump is of this process and the binary has no symbols (a
	// test binary run by go test): functions are named by FuncForPC.
	self bool
}

type section struct {
	addr, size uint64
	r          io.ReaderAt
}

func readSymbols(bin, ref string, refAddr uint64) (*symbols, error) {
	type sym struct {
		addr, size uint64
		name       string
	}
	var syms []sym
	st := &symbols{}
	if f, err := elf.Open(bin); err == nil {
		st.closer = f
		ss, err := f.Symbols()
		if err != nil && !errors.Is(err, elf.ErrNoSymbols) {
			return nil, fmt.Errorf("symbols of %s: %w", bin, err)
		}
		for _, s := range ss {
			if s.Value != 0 && s.Name != "" {
				syms = append(syms, sym{s.Value, s.Size, s.Name})
			}
		}
		for _, sc := range f.Sections {
			if sc.Addr != 0 && sc.Type != elf.SHT_NOBITS {
				st.sects = append(st.sects, section{sc.Addr, sc.Size, sc})
			}
		}
	} else if f, merr := macho.Open(bin); merr == nil {
		st.closer = f
		if f.Symtab != nil {
			for _, s := range f.Symtab.Syms {
				if s.Value != 0 && s.Name != "" {
					syms = append(syms, sym{s.Value, 0, strings.TrimPrefix(s.Name, "_")})
				}
			}
		}
		for _, sc := range f.Sections {
			if sc.Addr != 0 && sc.Offset != 0 {
				st.sects = append(st.sects, section{sc.Addr, sc.Size, sc})
			}
		}
	} else {
		return nil, fmt.Errorf("symbols of %s: %w", bin, errors.Join(err, merr))
	}
	slices.SortFunc(syms, func(a, b sym) int { return cmp.Compare(a.addr, b.addr) })
	for _, s := range syms {
		switch s.name {
		case ref:
			st.shift = refAddr - s.addr
		case "runtime.types":
			st.types = s.addr
		case "runtime.etypes":
			st.etypes = s.addr
		}
	}
	for i, s := range syms {
		end := s.addr + s.size
		if s.size == 0 {
			// Mach-O has no sizes: up to the next symbol, the last one only
			// at its address.
			end = s.addr + 1
			if i+1 < len(syms) {
				end = syms[i+1].addr
			}
		}
		st.addrs = append(st.addrs, s.addr+st.shift)
		st.ends = append(st.ends, end+st.shift)
		st.names = append(st.names, s.name)
	}
	if len(st.addrs) > 0 {
		st.lo, st.hi = st.addrs[0], st.ends[len(st.ends)-1]
	}
	st.self = len(st.addrs) == 0 && refAddr == uint64(reflect.ValueOf(runtime.GC).Pointer())
	return st, nil
}

func (st *symbols) close() {
	if st.closer != nil {
		st.closer.Close()
	}
}

// read reads n bytes of the binary at the unshifted address a.
func (st *symbols) read(a uint64, n int) []byte {
	for _, sc := range st.sects {
		if a >= sc.addr && a+uint64(n) <= sc.addr+sc.size {
			b := make([]byte, n)
			if _, err := sc.r.ReadAt(b, int64(a-sc.addr)); err != nil {
				return nil
			}
			return b
		}
	}
	return nil
}

// typeName decodes the type descriptor at the unshifted address a
// (internal/abi.Type: TFlag at 20, Str at 40, the name at types+Str: a
// byte of flags, a varint length, the bytes).
func (st *symbols) typeName(a uint64) string {
	if st.types == 0 || a < st.types || a >= st.etypes {
		return ""
	}
	t := st.read(a, 48)
	if t == nil {
		return ""
	}
	off := uint64(binary.LittleEndian.Uint32(t[40:]))
	if st.types+off >= st.etypes {
		return ""
	}
	h := st.read(st.types+off, 11)
	if h == nil {
		return ""
	}
	n, k := binary.Uvarint(h[1:])
	if k <= 0 || n == 0 || n > 1024 {
		return ""
	}
	b := st.read(st.types+off+1+uint64(k), int(n))
	if b == nil {
		return ""
	}
	name := string(b)
	if !utf8.ValidString(name) || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "" // not a type descriptor after all
	}
	if t[20]&(1<<1) != 0 { // TFlagExtraStar
		name = name[1:]
	}
	return name
}

// name of what a points to in the binary: a type, an itab, a symbol with
// the offset; empty outside the binary.
func (st *symbols) name(a uint64) string {
	if st.self {
		if f := runtime.FuncForPC(uintptr(a)); f != nil && f.Entry() == uintptr(a) {
			return f.Name()
		}
		return ""
	}
	if a < st.lo || a >= st.hi {
		return ""
	}
	if n := st.typeName(a - st.shift); n != "" {
		return "type " + n
	}
	// An itab (internal/abi.ITab): the interface at 0, the type at 8.
	if b := st.read(a-st.shift, 16); b != nil {
		// Words read from the file are not shifted.
		in := st.typeName(binary.LittleEndian.Uint64(b[0:]))
		ty := st.typeName(binary.LittleEndian.Uint64(b[8:]))
		if in != "" && ty != "" {
			return fmt.Sprintf("itab %s as %s", ty, in)
		}
	}
	i, ok := slices.BinarySearch(st.addrs, a)
	if !ok {
		i--
	}
	if i < 0 || a >= st.ends[i] {
		return ""
	}
	if strings.HasPrefix(st.names[i], "go:funcdesc") {
		// The func value of a function: its first word is the code.
		if b := st.read(a-st.shift, 8); b != nil {
			if n := st.name(binary.LittleEndian.Uint64(b) + st.shift); n != "" && !strings.HasPrefix(n, "go:funcdesc") {
				return "func value " + n
			}
		}
	}
	if a == st.addrs[i] {
		return st.names[i]
	}
	return fmt.Sprintf("%s+0x%x", st.names[i], a-st.addrs[i])
}

// details of the objects on the paths, from a second reading: the symbols
// their words point to, and the stack that allocated them.
type details struct {
	words map[int][]string // "+off symbol"
	alloc map[int][]string
	typ   map[int]string // from the header of the allocation
}

// informative: a name that says something of the object, not a position
// inside a table of the binary.
func informative(n string) bool {
	for _, p := range []string{"type:*", "runtime.gcbits", "go:funcdesc", "runtime.etypes", "runtime.end", "runtime.types"} {
		if strings.HasPrefix(n, p) {
			return false
		}
	}
	return true
}

func (g *graph) details(path string, want map[int]bool, st *symbols) (details, error) {
	d := details{words: map[int][]string{}, alloc: map[int][]string{}, typ: map[int]string{}}
	f, err := os.Open(path)
	if err != nil {
		return d, err
	}
	defer f.Close()
	r := &reader{r: bufio.NewReaderSize(f, 1<<20)}
	io.ReadFull(r.r, make([]byte, len(header)))
	buckets := map[uint64][]string{}
	var fieldBuf []uint32
	for {
		tag := r.int()
		if r.err != nil {
			return d, fmt.Errorf("heap dump %s: %w", path, r.err)
		}
		switch tag {
		case tagEOF:
			return d, nil
		case tagObject:
			addr := r.int()
			b := r.bytes()
			fieldBuf = r.fields(fieldBuf[:0])
			o := g.find(addr)
			if o < 0 || !want[o] {
				continue
			}
			// An object of more than 512 bytes with pointers starts with
			// the header of its allocation: the pointer to its type.
			if len(b) > 512 {
				if n := st.name(binary.LittleEndian.Uint64(b)); strings.HasPrefix(n, "type ") {
					d.typ[o] = strings.TrimPrefix(n, "type ")
				}
			}
			for off := 0; off+8 <= len(b) && len(d.words[o]) < 6; off += 8 {
				if d.typ[o] != "" && off == 0 {
					continue
				}
				if n := st.name(binary.LittleEndian.Uint64(b[off:])); n != "" && informative(n) {
					d.words[o] = append(d.words[o], fmt.Sprintf("+0x%x %s", off, n))
				}
			}
		case tagOtherRoot:
			r.str()
			r.int()
		case tagType:
			r.int()
			r.int()
			r.str()
			r.int()
		case tagGoroutine:
			for range 8 {
				r.int()
			}
			r.str()
			for range 4 {
				r.int()
			}
		case tagStackFrame:
			for range 3 {
				r.int()
			}
			r.bytes()
			for range 3 {
				r.int()
			}
			r.str()
			fieldBuf = r.fields(fieldBuf[:0])
		case tagParams:
			r.int()
			r.int()
			r.int()
			r.int()
			r.str()
			r.str()
			r.int()
		case tagFinalizer, tagQueuedFinalizer:
			for range 5 {
				r.int()
			}
		case tagItab:
			r.int()
			r.int()
		case tagOSThread:
			for range 3 {
				r.int()
			}
		case tagMemStats:
			for range 24 + 256 + 1 {
				r.int()
			}
		case tagData, tagBSS:
			r.int()
			r.bytes()
			fieldBuf = r.fields(fieldBuf[:0])
		case tagDefer:
			for range 7 {
				r.int()
			}
		case tagPanic:
			for range 6 {
				r.int()
			}
		case tagMemProf:
			id := r.int()
			r.int()
			n := r.int()
			var frames []string
			for i := uint64(0); i < n && r.err == nil; i++ {
				fn := r.str()
				file := r.str()
				line := r.int()
				// The frames of the allocator say nothing.
				if strings.HasPrefix(fn, "runtime.") || len(frames) >= 8 {
					continue
				}
				frames = append(frames, fmt.Sprintf("%s (%s:%d)", fn, shortFile(file), line))
			}
			r.int()
			r.int()
			buckets[id] = frames
		case tagAllocSample:
			addr := r.int()
			id := r.int()
			if o := g.find(addr); o >= 0 && want[o] {
				d.alloc[o] = buckets[id]
			}
		default:
			return d, fmt.Errorf("heap dump %s: unknown record %d", path, tag)
		}
	}
}

// shortFile keeps the package directory and the file.
func shortFile(f string) string {
	parts := strings.Split(f, "/")
	if len(parts) > 2 {
		parts = parts[len(parts)-2:]
	}
	return strings.Join(parts, "/")
}

// Analyze reads the dump at path (and path+".json") and writes, for each
// target, the references to it from outside (at most max) with the
// shortest path from a root to each.
func Analyze(path string, w io.Writer, max int) error {
	b, err := os.ReadFile(path + ".json")
	if err != nil {
		return err
	}
	var m meta
	if err := json.Unmarshal(b, &m); err != nil {
		return fmt.Errorf("%s.json: %w", path, err)
	}
	g, err := read(path)
	if err != nil {
		return err
	}
	st, err := readSymbols(m.Bin, m.RefName, m.RefAddr)
	if err != nil {
		return err
	}
	defer st.close()
	fmt.Fprintf(w, "heap dump %s: %d objects, %d root pointers\n", path, len(g.addrs), len(g.roots))
	blocked := map[int]bool{}
	tidx := make([]int, len(m.Targets))
	for i, t := range m.Targets {
		tidx[i] = g.find(t.Addr)
		if tidx[i] >= 0 {
			blocked[tidx[i]] = true
		}
	}
	s := g.walk(blocked)
	type report struct {
		t    Target
		o    int
		refs []referrer
	}
	var reps []report
	want := map[int]bool{}
	for i, t := range m.Targets {
		o := tidx[i]
		rp := report{t: t, o: o}
		if o >= 0 {
			rp.refs = g.referrers(s, o)
			for _, rf := range rp.refs[:min(max, len(rp.refs))] {
				if rf.obj >= 0 {
					for _, p := range s.path(rf.obj) {
						want[p.obj] = true
					}
				}
			}
			want[o] = true
		}
		reps = append(reps, rp)
	}
	d, err := g.details(path, want, st)
	if err != nil {
		return err
	}
	for _, rp := range reps {
		if rp.o < 0 {
			fmt.Fprintf(w, "%s (0x%x): not in the dump (collected)\n", rp.t.Label, rp.t.Addr)
			continue
		}
		fmt.Fprintf(w, "%s (0x%x, object of %d bytes): %d references from outside it\n", rp.t.Label, rp.t.Addr, g.sizes[rp.o], len(rp.refs))
		if len(rp.refs) == 0 {
			fmt.Fprintf(w, "  none: unreachable, it goes at the next collection\n")
		}
		for i, rf := range rp.refs {
			if i == max {
				fmt.Fprintf(w, "  ... %d more\n", len(rp.refs)-max)
				break
			}
			fmt.Fprintf(w, "  [%d]\n", i+1)
			if rf.obj < 0 {
				fmt.Fprintf(w, "    root: %s\n", g.rootLabel(rf.root, st))
				continue
			}
			p := s.path(rf.obj)
			fmt.Fprintf(w, "    root: %s\n", g.rootLabel(int(s.via[rf.obj]), st))
			for j, stp := range p {
				field := rf.field
				if j+1 < len(p) {
					field = p[j+1].field
				}
				if ty := d.typ[stp.obj]; ty != "" {
					// The header is not part of the value.
					fmt.Fprintf(w, "    -> 0x%x %s (%d bytes), its field at +0x%x\n", g.addrs[stp.obj]+8, ty, g.sizes[stp.obj], field-8)
				} else {
					fmt.Fprintf(w, "    -> 0x%x (%d bytes), pointer at +0x%x\n", g.addrs[stp.obj], g.sizes[stp.obj], field)
				}
				if ws := d.words[stp.obj]; len(ws) > 0 {
					fmt.Fprintf(w, "         points to: %s\n", strings.Join(ws, ", "))
				}
				if a := d.alloc[stp.obj]; len(a) > 0 {
					fmt.Fprintf(w, "         allocated by: %s\n", strings.Join(a[:min(4, len(a))], " <- "))
				}
			}
			fmt.Fprintf(w, "    -> the target\n")
		}
		if a := d.alloc[rp.o]; len(a) > 0 {
			fmt.Fprintf(w, "  the target was allocated by: %s\n", strings.Join(a[:min(4, len(a))], " <- "))
		}
	}
	return nil
}

func (g *graph) rootLabel(ri int, st *symbols) string {
	rt := g.roots[ri]
	switch rt.kind {
	case 'd', 'b':
		seg := map[byte]string{'d': "data", 'b': "bss"}[rt.kind]
		if n := st.name(rt.where); n != "" {
			return fmt.Sprintf("global %s (%s)", n, seg)
		}
		return fmt.Sprintf("global at 0x%x (%s)", rt.where, seg)
	case 'f':
		fr := g.frames[rt.frame]
		sys := ""
		if fr.system {
			sys = ", runtime"
		}
		return fmt.Sprintf("goroutine %d [%s%s], frame %d %s", fr.goid, fr.wait, sys, fr.depth, fr.name)
	default:
		return rt.label
	}
}
