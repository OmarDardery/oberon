package terminal_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/OmarDardery/oberon/internal/terminal"
	"github.com/OmarDardery/oberon/internal/terminal/fake"
)

type session struct {
	t    *testing.T
	c    net.Conn
	r    *bufio.Reader
	over chan struct{}
}

func dial(t *testing.T, s *terminal.Service) *session {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ends [2]net.Conn
	for i, fd := range fds {
		f := os.NewFile(uintptr(fd), "socket")
		if ends[i], err = net.FileConn(f); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	a, b := ends[0], ends[1]
	over := make(chan struct{})
	go func() { _ = s.Serve(b); close(over) }()
	t.Cleanup(func() { a.Close(); <-over })
	return &session{t, a, bufio.NewReader(a), over}
}

func (s *session) login(user, password string) string {
	s.t.Helper()
	json.NewEncoder(s.c).Encode(terminal.Login{User: user, Password: password, Rows: 31, Cols: 77})
	var a terminal.Answer
	line, err := s.r.ReadBytes('\n')
	if err != nil || json.Unmarshal(line, &a) != nil {
		s.t.Fatalf("answer: %q, %v", line, err)
	}
	return a.Error
}

func (s *session) say(m terminal.Input) { json.NewEncoder(s.c).Encode(m) }

// until reads what the shell prints up to some text.
func (s *session) until(want string) string {
	s.t.Helper()
	_ = s.c.SetReadDeadline(time.Now().Add(10 * time.Second))
	var got strings.Builder
	for !strings.Contains(got.String(), want) {
		b, err := s.r.ReadByte()
		if err != nil {
			s.t.Fatalf("got %q, want %q: %v", got.String(), want, err)
		}
		got.WriteByte(b)
	}
	return got.String()
}

func (s *session) ends() {
	s.t.Helper()
	select {
	case <-s.over:
	case <-time.After(10 * time.Second):
		s.t.Fatal("the service goes on")
	}
}

func TestShell(t *testing.T) {
	s := dial(t, fake.Service(t))
	if e := s.login("omar", fake.Password); e != "" {
		t.Fatal(e)
	}
	if got := s.until("$ "); !strings.HasPrefix(got, "Welcome.") {
		t.Errorf("before the shell: %q", got)
	}
	s.say(terminal.Input{Text: "stty size; echo $TERM\r"})
	s.until("31 77\r\nxterm-256color")
	s.say(terminal.Input{Rows: 20, Cols: 40})
	s.say(terminal.Input{Text: "stty size\r"})
	s.until("20 40")
	// Something in the background doesn't keep the terminal open.
	s.say(terminal.Input{Text: "sleep 30 & echo $!; exit\r"})
	go io.Copy(io.Discard, s.r)
	s.ends()
}

// When the page is gone, the shell ends, also while a program runs. What
// ignores that is systemd's to end; the boot test looks at it.
func TestPageGoes(t *testing.T) {
	s := dial(t, fake.Service(t))
	if e := s.login("omar", fake.Password); e != "" {
		t.Fatal(e)
	}
	s.until("$ ")
	s.say(terminal.Input{Text: "echo pid=$$.; sleep 100\r"})
	pid := 0
	for pid == 0 {
		_, after, _ := strings.Cut(s.until("\n"), "pid=")
		fmt.Sscanf(after, "%d", &pid)
	}
	s.c.Close()
	s.ends()
	for end := time.Now().Add(10 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the shell goes on")
		}
	}
}

func TestIdle(t *testing.T) {
	sv := fake.Service(t)
	sv.Idle = time.Second
	s := dial(t, sv)
	s.login("omar", fake.Password)
	s.until("nothing happened")
	s.ends()
}

func TestRefused(t *testing.T) {
	sv := fake.Service(t)
	now := time.Now()
	sv.Now = func() time.Time { return now }
	try := func(user, password, want string) {
		t.Helper()
		if e := dial(t, sv).login(user, password); (want == "") != (e == "") || !strings.Contains(e, want) {
			t.Errorf("%s with %q: %q, want %q", user, password, e, want)
		}
	}
	// These don't get as far as a try.
	for range 6 {
		try("root", fake.Password, "Root")
		try("tv", fake.Password, "may not use")
		try("omar", "", "Wrong")
		try("omar", "a\nb", "Wrong")
	}
	for range 4 {
		try("omar", "wrong", "Wrong")
	}
	try("omar", fake.Password, "") // starts the count again
	for range 5 {
		try("omar", "wrong", "Wrong")
	}
	try("omar", fake.Password, "again in 10 minutes")
	now = now.Add(11 * time.Minute)
	for range 5 {
		try("omar", "wrong", "Wrong")
	}
	try("omar", fake.Password, "again in 20 minutes")
	now = now.Add(21 * time.Minute)
	try("omar", fake.Password, "")

	// su that lets somebody in without a question is not to be used.
	sv.LoggedIn = func(int, int) bool { return true }
	try("omar", fake.Password, "didn’t ask")
}
