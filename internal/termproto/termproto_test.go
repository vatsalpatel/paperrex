package termproto

import (
	"strings"
	"testing"
	"time"
)

// The token, pid, time and mac come from the example in the protocol spec.
func TestClearResumeMatchesSpecExample(t *testing.T) {
	got := ClearResume("dummy-token-replace-me", 74877, time.Unix(1795543200, 0))
	want := "\x1b]7577;pid=74877:time=1795543200:clear=1:mac=c30603369f98fef581a4098be889175b0c74f0641e49f8b25f4326cb38f97c93\x1b\\"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestResumeEncodesArguments(t *testing.T) {
	got := Resume("dummy-token-replace-me", 7, time.Unix(1795543200, 0), "/tmp", []string{"prx", "sleep"})
	if !strings.HasPrefix(got, "\x1b]7577;pid=7:time=1795543200:argv=cHJ4,c2xlZXA=:cwd=L3RtcA==:mac=") {
		t.Fatalf("got %q", got)
	}
}

func TestResumeNeedsToken(t *testing.T) {
	if got := Resume("", 7, time.Now(), "/tmp", []string{"prx"}); got != "" {
		t.Fatalf("got %q", got)
	}
}
