package ui

import (
	"strconv"
	"strings"
)

type input int

const (
	focusIn input = iota
	focusOut
	keyEnter
	keyWake
	keyShell
	keyQuit
)

const pasteEnd = "\x1b[201~"

// keyReader turns terminal input into the few keys the sleeping screen knows.
// Everything else is dropped, above all pasted text and longer sequences whose
// letters could pass for a key.
type keyReader struct {
	pending string
	pasting bool
}

func (k *keyReader) read(data string) []input {
	if k.pending == "\x1b" && data != "" && !strings.ContainsAny(data[:1], "[O]P_^") {
		// That was the Esc key by itself.
		k.pending = ""
	}
	s := k.pending + data
	k.pending = ""
	var out []input
	for s != "" {
		if k.pasting {
			_, rest, ok := strings.Cut(s, pasteEnd)
			if !ok {
				k.pending = s[max(len(s)-len(pasteEnd)+1, 0):]
				return out
			}
			k.pasting, s = false, rest
			continue
		}
		if s[0] != '\x1b' {
			if in, ok := plainKey(rune(s[0])); ok {
				out = append(out, in)
			}
			s = s[1:]
			continue
		}
		if s == "\x1b" {
			// The Esc key, or the start of a sequence. The next read tells.
			k.pending = s
			return out
		}
		n := sequence(s)
		if n == 0 {
			k.pending = s
			return out
		}
		switch seq := s[:n]; seq {
		case "\x1b[I":
			out = append(out, focusIn)
		case "\x1b[O":
			out = append(out, focusOut)
		case "\x1b[200~":
			k.pasting = true
		default:
			if in, ok := kittyKey(seq); ok {
				out = append(out, in)
			}
		}
		s = s[n:]
	}
	return out
}

// sequence returns the length of the escape sequence s starts with, or 0 when
// the rest of it hasn't arrived.
func sequence(s string) int {
	switch s[1] {
	case '[':
		for i := 2; i < len(s); i++ {
			if s[i] >= 0x40 && s[i] <= 0x7e {
				return i + 1
			}
		}
		return 0
	case 'O':
		if len(s) < 3 {
			return 0
		}
		return 3
	case ']', 'P', '_', '^':
		bell, end := strings.IndexByte(s, '\a'), strings.Index(s, "\x1b\\")
		switch {
		case bell >= 0 && (end < 0 || bell < end):
			return bell + 1
		case end >= 0:
			return end + 2
		}
		return 0
	}
	return 2
}

func plainKey(r rune) (input, bool) {
	switch r {
	case '\r', '\n':
		return keyEnter, true
	case 'w':
		return keyWake, true
	case 's', 0x03:
		return keyShell, true
	case 'q':
		return keyQuit, true
	}
	return 0, false
}

// kittyKey reads ESC [ code ; modifiers:event u.
func kittyKey(seq string) (input, bool) {
	body, ok := strings.CutSuffix(strings.TrimPrefix(seq, "\x1b["), "u")
	if !ok {
		return 0, false
	}
	key, rest, _ := strings.Cut(body, ";")
	key, _, _ = strings.Cut(key, ":")
	code, err := strconv.Atoi(key)
	if err != nil {
		return 0, false
	}
	mods, _, _ := strings.Cut(rest, ";")
	mods, event, _ := strings.Cut(mods, ":")
	const release = "3"
	const capsAndNum = 64 | 128
	held, _ := strconv.Atoi(mods)
	held = max(held-1, 0) &^ capsAndNum
	const ctrl = 4
	switch {
	case event == release:
		return 0, false
	case held == ctrl && code == 'c':
		return keyShell, true
	case held != 0:
		return 0, false
	}
	return plainKey(rune(code))
}
