//go:build !linux && !darwin && !windows

package main

func ttys() (in, out bool) { return false, false }

func consoleWindow() string { return "none" }

func rawInput() (restore func()) { return func() {} }

func startChild() (int, error) { return 0, nil }
