package main

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/nathfavour/vibeauracle/tooling/lang"
)

func (m *model) handleLangCommand(parts []string) (tea.Model, tea.Cmd) {
	if len(parts) < 2 {
		m.messages = append(m.messages, systemStyle.Render(" LANG ")+"\n"+helpStyle.Render(
			"Offline code intelligence for Go, TypeScript and Rust.\n\nUsage: /lang <subcommand> [path] [query]\nSubcommands: /detect, /outline, /index, /check"))
		return m, nil
	}
	sub := strings.ToLower(strings.TrimPrefix(parts[1], "/"))
	path := "."
	if len(parts) > 2 {
		path = parts[2]
	}
	fail := func(err error) (tea.Model, tea.Cmd) {
		m.messages = append(m.messages, errorStyle.Render(" LANG ERROR ")+"\n"+err.Error())
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil
	}

	var sb strings.Builder
	switch sub {
	case "detect":
		info, err := lang.Detect(path)
		if err != nil {
			return fail(err)
		}
		sb.WriteString("root: " + info.Root + "\n")
		for _, l := range info.Languages {
			fmt.Fprintf(&sb, "- %s: %d files", l.Language, l.Files)
			if len(l.Markers) > 0 {
				sb.WriteString(" (" + strings.Join(l.Markers, ", ") + ")")
			}
			sb.WriteString("\n")
		}
		if len(info.Languages) == 0 {
			sb.WriteString("no Go, TypeScript or Rust sources detected")
		}
	case "outline":
		outlines, err := lang.OutlineDir(path)
		if err != nil {
			return fail(err)
		}
		count := 0
		for _, o := range outlines {
			header := false
			for _, s := range o.Symbols {
				if count >= 120 {
					break
				}
				if !header {
					fmt.Fprintf(&sb, "# %s (%s)\n", o.File, o.Lang)
					header = true
				}
				count++
				fmt.Fprintf(&sb, "%d %s %s", s.Line, s.Kind, s.Name)
				if s.Receiver != "" {
					fmt.Fprintf(&sb, " [%s]", s.Receiver)
				}
				if s.Signature != "" {
					fmt.Fprintf(&sb, " — %s", s.Signature)
				}
				sb.WriteString("\n")
			}
		}
		if count == 0 {
			sb.WriteString("no symbols found")
		} else if count >= 120 {
			sb.WriteString("... truncated at 120 symbols")
		}
	case "index":
		entries, err := lang.Index(path)
		if err != nil {
			return fail(err)
		}
		query := ""
		if len(parts) > 3 {
			query = strings.ToLower(parts[3])
		}
		count := 0
		for _, e := range entries {
			if query != "" && !strings.Contains(strings.ToLower(e.Name), query) {
				continue
			}
			if count >= 100 {
				break
			}
			count++
			fmt.Fprintf(&sb, "%s:%d %s %s\n", e.File, e.Line, e.Kind, e.Name)
		}
		if count == 0 {
			sb.WriteString("no matching symbols")
		} else if count >= 100 {
			sb.WriteString("... truncated at 100 symbols")
		}
	case "check":
		diags, err := lang.Check(path)
		if err != nil {
			return fail(err)
		}
		if len(diags) == 0 {
			sb.WriteString("ok: no issues found")
		} else {
			for _, d := range diags {
				pos := d.File
				if d.Line > 0 {
					pos += fmt.Sprintf(":%d", d.Line)
					if d.Column > 0 {
						pos += fmt.Sprintf(":%d", d.Column)
					}
				}
				fmt.Fprintf(&sb, "%s: %s: %s\n", pos, d.Severity, d.Message)
			}
		}
	default:
		sb.WriteString("unknown subcommand; use /detect, /outline, /index or /check")
	}

	m.messages = append(m.messages, systemStyle.Render(" LANG ")+"\n"+helpStyle.Render(strings.TrimSpace(sb.String())))
	m.viewport.SetContent(m.renderMessages())
	m.viewport.GotoBottom()
	return m, nil
}
