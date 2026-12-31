package cmd

import (
	"fmt"

	"lodev/internal/config"
	"lodev/internal/registry"
)

// copyError is a folder whose project name belongs to another folder: a git worktree, clone or
// cp -R of project name, whose containers and database are the original's.
type copyError struct{ name, path string }

func (e copyError) Error() string {
	return fmt.Sprintf("this folder is a copy of project %s (%s): run lodev create --from=%s to give it its own name", e.name, e.path, e.name)
}

// errIfCopy returns a copyError when p's name is registered to another folder that still exists.
func errIfCopy(p *config.Project) error {
	reg, err := registry.Load()
	if err != nil {
		return err
	}
	if path, taken := reg.Owner(p); taken {
		return copyError{p.Name, path}
	}
	return nil
}
