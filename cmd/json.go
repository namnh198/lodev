package cmd

import (
	"encoding/json"
	"io"
)

// printJSON writes v as the JSON every -j prints: indented, snake_case keys, a list is [] and
// never null, and nothing else on stdout (warnings go to stderr).
func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false) // URLs with & stay readable
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
