package proc

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	sysProcInfo   = 336
	pidRusageCall = 9
	// Offsets in struct rusage_info_v0, which starts with a UUID.
	userTimeAt   = 16
	systemTimeAt = 24
	footprintAt  = 16 + 7*8
	rusageSize   = 16 + 10*8
)

// native asks the kernel directly. Running ps takes about 35 ms of CPU.
func native() (Table, error) {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return Table{}, err
	}
	if len(procs) == 0 {
		return Table{}, errors.New("the kernel listed no processes")
	}
	t := newTable(len(procs))
	t.arguments = arguments
	for _, k := range procs {
		p := Process{PID: int(k.Proc.P_pid), PPID: int(k.Eproc.Ppid)}
		if u, ok := usageOf(p.PID); ok {
			p.Memory, p.CPU = u.footprint, u.cpu
		}
		// The same form that ps uses when it can't read the arguments.
		p.Command = "(" + unix.ByteSliceToString(k.Proc.P_comm[:]) + ")"
		t.add(p)
	}
	return t, nil
}

type rusage struct {
	footprint int64
	cpu       time.Duration
}

// usageOf fails for processes of other users. The footprint is the number
// Activity Monitor shows. Resident memory counts code shared with other
// programs, and misses what was compressed or swapped.
func usageOf(pid int) (rusage, bool) {
	var raw [rusageSize]byte
	_, _, errno := syscall.Syscall6(sysProcInfo, pidRusageCall, uintptr(pid), 0, 0, uintptr(unsafe.Pointer(&raw)), 0)
	if errno != 0 {
		return rusage{}, false
	}
	at := func(offset int) uint64 { return binary.LittleEndian.Uint64(raw[offset:]) }
	ticks := at(userTimeAt) + at(systemTimeAt)
	return rusage{int64(at(footprintAt)), time.Duration(float64(ticks) * tickLength())}, true
}

func footprint(pid int) (int64, bool) {
	u, ok := usageOf(pid)
	return u.footprint, ok
}

// tickLength is in nanoseconds. Apple silicon counts CPU time in 24 MHz ticks.
var tickLength = sync.OnceValue(func() float64 {
	hz, err := unix.SysctlUint64("hw.tbfrequency")
	if err != nil || hz == 0 {
		return 1
	}
	return 1e9 / float64(hz)
})

// arguments reads a count, the program's path, padding, then the arguments.
func arguments(pid int) (string, bool) {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(raw) < 4 {
		return "", false
	}
	count := int(binary.LittleEndian.Uint32(raw))
	_, rest, ok := bytes.Cut(raw[4:], []byte{0})
	if !ok || count < 1 {
		return "", false
	}
	rest = bytes.TrimLeft(rest, "\x00")
	var args []string
	for len(args) < count && len(rest) > 0 {
		var arg []byte
		arg, rest, _ = bytes.Cut(rest, []byte{0})
		args = append(args, string(arg))
	}
	command := lineBreaks.Replace(strings.TrimSpace(strings.Join(args, " ")))
	return command, command != ""
}

// lineBreaks escapes like ps does, so that rules see the same text from both.
var lineBreaks = strings.NewReplacer("\n", `\012`, "\t", `\011`, "\r", `\015`)
