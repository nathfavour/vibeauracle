package brain

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nathfavour/vibeauracle/tooling/lang"
)

// SkillInfo represents a discovered agent skill.
type SkillInfo struct {
	Name string
	Path string
}

// DiscoverSkills finds all .agent/skills directories in the project tree.
// It returns a list of SkillInfo objects representing individual skills found.
func (b *Brain) DiscoverSkills() []SkillInfo {
	var skills []SkillInfo
	cwd, err := os.Getwd()
	if err != nil {
		return nil
	}

	err = filepath.Walk(cwd, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // Skip paths with errors
		}

		// Check if this is a directory named "skills" inside an ".agent" directory
		if info.IsDir() && info.Name() == "skills" {
			parent := filepath.Dir(path)
			if filepath.Base(parent) == ".agent" {
				// We found a .agent/skills directory
				// List subdirectories which are the individual skills
				entries, err := os.ReadDir(path)
				if err == nil {
					for _, entry := range entries {
						if entry.IsDir() {
							// Check if it has a SKILL.md
							skillMdPath := filepath.Join(path, entry.Name(), "SKILL.md")
							if _, err := os.Stat(skillMdPath); err == nil {
								skills = append(skills, SkillInfo{
									Name: entry.Name(),
									Path: filepath.Join(path, entry.Name()),
								})
							}
						}
					}
				}
				// We can skip walking deeper into this directory for speed
				return filepath.SkipDir
			}
		}

		if info.IsDir() {
			name := info.Name()
			// Skip hidden directories except .agent, plus heavy vendor/build trees.
			if name != ".agent" && len(name) > 1 && name[0] == '.' {
				return filepath.SkipDir
			}
			switch name {
			case "node_modules", "vendor", "target", "dist", "build", ".venv":
				return filepath.SkipDir
			}
		}

		return nil
	})

	if err != nil {
		return nil
	}

	return skills
}

// GetSkills returns the currently discovered skills.
func (b *Brain) GetSkills() []SkillInfo {
	return b.skillDirectories
}

// projectBrief summarizes detected languages offline for prompt injection.
func projectBrief(root string) string {
	info, err := lang.Detect(root)
	if err != nil || len(info.Languages) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, l := range info.Languages {
		fmt.Fprintf(&sb, "- %s: %d files", l.Language, l.Files)
		if len(l.Markers) > 0 {
			sb.WriteString(" (" + strings.Join(l.Markers, ", ") + ")")
		}
		sb.WriteString("\n")
	}
	sb.WriteString("Prefer lang_outline, lang_index and lang_check for offline structural analysis before reading many files.")
	return sb.String()
}
