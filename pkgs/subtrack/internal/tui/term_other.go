//go:build !linux

package tui

import "fmt"

type termState struct{}

func isTerminal(_ uintptr) bool {
	return false
}

func makeRaw(_ uintptr) (*termState, error) {
	return nil, fmt.Errorf("raw watch mode is only supported on Linux terminals")
}

func restoreTerm(_ uintptr, _ *termState) error {
	return nil
}
