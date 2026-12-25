package proc

import (
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	table := Parse([]byte("    1     0   1024   1:02.50 /sbin/launchd\n   20     1   2048   0:01.00 claude --resume x\n  300    20   4096 1-02:03:04 sh -c a  b\nbroken\n"))
	if got := table.TreeMemory(20); got != 6144*1024 {
		t.Errorf("TreeMemory = %d", got)
	}
	children := table.Children(20)
	if len(children) != 1 || children[0].Command != "sh -c a  b" {
		t.Errorf("Children = %+v", children)
	}
	if table.Has(999) {
		t.Error("Has(999) = true")
	}
}

func TestUsage(t *testing.T) {
	at := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	before := Parse([]byte("20 1 1 0:10.00 claude\n"))
	now := Parse([]byte("20 1 1 0:11.00 claude\n30 20 1 0:00.50 gopls\n"))
	before.At, now.At = at, at.Add(2*time.Second)
	u := Usage{Before: before, Now: now}
	if u.CPU(20) != 0.5 || u.TreeCPU(20) != 0.75 || u.CPU(99) != 0 {
		t.Errorf("CPU = %v %v %v", u.CPU(20), u.TreeCPU(20), u.CPU(99))
	}
	if (Usage{Now: now}).CPU(20) != 0 {
		t.Error("one snapshot gives no usage")
	}
	if got := cpuTime("1-02:03:04"); got != 26*time.Hour+3*time.Minute+4*time.Second {
		t.Errorf("cpuTime = %v", got)
	}
}
