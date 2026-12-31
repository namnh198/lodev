// Package registry tracks known projects in ~/.lodev/projects.json.
package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"lodev/internal/atomicfile"
	"lodev/internal/config"
)

type Entry struct {
	Path    string   `json:"path"`
	Domains []string `json:"domains"`
	// CopyOf is the project lodev create --from copied: this one's own name is only in its
	// git-ignored config.local.yaml, so the registry remembers what it is when that file is lost.
	CopyOf string `json:"copy_of,omitempty"`
}

type Registry map[string]Entry

func file() string { return filepath.Join(config.Home(), "projects.json") }

func Load() (Registry, error) {
	r := Registry{}
	data, err := os.ReadFile(file())
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	return r, json.Unmarshal(data, &r)
}

func (r Registry) Save() error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	// A new file renamed into place: a crash or full disk never leaves broken JSON behind.
	return atomicfile.Write(file(), data, 0o644)
}

// SamePath reports whether a and b are one folder, also through a symlink or, on macOS, in another
// letter case (os.Getwd keeps the path the shell was in). A path that does not exist compares as given.
func SamePath(a, b string) bool {
	if a == b {
		return true
	}
	fa, err := os.Stat(a)
	if err != nil {
		return false
	}
	fb, err := os.Stat(b)
	return err == nil && os.SameFile(fa, fb)
}

// stale entries point at a folder that is no longer a lodev project (moved or deleted).
func stale(e Entry) bool {
	_, err := os.Stat(filepath.Join(e.Path, ".lodev", "config.yaml"))
	return err != nil
}

// At is the entry of the project in the folder root, and its name.
func (r Registry) At(root string) (name string, e Entry, ok bool) {
	for name, e := range r {
		if SamePath(e.Path, root) {
			return name, e, true
		}
	}
	return "", Entry{}, false
}

// Owner is the other folder registered under p's name, unless it is no lodev project any more.
func (r Registry) Owner(p *config.Project) (path string, taken bool) {
	e, ok := r[p.Name]
	if !ok || SamePath(e.Path, p.Root) || stale(e) {
		return "", false
	}
	return e.Path, true
}

// Conflict refuses p's name, a web domain or an extra host (its services' VIRTUAL_HOST) that another project uses.
func (r Registry) Conflict(p *config.Project, extra ...string) error {
	if path, taken := r.Owner(p); taken {
		return fmt.Errorf("project name %q is already used by %s", p.Name, path)
	}
	for _, name := range r.Names() {
		e := r[name]
		if SamePath(e.Path, p.Root) || stale(e) {
			continue
		}
		for _, d := range slices.Concat(p.WebDomains(), extra) {
			if slices.Contains(e.Domains, d) {
				return fmt.Errorf("domain %s is already used by project %q (%s)", d, name, e.Path)
			}
		}
	}
	return nil
}

// Put records p with its web domains and extra hosts, and returns the old names dropped for the
// same folder (a renamed `name:`).
func (r Registry) Put(p *config.Project, extra ...string) []string {
	var dropped []string
	_, was, _ := r.At(p.Root)
	for name, e := range r {
		if SamePath(e.Path, p.Root) && name != p.Name {
			delete(r, name)
			dropped = append(dropped, name)
		}
	}
	r[p.Name] = Entry{Path: p.Root, Domains: slices.Concat(p.WebDomains(), extra), CopyOf: was.CopyOf}
	return dropped
}

func (r Registry) Names() []string {
	names := make([]string, 0, len(r))
	for n := range r {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (r Registry) AllDomains() []string {
	var all []string
	for _, e := range r {
		all = append(all, e.Domains...)
	}
	sort.Strings(all)
	return slices.Compact(all)
}
