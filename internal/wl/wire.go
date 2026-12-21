// Package wl is a small Wayland client: just enough of the wire protocol to
// create a virtual keyboard (zwp_virtual_keyboard_v1) and a virtual pointer
// (zwlr_virtual_pointer_v1). Umbriel creates both managers through wlroots
// (src/server/server.cpp), and its security model applies to them: virtual
// input cannot approve Umbriel's permission prompts.
//
// It has no dependencies beyond the standard library, so Oberon builds as a
// static Go binary without libwayland.
package wl

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

const displayID = 1

// Conn is a connection to a Wayland compositor.
type Conn struct {
	c      *net.UnixConn
	mu     sync.Mutex // guards writes and nextID
	nextID uint32

	registry uint32

	// Registry globals. The read loop adds to them whenever the compositor
	// announces one (a new output, for example), so they need a lock.
	gmu     sync.RWMutex
	globals map[string]global

	// Handlers for events, by object ID. Only touched by the reader.
	hmu      sync.Mutex
	handlers map[uint32]func(opcode uint16, args []byte)
	errc     chan error
	closed   chan struct{}
}

type global struct {
	name    uint32
	version uint32
}

// SocketPath returns the compositor socket from WAYLAND_DISPLAY.
func SocketPath() (string, error) {
	d := os.Getenv("WAYLAND_DISPLAY")
	if d == "" {
		d = "wayland-0"
	}
	if filepath.IsAbs(d) {
		return d, nil
	}
	rt := os.Getenv("XDG_RUNTIME_DIR")
	if rt == "" {
		return "", errors.New("wl: XDG_RUNTIME_DIR is not set")
	}
	return filepath.Join(rt, d), nil
}

// Connect opens the compositor socket and reads the registry.
func Connect(path string) (*Conn, error) {
	addr, err := net.ResolveUnixAddr("unix", path)
	if err != nil {
		return nil, err
	}
	uc, err := net.DialUnix("unix", nil, addr)
	if err != nil {
		return nil, fmt.Errorf("wl: connect %s: %w", path, err)
	}
	return newConn(uc)
}

func newConn(uc *net.UnixConn) (*Conn, error) {
	c := &Conn{
		c:        uc,
		nextID:   2,
		globals:  map[string]global{},
		handlers: map[uint32]func(uint16, []byte){},
		errc:     make(chan error, 1),
		closed:   make(chan struct{}),
	}
	c.handlers[displayID] = c.onDisplay
	go c.readLoop()

	registry := c.newID()
	c.handle(registry, func(op uint16, args []byte) {
		if op != 0 { // global_remove
			return
		}
		r := reader{b: args}
		name := r.uint()
		iface := r.string()
		ver := r.uint()
		if r.err == nil {
			c.gmu.Lock()
			c.globals[iface] = global{name: name, version: ver}
			c.gmu.Unlock()
		}
	})
	if err := c.send(displayID, 1, nil, newIDArg(registry)); err != nil {
		uc.Close()
		return nil, err
	}
	if err := c.Roundtrip(); err != nil {
		uc.Close()
		return nil, err
	}
	c.registry = registry
	return c, nil
}

// Close closes the connection.
func (c *Conn) Close() error { return c.c.Close() }

// Has reports whether the compositor advertises an interface.
func (c *Conn) Has(iface string) bool {
	c.gmu.RLock()
	defer c.gmu.RUnlock()
	_, ok := c.globals[iface]
	return ok
}

// Err returns a channel that receives the error that ended the connection.
func (c *Conn) Err() <-chan error { return c.errc }

func (c *Conn) newID() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := c.nextID
	c.nextID++
	return id
}

func (c *Conn) handle(id uint32, fn func(uint16, []byte)) {
	c.hmu.Lock()
	c.handlers[id] = fn
	c.hmu.Unlock()
}

// bind binds a global and returns the new object ID.
func (c *Conn) bind(iface string, maxVersion uint32) (uint32, uint32, error) {
	c.gmu.RLock()
	g, ok := c.globals[iface]
	c.gmu.RUnlock()
	if !ok {
		return 0, 0, fmt.Errorf("wl: compositor does not offer %s", iface)
	}
	v := min(g.version, maxVersion)
	id := c.newID()
	// wl_registry.bind(name: uint, id: new_id untyped) -> name, iface, version, id
	err := c.send(c.registry, 0, nil, uintArg(g.name), stringArg(iface), uintArg(v), newIDArg(id))
	return id, v, err
}

// RoundtripTimeout is how long Roundtrip waits for a stuck compositor before
// it gives the connection up as lost.
var RoundtripTimeout = 3 * time.Second

// Roundtrip waits until the compositor has handled every request sent so far.
func (c *Conn) Roundtrip() error {
	cb := c.newID()
	done := make(chan struct{})
	c.handle(cb, func(op uint16, _ []byte) {
		if op == 0 {
			close(done)
		}
	})
	if err := c.send(displayID, 0, nil, newIDArg(cb)); err != nil {
		return err
	}
	t := time.NewTimer(RoundtripTimeout)
	defer t.Stop()
	select {
	case <-done:
		return nil
	case err := <-c.errc:
		c.errc <- err
		return err
	case <-t.C:
		err := fmt.Errorf("wl: the compositor did not answer within %s", RoundtripTimeout)
		c.fail(err)
		c.c.Close()
		return err
	}
}

