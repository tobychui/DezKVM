package main

import "golang.org/x/sys/unix"

const (
	ioctlGetTermios = unix.TIOCGETA
	ioctlSetTermios = unix.TIOCSETA
)

func setSpeed115200(t *unix.Termios) {
	t.Ispeed = 115200
	t.Ospeed = 115200
}

func defaultPortGlob() string { return "/dev/cu.usbmodem*" }
