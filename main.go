/*
 * Copyright (c) 2026 Vadim Vygonets <vadik@vygo.net>
 *
 * Permission to use, copy, modify, and distribute this software for any
 * purpose with or without fee is hereby granted, provided that the above
 * copyright notice and this permission notice appear in all copies.
 *
 * THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES
 * WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF
 * MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR
 * ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
 * WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER IN AN
 * ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING OUT OF
 * OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.
 */

package main

import (
	"bufio"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
)

const (
	socket    = "/var/run/acpid.socket"
	envEvent  = "LINE"
	envMissed = "MISSED"
)

var env []string

func environ() []string {
	return append(make([]string, 0, len(env)+2), env...)
}

type match struct {
	pattern string         // glob or regexp as given on the command lnie
	re      *regexp.Regexp // regexp generated from pattern
	cmdline string         // command line
	m       sync.Mutex     // mutex for cmd, pending and missed
	cmd     *exec.Cmd      // running process
	pending string         // pending ACPI event
	missed  int            // missed ACPI events
}

var cmds []match

func (m *match) init(pattern, cmdline string) error {
	m.pattern = pattern
	m.cmdline = cmdline
	var err error
	m.re, err = regexp.Compile(mkregexp(pattern))
	return err
}

func (m *match) start(line string) {
	if m.cmd != nil {
		// avoid printing while holding the mutex
		log.Print(m.pattern, ": already running")
	}
	m.m.Lock()
	defer m.m.Unlock()
	if m.cmd != nil {
		if m.pending != "" {
			m.missed++
		}
		m.pending = line
		return
	}
	m.exec(line)
}

func (m *match) exec(line string) {
	m.cmd = exec.Command("/bin/sh", "-c", m.cmdline)
	m.cmd.Env = append(environ(), envEvent+"="+line)
	if m.missed != 0 {
		m.cmd.Env = append(m.cmd.Env,
			fmt.Sprintf(envMissed+"=%d", m.missed))
		m.missed = 0
	}
	go m.run()
}

func (m *match) run() {
	m.cmd.Stdout = os.Stdout
	m.cmd.Stderr = os.Stderr
	if err := m.cmd.Run(); err != nil {
		log.Println(m.pattern+":", err)
	}
	m.m.Lock()
	defer m.m.Unlock()
	m.cmd = nil
	if m.pending != "" {
		m.exec(m.pending)
		m.pending = ""
	}
}

func mkregexp(s string) string {
	if s == "" || s[0] == '^' {
		return s
	}

	var b strings.Builder
	b.WriteRune('^')
	for _, v := range s {
		switch v {
		case '?':
			b.WriteString("[^ ]")
		case '-':
			b.WriteString("[^ ]*")
		case '*':
			b.WriteString(".*")
		default:
			if strings.IndexRune("$()+.[\\]^{|}", v) != -1 {
				b.WriteRune('\\')
			}
			b.WriteRune(v)
		}
	}
	b.WriteRune('$')
	return b.String()
}

func usage() {
	os.Stderr.WriteString(`Usage:
  ` + os.Args[0] + ` pattern command [pattern command...]

acpirun reads ACPI events from the acpid socket.  When an event is
received, it's matched against each pattern in order given on the
command line, and the command corresponsing to the first matching
pattern is run.


EVENTS

ACPI events are received from the ACPI daemon socket as text lines.
Events can be monitored using acpi_listen(8) or by running:
  ` + os.Args[0] + ` '' 'echo $` + envEvent + `'


PATTERNS

Patterns have the following syntax:

An empty string ("") matches any event.  If used, it should appear
last.

A string starting with "^" is a regular expression as implemented by
the Go regexp package.  The regexp specification is available via
"go doc regexp/syntax" and from https://pkg.go.dev/regexp/syntax .

Any other pattern is interpreted a simple glob matching the whole
event.  The globs are intentionally limited and can not express any
pattern, e.g., there's no quoting of special characters.  The
characters in the globs match as follows:

  ?     matches any character except SPACE (' ').
  -     matches zero or more characters except SPACE (' ').
  *     matches any sequence of zero or more characters.
  Any other character matches itself.


COMMANDS

Commands are run through /bin/sh with stdin set to /dev/null and the
environment variable $` + envEvent + ` set to the event.

No more than one process corresponding to the same pattern is run
simultaneously.  If events matching the pattern arrive while the
process is still running, when it finishes the command will be run
once again with $` + envEvent + ` set to the last such event.  If more than one
matching event has arrived, the environment variable $` + envMissed + ` will be
set to the number of missed events.

Commands for different patterns can run simultaneously.
`)
	os.Exit(2)
}

func parseArgs() {
	args := os.Args[1:]
	if len(args) == 0 || len(args)%2 != 0 {
		usage()
	}
	cmds = make([]match, len(args)/2)
	for i := range cmds {
		if err := cmds[i].init(args[0], args[1]); err != nil {
			fmt.Fprintf(os.Stderr, "%q: %v\n", args[0], err)
			os.Exit(2)
		}
		args = args[2:]
	}
}

func openSocket() (*net.UnixConn, error) {
	if ua, err := net.ResolveUnixAddr("unix", socket); err != nil {
		return nil, err
	} else {
		return net.DialUnix(ua.Net, nil, ua)
	}
}

func main() {
	log.SetPrefix("acpirun: ")
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	parseArgs()

	c, err := openSocket()
	if err != nil {
		log.Fatal(err)
	}
	defer c.Close()

	os.Unsetenv(envEvent)
	os.Unsetenv(envMissed)
	env = os.Environ()

	sc := bufio.NewScanner(c)
	for sc.Scan() {
		s := sc.Text()
		for k := range cmds {
			if cmds[k].re.MatchString(s) {
				cmds[k].start(s)
				break
			}
		}
	}
	if err = sc.Err(); err != nil {
		log.Fatal(err)
	}
	log.Fatal("socket closed")
}
