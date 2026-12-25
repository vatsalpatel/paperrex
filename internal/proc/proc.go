// Package proc reads the process table.
package proc

import (
	"bufio"
	"bytes"
	"context"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Process struct {
	PID  int
	PPID int
	// Memory is what the process really uses. See usageOf.
	Memory  int64
	CPU     time.Duration
	Command string
}

type Table struct {
	At time.Time

	byPID    map[int]Process
	children map[int][]Process
	// arguments looks up a command line when somebody asks for the process.
	// Reading them all takes four times as long as the rest of a snapshot. A
	// process that is gone by then keeps its short name, which no rule takes
	// for a helper.
	arguments func(pid int) (string, bool)
}

func (t Table) full(p Process) Process {
	if t.arguments != nil {
		if command, ok := t.arguments(p.PID); ok {
			p.Command = command
		}
	}
	return p
}

func newTable(size int) Table {
	return Table{byPID: make(map[int]Process, size), children: map[int][]Process{}}
}

func (t Table) add(p Process) {
	t.byPID[p.PID] = p
	t.children[p.PPID] = append(t.children[p.PPID], p)
}

func Snapshot(ctx context.Context) (Table, error) {
	t, err := native()
	if err != nil {
		t, err = fromPs(ctx)
	}
	t.At = time.Now()
	return t, err
}

func fromPs(ctx context.Context) (Table, error) {
	out, err := exec.CommandContext(ctx, "ps", "-axww", "-o", "pid=,ppid=,rss=,time=,command=").Output()
	if err != nil {
		return Table{}, err
	}
	t := Parse(out)
	for pid, p := range t.byPID {
		if used, ok := footprint(pid); ok {
			p.Memory = used
			t.byPID[pid] = p
		}
	}
	return t, nil
}

func Parse(out []byte) Table {
	t := newTable(0)
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(nil, 4<<20)
	for sc.Scan() {
		pid, rest := field(sc.Text())
		ppid, rest := field(rest)
		rss, rest := field(rest)
		cpu, command := field(rest)
		p := Process{Command: strings.TrimSpace(command)}
		var err error
		if p.PID, err = strconv.Atoi(pid); err != nil {
			continue
		}
		if p.PPID, err = strconv.Atoi(ppid); err != nil {
			continue
		}
		kb, err := strconv.ParseInt(rss, 10, 64)
		if err != nil {
			continue
		}
		p.Memory = kb * 1024
		p.CPU = cpuTime(cpu)
		t.add(p)
	}
	return t
}

func field(s string) (string, string) {
	s = strings.TrimLeft(s, " ")
	head, rest, _ := strings.Cut(s, " ")
	return head, rest
}

func (t Table) Has(pid int) bool {
	_, ok := t.byPID[pid]
	return ok
}

func (t Table) Children(pid int) []Process {
	children := slices.Clone(t.children[pid])
	for i, c := range children {
		children[i] = t.full(c)
	}
	return children
}

// TreeMemory adds up the memory of a process and everything below it.
func (t Table) TreeMemory(pid int) int64 {
	total := t.byPID[pid].Memory
	for _, c := range t.children[pid] {
		total += t.TreeMemory(c.PID)
	}
	return total
}

func (t Table) Get(pid int) (Process, bool) {
	p, ok := t.byPID[pid]
	return t.full(p), ok
}

// cpuTime reads [days-][hours:]minutes:seconds, as macOS and Linux print it.
func cpuTime(s string) time.Duration {
	days, clock, ok := strings.Cut(s, "-")
	if !ok {
		days, clock = "0", s
	}
	var seconds float64
	for part := range strings.SplitSeq(clock, ":") {
		n, err := strconv.ParseFloat(part, 64)
		if err != nil {
			return 0
		}
		seconds = seconds*60 + n
	}
	d, _ := strconv.Atoi(days)
	return time.Duration(seconds*float64(time.Second)) + time.Duration(d)*24*time.Hour
}

// Usage is what processes used between two snapshots.
type Usage struct{ Before, Now Table }

// CPU returns the share of one core, so two busy cores are 2.
func (u Usage) CPU(pid int) float64 {
	elapsed := u.Now.At.Sub(u.Before.At)
	now, ok := u.Now.byPID[pid]
	if !ok || u.Before.At.IsZero() || elapsed <= 0 {
		return 0
	}
	used := now.CPU
	if before, ok := u.Before.byPID[pid]; ok && before.CPU <= now.CPU {
		used -= before.CPU
	}
	return float64(used) / float64(elapsed)
}

func (u Usage) TreeCPU(pid int) float64 {
	total := u.CPU(pid)
	for _, c := range u.Now.children[pid] {
		total += u.TreeCPU(c.PID)
	}
	return total
}
