package rex

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRememberServers(t *testing.T) {
	calls, fail := 0, true
	run := RememberServers(func(context.Context, ...string) ([]byte, error) {
		calls++
		if fail {
			return nil, errors.New("no")
		}
		return []byte(`{"home":{"endpoint":"unix:///a"}}`), nil
	}, 50*time.Millisecond)
	ask := func(want int, args ...string) {
		t.Helper()
		run(t.Context(), args...)
		if calls != want {
			t.Errorf("%v: %d calls, want %d", args, calls, want)
		}
	}
	ask(1, listHosts...)
	fail = false
	ask(2, listHosts...)
	ask(2, listHosts...)
	ask(3, "ls", "--json")
	ask(4, "ls", "--json")
	time.Sleep(60 * time.Millisecond)
	ask(5, listHosts...)
}
