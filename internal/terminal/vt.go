package terminal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"unicode/utf8"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"

	"github.com/ByteTrue/byspace/internal/local"
	ghostty "github.com/ByteTrue/byspace/packages/server/src/terminal/ghostty-vt/wasm"
)

// One WASM instance per PTY worker. No WASI, system imports, filesystem or
// network. Only the pinned 1.1.0 module is instantiated. ABI names below match
// ghostty_type_json() for that release (wasm32, little endian).
type vt struct {
	cacheDir      string
	cache         wazero.CompilationCache
	rt            wazero.Runtime
	mod           api.Module
	mem           api.Memory
	term, scratch uint32
	suffix        []byte
	style         byte
	recent        []byte
}

func newVT(size Size, cacheDir string) (v *vt, err error) {
	ctx := context.Background()
	// Pin the ABI independently of the asset. A new release needs an
	// explicit compatibility check against the upstream formatter.
	if fmt.Sprintf("%x", sha256.Sum256(ghostty.Binary)) != "9f8d64ca39a1a74391dcf3bfff0eb4f6899c51a613b499581b5566ba64120acf" {
		return nil, errors.New("invalid libghostty-vt 1.1.0 asset")
	}
	config := wazero.NewRuntimeConfig().WithMemoryLimitPages(2048)
	var cache wazero.CompilationCache
	if local.Prepare(cacheDir) == nil {
		if cache, err = wazero.NewCompilationCacheWithDir(cacheDir); err == nil {
			config = config.WithCompilationCache(cache)
		}
	}
	rt := wazero.NewRuntimeWithConfig(ctx, config)
	mod, err := rt.Instantiate(ctx, ghostty.Binary)
	if err != nil {
		rt.Close(ctx)
		return nil, err
	}
	v = &vt{cacheDir: cacheDir, cache: cache, rt: rt, mod: mod, mem: mod.Memory()}
	defer func() {
		if failure := recover(); failure != nil {
			rt.Close(ctx)
			err = fmt.Errorf("initialize terminal: %v", failure)
			v = nil
		}
	}()
	v.scratch = v.call("wasm_alloc", 64<<10)
	if v.scratch == 0 {
		panic("terminal allocation failed")
	}
	v.term = v.handle("terminal_new", 0, uint32(size.Cols), uint32(size.Rows))
	v.limits(v.term)
	v.option(v.term, 34, 2027|1<<16) // MODE_DEFAULT: grapheme clusters
	if runtime.GOOS == "windows" {
		v.option(v.term, 41, 0)
	} else {
		v.option(v.term, 41, 1)
	}
	return v, nil
}

func (v *vt) close() {
	v.rt.Close(context.Background())
	if v.cache != nil {
		v.cache.Close(context.Background())
	}
}

// A failed C result invalidates this operation. The worker catches traps
// at the parse/format boundary, never returning a half-written snapshot.
func (v *vt) call(name string, args ...uint32) uint32 {
	var stack [5]uint64
	for i, arg := range args {
		stack[i] = uint64(arg)
	}
	fn := v.mod.ExportedFunction("ghostty_" + name)
	if err := fn.CallWithStack(context.Background(), stack[:]); err != nil {
		panic(err)
	}
	return uint32(stack[0])
}

func (v *vt) check(name string, args ...uint32) {
	if code := v.call(name, args...); code != 0 {
		panic(fmt.Errorf("ghostty %s: %d", name, code))
	}
}

func (v *vt) handle(name string, first uint32, args ...uint32) uint32 {
	slot := v.call("wasm_alloc_opaque")
	defer v.call("wasm_free_opaque", slot)
	v.check(name, append([]uint32{first, slot}, args...)...)
	return v.call("wasm_take_opaque", slot)
}

func (v *vt) option(t, key, value uint32) {
	v.mem.WriteUint32Le(v.scratch, value)
	v.check("terminal_set", t, key, v.scratch)
}

func (v *vt) limits(t uint32) {
	v.option(t, 29, 10000)  // SCROLLBACK_MAX_LINES
	v.option(t, 28, 16<<20) // SCROLLBACK_MAX_BYTES
}

