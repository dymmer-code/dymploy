package manifest

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// NamedManifest pairs a parsed manifest with its path relative to the repository root.
type NamedManifest struct {
	Name     string
	Manifest *Manifest
}

// ReadDir returns the manifest of a working copy, or a message for a job's log when it cannot be used. The
// file comes from the repository: it must be a plain file of it, not a link to something else.
func ReadDir(dir string) (*Manifest, string) {
	fsys := os.DirFS(dir)
	name, err := Find(fsys)
	if err != nil {
		return nil, err.Error()
	}
	return readOne(dir, fsys, name)
}

// ReadAllDir returns all manifests in dir (root dymploy.yaml/yml and dymploy.d/*.yaml|yml),
// or a message for a job's log when any cannot be used.
func ReadAllDir(dir string) ([]NamedManifest, string) {
	fsys := os.DirFS(dir)
	names, err := FindAll(fsys)
	if err != nil {
		return nil, err.Error()
	}
	out := make([]NamedManifest, 0, len(names))
	for _, name := range names {
		m, bad := readOne(dir, fsys, name)
		if bad != "" {
			return nil, bad
		}
		out = append(out, NamedManifest{Name: name, Manifest: m})
	}
	return out, ""
}

func readOne(dir string, fsys fs.FS, name string) (*Manifest, string) {
	full := filepath.Join(dir, name)
	fi, err := os.Lstat(full)
	if err != nil || !fi.Mode().IsRegular() {
		return nil, name + " must be a regular file"
	}
	if fi.Size() > MaxSize {
		return nil, fmt.Sprintf("%s is too large (the limit is %d bytes)", name, MaxSize)
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return nil, "reading " + name + ": " + err.Error()
	}
	m, err := Parse(data)
	if err != nil {
		return nil, name + ": " + err.Error()
	}
	if err := m.CheckFiles(os.DirFS(dir)); err != nil {
		return nil, name + ": " + err.Error()
	}
	return m, ""
}
