package gametypes

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Tab placements supported by the frontend registry.
const (
	PlacementAppend         = "append"
	PlacementReplaceDefault = "replace-default"
	PlacementRemoveDefault  = "remove-default"
)

// DefaultTabIDs are the presenter shell tabs provided by the core frontend.
var DefaultTabIDs = []string{"game", "scoring", "history", "presenters", "settings", "state"}

type Manifest struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Version     string          `json:"version"`
	Description string          `json:"description,omitempty"`
	Logic       ManifestLogic   `json:"logic"`
	Frontend    ManifestUI      `json:"frontend"`
	Scoring     ManifestScoring `json:"scoring"`
}

type ManifestLogic struct {
	Runtime    string `json:"runtime"`
	Entrypoint string `json:"entrypoint"`
}

type ManifestUI struct {
	Class     string    `json:"class"`
	Presenter string    `json:"presenter"`
	Settings  string    `json:"settings"`
	Tabs      []TabSpec `json:"tabs,omitempty"`
}

type TabSpec struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Component string `json:"component,omitempty"`
	Placement string `json:"placement"`
	Target    string `json:"target,omitempty"`
}

type ManifestScoring struct {
	Interface        string    `json:"interface"`
	QuickScores      []float64 `json:"quickScores,omitempty"`
	AllowFailed      *bool     `json:"allowFailed,omitempty"`
	DefaultTeamCount int       `json:"defaultTeamCount,omitempty"`
}

type ScoringOptions struct {
	Interface        string    `json:"interface"`
	QuickScores      []float64 `json:"quickScores"`
	AllowFailed      bool      `json:"allowFailed"`
	DefaultTeamCount int       `json:"defaultTeamCount"`
}

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)

// ScoringOptions returns resolved scoring settings with defaults applied.
func (m *Manifest) ScoringOptions() ScoringOptions {
	allow := true
	if m.Scoring.AllowFailed != nil {
		allow = *m.Scoring.AllowFailed
	}
	quick := m.Scoring.QuickScores
	if quick == nil {
		quick = []float64{}
	}
	teams := m.Scoring.DefaultTeamCount
	if teams <= 0 {
		teams = 4
	}
	return ScoringOptions{
		Interface:        m.Scoring.Interface,
		QuickScores:      quick,
		AllowFailed:      allow,
		DefaultTeamCount: teams,
	}
}

// ParseAndValidate parses manifest JSON strictly and validates its structure.
// If baseDir is non-empty, referenced files are checked for existence on disk.
// The frontend Dir is only used for validation of component paths.
func ParseAndValidate(raw []byte, baseDir string) (*Manifest, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("invalid manifest JSON: %w", err)
	}
	if dec.More() {
		return nil, fmt.Errorf("invalid manifest JSON: trailing data")
	}
	checkFile := func(rel string) error {
		if baseDir == "" {
			return nil
		}
		st, err := os.Stat(filepath.Join(baseDir, filepath.FromSlash(rel)))
		if err != nil {
			return fmt.Errorf("file %q does not exist", rel)
		}
		if st.IsDir() {
			return fmt.Errorf("file %q is a directory", rel)
		}
		return nil
	}
	if err := validateManifest(&m, checkFile); err != nil {
		return nil, err
	}
	return &m, nil
}

