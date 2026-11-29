package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"sibilla/internal/config"
)

// The pinned official CLI picks the nearest directory holding a project
// configuration as its working directory and reads the link from that one, so a
// directory with a link but no configuration is not a project at all.
const (
	supabaseDir = "supabase"
	// linkedRefFile holds the linked project's ref, in the layout the pinned CLI
	// writes.
	linkedRefFile = ".temp/project-ref"
)

// projectConfigFiles are the names a project configuration goes by, in the order
// the CLI looks for them.
var projectConfigFiles = []string{"config.json", "config.jsonc", "config.toml"}

// linkedProject is the project a directory is linked to: its ref and the file it
// came from, so an error can name both.
type linkedProject struct {
	Ref  string
	File string
}

// findLinkedProject reads the link from the nearest directory holding a
// supabase/config.toml, the way the pinned CLI does, so a nested app with its own
// configuration never takes its parent's project.
func findLinkedProject(dir string) (linkedProject, error) {
	workdir, project, err := projectWorkdir(dir)
	if err != nil {
		return linkedProject{}, err
	}
	link := linkFile(workdir)
	ref, err := readLinkedRef(link)
	if err != nil {
		return linkedProject{}, err
	}
	if ref == "" {
		return linkedProject{}, notLinked(workdir, project)
	}
	return linkedProject{Ref: ref, File: link}, nil
}

// projectWorkdir is the directory the pinned CLI works in from dir: the nearest
// one holding a project configuration, else dir itself. project says which.
func projectWorkdir(dir string) (workdir string, project bool, err error) {
	start, err := filepath.Abs(dir)
	if err != nil {
		return "", false, fmt.Errorf("cannot read the working directory: %w", err)
	}
	for current := start; ; {
		if hasProjectConfig(current) {
			return current, true, nil
		}
		parent := filepath.Dir(current)
		if parent == current {
			return start, false, nil
		}
		current = parent
	}
}

func linkFile(workdir string) string {
	return filepath.Join(workdir, supabaseDir, filepath.FromSlash(linkedRefFile))
}

// writeLink links a working directory to a project in the layout the pinned CLI
// writes, which is where findLinkedProject reads it back.
func writeLink(workdir, ref string) error {
	link := linkFile(workdir)
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return fmt.Errorf("cannot make %s: %w", filepath.Dir(link), err)
	}
	if err := os.WriteFile(link, []byte(ref), 0o644); err != nil {
		return fmt.Errorf("cannot write the link at %s: %w", link, err)
	}
	return nil
}

// hasProjectConfig says whether a directory holds a project's configuration.
func hasProjectConfig(dir string) bool {
	for _, name := range projectConfigFiles {
		if _, err := os.Stat(filepath.Join(dir, supabaseDir, name)); err == nil {
			return true
		}
	}
	return false
}

// notLinked is the error of a directory with no link. A directory that holds a
// project configuration is a project of its own, and the message says which.
func notLinked(workdir string, project bool) error {
	if project {
		return &config.Error{
			Message: fmt.Sprintf("%s is a project of its own and is not linked", workdir),
			Hint:    "run sibilla link <project> there, or pass --project <name-or-ref>",
		}
	}
	return &config.Error{
		Message: "this directory is not linked to a project",
		Hint:    "run sibilla link <project> here, or pass --project <name-or-ref>",
	}
}

// readLinkedRef reads the ref a link file holds. A missing or empty file is no
// link; a file that cannot be read is an error that names it.
func readLinkedRef(path string) (string, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", &config.Error{
			Message: fmt.Sprintf("cannot read the link at %s", path),
			Hint:    "run sibilla link <project> again",
		}
	}
	return strings.TrimSpace(string(contents)), nil
}
