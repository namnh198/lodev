package ui

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// A download that fails partway still ends the bar's line, so the error starts on its own line.
func TestProgressEndsLineOnError(t *testing.T) {
	var out bytes.Buffer
	r := io.MultiReader(strings.NewReader("abc"), iotest.ErrReader(errors.New("reset")))
	if _, err := io.ReadAll(Progress(&out, true, "Downloading x", 10, r)); err == nil {
		t.Fatal("want the read error")
	}
	if got := out.String(); !strings.HasSuffix(got, "\n") || strings.Count(got, "\n") != 2 {
		t.Errorf("got %q", got)
	}
}
