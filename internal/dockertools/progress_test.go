package dockertools

import (
	"bytes"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
)

func readThrough(t *testing.T, terminal bool, total int64, size int) string {
	t.Helper()
	var out bytes.Buffer
	oldOut, oldTerm := progressOut, isTerminal
	progressOut, isTerminal = &out, func() bool { return terminal }
	defer func() { progressOut, isTerminal = oldOut, oldTerm }()
	if _, err := io.Copy(io.Discard, wrapProgress(Compose, total, bytes.NewReader(make([]byte, size)))); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

var downloadLine = fmt.Sprintf("Downloading docker-compose v5.8.1 (%s/%s)\n", runtime.GOOS, runtime.GOARCH)

func TestProgressBar(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	got := readThrough(t, true, 3_000_000, 3_000_000)
	if !strings.Contains(got, "\r") {
		t.Errorf("bar must redraw with \\r: %q", got)
	}
	if want := fmt.Sprintf("◇  Downloaded docker-compose v5.8.1 (%s/%s)  3.0 MB\n", runtime.GOOS, runtime.GOARCH); !strings.HasSuffix(got, want) {
		t.Errorf("output %q does not end with %q", got, want)
	}
}

func TestProgressNoTerminal(t *testing.T) {
	if got := readThrough(t, false, 3_000_000, 3_000_000); got != downloadLine {
		t.Errorf("got %q", got)
	}
}

func TestProgressUnknownSize(t *testing.T) {
	if got := readThrough(t, true, -1, 1000); got != downloadLine {
		t.Errorf("got %q", got)
	}
}
