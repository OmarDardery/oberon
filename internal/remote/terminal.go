package remote

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/OmarDardery/oberon/internal/terminal"
)

// terminal connects a paired phone with the service that logs it in and runs
// the shell. The daemon only passes on what they say. The phone sends the
// login and what is typed as JSON; what the shell prints goes back in binary
// frames. Either end closes the other, which ends the shell.
func (s *Server) terminal(w http.ResponseWriter, r *http.Request) {
	cfg := s.d.Config().Terminal
	if cfg.Socket == "" {
		writeErr(w, http.StatusNotFound, errors.New("the terminal is not turned on; set programs.oberon.terminal.enable"))
		return
	}
	if s.level(r) != Remote {
		writeErr(w, http.StatusForbidden, errors.New("only for paired phones"))
		return
	}
	if !sameOrigin(w, r) {
		return
	}
	ws, err := upgrade(w, r)
	if err != nil {
		return
	}
	defer ws.Close()
	// A phone that lost its connection doesn't say goodbye.
	ws.patience = 45 * time.Second
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer s.keepLive(r, func() { cancel(); ws.Close() })()
	go ws.keepAlive(ctx, 15*time.Second)

	answer := func(a terminal.Answer) {
		b, _ := json.Marshal(a)
		_ = ws.WriteText(b)
	}
	b, err := ws.Read()
	if err != nil {
		return
	}
	var l terminal.Login
	if json.Unmarshal(b, &l) != nil {
		return
	}
	l.Phone = s.tokens.Name(requestToken(r))
	c, err := net.Dial("unix", cfg.Socket)
	if err != nil {
		s.log.Error("the terminal's service", "err", err)
		answer(terminal.Answer{Error: "The terminal’s service isn’t running."})
		return
	}
	defer c.Close()
	out := json.NewEncoder(c)
	if out.Encode(l) != nil {
		return
	}
	go func() { // to the phone
		defer ws.Close()
		from := bufio.NewReader(c)
		line, err := from.ReadBytes('\n')
		var a terminal.Answer
		if err != nil || json.Unmarshal(line, &a) != nil {
			answer(terminal.Answer{Error: "The login didn’t work. The TV’s log says why."})
			return
		}
		answer(a)
		buf := make([]byte, 16<<10)
		for {
			n, err := from.Read(buf)
			if n > 0 && ws.WriteBinary(buf[:n]) != nil {
				return
			}
			if err != nil {
				_ = ws.write(0x8, nil)
				return
			}
		}
	}()
	for {
		b, err := ws.Read()
		if err != nil {
			return
		}
		var m terminal.Input
		if json.Unmarshal(b, &m) == nil && out.Encode(m) != nil {
			return
		}
	}
}
