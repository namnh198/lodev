package ui

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

// asTerminal makes prompts read keys as from a raw terminal.
func asTerminal(t *testing.T) {
	t.Helper()
	old := rawInput
	t.Cleanup(func() { rawInput = old })
	rawInput = func(io.Reader) (func(), bool) { return func() {}, true }
}

// screen is what stays on the terminal: the text after the last erase, without carriage returns.
func screen(s string) string {
	if i := strings.LastIndex(s, "\x1b[J"); i >= 0 {
		s = s[i+len("\x1b[J"):]
	}
	return strings.ReplaceAll(s, "\r", "")
}

func TestSelectMovesAndPicks(t *testing.T) {
	asTerminal(t)
	var out bytes.Buffer
	// down stops at the last option, k comes back up
	got, err := Select(strings.NewReader("\x1b[Bj\x1b[Bk\r"), &out, "Webserver", []string{"nginx", "apache", "none"}, "apache")
	if err != nil || got != "apache" {
		t.Fatalf("got %q %v", got, err)
	}
	if s := screen(out.String()); s != "◇  Webserver\n│  apache\n" {
		t.Errorf("screen %q", s)
	}
	if !strings.Contains(plain(out.String()), "◆  Webserver\n│  ○ nginx\n│  ● apache\n│  ○ none\n└") {
		t.Errorf("list not drawn:\n%q", out.String())
	}
}

func TestPromptsCancel(t *testing.T) {
	asTerminal(t)
	for _, key := range []string{"\x03", "\x1b", ""} { // Ctrl+C, Esc, EOF
		var out bytes.Buffer
		if _, err := Select(strings.NewReader(key), &out, "Webserver", []string{"nginx"}, "nginx"); !errors.Is(err, ErrAborted) {
			t.Errorf("select %q: %v", key, err)
		}
		if s := screen(out.String()); s != "■  Webserver\n" {
			t.Errorf("select %q screen %q", key, s)
		}
		if _, err := Text(strings.NewReader("ab"+key), io.Discard, "Name", "x", nil, nil); !errors.Is(err, ErrAborted) {
			t.Errorf("text %q: %v", key, err)
		}
		if _, err := Confirm(strings.NewReader(key), io.Discard, "Sure?", false); !errors.Is(err, ErrAborted) {
			t.Errorf("confirm %q: %v", key, err)
		}
		if _, err := ConfirmTyped(strings.NewReader(key), io.Discard, "Type yes:", "yes"); !errors.Is(err, ErrAborted) {
			t.Errorf("typed %q: %v", key, err)
		}
	}
}

func TestTextDefaultAndEditing(t *testing.T) {
	asTerminal(t)
	var out bytes.Buffer
	got, err := Text(strings.NewReader("\r"), &out, "Project name", "shop", nil, nil)
	if err != nil || got != "shop" {
		t.Fatalf("enter keeps the default: %q %v", got, err)
	}
	if s := screen(out.String()); s != "◇  Project name\n│  shop\n" {
		t.Errorf("screen %q", s)
	}
	got, _ = Text(strings.NewReader("blgé\x7f\x7fog\r"), io.Discard, "Project name", "shop", nil, nil)
	if got != "blog" {
		t.Errorf("backspace: %q", got)
	}
}

func TestTextValidationKeepsAsking(t *testing.T) {
	asTerminal(t)
	var out bytes.Buffer
	check := func(v string) error {
		if strings.Contains(v, " ") {
			return errors.New("no spaces")
		}
		return nil
	}
	got, err := Text(strings.NewReader("a b\r\x7f\x7fc\r"), &out, "Project name", "shop", nil, check)
	if err != nil || got != "ac" {
		t.Fatalf("got %q %v", got, err)
	}
	if !strings.Contains(plain(out.String()), "▲  Project name\n│  a b\n└  no spaces") {
		t.Errorf("error not shown:\n%q", out.String())
	}
	if _, err := Text(strings.NewReader("9\r\x7f8.4\r"), &out, "PHP version", "8.4", []string{"8.3", "8.4"}, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plain(out.String()), "└  must be one of: 8.3, 8.4") {
		t.Errorf("opts error not shown:\n%q", out.String())
	}
}

