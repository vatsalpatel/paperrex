// Package ui holds paperrex's screens.
package ui

import (
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/vatsalpatel/paperrex/internal/human"
	"github.com/vatsalpatel/paperrex/internal/state"
)

type Choice int

const (
	// Closed means the terminal went away. The nap goes on.
	Closed Choice = iota
	Wake
	Shell
	Quit
)

var (
	title = lipgloss.NewStyle().Bold(true)
	faint = lipgloss.NewStyle().Faint(true)
	fault = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
)

type Sleep struct {
	Nap   state.Nap
	Home  string
	Error string
	// Auto wakes when the pane gains focus.
	Auto bool
	// Seen runs when somebody first looks at an unread reply.
	Seen func()
	// Minute runs about once a minute and may change the settings above.
	Minute func(*Sleep)

	now    time.Time
	width  int
	height int
}

// Flicking past a tab shouldn't start an agent.
const focusDelay = 500 * time.Millisecond

// Rex reports the current focus when the screen starts. Focus that comes later
// means somebody arrived.
const settleTime = time.Second

// visit decides when a pane has been looked at for long enough to wake.
type visit struct {
	started time.Time
	// left is false while the pane has been on screen since the start. Rex
	// doesn't always report a focus-out first: a tab that never had the focus
	// gets only a focus-in.
	left    bool
	focused bool
	since   time.Time
}

func (v *visit) focus(in bool, now time.Time) {
	if !in || now.Sub(v.started) >= settleTime {
		v.left = true
	}
	v.focused, v.since = in, now
}

// due returns when to wake, and false when nobody came back to the pane.
func (v visit) due() (time.Time, bool) {
	return v.since.Add(focusDelay), v.left && v.focused
}

func (m Sleep) Render() string {
	width := m.width
	if width <= 0 {
		width = 80
	}
	now := m.now
	if now.IsZero() {
		now = time.Now()
	}
	const indent = 4
	inner := max(min(width-indent-2, 100), 10)
	pad := strings.Repeat(" ", indent)

	name := human.OneLine(m.Nap.Tab)
	if name == "" {
		name = m.Nap.Agent
	}
	facts := "asleep " + human.Duration(now.Sub(m.Nap.NappedAt))
	if m.Nap.FreedBytes > 0 {
		facts += " · freed " + human.Bytes(m.Nap.FreedBytes)
	}

	top := []string{
		"",
		"💤  " + title.Render(clip(name, inner)),
		pad + faint.Render(clip(human.OneLine(human.Path(m.Nap.CWD, m.Home)), inner)),
		pad + faint.Render(clip(facts, inner)),
		"",
	}
	bottom := []string{"", pad + clip("enter wake   s shell   q quit (forget this nap)", inner)}
	if m.Error != "" {
		bottom = append(bottom, pad+fault.Render(clip(human.OneLine(m.Error), inner)))
	}

	reply := strings.TrimSpace(human.Printable(m.Nap.LastReply))
	if reply == "" {
		return strings.Join(append(top, bottom...), "\n")
	}
	lines := strings.Split(lipgloss.NewStyle().Width(inner).Render(reply), "\n")
	// The end of a reply says what happened, so that's the part that stays.
	if room := m.height - len(top) - len(bottom) - 1; m.height > 0 && len(lines) > room {
		lines = append([]string{"…"}, lines[len(lines)-max(room-1, 1):]...)
	}
	body := []string{pad + faint.Render("last reply:")}
	for _, l := range lines {
		body = append(body, pad+strings.TrimRight(l, " "))
	}
	return strings.Join(append(append(top, body...), bottom...), "\n")
}

func clip(s string, width int) string { return ansi.Truncate(s, width, "…") }
