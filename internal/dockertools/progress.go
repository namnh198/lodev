package dockertools

import (
	"fmt"
	"io"
	"runtime"

	"lodev/internal/ui"
)

// wrapProgress prints the download line and, on a terminal with a known size, a progress bar.
func wrapProgress(t Tool, total int64, r io.Reader) io.Reader {
	line := fmt.Sprintf("Downloading %s %s (%s/%s)", t.Name(), t.Version(), runtime.GOOS, runtime.GOARCH)
	return ui.Progress(progressOut, isTerminal(), line, total, r)
}
