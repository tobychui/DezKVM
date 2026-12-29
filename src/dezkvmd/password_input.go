package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
	"imuslab.com/dezkvm/dezkvmd/mod/auth"
)

// readNewPassword asks for a password twice without showing it. Input that is
// not a terminal gives the password in one line.
func readNewPassword(in *os.File, out io.Writer) (string, error) {
	if !term.IsTerminal(int(in.Fd())) {
		return passwordLine(in)
	}
	ask := func(prompt string) (string, error) {
		fmt.Fprint(out, prompt)
		typed, err := term.ReadPassword(int(in.Fd()))
		fmt.Fprintln(out)
		return string(typed), err
	}
	password, err := ask("Enter new password: ")
	if err != nil {
		return "", err
	}
	if err := auth.CheckPassword(password); err != nil {
		return "", err
	}
	again, err := ask("Enter it again: ")
	if err != nil {
		return "", err
	}
	if password != again {
		return "", errors.New("the two passwords are different")
	}
	return password, nil
}

// passwordLine reads one line. Spaces belong to the password.
func passwordLine(in io.Reader) (string, error) {
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	password := strings.TrimRight(line, "\r\n")
	return password, auth.CheckPassword(password)
}
