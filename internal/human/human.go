// Package human formats values for people.
package human

import (
	"strconv"
	"strings"
	"time"
	"unicode"
)

func Duration(d time.Duration) string {
	minutes := int(d.Minutes())
	switch {
	case minutes < 1:
		return "under 1m"
	case minutes < 60:
		return strconv.Itoa(minutes) + "m"
	case minutes%60 == 0:
		return strconv.Itoa(minutes/60) + "h"
	}
	return strconv.Itoa(minutes/60) + "h " + strconv.Itoa(minutes%60) + "m"
}

// Age is a rougher Duration for narrow columns.
func Age(d time.Duration) string {
	hours := int(d.Hours())
	switch {
	case hours < 1:
		return strconv.Itoa(max(int(d.Minutes()), 0)) + "m"
	case hours < 48:
		return strconv.Itoa(hours) + "h"
	}
	return strconv.Itoa(hours/24) + "d"
}

func Bytes(n int64) string { return strconv.FormatInt(n>>20, 10) + " MB" }

func GB(n int64) string { return strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GB" }

func Path(path, home string) string {
	if path == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(path, home+"/"); ok && home != "" {
		return "~/" + rest
	}
	return path
}

// Printable drops control characters, so that text from a transcript or a tab
// label can't move the cursor or change terminal state.
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r):
			return -1
		}
		return r
	}, s)
}

func OneLine(s string) string { return strings.Join(strings.Fields(Printable(s)), " ") }
