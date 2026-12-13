//go:build linux

package tui

import (
	"fmt"
	"syscall"
	"unsafe"
)

type termState struct {
	termios syscall.Termios
}

func isTerminal(fd uintptr) bool {
	var t syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(syscall.TCGETS), uintptr(unsafe.Pointer(&t)))
	return errno == 0
}

func makeRaw(fd uintptr) (*termState, error) {
	var oldState syscall.Termios
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(syscall.TCGETS), uintptr(unsafe.Pointer(&oldState))); errno != 0 {
		return nil, fmt.Errorf("tcgets failed: %w", errno)
	}

	newState := oldState
	// Disable canonical mode, echo, and extended processing; keep ISIG off so Ctrl-C is read cleanly.
	newState.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	newState.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	newState.Cflag &^= syscall.CSIZE | syscall.PARENB
	newState.Cflag |= syscall.CS8
	newState.Cc[syscall.VMIN] = 1
	newState.Cc[syscall.VTIME] = 0

	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(syscall.TCSETS), uintptr(unsafe.Pointer(&newState))); errno != 0 {
		return nil, fmt.Errorf("tcsets failed: %w", errno)
	}

	return &termState{termios: oldState}, nil
}

func restoreTerm(fd uintptr, st *termState) error {
	if st == nil {
		return nil
	}
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(syscall.TCSETS), uintptr(unsafe.Pointer(&st.termios))); errno != 0 {
		return fmt.Errorf("restore terminal failed: %w", errno)
	}
	return nil
}
