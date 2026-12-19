package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/nathfavour/vibeauracle/brain"
	"github.com/nathfavour/vibeauracle/internal/doctor"
	vmodel "github.com/nathfavour/vibeauracle/model"
	"github.com/nathfavour/vibeauracle/tooling"
	"github.com/spf13/cobra"
)

func reportDirectUsage(resp interface{}) {
	if !directVerbose {
		return
	}
	r, ok := resp.(brain.Response)
	if !ok || r.Metadata == nil {
		return
	}
	u, _ := r.Metadata["usage"].(vmodel.Usage)
	fmt.Fprintf(os.Stderr, "\n[usage] in=%d out=%d total=%d cost=%.6f turns=%v tool_calls=%v errors=%v parse_failures=%v\n",
		u.InputTokens, u.OutputTokens, u.TotalTokens, u.Cost,
		r.Metadata["agent_turns"], r.Metadata["tool_calls"], r.Metadata["tool_errors"], r.Metadata["parse_failures"])
	fmt.Fprintf(os.Stderr, "[prompt] base_chars=%v last_chars=%v total_chars=%v\n",
		r.Metadata["base_prompt_chars"], r.Metadata["prompt_chars_last"], r.Metadata["prompt_chars_total"])
	if reason, _ := r.Metadata["stopped_reason"].(string); reason != "" {
		fmt.Fprintf(os.Stderr, "[stopped] %s\n", reason)
	}
}

var (
	agentModeOverride    string
	directVerbose        bool
	directNonInteractive bool
)

var directCmd = &cobra.Command{
	Use:   "direct [prompt]",
	Short: "Direct CLI interaction without TUI (Verbose Debug Mode)",
	Long: `Direct mode bypasses the Bubble Tea TUI to provide a raw, 
stream-to-terminal experience. Highly recommended for debugging 
complex agentic loops and provider issues.`,
	Run: func(cmd *cobra.Command, args []string) {
		doctor.Start()
		loadedSecrets, err := hydrateEnvSecrets(context.Background())
		if err != nil {
			fmt.Fprintf(os.Stderr, "secret load error: %v\n", err)
			os.Exit(1)
		}
		if directVerbose && len(loadedSecrets) > 0 {
			fmt.Fprintf(os.Stderr, "secrets loaded: %s\n", strings.Join(loadedSecrets, ", "))
		}
		b := brain.New()
		if agentModeOverride != "" {
			_ = b.SetAgentMode(agentModeOverride)
		}

		// Setup Verbose Status Reporting
		tooling.StatusReporter = func(icon, step, msg string, extra ...string) {
			if directVerbose {
				fmt.Printf("\033[34m[%s] %-12s |\033[0m %s\n", icon, strings.ToUpper(step), msg)
				if len(extra) > 0 {
					fmt.Printf("\033[32mDETAILS:\033[0m %s\n", extra[0])
				}
			}
			// Always send to doctor for persistent logs
			doctor.Send("tooling", doctor.SignalInit, fmt.Sprintf("%s %s", step, msg), nil)
		}
		// Connect brain callbacks to stdout
		b.OnStreamDelta = func(delta string) {
			fmt.Print(delta)
		}
		b.OnStreamDone = func(full string) {
			fmt.Println()
		}

		// One-shot execution if prompt provided
		if len(args) > 0 {
			prompt := strings.Join(args, " ")
			if directVerbose {
				fmt.Printf("\033[1;32mUser:\033[0m %s\n", prompt)
			}
			resp, err := b.Process(context.Background(), brain.Request{Content: prompt})
			reportDirectUsage(resp)
			if err != nil {
				fmt.Printf("\n\033[31mBRAIN ERROR:\033[0m %v\n", err)
				os.Exit(1)
			}
			return
		}

		// If stdin is a pipe and no args provided, read all as one-shot prompt
		fi, _ := os.Stdin.Stat()
		if (fi.Mode()&os.ModeCharDevice) == 0 && len(args) == 0 {
			scanner := bufio.NewScanner(os.Stdin)
			var fullPrompt strings.Builder
			for scanner.Scan() {
				fullPrompt.WriteString(scanner.Text() + "\n")
			}
			prompt := strings.TrimSpace(fullPrompt.String())
			if prompt != "" {
				resp, err := b.Process(context.Background(), brain.Request{Content: prompt})
				reportDirectUsage(resp)
				if err != nil {
					fmt.Printf("\n\033[31mBRAIN ERROR:\033[0m %v\n", err)
					os.Exit(1)
				}
				return
			}
		}

		if directNonInteractive && len(args) == 0 {
			return
		}

		// REPL Mode
		scanner := bufio.NewScanner(os.Stdin)
		fmt.Println("\033[1;35m--- VibeAuracle Direct REPL ---\033[0m")
		fmt.Println("Type 'exit' to quit, 'clear' to clear screen.")
		if directVerbose {
			fmt.Println("Extremely Verbose Mode: ACTIVE")
		}
		fmt.Println()

		for {
			fmt.Print("\033[1;32m> \033[0m")
			if !scanner.Scan() {
				break
			}
			input := strings.TrimSpace(scanner.Text())

			if input == "" {
				continue
			}
			if input == "exit" || input == "quit" {
				break
			}
			if input == "clear" {
				fmt.Print("\033[H\033[2J")
				continue
			}

			// Handle Slash Commands in Direct Mode
			if strings.HasPrefix(input, "/") {
				fmt.Println("\033[33mNote: TUI commands like /shot or /show-tree are disabled in direct mode.\033[0m")
				// We could potentially route these to handleSlashCommand, but many are TUI specific.
				// For now, let the brain handle them as text or ignore.
			}

			resp, err := b.Process(context.Background(), brain.Request{Content: input})
			reportDirectUsage(resp)
			if err != nil {
				fmt.Printf("\n\033[31mBRAIN ERROR:\033[0m %v\n", err)
			}
			fmt.Println()
		}
	},
}

func init() {
	directCmd.Flags().BoolVarP(&directVerbose, "verbose", "v", false, "Enable extremely verbose logging (defaults to false in direct mode)")
	directCmd.Flags().BoolVarP(&directNonInteractive, "non-interactive", "n", false, "Exit after one-shot (if prompt provided)")
	directCmd.Flags().StringVarP(&agentModeOverride, "agent", "a", "", "Override agent mode (vibe, auracle, custom)")
	rootCmd.AddCommand(directCmd)
}
