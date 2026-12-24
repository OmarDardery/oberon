// Package terminal gives a paired phone a shell on this machine, after a login
// with a user's password.
//
// systemd starts the service for each connection to its socket, as a user of
// its own that has no rights. It doesn't look at passwords itself: it runs su
// and types the password there. When the service ends, systemd ends whatever
// is left of the shell.
package terminal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/OmarDardery/oberon/internal/file"
	"github.com/OmarDardery/oberon/internal/tries"
)

// Login is the first message on the socket, one line of JSON. The service
// answers with a line, Answer. After that it sends what the shell prints as it
// is, and takes lines with Input.
type Login struct {
	User     string `json:"user"`
	Password string `json:"password"`
	Phone    string `json:"phone"` // for the log
	Rows     uint16 `json:"rows"`
	Cols     uint16 `json:"cols"`
}

// Answer to a Login. Without an error the shell is there.
type Answer struct {
	Error string `json:"error,omitempty"`
}

// Input is what somebody typed, or a new size.
type Input struct {
	Text string `json:"text,omitempty"`
	Rows uint16 `json:"rows,omitempty"`
	Cols uint16 `json:"cols,omitempty"`
}

// Service logs in the users that the config names.
type Service struct {
	Users []string
	State string // its own folder, for the count of wrong passwords
	Su    string
	Log   *slog.Logger
	// Idle ends a shell that nobody types in and that prints nothing.
	Idle time.Duration

	// Tests replace these.
	Now      func() time.Time
	Lookup   func(name string) (*user.User, error)
	LoggedIn func(su, uid int) bool
}

const (
	// su answers a wrong password only after a few seconds.
	patience = 30 * time.Second
	poll     = 20 * time.Millisecond
)

var errWrong = errors.New("Wrong password, or this user can’t log in.")

// Serve does one login and one shell. It returns when that is over.
func (s *Service) Serve(c net.Conn) error {
	defer c.Close()
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.Lookup == nil {
		s.Lookup = user.Lookup
	}
	if s.LoggedIn == nil {
		s.LoggedIn = loggedIn
	}
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	in := json.NewDecoder(c)
	var l Login
	if err := in.Decode(&l); err != nil {
		return err
	}
	_ = c.SetReadDeadline(time.Time{})
	sh, err := s.login(l)
	var a Answer
	if err != nil {
		s.Log.Warn("no login", "user", l.User, "phone", l.Phone, "err", err)
		a.Error = err.Error()
	}
	if werr := json.NewEncoder(c).Encode(a); err != nil {
		return werr
	} else if werr != nil {
		sh.end()
		return werr
	}
	s.Log.Info("a shell is open", "user", l.User, "phone", l.Phone)
	why := s.relay(sh, c, in)
	s.Log.Info("the shell is closed", "user", l.User, "phone", l.Phone, "why", why)
	return nil
}

// shell is su with the user's shell in it.
type shell struct {
	cmd    *exec.Cmd
	master *os.File
	ended  chan struct{} // closed when su has
	first  []byte        // printed while logging in
}

// end hangs up, as closing a terminal window does.
func (sh *shell) end() {
	sh.master.Close()
	// su itself; the rest belongs to somebody else and is systemd's to end.
	_ = syscall.Kill(-sh.cmd.Process.Pid, syscall.SIGHUP)
}

func (s *Service) login(l Login) (*shell, error) {
	if !slices.Contains(s.Users, l.User) {
		return nil, errors.New("This user may not use the terminal.")
	}
	u, err := s.Lookup(l.User)
	if err != nil {
		return nil, err
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil || uid == 0 {
		return nil, errors.New("Root can’t log in here. Log in as yourself and use sudo.")
	}
	// The terminal would act on a control character.
	if l.Password == "" || strings.ContainsFunc(l.Password, unicode.IsControl) {
		return nil, errWrong
	}

	// One try at a time, so that many at once don't get around the count.
	lock, err := os.OpenFile(filepath.Join(s.State, "lock"), os.O_CREATE|os.O_RDWR|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return nil, err
	}
	path := filepath.Join(s.State, "tries.json")
	var count tries.Count
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &count); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	save := func() error {
		data, _ := json.Marshal(count)
		return file.Write(path, data, 0o600)
	}
	if left := count.Left(s.Now()); left > 0 {
		return nil, fmt.Errorf("Wrong password too often. Try again in %d minutes.", int(math.Ceil(left.Minutes())))
	}

	sh, err := s.start(l)
	if err != nil {
		return nil, err
	}
	if err := s.askedForPassword(sh, uid); err != nil {
		sh.end()
		return nil, err
	}
	count.Take(s.Now())
	if err := save(); err != nil {
		sh.end()
		return nil, err
	}
	if err := s.typePassword(sh, uid, l.Password); err != nil {
		sh.end()
		return nil, err
	}
	count = tries.Count{}
	if err := save(); err != nil {
		sh.end()
		return nil, err
	}
	return sh, nil
}