func (v *vt) get(t, key uint32) uint32 {
	v.mem.WriteUint32Le(v.scratch, 0)
	v.check("terminal_get", t, key, v.scratch)
	value, _ := v.mem.ReadUint32Le(v.scratch)
	return value
}

func (v *vt) mode(t, mode uint32) bool {
	v.mem.WriteUint32Le(v.scratch, mode)
	v.check("terminal_get", t, 37, v.scratch)
	enabled, _ := v.mem.ReadByte(v.scratch + 2)
	return enabled != 0
}

func (v *vt) write(t uint32, b []byte) {
	for len(b) > 0 {
		n := min(len(b), 64<<10)
		v.mem.Write(v.scratch, b[:n])
		v.call("terminal_vt_write", t, v.scratch, uint32(n))
		b = b[n:]
	}
}

// The formatter records cursor blink but not an explicitly chosen DECSCUSR
// shape. Remember fragmented sequences, including a reset to the default.
var cursorShape = regexp.MustCompile("\x1bc|\x1b\\[([0-9]{0,3}) q")

func (v *vt) trackCursor(b []byte) {
	if len(v.recent) == 0 && !bytes.Contains(b, []byte{27}) {
		return
	}
	window := append(v.recent, b...)
	for _, m := range cursorShape.FindAllSubmatchIndex(window, -1) {
		if m[1] <= len(v.recent) {
			continue
		}
		if m[2] < 0 {
			v.style = 0
			continue
		}
		n, _ := strconv.Atoi(string(window[m[2]:m[3]]))
		if n <= 6 {
			v.style = byte(n)
		}
	}
	tail := window[max(0, len(window)-8):]
	if i := bytes.LastIndexByte(tail, 27); i >= 0 {
		v.recent = bytes.Clone(tail[i:])
	} else {
		v.recent = nil
	}
}

// Isolate parser traps to a single worker. Reset its grid with the same
// dimensions; never retry the bytes that trapped or send them as input.
func (v *vt) recoverGrid(size Size) {
	if recover() == nil {
		return
	}
	dir := v.cacheDir
	v.close()
	fresh, err := newVT(size, dir)
	if err != nil {
		panic(err)
	}
	*v = *fresh
}

func (v *vt) feed(b []byte, size Size) {
	defer v.recoverGrid(size)
	v.trackCursor(b)
	v.write(v.term, b)
	// Keep only an unfinished control sequence or UTF-8 prefix so a new
	// observer starting mid-sequence can parse the very next live byte.
	if v.get(v.term, 38) != 0 {
		v.suffix = nil
	} else {
		// A partial code point may follow a complete CSI in this same
		// read. Do not replay that CSI or any text it preceded.
		start := len(b) - 1
		for start > 0 && !utf8.RuneStart(b[start]) {
			start--
		}
		if utf8.RuneStart(b[start]) && !utf8.FullRune(b[start:]) && len(v.suffix) == 0 {
			v.suffix = bytes.Clone(b[start:])
			return
		}
		if i := bytes.LastIndexByte(b, 27); i >= 0 {
			v.suffix = nil
			b = b[i:]
		}
		if len(v.suffix)+len(b) <= 64<<10 {
			v.suffix = append(v.suffix, b...)
		} else {
			v.suffix = nil
		}
		if len(v.suffix) > 0 && v.suffix[0] != 27 {
			last := len(v.suffix) - 1
			for last > 0 && !utf8.RuneStart(v.suffix[last]) {
				last--
			}
			v.suffix = bytes.Clone(v.suffix[last:])
		}
	}
}

func (v *vt) resize(size Size) {
	defer v.recoverGrid(size)
	v.check("terminal_resize", v.term, uint32(size.Cols), uint32(size.Rows), 0, 0)
}

func (v *vt) buffer(name string, h uint32) (uint32, uint32) {
	p := v.scratch
	v.check(name, h, 0, p, p+4)
	data, _ := v.mem.ReadUint32Le(p)
	length, _ := v.mem.ReadUint32Le(p + 4)
	return data, length
}

