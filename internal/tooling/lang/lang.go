// Package lang provides offline, native code intelligence for Go, TypeScript
// and Rust: project detection, structural outlines, symbol indexing and syntax
// diagnostics without network access or external binaries.
package lang

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type Symbol struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Receiver  string `json:"receiver,omitempty"`
	Signature string `json:"signature,omitempty"`
	File      string `json:"file,omitempty"`
	Line      int    `json:"line"`
	Exported  bool   `json:"exported,omitempty"`
}

type FileOutline struct {
	File    string   `json:"file"`
	Lang    string   `json:"lang"`
	Package string   `json:"package,omitempty"`
	Symbols []Symbol `json:"symbols"`
	Imports []string `json:"imports,omitempty"`
	Errors  []string `json:"errors,omitempty"`
}

type Diagnostic struct {
	File     string `json:"file"`
	Lang     string `json:"lang"`
	Line     int    `json:"line,omitempty"`
	Column   int    `json:"column,omitempty"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

type LanguageInfo struct {
	Language string   `json:"language"`
	Files    int      `json:"files"`
	Markers  []string `json:"markers,omitempty"`
}

type ProjectInfo struct {
	Root      string         `json:"root"`
	Languages []LanguageInfo `json:"languages"`
}

type IndexEntry struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Lang      string `json:"lang"`
	File      string `json:"file"`
	Line      int    `json:"line"`
	Signature string `json:"signature,omitempty"`
}

var ignoredDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "target": true,
	"dist": true, "build": true, ".venv": true, "__pycache__": true,
	".next": true, ".turbo": true, "coverage": true,
}

func langForExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".go":
		return "go"
	case ".ts", ".tsx", ".mts", ".cts":
		return "typescript"
	case ".js", ".jsx", ".mjs", ".cjs":
		return "javascript"
	case ".rs":
		return "rust"
	}
	return ""
}

func langForPath(path string) string {
	if lang := langForExt(filepath.Ext(path)); lang != "" {
		return lang
	}
	switch filepath.Base(path) {
	case "go.mod", "go.work":
		return "go"
	case "Cargo.toml":
		return "rust"
	case "package.json", "tsconfig.json":
		return "typescript"
	}
	return ""
}

func supportedLang(lang string) bool {
	return lang == "go" || lang == "typescript" || lang == "javascript" || lang == "rust"
}

func CleanPath(p string) string {
	if p == "" {
		p = "."
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return abs
}

// Detect inspects a directory tree and reports which supported languages and
// ecosystem markers are present.
func Detect(root string) (ProjectInfo, error) {
	root = CleanPath(root)
	info, err := os.Stat(root)
	if err != nil {
		return ProjectInfo{}, err
	}
	if !info.IsDir() {
		root = filepath.Dir(root)
	}
	info2, err := os.Stat(root)
	if err != nil || !info2.IsDir() {
		return ProjectInfo{}, fmt.Errorf("not a directory: %s", root)
	}

	counts := map[string]int{}
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && (ignoredDirs[d.Name()] || strings.HasPrefix(d.Name(), ".") && d.Name() != ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if lang := langForExt(filepath.Ext(path)); lang != "" {
			counts[lang]++
		}
		return nil
	})
	if err != nil {
		return ProjectInfo{}, err
	}

	markerDefs := []struct {
		lang, file string
	}{
		{"go", "go.mod"}, {"go", "go.work"},
		{"typescript", "package.json"}, {"typescript", "tsconfig.json"},
		{"rust", "Cargo.toml"},
	}
	markers := map[string][]string{}
	for _, m := range markerDefs {
		if _, err := os.Stat(filepath.Join(root, m.file)); err == nil {
			markers[m.lang] = append(markers[m.lang], m.file)
		}
	}

	langs := map[string]bool{}
	for l := range counts {
		langs[l] = true
	}
	for l := range markers {
		langs[l] = true
	}
	var out []LanguageInfo
	for l := range langs {
		out = append(out, LanguageInfo{Language: l, Files: counts[l], Markers: markers[l]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Language < out[j].Language })
	return ProjectInfo{Root: root, Languages: out}, nil
}

// OutlineFile parses a single source file into structural symbols.
func OutlineFile(path string) (FileOutline, error) {
	clean := CleanPath(path)
	lang := langForPath(clean)
	if !supportedLang(lang) {
		return FileOutline{}, fmt.Errorf("unsupported file type: %s", path)
	}
	src, err := os.ReadFile(clean)
	if err != nil {
		return FileOutline{}, err
	}
	out := FileOutline{File: clean, Lang: lang}
	switch lang {
	case "go":
		out = outlineGo(clean, src)
	case "typescript", "javascript":
		out = outlineTS(clean, lang, string(src))
	case "rust":
		out = outlineRust(clean, string(src))
	}
	for i := range out.Symbols {
		out.Symbols[i].File = clean
	}
	return out, nil
}

// OutlineDir outlines every supported source file under root.
func OutlineDir(root string) ([]FileOutline, error) {
	root = CleanPath(root)
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		o, err := OutlineFile(root)
		if err != nil {
			return nil, err
		}
		return []FileOutline{o}, nil
	}
	var files []string
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && (ignoredDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if supportedLang(langForExt(filepath.Ext(path))) {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	outlines := make([]FileOutline, 0, len(files))
	for _, f := range files {
		if o, err := OutlineFile(f); err == nil {
			outlines = append(outlines, o)
		}
	}
	return outlines, nil
}

// Index builds a flat, sorted symbol index for a file or directory.
func Index(root string) ([]IndexEntry, error) {
	outlines, err := OutlineDir(root)
	if err != nil {
		return nil, err
	}
	var entries []IndexEntry
	for _, o := range outlines {
		rel := o.File
		for _, s := range o.Symbols {
			entries = append(entries, IndexEntry{
				Name: s.Name, Kind: s.Kind, Lang: o.Lang, File: rel, Line: s.Line, Signature: s.Signature,
			})
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Name != entries[j].Name {
			return entries[i].Name < entries[j].Name
		}
		if entries[i].File != entries[j].File {
			return entries[i].File < entries[j].File
		}
		return entries[i].Line < entries[j].Line
	})
	return entries, nil
}

// Check runs offline syntax diagnostics on a file or directory.
func Check(root string) ([]Diagnostic, error) {
	root = CleanPath(root)
	var files []string
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		if supportedLang(langForPath(root)) {
			files = []string{root}
		}
	} else {
		err = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if d.IsDir() {
				if path != root && (ignoredDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
					return filepath.SkipDir
				}
				return nil
			}
			if supportedLang(langForExt(filepath.Ext(path))) {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		sort.Strings(files)
	}
	var diags []Diagnostic
	for _, f := range files {
		if len(diags) >= 200 {
			break
		}
		lang := langForPath(f)
		src, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if lang == "go" {
			diags = append(diags, checkGo(f, src)...)
		} else {
			diags = append(diags, checkDelimiters(f, lang, string(src))...)
		}
	}
	return diags, nil
}
