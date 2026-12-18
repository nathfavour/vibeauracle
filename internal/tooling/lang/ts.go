package lang

import (
	"regexp"
	"strings"
)

// maskCode replaces comments and string/char literals with spaces while
// preserving line breaks and byte offsets, so structural scanning is safe.
func maskCode(src, lang string) string {
	b := []byte(src)
	out := make([]byte, len(b))
	copy(out, b)
	blank := func(from, to int) {
		for i := from; i < to && i < len(out); i++ {
			if out[i] != '\n' && out[i] != '\r' {
				out[i] = ' '
			}
		}
	}
	n := len(b)
	for i := 0; i < n; {
		c := b[i]
		switch {
		case c == '/' && i+1 < n && b[i+1] == '/':
			j := i + 2
			for j < n && b[j] != '\n' {
				j++
			}
			blank(i, j)
			i = j
		case c == '/' && i+1 < n && b[i+1] == '*':
			j := i + 2
			for j+1 < n && !(b[j] == '*' && b[j+1] == '/') {
				j++
			}
			if j+1 < n {
				j += 2
			} else {
				j = n
			}
			blank(i, j)
			i = j
		case c == '#' && lang == "go":
			j := i + 1
			for j < n && b[j] != '\n' {
				j++
			}
			blank(i, j)
			i = j
		case lang == "rust" && (c == 'r' || c == 'b') && i+1 < n && (b[i+1] == '"' || b[i+1] == '#') && (i == 0 || !isIdentByte(b[i-1])):
			// Rust raw string: r"..." or r#"..."#
			j := i + 1
			if b[j] == '"' {
				j++
				for j < n && b[j] != '"' {
					j++
				}
				if j < n {
					j++
				}
				blank(i, j)
				i = j
				continue
			}
			hashes := 0
			for j < n && b[j] == '#' {
				hashes++
				j++
			}
			if j < n && b[j] == '"' {
				j++
				for j < n {
					if b[j] == '"' {
						k := 0
						for k < hashes && j+1+k < n && b[j+1+k] == '#' {
							k++
						}
						if k == hashes {
							j += 1 + hashes
							break
						}
					}
					j++
				}
				blank(i, j)
				i = j
				continue
			}
			out[i] = c
			i++
		case c == '"' || c == '\'' || c == '`':
			if c == '\'' && lang == "rust" {
				// Distinguish char literal from lifetime ('a).
				if i+2 < n && b[i+1] == '\\' {
					j := i + 2
					for j < n && b[j] != '\'' && b[j] != '\n' {
						j++
					}
					if j < n && b[j] == '\'' {
						blank(i, j+1)
						i = j + 1
						continue
					}
				} else if i+2 < n && b[i+2] == '\'' {
					blank(i, i+3)
					i += 3
					continue
				}
				i++
				continue
			}
			quote := c
			j := i + 1
			for j < n {
				if lang != "go" && b[j] == '\\' {
					j += 2
					continue
				}
				if b[j] == quote {
					j++
					break
				}
				if b[j] == '\n' && quote != '`' {
					break
				}
				j++
			}
			if j > n {
				j = n
			}
			blank(i, j)
			i = j
		default:
			i++
		}
	}
	return string(out)
}