func (c *Conn) onDisplay(op uint16, args []byte) {
	r := reader{b: args}
	switch op {
	case 0: // error(object_id, code, message)
		obj := r.uint()
		code := r.uint()
		msg := r.string()
		c.fail(fmt.Errorf("wl: protocol error on object %d, code %d: %s", obj, code, msg))
	case 1: // delete_id
		id := r.uint()
		c.hmu.Lock()
		delete(c.handlers, id)
		c.hmu.Unlock()
	}
}

func (c *Conn) fail(err error) {
	select {
	case c.errc <- err:
	default:
	}
}

func (c *Conn) readLoop() {
	defer close(c.closed)
	hdr := make([]byte, 8)
	oob := make([]byte, syscall.CmsgSpace(4*28))
	for {
		// Events Oberon cares about never carry file descriptors, but read
		// ancillary data anyway so any that arrive are closed.
		n, oobn, _, _, err := c.c.ReadMsgUnix(hdr, oob)
		if err == nil && n < 8 {
			_, err = io.ReadFull(c.c, hdr[n:])
		}
		if oobn > 0 {
			closeFDs(oob[:oobn])
		}
		if err != nil {
			c.fail(fmt.Errorf("wl: connection closed: %w", err))
			return
		}
		obj := binary.LittleEndian.Uint32(hdr[0:4])
		word := binary.LittleEndian.Uint32(hdr[4:8])
		size := int(word >> 16)
		op := uint16(word & 0xffff)
		if size < 8 {
			c.fail(errors.New("wl: bad message size"))
			return
		}
		body := make([]byte, size-8)
		if _, err := io.ReadFull(c.c, body); err != nil {
			c.fail(fmt.Errorf("wl: connection closed: %w", err))
			return
		}
		c.hmu.Lock()
		h := c.handlers[obj]
		c.hmu.Unlock()
		if h != nil {
			h(op, body)
		}
	}
}

func closeFDs(oob []byte) {
	msgs, err := syscall.ParseSocketControlMessage(oob)
	if err != nil {
		return
	}
	for _, m := range msgs {
		fds, err := syscall.ParseUnixRights(&m)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			syscall.Close(fd)
		}
	}
}

// arg is one encoded argument.
type arg []byte

func uintArg(v uint32) arg {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, v)
	return b
}
func intArg(v int32) arg     { return uintArg(uint32(v)) }
func newIDArg(id uint32) arg { return uintArg(id) }
func objectArg(id uint32) arg {
	return uintArg(id)
}

// fixedArg encodes a wl_fixed (24.8 signed fixed point).
func fixedArg(v float64) arg {
	return intArg(int32(math.Round(v * 256)))
}

func stringArg(s string) arg {
	n := len(s) + 1
	padded := (n + 3) &^ 3
	b := make([]byte, 4+padded)
	binary.LittleEndian.PutUint32(b, uint32(n))
	copy(b[4:], s)
	return b
}

// message is one encoded request.
type message []byte

func encode(obj uint32, opcode uint16, args ...arg) (message, error) {
	size := 8
	for _, a := range args {
		size += len(a)
	}
	if size > 4096 {
		return nil, errors.New("wl: message too large")
	}
	msg := make([]byte, 0, size)
	msg = binary.LittleEndian.AppendUint32(msg, obj)
	msg = binary.LittleEndian.AppendUint32(msg, uint32(size)<<16|uint32(opcode))
	for _, a := range args {
		msg = append(msg, a...)
	}
	return msg, nil
}

// send writes one request. fds are sent with it as SCM_RIGHTS.
func (c *Conn) send(obj uint32, opcode uint16, fds []int, args ...arg) error {
	msg, err := encode(obj, opcode, args...)
	if err != nil {
		return err
	}
	return c.write(msg, fds)
}

// write sends one or more encoded requests in a single write, so the
// compositor handles them in the same dispatch.
func (c *Conn) write(msg []byte, fds []int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var oob []byte
	if len(fds) > 0 {
		oob = syscall.UnixRights(fds...)
	}
	n, _, err := c.c.WriteMsgUnix(msg, oob, nil)
	if err != nil {
		return fmt.Errorf("wl: write: %w", err)
	}
	if n != len(msg) {
		return errors.New("wl: short write")
	}
	return nil
}

type reader struct {
	b   []byte
	err error
}

func (r *reader) uint() uint32 {
	if len(r.b) < 4 {
		r.err = io.ErrUnexpectedEOF
		return 0
	}
	v := binary.LittleEndian.Uint32(r.b)
	r.b = r.b[4:]
	return v
}

func (r *reader) string() string {
	n := int(r.uint())
	if r.err != nil {
		return ""
	}
	padded := (n + 3) &^ 3
	if n == 0 {
		return ""
	}
	if len(r.b) < padded {
		r.err = io.ErrUnexpectedEOF
		return ""
	}
	s := string(r.b[:n-1])
	r.b = r.b[padded:]
	return s
}
