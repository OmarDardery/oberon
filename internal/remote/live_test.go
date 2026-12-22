package remote

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// openWS opens the input socket the way a phone does.
func (e *env) openWS(tok string) net.Conn {
	e.t.Helper()
	c, err := net.Dial("tcp", strings.TrimPrefix(e.srv.URL, "http://"))
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { c.Close() })
	io.WriteString(c, "GET /api/ws?token="+tok+" HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n"+
		"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: AAAAAAAAAAAAAAAAAAAAAA==\r\n\r\n")
	if l, _ := bufio.NewReader(c).ReadString('\n'); !strings.Contains(l, "101") {
		e.t.Fatalf("upgrade: %q", l)
	}
	return c
}

func wsSend(c net.Conn, text string) {
	c.Write(append([]byte{0x81, 0x80 | byte(len(text)), 0, 0, 0, 0}, text...))
}

func closed(c net.Conn) bool {
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err := io.Copy(io.Discard, c)
	ne, isNet := err.(net.Error)
	return !isNet || !ne.Timeout()
}

// Forgetting a phone cuts its open connections, whichever way it is
// forgotten, and leaves other phones alone (review 2, M2).
func TestForgettingAPhoneCutsItOff(t *testing.T) {
	for name, forget := range map[string]func(e *env, tok string){
		"itself":      func(e *env, tok string) { e.do("DELETE", "/api/pair", tok, nil) },
		"from a list": func(e *env, tok string) { e.do("DELETE", "/api/devices/"+e.tokens.IDFor(tok), e.home, nil) },
		"all": func(e *env, _ string) {
			req, _ := http.NewRequest("DELETE", "/api/pair?all=1", nil)
			e.local.ServeHTTP(&discard{h: http.Header{}}, req)
		},
	} {
		e := setup(t)
		tok := e.pair()
		sock := e.openWS(tok)
		req, _ := http.NewRequest("GET", e.srv.URL+"/api/events?token="+tok, nil)
		stream, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Body.Close()
		wsSend(sock, `{"t":"text","s":"before"}`)
		waitFor(t, func() bool { return e.in.last() == "type before" })

		forget(e, tok)
		if !closed(sock) {
			t.Errorf("%s: the input socket is still open", name)
		}
		wsSend(sock, `{"t":"text","s":"after"}`)
		ended := make(chan struct{})
		go func() { io.Copy(io.Discard, stream.Body); close(ended) }()
		select {
		case <-ended:
		case <-time.After(2 * time.Second):
			t.Errorf("%s: the event stream is still open", name)
		}
		if got := e.in.last(); got != "type before" {
			t.Errorf("%s: a forgotten phone typed %q", name, got)
		}
	}
}

type discard struct{ h http.Header }

func (d *discard) Header() http.Header         { return d.h }
func (d *discard) Write(b []byte) (int, error) { return len(b), nil }
func (d *discard) WriteHeader(int)             {}

func TestForgettingOnePhoneKeepsOthers(t *testing.T) {
	e := setup(t)
	a := e.pair()
	code, _, _, err := e.tokens.StartPairing("")
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.tokens.Pair(code, "other", "10.0.0.9")
	if err != nil {
		t.Fatal(err)
	}
	sock := e.openWS(b)
	e.do("DELETE", "/api/pair", a, nil)
	wsSend(sock, `{"t":"text","s":"still here"}`)
	waitFor(t, func() bool { return e.in.last() == "type still here" })
}

// A drag cut off by a lost connection releases the button (review 2, M14).
func TestLostConnectionReleasesTheButton(t *testing.T) {
	e := setup(t)
	c := e.openWS(e.pair())
	wsSend(c, `{"t":"down"}`)
	waitFor(t, func() bool { return e.in.last() == "button 272 true" })
	c.Close()
	waitFor(t, func() bool { return e.in.last() == "button 272 false" })
}

// Back on the TV closes the pairing card (review 2, L7); a phone can't.
func TestCancelPairing(t *testing.T) {
	e := setup(t)
	tok := e.pair()
	code, _, _, err := e.tokens.StartPairing("")
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := e.do("DELETE", "/api/pair/start", tok, nil); st != 403 {
		t.Fatalf("a phone cancelled pairing: %d", st)
	}
	if st, _ := e.do("DELETE", "/api/pair/start", e.home, nil); st != 200 {
		t.Fatalf("cancel: %d", st)
	}
	if st, _ := e.do("POST", "/api/pair", "", map[string]string{"code": code}); st != 403 {
		t.Fatalf("the cancelled code still works: %d", st)
	}
}

func TestIdleScreenOffIsLocalOnly(t *testing.T) {
	e := setup(t)
	if st, _ := e.do("POST", "/api/screen", e.pair(), map[string]string{"action": "idle"}); st != 403 {
		t.Fatalf("a phone used the idle hook: %d", st)
	}
}
