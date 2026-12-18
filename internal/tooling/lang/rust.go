package lang

import (
	"regexp"
	"strings"
)

var (
	rsUseRe   = regexp.MustCompile(`(?m)^\s*(?:pub\s+)?use\s+([^;]+);`)
	rsItemRe  = regexp.MustCompile(`^\s*(pub(?:\([^)]*\))?\s+)?(?:async\s+)?(?:unsafe\s+)?(?:const\s+)?(?:extern\s+"[^"]*"\s+)?(fn|struct|enum|union|trait|type|mod|const|static|macro_rules!)\s+([A-Za-z_][\w]*)`)
	rsImplRe  = regexp.MustCompile(`^\s*(?:unsafe\s+)?impl(?:\s*<[^>]*>)?\s+(?:[A-Za-z_][\w:<>]*\s+for\s+)?([A-Za-z_][\w:]*)`)
	rsKeyword = map[string]bool{"if": true, "for": true, "while": true, "match": true, "loop": true, "fn": true, "let": true}
)

func outlineRust(path, src string) FileOutline {
	out := FileOutline{File: path, Lang: "rust"}
	masked := maskCode(src, "rust")
	origLines := splitLines(src)
	maskLines := splitLines(masked)
	depths := lineDepths(masked)

	for _, m := range rsUseRe.FindAllStringSubmatch(src, -1) {
		out.Imports = append(out.Imports, strings.TrimSpace(m[1]))
	}

	type scope struct {
		kind  string
		name  string
		depth int
	}
	var scopes []scope
	seen := map[string]bool{}

	for i, mline := range maskLines {
		oline := ""
		if i < len(origLines) {
			oline = origLines[i]
		}
		depth := depths[i]
		for len(scopes) > 0 && depth <= scopes[len(scopes)-1].depth {
			scopes = scopes[:len(scopes)-1]
		}
		trimmed := strings.TrimSpace(mline)
		if trimmed == "" {
			continue
		}
		add := func(sym Symbol) {
			key := sym.Kind + ":" + sym.Name + ":" + itoa(sym.Line)
			if !seen[key] {
				seen[key] = true
				out.Symbols = append(out.Symbols, sym)
			}
		}

		if m := rsImplRe.FindStringSubmatch(mline); m != nil {
			name := m[1]
			add(Symbol{Name: name, Kind: "impl", Signature: truncate(collapse(strings.TrimSpace(oline)), 140), Line: i + 1})
			scopes = append(scopes, scope{kind: "impl", name: name, depth: depth})
			continue
		}
		if m := rsItemRe.FindStringSubmatch(mline); m != nil {
			vis := strings.TrimSpace(m[1])
			kindWord := m[2]
			name := m[3]
			if rsKeyword[name] {
				continue
			}
			kind := kindWord
			if kind == "macro_rules!" {
				kind = "macro"
			}
			if kind == "fn" {
				kind = "function"
			}
			exported := strings.HasPrefix(vis, "pub")
			sym := Symbol{Name: name, Kind: kind, Signature: truncate(collapse(strings.TrimSpace(oline)), 140), Line: i + 1, Exported: exported}
			if kindWord == "fn" && len(scopes) > 0 {
				top := scopes[len(scopes)-1]
				if top.kind == "impl" && depth == top.depth+1 {
					sym.Kind = "method"
					sym.Receiver = top.name
				} else if top.kind == "trait" && depth == top.depth+1 {
					sym.Kind = "method"
					sym.Receiver = top.name
				}
			}
			add(sym)
			if kindWord == "trait" || kindWord == "mod" {
				scopes = append(scopes, scope{kind: kindWord, name: name, depth: depth})
			}
			continue
		}
	}
	return out
}
