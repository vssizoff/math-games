package gametypes

import (
	"fmt"
	"io/fs"
	"sort"
	"strings"
)

// Type is an installed game type loaded from the embedded bundle.
type Type struct {
	Manifest Manifest
	// FS is rooted at the type bundle directory and contains manifest.json and logic/**.
	FS fs.FS
}

// Entrypoint returns the Lua entrypoint source and a map of module name -> source.
// Module names are slash-separated paths relative to the logic directory without
// the ".lua" extension (e.g. "main", "modules/scoring").
func (t *Type) LuaSources() (entry string, modules map[string]string, err error) {
	rawEntry, err := fs.ReadFile(t.FS, t.Manifest.Logic.Entrypoint)
	if err != nil {
		return "", nil, fmt.Errorf("read lua entrypoint: %w", err)
	}
	entry = string(rawEntry)
	modules = map[string]string{}
	const logicDir = "logic"
	err = fs.WalkDir(t.FS, logicDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".lua") || p == t.Manifest.Logic.Entrypoint {
			return nil
		}
		b, err := fs.ReadFile(t.FS, p)
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(p, logicDir+"/")
		name = strings.TrimSuffix(name, ".lua")
		modules[name] = string(b)
		return nil
	})
	if err != nil {
		return "", nil, fmt.Errorf("read lua modules: %w", err)
	}
	return entry, modules, nil
}

// Registry is the set of game types bundled into the binary.
type Registry struct {
	types map[string]*Type
	ids   []string
}

// LoadEmbedded loads all bundles embedded at build time by cmd/genregistry.
func LoadEmbedded() (*Registry, error) {
	return loadFromFS(embeddedBundles, "bundles")
}

func loadFromFS(fsys fs.FS, root string) (*Registry, error) {
	reg := &Registry{types: map[string]*Type{}}
	entries, err := fs.ReadDir(fsys, root)
	if err != nil {
		return nil, fmt.Errorf("read embedded bundles: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := root + "/" + e.Name()
		raw, err := fs.ReadFile(fsys, dir+"/manifest.json")
		if err != nil {
			return nil, fmt.Errorf("bundle %s: read manifest: %w", e.Name(), err)
		}
		m, err := ParseAndValidate(raw, "")
		if err != nil {
			return nil, fmt.Errorf("bundle %s: %w", e.Name(), err)
		}
		if m.ID != e.Name() {
			return nil, fmt.Errorf("bundle dir %q does not match manifest id %q", e.Name(), m.ID)
		}
		sub, err := fs.Sub(fsys, dir)
		if err != nil {
			return nil, err
		}
		reg.types[m.ID] = &Type{Manifest: *m, FS: sub}
		reg.ids = append(reg.ids, m.ID)
	}
	sort.Strings(reg.ids)
	return reg, nil
}

// NewRegistryFromTypes builds a registry from in-memory types (used in tests).
func NewRegistryFromTypes(types ...*Type) *Registry {
	reg := &Registry{types: map[string]*Type{}}
	for _, t := range types {
		reg.types[t.Manifest.ID] = t
		reg.ids = append(reg.ids, t.Manifest.ID)
	}
	sort.Strings(reg.ids)
	return reg
}

func (r *Registry) Get(id string) (*Type, bool) {
	t, ok := r.types[id]
	return t, ok
}

func (r *Registry) List() []*Type {
	out := make([]*Type, 0, len(r.ids))
	for _, id := range r.ids {
		out = append(out, r.types[id])
	}
	return out
}
