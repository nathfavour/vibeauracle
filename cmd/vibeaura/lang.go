package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/nathfavour/vibeauracle/tooling/lang"
	"github.com/spf13/cobra"
)

var langJSON bool

var langCmd = &cobra.Command{
	Use:   "lang",
	Short: "Offline code intelligence for Go, TypeScript and Rust",
	Long:  `Native, offline structural analysis: project detection, symbol outlines, symbol index and syntax checks. No network or LLM required.`,
}

func langOutput(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}

var langDetectCmd = &cobra.Command{
	Use:   "detect [path]",
	Short: "Detect languages and ecosystem markers",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		path := "."
		if len(args) > 0 {
			path = args[0]
		}
		info, err := lang.Detect(path)
		if err != nil {
			return err
		}
		if langJSON {
			return langOutput(info)
		}
		fmt.Println("root:", info.Root)
		for _, l := range info.Languages {
			markers := ""
			if len(l.Markers) > 0 {
				markers = " (" + strings.Join(l.Markers, ", ") + ")"
			}
			fmt.Printf("- %s: %d files%s\n", l.Language, l.Files, markers)
		}
		if len(info.Languages) == 0 {
			fmt.Println("no Go, TypeScript or Rust sources detected")
		}
		return nil
	},
}

var langOutlineCmd = &cobra.Command{
	Use:   "outline <path>",
	Short: "Print structural symbols for a file or directory",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		outlines, err := lang.OutlineDir(args[0])
		if err != nil {
			return err
		}
		if langJSON {
			return langOutput(outlines)
		}
		for _, o := range outlines {
			fmt.Printf("# %s (%s", o.File, o.Lang)
			if o.Package != "" {
				fmt.Printf(", package %s", o.Package)
			}
			fmt.Println(")")
			for _, s := range o.Symbols {
				fmt.Printf("%4d %-9s %s", s.Line, s.Kind, s.Name)
				if s.Receiver != "" {
					fmt.Printf(" [%s]", s.Receiver)
				}
				if s.Signature != "" {
					fmt.Printf(" — %s", s.Signature)
				}
				fmt.Println()
			}
			for _, e := range o.Errors {
				fmt.Println("  !", e)
			}
		}
		return nil
	},
}

var langIndexQuery string
var langIndexLimit int

var langIndexCmd = &cobra.Command{
	Use:   "index [path]",
	Short: "Build the offline symbol index",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		path := "."
		if len(args) > 0 {
			path = args[0]
		}
		entries, err := lang.Index(path)
		if err != nil {
			return err
		}
		q := strings.ToLower(strings.TrimSpace(langIndexQuery))
		var filtered []lang.IndexEntry
		for _, e := range entries {
			if q != "" && !strings.Contains(strings.ToLower(e.Name), q) {
				continue
			}
			filtered = append(filtered, e)
			if langIndexLimit > 0 && len(filtered) >= langIndexLimit {
				break
			}
		}
		if langJSON {
			if filtered == nil {
				filtered = []lang.IndexEntry{}
			}
			return langOutput(filtered)
		}
		for _, e := range filtered {
			fmt.Printf("%s:%d %-9s %s", e.File, e.Line, e.Kind, e.Name)
			if e.Signature != "" && e.Kind != "const" && e.Kind != "var" && e.Kind != "let" {
				fmt.Printf(" — %s", e.Signature)
			}
			fmt.Println()
		}
		return nil
	},
}

var langCheckCmd = &cobra.Command{
	Use:   "check [path]",
	Short: "Run offline syntax diagnostics",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		path := "."
		if len(args) > 0 {
			path = args[0]
		}
		diags, err := lang.Check(path)
		if err != nil {
			return err
		}
		if langJSON {
			if diags == nil {
				diags = []lang.Diagnostic{}
			}
			if err := langOutput(diags); err != nil {
				return err
			}
		} else if len(diags) == 0 {
			fmt.Println("ok: no issues found")
		} else {
			for _, d := range diags {
				pos := d.File
				if d.Line > 0 {
					pos += fmt.Sprintf(":%d", d.Line)
					if d.Column > 0 {
						pos += fmt.Sprintf(":%d", d.Column)
					}
				}
				fmt.Fprintf(os.Stdout, "%s: %s: %s\n", pos, d.Severity, d.Message)
			}
		}
		if len(diags) > 0 {
			return fmt.Errorf("%d issue(s) found", len(diags))
		}
		return nil
	},
}

func init() {
	langCmd.PersistentFlags().BoolVar(&langJSON, "json", false, "Output JSON")
	langIndexCmd.Flags().StringVar(&langIndexQuery, "query", "", "Filter symbols by name substring")
	langIndexCmd.Flags().IntVar(&langIndexLimit, "limit", 200, "Maximum symbols to print (0 = all)")
	langCmd.AddCommand(langDetectCmd, langOutlineCmd, langIndexCmd, langCheckCmd)
	rootCmd.AddCommand(langCmd)
}
