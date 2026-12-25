package install

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/term"
)

// ui talks to the person at the terminal, and runs programs.
type ui struct {
	out      io.Writer
	in       *os.File
	lines    *bufio.Reader
	terminal bool
}

func newUI() ui {
	return ui{out: os.Stdout, in: os.Stdin, lines: bufio.NewReader(os.Stdin), terminal: term.IsTerminal(int(os.Stdin.Fd()))}
}

func (u ui) say(f string, a ...any)  { fmt.Fprintf(u.out, f+"\n", a...) }
func (u ui) warn(f string, a ...any) { u.say("  Warning: "+f, a...) }

func (u ui) ask(question, preset string) (string, error) {
	if !u.terminal {
		return "", errors.New("there is no terminal to ask at. Add --yes and the missing options")
	}
	if preset != "" {
		question += " [" + preset + "]"
	}
	fmt.Fprint(u.out, question+": ")
	s, err := u.lines.ReadString('\n')
	if s = strings.TrimSpace(s); s == "" && err == nil {
		s = preset
	}
	return s, err
}

func (u ui) confirm(question string) (bool, error) {
	s, err := u.ask(question+" (y/n)", "")
	s = strings.ToLower(s)
	return s == "y" || s == "yes", err
}

// secret reads a line without showing it. Without a terminal, it takes the
// first line of standard input.
func (u ui) secret(question string) (string, error) {
	if !u.terminal {
		s, err := u.lines.ReadString('\n')
		if s = strings.TrimSpace(s); s == "" {
			return "", errors.New("no token was given on standard input")
		} else if errors.Is(err, io.EOF) {
			err = nil
		}
		return s, err
	}
	fmt.Fprint(u.out, question)
	b, err := term.ReadPassword(int(u.in.Fd()))
	fmt.Fprintln(u.out)
	return strings.TrimSpace(string(b)), err
}

func (u ui) sh(name string, args ...string) (string, error) { return u.shIn("", name, args...) }

// shIn runs a program and returns its output. An error holds what the program
// said, so the person can look it up.
func (u ui) shIn(in, name string, args ...string) (string, error) {
	c := exec.Command(name, args...)
	c.Stdin = strings.NewReader(in)
	c.Dir = "/"
	c.Env = append(os.Environ(), "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_MODE=l",
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
	var out, all bytes.Buffer
	c.Stdout, c.Stderr = io.MultiWriter(&out, &all), &all
	if err := c.Run(); err != nil {
		return out.String(), fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, last(all.String(), 20))
	}
	return out.String(), nil
}

func last(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(l[max(0, len(l)-n):], "\n")
}

func (u ui) journal(unit string) string {
	out, _ := u.sh("journalctl", "-u", unit, "-n", "15", "--no-pager", "-o", "cat")
	return strings.TrimSpace(out)
}