func TestConfirmToggle(t *testing.T) {
	asTerminal(t)
	var out bytes.Buffer
	if ok, err := Confirm(strings.NewReader("\r"), &out, "Delete these?", false); err != nil || ok {
		t.Errorf("enter keeps the safe default: %v %v", ok, err)
	}
	if !strings.Contains(plain(out.String()), "│  ○ Yes / ● No") {
		t.Errorf("toggle not drawn:\n%q", out.String())
	}
	if s := screen(out.String()); s != "◇  Delete these?\n│  No\n" {
		t.Errorf("screen %q", s)
	}
	if ok, _ := Confirm(strings.NewReader("\x1b[D\r"), io.Discard, "Delete these?", false); !ok {
		t.Error("left moves to Yes")
	}
	if ok, _ := Confirm(strings.NewReader("\r"), io.Discard, "Run these?", true); !ok {
		t.Error("default yes")
	}
	if ok, _ := Confirm(strings.NewReader("y"), io.Discard, "Delete these?", false); !ok {
		t.Error("y answers yes")
	}
	if ok, _ := Confirm(strings.NewReader("n"), io.Discard, "Run these?", true); ok {
		t.Error("n answers no")
	}
}

func TestConfirmTypedNeedsTheWord(t *testing.T) {
	asTerminal(t)
	var out bytes.Buffer
	if ok, err := ConfirmTyped(strings.NewReader("yes\r"), &out, "Type 'yes':", "yes"); err != nil || !ok {
		t.Errorf("yes: %v %v", ok, err)
	}
	if s := screen(out.String()); s != "◇  Type 'yes':\n│  yes\n" {
		t.Errorf("screen %q", s)
	}
	out.Reset()
	if ok, err := ConfirmTyped(strings.NewReader("y\r"), &out, "Type 'yes':", "yes"); err != nil || ok {
		t.Errorf("y: %v %v", ok, err)
	}
	if s := screen(out.String()); s != "■  Type 'yes':\n│  y\n" {
		t.Errorf("screen %q", s)
	}
}

// Without a terminal the prompts read lines, and answers piped together reach each prompt.
func TestPromptsReadLines(t *testing.T) {
	in := strings.NewReader("Bad\nok\nfoo\nnone\n\nyes\n\n")
	var out bytes.Buffer
	check := func(v string) error {
		if v == "Bad" {
			return errors.New("lowercase only")
		}
		return nil
	}
	name, _ := Text(in, &out, "Project name", "shop", nil, check)
	web, _ := Select(in, &out, "Webserver", []string{"nginx", "none"}, "nginx")
	del, _ := Confirm(in, &out, "Delete?", false)
	typed, _ := ConfirmTyped(in, &out, "Type 'yes':", "yes")
	run, _ := Confirm(in, &out, "Run?", true)
	if name != "ok" || web != "none" || del || !typed || !run {
		t.Errorf("answers %q %q %v %v %v", name, web, del, typed, run)
	}
	want := "Project name (shop):   lowercase only\nProject name (shop): " +
		"Webserver [nginx, none] (nginx):   must be one of: nginx, none\nWebserver [nginx, none] (nginx): " +
		"Delete? [y/N] Type 'yes': Run? [Y/n] "
	if out.String() != want {
		t.Errorf("out %q\nwant %q", out.String(), want)
	}
	if _, err := Text(in, &out, "Name", "x", nil, nil); !errors.Is(err, ErrAborted) {
		t.Errorf("EOF: %v", err)
	}
	if ok, err := Confirm(in, &out, "Run?", true); ok || err != nil {
		t.Errorf("EOF declines: %v %v", ok, err)
	}
}

// plain is every frame drawn, without the carriage returns raw mode needs.
func plain(s string) string { return strings.ReplaceAll(s, "\r", "") }

// A title wider than the terminal wraps: the redraw moves up over every row, not every line.
func TestPromptRedrawCountsWrappedRows(t *testing.T) {
	asTerminal(t)
	old := termWidth
	t.Cleanup(func() { termWidth = old })
	termWidth = func(io.Writer) int { return 10 }
	var out bytes.Buffer
	// "◆  " and the 25-column title take 3 rows, the 2 options and └ one each.
	if _, err := Select(strings.NewReader("j\r"), &out, strings.Repeat("t", 25), []string{"a", "b"}, "a"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\r\x1b[5A\x1b[J") {
		t.Errorf("redraw does not move up 5 rows: %q", out.String())
	}
	if n := rows("\x1b[36m◆\x1b[0m  "+strings.Repeat("t", 7), 10); n != 1 {
		t.Errorf("color codes counted as columns: %d rows", n)
	}
}
