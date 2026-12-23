package remote

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// A minimal WebSocket server (RFC 6455), enough for the remote's input
// channel: the phone sends small text frames, the server answers pings and
// can send text frames back. It saves a round trip per touchpad move compared
// with one HTTP request each.

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// maxFrame caps incoming messages; input messages are tiny.
const maxFrame = 64 * 1024

type wsConn struct {
	c  net.Conn
	r  *bufio.Reader
	mu sync.Mutex
	// patience is how long the other end may say nothing, not even to a ping.
	patience time.Duration
}

func headerHas(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

// wsAccept is Sec-WebSocket-Accept for a key.
func wsAccept(key string) string {
	h := sha1.Sum([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(h[:])
}

func upgrade(w http.ResponseWriter, r *http.Request) (*wsConn, error) {
	if r.Method != http.MethodGet || !headerHas(r.Header, "Connection", "upgrade") ||
		!headerHas(r.Header, "Upgrade", "websocket") || r.Header.Get("Sec-WebSocket-Version") != "13" {
		http.Error(w, "websocket upgrade required", http.StatusBadRequest)
		return nil, errors.New("not a websocket request")
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		http.Error(w, "missing Sec-WebSocket-Key", http.StatusBadRequest)
		return nil, errors.New("missing key")
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "cannot hijack", http.StatusInternalServerError)
		return nil, errors.New("cannot hijack")
	}
	conn, brw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	resp := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + wsAccept(key) + "\r\n\r\n"
	if _, err := conn.Write([]byte(resp)); err != nil {
		conn.Close()
		return nil, err
	}
	return &wsConn{c: conn, r: brw.Reader, patience: 2 * time.Minute}, nil
}

// Read returns the next text or binary message. It answers pings and returns
// io.EOF on a close frame.
func (ws *wsConn) Read() ([]byte, error) {
	var msg []byte
	for {
		_ = ws.c.SetReadDeadline(time.Now().Add(ws.patience))
		fin, op, payload, err := ws.readFrame()
		if err != nil {
			return nil, err
		}
		switch op {
		case 0x8: // close
			_ = ws.write(0x8, nil)
			return nil, io.EOF
		case 0x9: // ping
			if err := ws.write(0xA, payload); err != nil {
				return nil, err
			}
			continue
		case 0xA: // pong
			continue
		case 0x0, 0x1, 0x2:
			msg = append(msg, payload...)
			if len(msg) > maxFrame {
				return nil, errors.New("websocket message too large")
			}
			if fin {
				return msg, nil
			}
		default:
			return nil, errors.New("bad websocket opcode")
		}
	}
}

func (ws *wsConn) readFrame() (fin bool, op byte, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(ws.r, h[:]); err != nil {
		return
	}
	fin = h[0]&0x80 != 0
	op = h[0] & 0x0f
	masked := h[1]&0x80 != 0
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		if _, err = io.ReadFull(ws.r, b[:]); err != nil {
			return
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err = io.ReadFull(ws.r, b[:]); err != nil {
			return
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if !masked {
		err = errors.New("client frames must be masked")
		return
	}
	if n > maxFrame {
		err = errors.New("websocket frame too large")
		return
	}
	var mask [4]byte
	if _, err = io.ReadFull(ws.r, mask[:]); err != nil {
		return
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(ws.r, payload); err != nil {
		return
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return
}

// Ping sends a ping frame; the browser answers with a pong, which renews the
// read deadline in Read.
func (ws *wsConn) Ping() error { return ws.write(0x9, nil) }

// keepAlive pings until ctx ends or the connection is gone.
func (ws *wsConn) keepAlive(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if ws.Ping() != nil {
				ws.Close()
				return
			}
		}
	}
}

// WriteText sends a text frame.
func (ws *wsConn) WriteText(b []byte) error { return ws.write(0x1, b) }

// WriteBinary sends a binary frame.
func (ws *wsConn) WriteBinary(b []byte) error { return ws.write(0x2, b) }

func (ws *wsConn) write(op byte, payload []byte) error {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	hdr := []byte{0x80 | op}
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n < 1<<16:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	_ = ws.c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := ws.c.Write(hdr); err != nil {
		return err
	}
	_, err := ws.c.Write(payload)
	return err
}

func (ws *wsConn) Close() error { return ws.c.Close() }
