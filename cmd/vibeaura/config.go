package main

import (
	"fmt"
	"strconv"
	"strings"

	vmodel "github.com/nathfavour/vibeauracle/model"
	"github.com/nathfavour/vibeauracle/sys"
	"github.com/spf13/cobra"
)

var configCmd = &cobra.Command{
	Use:   "config [key] [value]",
	Short: "View or update configuration settings",
	Long: `View or update configuration settings for vibeauracle.
If no arguments are provided, it lists all current settings.
If only a key is provided, it shows the current value for that key.
If both key and value are provided, it updates the setting.

Keys:
  update.beta             Enable/disable beta updates (build from master)
  update.build_from_source  Enable/disable building from source for all updates
  update.auto_update      Enable/disable automatic updates (default: true)
  update.verbose          Show detailed output during updates (default: false)
  model.provider          AI provider (ollama, openrouter, byok)
  model.name              AI model name
  model.endpoint          AI provider endpoint
  model.max_tokens        Max output tokens per response (0 = unlimited)
  agent.max_turns         Max agent turns (0 = unlimited)
  agent.context_budget    Agent prompt context budget in chars
  agent.max_observation_chars  Max chars per tool result
  agent.max_consecutive_errors Failed turns before halting
  agent.max_repeats       Repeated identical tool calls before halting
  agent.tool_timeout_seconds   Per-tool timeout in seconds
  agent.max_total_tokens  Total token budget (0 = unlimited)`,
	RunE: func(cmd *cobra.Command, args []string) error {
		cm, err := sys.NewConfigManager()
		if err != nil {
			return fmt.Errorf("initializing config: %w", err)
		}
		cfg, err := cm.Load()
		if err != nil {
			return fmt.Errorf("loading config: %w", err)
		}

		if len(args) == 0 {
			printTitle("⚙️", "CONFIGURATION")
			printKeyValue("update.beta            ", fmt.Sprintf("%v", cfg.Update.Beta))
			printKeyValue("update.build_from_source", fmt.Sprintf("%v", cfg.Update.BuildFromSource))
			printKeyValueHighlight("update.auto_update     ", fmt.Sprintf("%v", cfg.Update.AutoUpdate))
			printKeyValue("update.verbose         ", fmt.Sprintf("%v", cfg.Update.Verbose))
			printKeyValue("model.provider         ", cfg.Model.Provider)
			printKeyValueHighlight("model.name             ", cfg.Model.Name)
			printKeyValue("model.endpoint         ", cfg.Model.Endpoint)
			printKeyValue("model.max_tokens       ", fmt.Sprintf("%d", cfg.Model.MaxTokens))
			printKeyValue("agent.max_turns        ", fmt.Sprintf("%d", cfg.Agent.MaxTurns))
			printKeyValue("agent.context_budget   ", fmt.Sprintf("%d", cfg.Agent.ContextBudget))
			printKeyValue("agent.max_observation_chars", fmt.Sprintf("%d", cfg.Agent.MaxObservationChars))
			printKeyValue("agent.max_consecutive_errors", fmt.Sprintf("%d", cfg.Agent.MaxConsecutiveErrors))
			printKeyValue("agent.max_repeats      ", fmt.Sprintf("%d", cfg.Agent.MaxRepeats))
			printKeyValue("agent.tool_timeout_seconds", fmt.Sprintf("%d", cfg.Agent.ToolTimeoutSeconds))
			printKeyValue("agent.max_total_tokens ", fmt.Sprintf("%d", cfg.Agent.MaxTotalTokens))
			printKeyValue("ui.theme               ", cfg.UI.Theme)
			printNewline()
			return nil
		}

		key := args[0]
		if len(args) == 1 {
			switch key {
			case "update.beta":
				fmt.Println(cfg.Update.Beta)
			case "update.build_from_source":
				fmt.Println(cfg.Update.BuildFromSource)
			case "update.auto_update":
				fmt.Println(cfg.Update.AutoUpdate)
			case "update.verbose":
				fmt.Println(cfg.Update.Verbose)
			case "model.provider":
				fmt.Println(cfg.Model.Provider)
			case "model.name":
				fmt.Println(cfg.Model.Name)
			case "model.endpoint":
				fmt.Println(cfg.Model.Endpoint)
			case "model.max_tokens":
				fmt.Println(cfg.Model.MaxTokens)
			case "agent.max_turns":
				fmt.Println(cfg.Agent.MaxTurns)
			case "agent.context_budget":
				fmt.Println(cfg.Agent.ContextBudget)
			case "agent.max_observation_chars":
				fmt.Println(cfg.Agent.MaxObservationChars)
			case "agent.max_consecutive_errors":
				fmt.Println(cfg.Agent.MaxConsecutiveErrors)
			case "agent.max_repeats":
				fmt.Println(cfg.Agent.MaxRepeats)
			case "agent.tool_timeout_seconds":
				fmt.Println(cfg.Agent.ToolTimeoutSeconds)
			case "agent.max_total_tokens":
				fmt.Println(cfg.Agent.MaxTotalTokens)
			case "ui.theme":
				fmt.Println(cfg.UI.Theme)
			default:
				return fmt.Errorf("unknown config key: %s", key)
			}
			return nil
		}

		value := args[1]
		switch key {
		case "update.beta":
			b, err := strconv.ParseBool(value)
			if err != nil {
				return fmt.Errorf("invalid boolean value for %s: %s", key, value)
			}
			cfg.Update.Beta = b
		case "update.build_from_source":
			b, err := strconv.ParseBool(value)
			if err != nil {
				return fmt.Errorf("invalid boolean value for %s: %s", key, value)
			}
			cfg.Update.BuildFromSource = b
		case "update.auto_update":
			b, err := strconv.ParseBool(value)
			if err != nil {
				return fmt.Errorf("invalid boolean value for %s: %s", key, value)
			}
			cfg.Update.AutoUpdate = b
		case "update.verbose":
			b, err := strconv.ParseBool(value)
			if err != nil {
				return fmt.Errorf("invalid boolean value for %s: %s", key, value)
			}
			cfg.Update.Verbose = b
		case "model.provider":
			oldProvider := cfg.Model.Provider
			normalized := vmodel.NormalizeProvider(value)
			if normalized == "" {
				return fmt.Errorf("unsupported provider %q (supported: %s)", value, strings.Join(vmodel.SupportedProviders(), ", "))
			}
			cfg.Model.Provider = normalized
			if strings.TrimRight(cfg.Model.Endpoint, "/") == vmodel.DefaultEndpoint(oldProvider) {
				cfg.Model.Endpoint = vmodel.DefaultEndpoint(normalized)
			}
			if cfg.Model.Name == "" || cfg.Model.Name == vmodel.DefaultModel(oldProvider) {
				cfg.Model.Name = vmodel.DefaultModel(normalized)
			}
			cfg.Model.UserConfigured = true
		case "model.name":
			cfg.Model.Name = value
			cfg.Model.UserConfigured = true
		case "model.endpoint":
			cfg.Model.Endpoint = value
			cfg.Model.UserConfigured = true
		case "model.max_tokens":
			n, err := parseNonNegativeInt(key, value)
			if err != nil {
				return err
			}
			cfg.Model.MaxTokens = n
		case "agent.max_turns":
			n, err := parseNonNegativeInt(key, value)
			if err != nil {
				return err
			}
			cfg.Agent.MaxTurns = n
		case "agent.context_budget":
			n, err := parseNonNegativeInt(key, value)
			if err != nil {
				return err
			}
			cfg.Agent.ContextBudget = n
		case "agent.max_observation_chars":
			n, err := parseNonNegativeInt(key, value)
			if err != nil {
				return err
			}
			cfg.Agent.MaxObservationChars = n
		case "agent.max_consecutive_errors":
			n, err := parseNonNegativeInt(key, value)
			if err != nil {
				return err
			}
			cfg.Agent.MaxConsecutiveErrors = n
		case "agent.max_repeats":
			n, err := parseNonNegativeInt(key, value)
			if err != nil {
				return err
			}
			cfg.Agent.MaxRepeats = n
		case "agent.tool_timeout_seconds":
			n, err := parseNonNegativeInt(key, value)
			if err != nil {
				return err
			}
			cfg.Agent.ToolTimeoutSeconds = n
		case "agent.max_total_tokens":
			n, err := parseNonNegativeInt(key, value)
			if err != nil {
				return err
			}
			cfg.Agent.MaxTotalTokens = n
		case "ui.theme":
			cfg.UI.Theme = value
		default:
			return fmt.Errorf("unknown config key: %s", key)
		}

		if err := cm.Save(cfg); err != nil {
			return fmt.Errorf("saving config: %w", err)
		}

		printStatus("SET", key+" → "+value)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(configCmd)
}

func parseNonNegativeInt(key, value string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid non-negative integer for %s: %s", key, value)
	}
	return n, nil
}