func (s *Service) start(l Login) (*shell, error) {
	master, slave, err := openPTY()
	if err != nil {
		return nil, err
	}
	defer slave.Close()
	_ = setSize(master, l.Rows, l.Cols)
	cmd := exec.Command(s.Su, "-l", l.User)
	cmd.Env = []string{"TERM=xterm-256color", "PATH=" + os.Getenv("PATH")}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		master.Close()
		return nil, err
	}
	sh := &shell{cmd: cmd, master: master, ended: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(sh.ended)
	}()
	return sh, nil
}

// askedForPassword waits until su does.
func (s *Service) askedForPassword(sh *shell, uid int) error {
	for end := time.Now().Add(patience); time.Now().Before(end); time.Sleep(poll) {
		select {
		case <-sh.ended:
			return errWrong
		default:
		}
		echo, err := echoes(sh.master)
		// In this order: a shell turns the echo off as well.
		if s.LoggedIn(sh.cmd.Process.Pid, uid) {
			return errors.New("su didn’t ask for a password, so the terminal stays closed.")
		}
		if err == nil && !echo {
			return nil
		}
	}
	return errors.New("su didn’t ask for a password.")
}

// typePassword answers su, and waits until it has started the shell.
func (s *Service) typePassword(sh *shell, uid int, password string) error {
	if _, err := io.WriteString(sh.master, password+"\n"); err != nil {
		return err
	}
	buf := make([]byte, 4096)
	for end := time.Now().Add(patience); time.Now().Before(end); {
		// First whether it was there, then what it printed: nothing gets lost.
		in := s.LoggedIn(sh.cmd.Process.Pid, uid)
		_ = sh.master.SetReadDeadline(time.Now().Add(poll))
		n, err := sh.master.Read(buf)
		sh.first = append(sh.first, buf[:n]...)
		if in {
			// Without su's question, and the end of its line.
			if _, after, ok := bytes.Cut(sh.first, []byte("\n")); ok {
				sh.first = after
			}
			return sh.master.SetReadDeadline(time.Time{})
		}
		if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			return errWrong
		}
	}
	return errors.New("The login asks for more than a password, which the terminal can’t answer.")
}

// loggedIn says whether su has started a program as the user: only after it
// took the password.
func loggedIn(su, uid int) bool {
	dirs, _ := filepath.Glob("/proc/[0-9]*")
	for _, d := range dirs {
		data, err := os.ReadFile(d + "/status")
		if err != nil {
			continue
		}
		parent, real := -1, -1
		for line := range strings.Lines(string(data)) {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			switch f[0] {
			case "PPid:":
				parent, _ = strconv.Atoi(f[1])
			case "Uid:":
				real, _ = strconv.Atoi(f[1])
			}
		}
		if real == uid && (parent == su || filepath.Base(d) == strconv.Itoa(su)) {
			return true
		}
	}
	return false
}

// relay carries everything between the shell and the phone until one of them
// is gone or nothing has happened for a while. It says why it ended.
func (s *Service) relay(sh *shell, c net.Conn, in *json.Decoder) string {
	defer sh.end()
	quiet := time.NewTimer(s.Idle)
	defer quiet.Stop()
	over := make(chan string, 3)
	go func() { // to the shell
		for {
			var m Input
			if in.Decode(&m) != nil {
				over <- "the page is gone"
				return
			}
			quiet.Reset(s.Idle)
			if m.Rows > 0 && m.Cols > 0 {
				_ = setSize(sh.master, m.Rows, m.Cols)
			}
			// A program that doesn't read must not keep us from noticing that
			// the page is gone.
			_ = sh.master.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_, _ = io.WriteString(sh.master, m.Text)
		}
	}()
	go func() { // to the phone
		buf := sh.first
		for {
			if len(buf) > 0 {
				if _, err := c.Write(buf); err != nil {
					over <- "the page is gone"
					return
				}
				quiet.Reset(s.Idle)
			}
			next := make([]byte, 16<<10)
			n, err := sh.master.Read(next)
			if buf = next[:n]; n == 0 && err != nil {
				over <- "the shell ended"
				return
			}
		}
	}()
	select {
	case why := <-over:
		return why
	case <-sh.ended:
		// Something in the background may hold on to the terminal. What was
		// printed last still goes out.
		_ = sh.master.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		return <-over
	case <-quiet.C:
		_, _ = fmt.Fprintf(c, "\r\n[Closed: nothing happened for %d minutes.]\r\n", int(s.Idle.Minutes()))
		return "nothing happened"
	}
}
