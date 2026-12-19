package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/nathfavour/vibeauracle/brain"
	"github.com/nathfavour/vibeauracle/internal/doctor"
	"github.com/nathfavour/vibeauracle/internal/watcher"
	vmodel "github.com/nathfavour/vibeauracle/model"
	"github.com/nathfavour/vibeauracle/sys"
	"github.com/nathfavour/vibeauracle/tooling"
	"github.com/spf13/cobra"
)

var (
	Version         = "dev"
	Commit          = "none"
	BuildDate       = "unknown"
	resumeStateFile string // For hot-swap restoration
	uiProgram       *tea.Program
)

func init() { // Try to populate Version and Commit from build info if they are defaults
	// Suppress noisy quic-go warnings about UDP buffer sizes
	if os.Getenv("QUIC_GO_LOG_LEVEL") == "" {
		os.Setenv("QUIC_GO_LOG_LEVEL", "error")
	}

	if info, ok := debug.ReadBuildInfo(); ok {
		if Version == "dev" && info.Main.Version != "" && info.Main.Version != "(devel)" {
			Version = info.Main.Version
		}

		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				if Commit == "none" {
					Commit = setting.Value
				}
			case "vcs.time":
				if BuildDate == "unknown" {
					BuildDate = setting.Value
				}
			}
		}
	}

	// If we're still in "dev" mode, try to find the current git branch
	if Version == "dev" {
		if _, err := os.Stat(".git"); err == nil {
			branchCmd := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD")
			if branchBytes, err := branchCmd.Output(); err == nil {
				Version = "dev-" + strings.TrimSpace(string(branchBytes))
			}
		}
	}
}

var rootCmd = &cobra.Command{
	Use:     "vibeaura",
	Version: Version,
	Short:   "vibe auracle - Distributed, System-Intimate AI Engineering Ecosystem",
	Long: `vibe auracle is a keyboard-centric interface that unifies the terminal, 
	the IDE, and the AI assistant into a single system-aware experience.`,
	PersistentPreRun: func(cmd *cobra.Command, args []string) {
		// Background update checks only make sense for the interactive TUI.
		if cmd.Parent() != nil {
			return
		}

		// If managed by anyisland, it handles update scheduling via the update_command
		// specified in anyisland.json. We disable our internal background loop to avoid clashing.
		if sys.IsManagedByAnyisland() {
			return
		}

		cm, err := sys.NewConfigManager()
		if err != nil {
			return
		}
		cfg, err := cm.Load()
		if err != nil {
			return
		}
		if cfg.Update.AutoUpdate {
			go autoUpdateIfAvailable(cfg)
		}
	},
}

func autoUpdateIfAvailable(cfg *sys.Config) {
	available, latest := CheckForUpdate(cfg, false)
	if !available || latest == nil {
		return
	}

	_ = PerformUpdate(cfg, latest)
}

var (
	authCmd           = &cobra.Command{Use: "auth", Short: "Manage AI credentials"}
	authOllamaCmd     = &cobra.Command{Use: "ollama [endpoint]", Short: "Configure Ollama", Args: cobra.MaximumNArgs(1)}
	authOpenRouterCmd = &cobra.Command{Use: "openrouter <api-key> [endpoint]", Short: "Configure OpenRouter", Args: cobra.RangeArgs(1, 2)}
	authBYOKCmd       = &cobra.Command{Use: "byok <api-key> [endpoint]", Short: "Configure an OpenAI-compatible BYOK endpoint", Args: cobra.RangeArgs(1, 2)}

	modelsCmd     = &cobra.Command{Use: "models", Short: "Manage AI models"}
	modelsListCmd = &cobra.Command{Use: "list"}
	modelsUseCmd  = &cobra.Command{Use: "use <provider> <model>", Args: cobra.ExactArgs(2)}

	agentCmd     = &cobra.Command{Use: "agent", Short: "Select agent engine"}
	agentVibeCmd = &cobra.Command{Use: "vibe"}

	sysCmd      = &cobra.Command{Use: "sys", Short: "System controls"}
	sysStatsCmd = &cobra.Command{Use: "stats"}

	restartCmd = &cobra.Command{Use: "restart", Short: "Restart VibeAuracle"}
)

