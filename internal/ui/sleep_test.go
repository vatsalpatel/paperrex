package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/vatsalpatel/paperrex/internal/state"
)

func TestKeys(t *testing.T) {
	for name, tc := range map[string]struct {
		chunks []string
		want   []input
	}{
		"plain":                 {[]string{"\r", "w", "s", "\x03", "q"}, []input{keyEnter, keyWake, keyShell, keyShell, keyQuit}},
		"focus":                 {[]string{"\x1b[O\x1b[I"}, []input{focusOut, focusIn}},
		"other letters":         {[]string{"xyzWSQ \t"}, nil},
		"arrows and F keys":     {[]string{"\x1b[A\x1bOB\x1b[1;5C\x1b[15~\x1bOq\x1bOs"}, nil},
		"alt+w":                 {[]string{"\x1bw"}, nil},
		"esc, then enter":       {[]string{"\x1b", "\r"}, []input{keyEnter}},
		"esc, then w":           {[]string{"\x1b", "w"}, []input{keyWake}},
		"paste split at esc":    {[]string{"\x1b", "[200~wq\r", "\x1b", "[201~w"}, []input{keyWake}},
		"split sequence":        {[]string{"\x1b[", "1;2", "s", "w"}, []input{keyWake}},
		"split focus":           {[]string{"\x1b[", "I"}, []input{focusIn}},
		"paste":                 {[]string{"\x1b[200~wq\r", "s\x1b[I\x1b[20", "1~w"}, []input{keyWake}},
		"terminal answers":      {[]string{"\x1b]11;rgb:ffff/w\x1b\\\x1b]0;q\a\x1bPsw\x1b\\"}, nil},
		"kitty":                 {[]string{"\x1b[13u\x1b[119;1u\x1b[99;5u\x1b[115;129u"}, []input{keyEnter, keyWake, keyShell, keyShell}},
		"kitty release and alt": {[]string{"\x1b[119;1:3u\x1b[119;3u\x1b[113;5u"}, nil},
		"kitty press":           {[]string{"\x1b[119::119;1:1u"}, []input{keyWake}},
	} {
		var k keyReader
		var got []input
		for _, c := range tc.chunks {
			got = append(got, k.read(c)...)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

func FuzzKeys(f *testing.F) {
	f.Add("\x1b[200~w\x1b[201~", 3)
	f.Fuzz(func(t *testing.T, s string, cut int) {
		var k keyReader
		cut = max(min(cut, len(s)), 0)
		k.read(s[:cut])
		k.read(s[cut:])
	})
}

func TestVisit(t *testing.T) {
	at := time.Unix(100, 0)
	due := func(events ...bool) (time.Time, bool) {
		v := visit{started: at}
		for i, in := range events {
			v.focus(in, at.Add(time.Duration(i)*time.Second))
		}
		return v.due()
	}
	for name, events := range map[string][]bool{"never seen": nil, "on screen all along": {true}, "left": {false}, "came and left": {false, true, false}} {
		if _, ok := due(events...); ok {
			t.Errorf("%s: wakes", name)
		}
	}
	if when, ok := due(false, true, false, true); !ok || !when.Equal(at.Add(3*time.Second+focusDelay)) {
		t.Errorf("came back: %v %v", when, ok)
	}
	v := visit{started: at}
	v.focus(true, at.Add(time.Minute))
	if when, ok := v.due(); !ok || !when.Equal(at.Add(time.Minute+focusDelay)) {
		t.Errorf("first visit, with no focus-out before it: %v %v", when, ok)
	}
}

func TestFrameFits(t *testing.T) {
	m := Sleep{Nap: state.Nap{Tab: "demo", LastReply: strings.Repeat("many words here ", 400) + "THE END", NappedAt: time.Now()}, width: 50, height: 12}
	frame := m.frame()
	lines := strings.Split(frame, "\r\n")
	if len(lines) > 12 || !strings.Contains(frame, "THE END") || !strings.Contains(frame, "enter wake") {
		t.Errorf("%d lines:\n%s", len(lines), frame)
	}
	for _, l := range lines {
		if lipgloss.Width(l) > 50 {
			t.Errorf("too wide: %q", l)
		}
	}
	m.height = 3
	if n := strings.Count(m.frame(), "\r\n"); n > 2 {
		t.Errorf("%d line breaks on a 3 line screen", n)
	}
}

func TestNextMinute(t *testing.T) {
	from := time.Unix(1000, 0)
	if got := nextMinute(from, from.Add(130*time.Second)).Sub(from); got != 180*time.Second {
		t.Errorf("got %s", got)
	}
	if got := nextMinute(from, from.Add(-time.Hour)).Sub(from.Add(-time.Hour)); got <= 0 || got > time.Minute {
		t.Errorf("a clock that went back waits %s", got)
	}
}
