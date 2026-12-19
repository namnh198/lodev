package cmd

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"lodev/internal/config"
	"lodev/internal/dotlodev_assets"
	"lodev/internal/ui"
)

// askProject asks for every value whose flag was not given (set is keyed by flag name).
func askProject(in io.Reader, out io.Writer, p *config.Project, set map[string]bool) error {
	oldName, oldType := p.Name, p.Type
	steps := []struct {
		flag, title string
		val         *string
		opts        []string
		check       func(string) error
	}{
		{"name", "Project name", &p.Name, nil, config.CheckName},
		{"type", "Project type", &p.Type, config.Types, nil},
		{"php", "PHP version", &p.PHP, config.SupportedPHP, nil},
	}
	for _, s := range steps {
		if s.flag == "php" && p.Type == "nextjs" { // nextjs runs node: its default php is never used
			continue
		}
		if !set[s.flag] {
			v, err := choose(in, out, s.flag, s.title, *s.val, s.opts, s.check)
			if err != nil {
				return err
			}
			*s.val = v
		}
	}
	settleAnswers(p, oldName, oldType, set["docroot"])
	if !set["docroot"] && p.Type != "nextjs" {
		def := p.Docroot
		if def == "" {
			def = "."
		}
		v, err := ui.Text(in, out, `Document root, relative to the project; "." for the project root`, def, nil, nil)
		if err != nil {
			return err
		}
		p.Docroot = v
	}
	if !set["webserver"] {
		v, err := choose(in, out, "webserver", "Webserver", p.Webserver, config.Webservers, nil)
		if err != nil {
			return err
		}
		p.Webserver = v
	}
	settleAnswers(p, p.Name, p.Type, true)
	p.ApplyDefaults()
	return p.Validate()
}

// confirm is true when yes was passed, else asks title on the terminal (default No).
func confirm(title string, yes bool) (bool, error) {
	if yes {
		return true, nil
	}
	return ui.Confirm(os.Stdin, os.Stdout, title, false)
}

// confirmTyped is ui.ErrAborted unless yes was passed or the user types "yes" at title.
func confirmTyped(title string, yes bool) error {
	if yes {
		return nil
	}
	if ok, err := ui.ConfirmTyped(os.Stdin, os.Stdout, title, "yes"); err != nil || !ok {
		return ui.ErrAborted
	}
	return nil
}

// selectFlags are asked as a list on a terminal; the rest are typed.
var selectFlags = []string{"type", "webserver"}

func choose(in io.Reader, w io.Writer, flag, title, def string, opts []string, check func(string) error) (string, error) {
	if slices.Contains(selectFlags, flag) {
		return ui.Select(in, w, title, opts, def)
	}
	return ui.Text(in, w, title, def, opts, check)
}

// settleAnswers makes values derived from earlier defaults follow the user's answers.
func settleAnswers(p *config.Project, oldName, oldType string, docrootSet bool) {
	if p.Name != oldName && slices.Equal(p.Domains, []string{oldName + "." + config.TLD()}) {
		p.Domains = nil
	}
	if p.Type != oldType {
		p.Services = typeServices(p.Type)
		if !docrootSet {
			p.Docroot = config.DefaultDocroot(p.Type)
		}
	}
	if p.Docroot == "." {
		p.Docroot = ""
	}
}

// scaffold copies dotlodev_assets into .lodev: inert *.example files showing where to customize,
// and php/prepend.php. Existing files are kept, and only the project's webserver folder is copied.
func scaffold(root, webserver string) error {
	// A symlinked homeadditional (a teammate's dotfiles) may not exist here: never write through it.
	fi, err := os.Lstat(filepath.Join(root, ".lodev", "homeadditional"))
	symlinkedHome := err == nil && fi.Mode()&os.ModeSymlink != 0
	return fs.WalkDir(dotlodev_assets.FS, ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		switch top, _, _ := strings.Cut(rel, "/"); {
		case (top == "nginx" || top == "apache") && top != webserver, top == "homeadditional" && symlinkedHome:
			return nil
		case top == "commands" && !strings.HasSuffix(rel, ".example"): // shipped commands sync to ~/.lodev, never into a project
			return nil
		}
		path := filepath.Join(root, ".lodev", filepath.FromSlash(rel))
		if _, err := os.Stat(path); err == nil {
			return nil
		}
		data, err := dotlodev_assets.FS.ReadFile(rel)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return os.WriteFile(path, data, 0o644)
	})
}
