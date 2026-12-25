package ui

import (
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"golang.org/x/sys/unix"
)

const (
	enterScreen = "\x1b[?1049h\x1b[?25l\x1b[?2004h"
	leaveScreen = "\x1b[?1004l\x1b[?2004l\x1b[?25h\x1b[?1049l"
	reportFocus = "\x1b[?1004h"
)

// Run shows the sleeping screen until the user picks something. Every sleeping
// tab runs one, so it's a plain loop: Bubble Tea takes twice the memory. It
// leaves nothing behind that reads the terminal, because an agent comes next.
func (m Sleep) Run() (Choice, error) {
	in, out := os.Stdin, os.Stdout
	before, err := term.MakeRaw(in.Fd())
	if err != nil {
		return Closed, err
	}
	defer term.Restore(in.Fd(), before)

	wake, signals, stop, err := signalPipe()
	if err != nil {
		return Closed, err
	}
	defer stop()

	out.WriteString(enterScreen + reportFocus)
	defer out.WriteString(leaveScreen)

	var keys keyReader
	seen := visit{started: time.Now()}
	buf := make([]byte, 1024)
	shown := ""
	for {
		m.now = time.Now()
		m.width, m.height, _ = term.GetSize(out.Fd())
		if frame := m.frame(); frame != shown {
			if _, err := out.WriteString(frame); err != nil {
				return Closed, nil
			}
			shown = frame
		}

		next := nextMinute(m.Nap.NappedAt, m.now)
		if due, ok := seen.due(); ok && m.Auto {
			if !m.now.Before(due) {
				return Wake, nil
			}
			if due.Before(next) {
				next = due
			}
		}
		typed, signaled, err := waitFor(int(in.Fd()), int(wake.Fd()), next.Sub(m.now))
		if err != nil {
			return Closed, err
		}
		if signaled {
			wake.Read(buf)
			select {
			case <-signals:
				return Closed, nil
			default:
				// A resize can leave parts of the old frame behind.
				shown = ""
			}
		}
		if !typed && !signaled && m.Minute != nil {
			m.Minute(&m)
		}
		if !typed {
			continue
		}
		n, err := in.Read(buf)
		if n == 0 || err != nil {
			return Closed, nil
		}
		for _, key := range keys.read(string(buf[:n])) {
			switch key {
			case focusIn, focusOut:
				seen.focus(key == focusIn, time.Now())
				if key == focusIn && m.Nap.Unread {
					m.Nap.Unread = false
					if m.Seen != nil {
						m.Seen()
					}
				}
			case keyEnter, keyWake:
				return Wake, nil
			case keyShell:
				return Shell, nil
			case keyQuit:
				return Quit, nil
			}
		}
	}
}

func (m Sleep) frame() string {
	lines := strings.Split(m.Render(), "\n")
	if m.height > 0 && len(lines) > m.height {
		lines = lines[:m.height]
	}
	// Synchronized output, so that no half drawn frame shows.
	return "\x1b[?2026h\x1b[H" + strings.Join(lines, "\x1b[K\r\n") + "\x1b[K\x1b[J\x1b[?2026l"
}

// nextMinute is when "asleep 5m" becomes "asleep 6m".
func nextMinute(from, now time.Time) time.Time {
	left := time.Minute - now.Sub(from)%time.Minute
	return now.Add(min(max(left, time.Second), time.Minute))
}

// signalPipe makes signals visible to select. The channel closes when the
// program has to stop. Any other wakeup is a resize.
func signalPipe() (*os.File, <-chan struct{}, func(), error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, err
	}
	caught := make(chan os.Signal, 4)
	ending := make(chan struct{})
	signal.Notify(caught, syscall.SIGWINCH, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	go func() {
		ended := false
		for s := range caught {
			if s != syscall.SIGWINCH && !ended {
				ended = true
				close(ending)
			}
			w.Write([]byte{0})
		}
		w.Close()
	}()
	return r, ending, func() {
		signal.Stop(caught)
		close(caught)
		r.Close()
	}, nil
}

func waitFor(input, wake int, timeout time.Duration) (typed, signaled bool, err error) {
	var set unix.FdSet
	set.Set(input)
	set.Set(wake)
	left := unix.NsecToTimeval(max(timeout, 0).Nanoseconds())
	_, err = unix.Select(max(input, wake)+1, &set, nil, nil, &left)
	if err == unix.EINTR {
		return false, false, nil
	}
	return err == nil && set.IsSet(input), err == nil && set.IsSet(wake), err
}
