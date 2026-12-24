package terminal

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// ioctl works on a file without making it blocking, which File.Fd does.
func ioctl(f *os.File, req uintptr, arg unsafe.Pointer) error {
	c, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var errno syscall.Errno
	if err := c.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	}); err != nil {
		return err
	}
	if errno != 0 {
		return errno
	}
	return nil
}

// openPTY makes a pseudo terminal: our end and the program's.
func openPTY() (master, slave *os.File, err error) {
	// Not blocking, so that reads and writes take a deadline.
	fd, err := syscall.Open("/dev/ptmx", syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("/dev/ptmx: %w", err)
	}
	master = os.NewFile(uintptr(fd), "/dev/ptmx")
	var unlock int32
	var n uint32
	err = errors.Join(ioctl(master, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)), ioctl(master, syscall.TIOCGPTN, unsafe.Pointer(&n)))
	if err == nil {
		slave, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	}
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	return master, slave, nil
}

func setSize(master *os.File, rows, cols uint16) error {
	size := struct{ rows, cols, x, y uint16 }{rows: rows, cols: cols}
	return ioctl(master, syscall.TIOCSWINSZ, unsafe.Pointer(&size))
}

// echoes says whether the terminal shows what is typed. Programs turn that
// off to ask for a password.
func echoes(master *os.File) (bool, error) {
	var t syscall.Termios
	err := ioctl(master, syscall.TCGETS, unsafe.Pointer(&t))
	return t.Lflag&syscall.ECHO != 0, err
}
