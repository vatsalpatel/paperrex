package proc

import (
	"math"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestNativeAgreesWithPs(t *testing.T) {
	child := exec.Command("/bin/sh", "-c", "sleep 3\n:\t#", "a  b", "")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer child.Process.Kill()
	for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); {
	}

	got, err := native()
	if err != nil {
		t.Fatal(err)
	}
	want, err := fromPs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{os.Getpid(), child.Process.Pid} {
		g, _ := got.Get(pid)
		w, _ := want.Get(pid)
		if g.PID != pid || g.PPID != w.PPID || g.Command != w.Command {
			t.Errorf("got %+v, ps says %+v", g, w)
		}
		if g.Memory <= 0 || math.Abs(float64(g.CPU-w.CPU)) > float64(200*time.Millisecond) {
			t.Errorf("got %+v, ps says %+v", g, w)
		}
	}
	if c := got.Children(os.Getpid()); len(c) == 0 {
		t.Error("the child is missing")
	}
	// Other users' processes have to be there too, without details.
	if p, ok := got.Get(1); !ok || p.Command == "" {
		t.Errorf("launchd = %+v", p)
	}
}

func BenchmarkSnapshot(b *testing.B) {
	for b.Loop() {
		if _, err := native(); err != nil {
			b.Fatal(err)
		}
	}
}