// needsBrain reports whether an invocation requires the full cognitive brain.
// Utility commands dispatch straight through Cobra for fast startup.
func needsBrain(args []string) bool {
	for _, a := range args {
		if a == "--version" || a == "-v" || a == "--help" || a == "-h" {
			return false
		}
	}
	for _, a := range args {
		if a == "" || strings.HasPrefix(a, "-") {
			continue
		}
		switch a {
		case "mcp", "kylrix", "lang", "version", "config", "completion", "help", "uninstall", "rollback", "update", "system-install", "direct", "daemon", "extension":
			return false
		}
		return true
	}
	return true // bare invocation launches the TUI
}

func main() {
	// Handle special setup command first to avoid recursion or unnecessary brain initialization
	if len(os.Args) > 1 && os.Args[1] == "system-install" {
		ensureInstalled(true)
		os.Exit(0)
	}

	// 2. Setup CLI Context
	rootCmd.SetOut(NewColorWriter(os.Stdout))
	rootCmd.SetErr(NewColorWriter(os.Stderr))
	rootCmd.PersistentFlags().StringVar(&resumeStateFile, "resume-state", "", "Internal use: resume state from file")
	rootCmd.PersistentFlags().MarkHidden("resume-state")
	registerCoreCommands()

	// Fast path: utility commands never initialize the brain, extensions,
	// connector, watcher, skills or provider discovery.
	if !needsBrain(os.Args[1:]) {
		if err := rootCmd.Execute(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	// 1. Initialize Core Brain (loads extensions, configs, etc.)
	if _, err := hydrateEnvSecrets(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "warning: secret load failed: %v\n", err)
	}
	b := brain.New()

	// 3. Define Main Interactive Loop

	rootCmd.Run = func(cmd *cobra.Command, args []string) {

		doctor.Start()

		ensureDaemonRunning(b)
		b.StartWatcher()

		// Inject Status Reporting into Tooling

		tooling.StatusReporter = func(icon, step, msg string, extra ...string) {
			extraData := ""
			if len(extra) > 0 {
				extraData = extra[0]
			}
			doctor.Send("tooling", doctor.SignalInit, fmt.Sprintf("%s %s", step, msg), nil)
			select {
			case StatusStream <- StatusEvent{Step: step, Message: msg, Extra: extraData}:
			default:
				// Drop if buffer full
			}
		}
		// Run TUI
		m := initialModel(b)
		uiProgram = tea.NewProgram(m, tea.WithAltScreen())
		p := uiProgram

		// Connect brain callbacks to the TUI program
		b.OnStreamDelta = func(delta string) {
			p.Send(streamDeltaMsg{Delta: delta})
		}
		b.OnStreamDone = func(full string) {
			p.Send(streamDoneMsg{FullContent: full})
		}
		b.OnUsage = func(usage vmodel.Usage) {
			p.Send(usageMsg(usage))
		}
		b.OnAgentState = func(state brain.AgentState) {
			p.Send(agentStateMsg(state))
		}
		b.OnFilesystemEvent = func(e watcher.Event) {
			p.Send(fsEventMsg(e))
		}

		if _, err := p.Run(); err != nil {
			doctor.Send("tui", doctor.SignalError, err.Error(), nil)
			fmt.Printf("Alas, there's been an error: %v", err)
			os.Exit(1)
		}
	}

	// 4. Register Sub-Commands (sharing the pre-initialized brain 'b')
	setupCommands(b)

	// 5. Register Dynamic Commands from Extensions
	registerDynamicCommands(rootCmd, b)

	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func registerCoreCommands() {
	for _, c := range []*cobra.Command{authOllamaCmd, authOpenRouterCmd, authBYOKCmd, modelsListCmd, modelsUseCmd, agentVibeCmd, sysStatsCmd} {
		c.Run = func(cmd *cobra.Command, args []string) { _ = cmd.Help() }
	}
	rootCmd.AddCommand(authCmd, modelsCmd, agentCmd, sysCmd, restartCmd)
	authCmd.AddCommand(authOllamaCmd, authOpenRouterCmd, authBYOKCmd)
	modelsCmd.AddCommand(modelsListCmd, modelsUseCmd)
	agentCmd.AddCommand(agentVibeCmd)
	sysCmd.AddCommand(sysStatsCmd)
}

func setupCommands(b *brain.Brain) {
	// Auth
	authCmd.Run = nil // group command

	authOllamaCmd.Run = func(cmd *cobra.Command, args []string) {
		endpoint := ""
		if len(args) > 0 {
			endpoint = args[0]
		}
		if err := b.ConfigureProvider("ollama", "", endpoint, ""); err != nil {
			printError(err.Error())
			os.Exit(1)
		}
		printSuccess("Ollama configured and set as active provider.")
	}

	authOpenRouterCmd.Run = func(cmd *cobra.Command, args []string) {
		endpoint := ""
		if len(args) > 1 {
			endpoint = args[1]
		}
		if err := b.ConfigureProvider("openrouter", args[0], endpoint, ""); err != nil {
			printError(err.Error())
			os.Exit(1)
		}
		printSuccess("OpenRouter configured and set as active provider.")
	}

	authBYOKCmd.Run = func(cmd *cobra.Command, args []string) {
		endpoint := ""
		if len(args) > 1 {
			endpoint = args[1]
		}
		if err := b.ConfigureProvider("byok", args[0], endpoint, ""); err != nil {
			printError(err.Error())
			os.Exit(1)
		}
		printSuccess("BYOK provider configured and set as active provider.")
	}

	// Models
	modelsListCmd.Run = func(cmd *cobra.Command, args []string) {
		printInfo("Discovering models...")
		discoveries, err := b.DiscoverModels(cmd.Context())
		if err != nil {
			printError(err.Error())
			os.Exit(1)
		}
		if len(discoveries) == 0 {
			printWarning("No models found.")
			return
		}
		printTitle("✨", "AVAILABLE MODELS")
		for _, d := range discoveries {
			printBulletWithMeta(fmt.Sprintf("% -30s", brain.ShortenModelName(d.Name)), d.Provider)
		}
	}

	modelsUseCmd.Run = func(cmd *cobra.Command, args []string) {
		if err := b.SetModel(args[0], args[1]); err != nil {
			printError(err.Error())
			os.Exit(1)
		}
		printStatus("SWITCHED", args[1])
	}

	// Agent
	agentVibeCmd.Run = func(cmd *cobra.Command, args []string) {
		b.SetAgentMode("vibe")
		printStatus("AGENT", "Now using Vibe loop")
	}

	// Sys
	sysStatsCmd.Run = func(cmd *cobra.Command, args []string) {

		res, _ := b.GetSnapshot()

		snapshot := res.(sys.Snapshot)

		printTitle("⚡", "POWER SNAPSHOT")

		printKeyValueHighlight("CPU", fmt.Sprintf("%.1f%%", snapshot.CPUUsage))

		printKeyValueHighlight("MEM", fmt.Sprintf("%.1f%%", snapshot.MemoryUsage))

		printKeyValue("CWD", snapshot.WorkingDir)

	}
}

func registerDynamicCommands(root *cobra.Command, b *brain.Brain) {
	for _, ext := range b.Extensions() {
		if !ext.Enabled || ext.Manifest == nil || len(ext.Manifest.CLICommands) == 0 {
			continue
		}

		for _, cliCmd := range ext.Manifest.CLICommands {
			cmd := cliCmd // capture
			extRef := ext // capture
			dynamicCmd := &cobra.Command{
				Use:   cmd.Name,
				Short: fmt.Sprintf("[%s] %s", extRef.Name, cmd.Description),
				Run: func(cobraCmd *cobra.Command, args []string) {
					execCmd := exec.Command(extRef.Manifest.Command, cmd.Action)
					execCmd.Stdout = os.Stdout
					execCmd.Stderr = os.Stderr
					execCmd.Stdin = os.Stdin
					if err := execCmd.Run(); err != nil {
						fmt.Printf("Error: %v\n", err)
						os.Exit(1)
					}
				},
			}
			root.AddCommand(dynamicCmd)
		}
	}
}
