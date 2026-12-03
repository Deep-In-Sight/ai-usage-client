//go:build !linux && !darwin && !windows

package pty

func start(Cmd) (Session, error) { return nil, ErrUnsupported }
