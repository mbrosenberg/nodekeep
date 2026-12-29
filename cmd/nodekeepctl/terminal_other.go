//go:build !linux

package main

import "golang.org/x/sys/unix"

// Nodekeep runs on Linux only. This is for development on macOS.
const getTermios, setTermios = unix.TIOCGETA, unix.TIOCSETA