func (v *vt) primary() uint32 {
	t := v.term
	// Clone before leaving the alternate screen. The real application must
	// continue on its alternate screen after a spectator attaches.
	data, n := v.buffer("snapshot_encode_alloc", t)
	defer v.call("free", 0, data, n)
	decoder := v.handle("snapshot_decoder_new_buf", 0, data, n)
	defer v.call("snapshot_decoder_free", decoder)
	clone := v.handle("snapshot_decoder_decode", decoder)
	v.limits(clone)
	for _, mode := range []uint32{47, 1047, 1049} {
		if v.mode(t, mode) {
			v.write(clone, []byte(fmt.Sprintf("\x1b[?%dl", mode)))
		}
	}
	return clone
}

func (v *vt) format(t uint32, plain bool, limit int) []byte {
	f := v.handle("formatter_terminal_new", 0, t)
	defer v.call("formatter_free", f)
	p := v.scratch
	set := func(key, value uint32) {
		v.mem.WriteUint32Le(p, value)
		v.check("formatter_set", f, key, p)
	}
	if plain {
		set(1, 0)
		set(2, 0)
		set(3, 1)
	} else {
		set(1, 1)
		set(3, 0)
		set(5, 0xffe) // VT, untrimmed, all extras except the client palette
		if v.mode(t, 7) {
			set(2, 1)
		} else {
			set(2, 0)
		}
	}
	total := v.get(t, 14)
	rows := v.get(t, 2)
	if limit >= 0 && int(total-rows) > limit {
		cols := v.get(t, 1)
		// GhosttySelection (20 bytes) followed at offset 32 by GhosttyPoint.
		b, _ := v.mem.Read(p, 56)
		clear(b)
		grid := func(col, row, offset uint32) {
			v.mem.WriteUint32Le(p+32, 2) // SCREEN
			v.mem.WriteUint16Le(p+40, uint16(col))
			v.mem.WriteUint32Le(p+44, row)
			v.check("terminal_grid_ref", t, p+32, p+offset)
		}
		grid(0, total-rows-uint32(limit), 0)
		grid(cols-1, total-1, 8)
		v.check("formatter_set", f, 4, p)
	}
	data, n := v.buffer("formatter_format_alloc", f)
	if data == 0 {
		return nil
	}
	defer v.call("free", 0, data, n)
	b, ok := v.mem.Read(data, n)
	if !ok {
		panic(errors.New("invalid terminal formatter result"))
	}
	return bytes.Clone(b)
}

// Clients own their theme. Only emit palette entries changed by the program.
func (v *vt) palette() []byte {
	p := v.scratch
	v.check("terminal_get", v.term, 21, p)
	v.check("terminal_get", v.term, 25, p+768)
	current, _ := v.mem.Read(p, 768)
	base, _ := v.mem.Read(p+768, 768)
	var out []byte
	for i := 0; i < 768; i += 3 {
		if !bytes.Equal(current[i:i+3], base[i:i+3]) {
			out = fmt.Appendf(out, "\x1b]4;%d;rgb:%02x/%02x/%02x\x1b\\", i/3, current[i], current[i+1], current[i+2])
		}
	}
	return out
}

func (v *vt) snapshot(limit int, plain bool) (s Snapshot, err error) {
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("terminal snapshot: %v", failure)
		}
	}()
	t := v.term
	s.TotalRows = int(v.get(t, 14))
	if plain {
		s.Bytes = v.format(t, true, -1)
		return s, nil
	}
	primary := t
	if v.get(t, 6) == 1 {
		primary = v.primary()
		defer v.call("terminal_free", primary)
	}
	s.History = int(v.get(primary, 15))
	s.Bytes = append(v.palette(), v.format(primary, false, limit)...)
	if primary != t {
		s.Bytes = append(s.Bytes, v.format(t, false, limit)...)
	}
	if flags := v.get(t, 8); flags > 0 {
		s.Bytes = fmt.Appendf(s.Bytes, "\x1b[=%d;1u", flags)
	}
	for _, mode := range []uint32{1, 2004} {
		if v.mode(t, mode) {
			s.Bytes = fmt.Appendf(s.Bytes, "\x1b[?%dh", mode)
		}
	}
	if v.style != 0 {
		s.Bytes = append(s.Bytes, "\x1b["+strconv.Itoa(int(v.style))+" q"...)
	}
	s.Bytes = append(s.Bytes, v.suffix...)
	return s, nil
}