func validateManifest(m *Manifest, checkFile func(string) error) error {
	if !idRe.MatchString(m.ID) {
		return fmt.Errorf("id %q must match %s", m.ID, idRe.String())
	}
	if strings.TrimSpace(m.Name) == "" {
		return fmt.Errorf("name is required")
	}
	if strings.TrimSpace(m.Version) == "" {
		return fmt.Errorf("version is required")
	}
	if m.Logic.Runtime != "lua-5.1" {
		return fmt.Errorf("logic.runtime must be \"lua-5.1\", got %q", m.Logic.Runtime)
	}
	if err := validateRelPath("logic.entrypoint", m.Logic.Entrypoint, ".lua"); err != nil {
		return err
	}
	if !strings.HasPrefix(m.Logic.Entrypoint, "logic/") {
		return fmt.Errorf("logic.entrypoint must be inside logic/")
	}
	if err := checkFile(m.Logic.Entrypoint); err != nil {
		return fmt.Errorf("logic.entrypoint: %w", err)
	}

	vuePaths := map[string]string{
		"frontend.class":     m.Frontend.Class,
		"frontend.presenter": m.Frontend.Presenter,
		"frontend.settings":  m.Frontend.Settings,
	}
	for field, p := range vuePaths {
		if err := validateRelPath(field, p, ".vue"); err != nil {
			return err
		}
		if err := checkFile(p); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
	}

	standard := map[string]bool{}
	for _, id := range DefaultTabIDs {
		standard[id] = true
	}
	seenTab := map[string]bool{}
	for i, t := range m.Frontend.Tabs {
		prefix := fmt.Sprintf("frontend.tabs[%d]", i)
		if !idRe.MatchString(t.ID) {
			return fmt.Errorf("%s.id %q is invalid", prefix, t.ID)
		}
		if seenTab[t.ID] {
			return fmt.Errorf("%s.id %q is duplicated", prefix, t.ID)
		}
		if strings.TrimSpace(t.Title) == "" {
			return fmt.Errorf("%s.title is required", prefix)
		}
		switch t.Placement {
		case PlacementAppend:
			if standard[t.ID] {
				return fmt.Errorf("%s.id %q collides with a default tab; use replace-default or remove-default", prefix, t.ID)
			}
			if t.Target != "" {
				return fmt.Errorf("%s.target is only allowed for replace-default/remove-default", prefix)
			}
			if err := validateRelPath(prefix+".component", t.Component, ".vue"); err != nil {
				return err
			}
			if err := checkFile(t.Component); err != nil {
				return fmt.Errorf("%s.component: %w", prefix, err)
			}
		case PlacementReplaceDefault:
			if !standard[t.Target] {
				return fmt.Errorf("%s.target %q must be a default tab id (%s)", prefix, t.Target, strings.Join(DefaultTabIDs, ", "))
			}
			if t.ID != t.Target {
				return fmt.Errorf("%s.id must equal target %q for replace-default", prefix, t.Target)
			}
			if err := validateRelPath(prefix+".component", t.Component, ".vue"); err != nil {
				return err
			}
			if err := checkFile(t.Component); err != nil {
				return fmt.Errorf("%s.component: %w", prefix, err)
			}
		case PlacementRemoveDefault:
			if !standard[t.Target] {
				return fmt.Errorf("%s.target %q must be a default tab id", prefix, t.Target)
			}
			if t.ID != t.Target {
				return fmt.Errorf("%s.id must equal target %q for remove-default", prefix, t.Target)
			}
			if t.Component != "" {
				return fmt.Errorf("%s.component must be empty for remove-default", prefix)
			}
		default:
			return fmt.Errorf("%s.placement %q is invalid", prefix, t.Placement)
		}
		seenTab[t.ID] = true
	}

	switch m.Scoring.Interface {
	case "universal", "custom":
	default:
		return fmt.Errorf("scoring.interface must be \"universal\" or \"custom\", got %q", m.Scoring.Interface)
	}
	for i, s := range m.Scoring.QuickScores {
		if math.IsNaN(s) || math.IsInf(s, 0) {
			return fmt.Errorf("scoring.quickScores[%d] must be a finite number", i)
		}
	}
	if m.Scoring.DefaultTeamCount != 0 && (m.Scoring.DefaultTeamCount < 1 || m.Scoring.DefaultTeamCount > 100) {
		return fmt.Errorf("scoring.defaultTeamCount must be between 1 and 100")
	}
	return nil
}

func validateRelPath(field, p, ext string) error {
	if p == "" {
		return fmt.Errorf("%s is required", field)
	}
	if strings.HasPrefix(p, "/") || strings.Contains(p, "\\") {
		return fmt.Errorf("%s %q must be a relative path with forward slashes", field, p)
	}
	clean := path.Clean(p)
	if clean != p || clean == "." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
		return fmt.Errorf("%s %q must be a clean relative path without ..", field, p)
	}
	if !strings.HasSuffix(p, ext) {
		return fmt.Errorf("%s %q must have extension %s", field, p, ext)
	}
	return nil
}