func isIdentByte(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

// lineDepths returns brace depth at the start of each line.
func lineDepths(masked string) []int {
	lines := strings.Split(masked, "\n")
	depths := make([]int, len(lines))
	depth := 0
	for i, line := range lines {
		depths[i] = depth
		for j := 0; j < len(line); j++ {
			switch line[j] {
			case '{':
				depth++
			case '}':
				if depth > 0 {
					depth--
				}
			}
		}
	}
	return depths
}

func splitLines(s string) []string { return strings.Split(s, "\n") }

// checkDelimiters reports unmatched braces, parens and brackets using masked code.
func checkDelimiters(path, lang, src string) []Diagnostic {
	masked := maskCode(src, lang)
	var stack []stackEntry
	var diags []Diagnostic
	line, col := 1, 0
	pairs := map[byte]byte{'(': ')', '[': ']', '{': '}'}
	openFor := map[byte]byte{')': '(', ']': '[', '}': '{'}
	for i := 0; i < len(masked); i++ {
		c := masked[i]
		if c == '\n' {
			line++
			col = 0
			continue
		}
		col++
		if _, isOpen := pairs[c]; isOpen {
			stack = append(stack, stackEntry{ch: c, line: line, col: col})
			continue
		}
		if want, isClose := openFor[c]; isClose {
			if len(stack) == 0 {
				diags = append(diags, Diagnostic{File: path, Lang: lang, Line: line, Column: col, Severity: "error", Message: "unmatched closing '" + string(c) + "'"})
				if len(diags) >= 20 {
					return diags
				}
				continue
			}
			top := stack[len(stack)-1]
			if top.ch != want {
				diags = append(diags, Diagnostic{File: path, Lang: lang, Line: line, Column: col, Severity: "error", Message: "mismatched closing '" + string(c) + "' (opened '" + string(top.ch) + "')"})
			}
			stack = stack[:len(stack)-1]
		}
	}
	for i := len(stack) - 1; i >= 0 && len(diags) < 20; i-- {
		s := stack[i]
		diags = append(diags, Diagnostic{File: path, Lang: lang, Line: s.line, Column: s.col, Severity: "error", Message: "unclosed '" + string(s.ch) + "'"})
	}
	return diags
}

type stackEntry struct {
	ch   byte
	line int
	col  int
}

var (
	tsImportRe    = regexp.MustCompile(`(?m)^\s*import\s+(?:[^'"]*from\s+)?['"]([^'"]+)['"]`)
	tsDeclRe      = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:declare\s+)?(?:abstract\s+)?(function|class|interface|enum|namespace)\s*\*?\s*([A-Za-z_$][\w$]*)`)
	tsTypeRe      = regexp.MustCompile(`^\s*(?:export\s+)?(?:declare\s+)?type\s+([A-Za-z_$][\w$]*)\s*(?:<[^=]*>)?\s*=`)
	tsArrowRe     = regexp.MustCompile(`^\s*(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*(?::[^=]+)?=\s*(?:async\s*)?(?:\([^)]*\)|[A-Za-z_$][\w$]*)\s*(?::\s*[^=]+)?=>`)
	tsVarRe       = regexp.MustCompile(`^\s*(?:export\s+)?(const|let|var)\s+([A-Za-z_$][\w$]*)`)
	tsMethodRe    = regexp.MustCompile(`^\s*(?:(?:public|private|protected|static|readonly|async|override|abstract|declare|get|set)\s+)*(?:\*\s*)?([A-Za-z_$][\w$]*)\s*(?:<[^>]*>)?\s*\(([^)]*)\)\s*(?::\s*([^{;=]+))?\s*\{`)
	tsFuncLineRe  = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s*\*?\s*([A-Za-z_$][\w$]*)\s*(?:<[^>]*>)?\s*\(([^)]*)\)\s*(?::\s*([^{]+))?`)
	tsClassLineRe = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:abstract\s+)?class\s+([A-Za-z_$][\w$]*)`)
	tsIfaceLineRe = regexp.MustCompile(`^\s*(?:export\s+)?(?:declare\s+)?interface\s+([A-Za-z_$][\w$]*)`)
	tsKeyword     = map[string]bool{"if": true, "for": true, "while": true, "switch": true, "catch": true, "function": true, "return": true, "else": true, "do": true, "try": true, "with": true}
)

func outlineTS(path, lang, src string) FileOutline {
	out := FileOutline{File: path, Lang: lang}
	masked := maskCode(src, lang)
	origLines := splitLines(src)
	maskLines := splitLines(masked)
	depths := lineDepths(masked)
	seen := map[string]bool{}

	for _, m := range tsImportRe.FindAllStringSubmatch(src, -1) {
		out.Imports = append(out.Imports, m[1])
	}

	classAt := map[int]string{} // line index -> class name declared there
	for i, line := range maskLines {
		if m := tsClassLineRe.FindStringSubmatch(line); m != nil {
			if _, _, ok := tsDeclAt(line); ok {
				classAt[i] = m[1]
			}
		}
	}

	type scope struct {
		name  string
		depth int
	}
	var scopes []scope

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
		exported := strings.Contains(strings.SplitN(oline, "(", 2)[0], "export ")
		add := func(sym Symbol) {
			key := sym.Kind + ":" + sym.Name + ":" + itoa(sym.Line)
			if !seen[key] {
				seen[key] = true
				out.Symbols = append(out.Symbols, sym)
			}
		}

		if m := tsDeclRe.FindStringSubmatch(mline); m != nil {
			kindWord := m[1]
			name := m[2]
			kind := kindWord
			if kindWord == "function" {
				kind = "function"
			}
			sig := strings.TrimSpace(oline)
			sig = truncate(collapse(sig), 140)
			if f := tsFuncLineRe.FindStringSubmatch(mline); f != nil && f[3] != "" {
				sig = "function " + name + "(" + strings.TrimSpace(f[2]) + "): " + strings.TrimSpace(f[3])
			}
			add(Symbol{Name: name, Kind: kind, Signature: sig, Line: i + 1, Exported: exported})
			if kindWord == "class" || kindWord == "interface" || kindWord == "enum" || kindWord == "namespace" {
				scopes = append(scopes, scope{name: name, depth: depth})
			}
			continue
		}
		if m := tsTypeRe.FindStringSubmatch(mline); m != nil {
			add(Symbol{Name: m[1], Kind: "type", Signature: truncate(collapse(strings.TrimSpace(oline)), 140), Line: i + 1, Exported: exported})
			continue
		}
		if m := tsArrowRe.FindStringSubmatch(mline); m != nil {
			add(Symbol{Name: m[1], Kind: "function", Signature: truncate(collapse(strings.TrimSpace(oline)), 140), Line: i + 1, Exported: exported})
			continue
		}
		if len(scopes) > 0 {
			top := scopes[len(scopes)-1]
			if top.depth == depth-1 {
				if m := tsMethodRe.FindStringSubmatch(mline); m != nil {
					name := m[1]
					if !tsKeyword[name] {
						sig := name + "(" + strings.TrimSpace(m[2]) + ")"
						if strings.TrimSpace(m[3]) != "" {
							sig += ": " + strings.TrimSpace(m[3])
						}
						add(Symbol{Name: name, Kind: "method", Receiver: top.name, Signature: sig, Line: i + 1, Exported: exported})
						continue
					}
				}
			}
		}
		if depth == 0 {
			if m := tsVarRe.FindStringSubmatch(mline); m != nil {
				add(Symbol{Name: m[2], Kind: m[1], Signature: truncate(collapse(strings.TrimSpace(oline)), 140), Line: i + 1, Exported: exported})
			}
		}
	}
	return out
}

func tsDeclAt(line string) (string, string, bool) {
	if m := tsDeclRe.FindStringSubmatch(line); m != nil {
		return m[1], m[2], true
	}
	return "", "", false
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
