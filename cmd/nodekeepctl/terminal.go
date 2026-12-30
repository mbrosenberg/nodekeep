package main

import (
	"os"
	"os/signal"

	"golang.org/x/sys/unix"
)

func isTerminal(file *os.File) bool {
	_, err := unix.IoctlGetTermios(int(file.Fd()), unix.TCGETS)
	return err == nil
}

// hideInput stops the terminal from showing what the user types, until restore is
// called or the user interrupts the program.
func hideInput() (restore func(), err error) {
	fd := int(os.Stdin.Fd())
	before, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return nil, err
	}
	hidden := *before
	hidden.Lflag &^= unix.ECHO
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &hidden); err != nil {
		return nil, err
	}
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt)
	show := func() { _ = unix.IoctlSetTermios(fd, unix.TCSETS, before) }
	go func() {
		if _, ok := <-interrupted; ok {
			show()
			os.Exit(1)
		}
	}()
	return func() { signal.Stop(interrupted); close(interrupted); show() }, nil
}
