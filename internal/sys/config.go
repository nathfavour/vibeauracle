package sys

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/spf13/viper"
)

// CustomAgent represents a user-defined agent configuration
type CustomAgent struct {
	Name        string   `mapstructure:"name" json:"name"`
	Description string   `mapstructure:"description" json:"description"`
	Prompt      string   `mapstructure:"prompt" json:"prompt"`
	Tools       []string `mapstructure:"tools" json:"tools"`
}

// Config holds all configuration for vibe auracle
type Config struct {
	DeveloperMode bool `mapstructure:"-"` // Volatile detection of Go + Git

	Model struct {
		Provider       string `mapstructure:"provider"`
		Endpoint       string `mapstructure:"endpoint"`
		Name           string `mapstructure:"name"`
		MaxTokens      int    `mapstructure:"max_tokens"`
		UserConfigured bool   `mapstructure:"user_configured"`
	} `mapstructure:"model"`

	Agent struct {
		Mode                 string        `mapstructure:"mode"` // auracle|vibe|custom
		ActiveCustom         string        `mapstructure:"active_custom"`
		CustomAgents         []CustomAgent `mapstructure:"custom_agents"`
		UserConfigured       bool          `mapstructure:"user_configured"`
		MaxTurns             int           `mapstructure:"max_turns"`              // 0 = unlimited
		ContextBudget        int           `mapstructure:"context_budget"`         // approximate prompt chars
		MaxObservationChars  int           `mapstructure:"max_observation_chars"`  // per tool result
		MaxConsecutiveErrors int           `mapstructure:"max_consecutive_errors"` // failed turns before halting
		MaxRepeats           int           `mapstructure:"max_repeats"`            // repeated identical call+result threshold
		ToolTimeoutSeconds   int           `mapstructure:"tool_timeout_seconds"`   // per tool call timeout
		MaxTotalTokens       int           `mapstructure:"max_total_tokens"`       // 0 = unlimited
	} `mapstructure:"agent"`

	Prompt struct {
		Enabled                   bool    `mapstructure:"enabled"`
		Mode                      string  `mapstructure:"mode"` // auto|ask|plan|crud
		ProjectInstructions       string  `mapstructure:"project_instructions"`
		LearningEnabled           bool    `mapstructure:"learning_enabled"`
		RecommendationsEnabled    bool    `mapstructure:"recommendations_enabled"`
		RecommendationsSampleRate float64 `mapstructure:"recommendations_sample_rate"`
		RecommendationsMaxPerRun  int     `mapstructure:"recommendations_max_per_run"`
	} `mapstructure:"prompt"`

	Update struct {
		BuildFromSource bool      `mapstructure:"build_from_source"`
		Beta            bool      `mapstructure:"beta"`
		AutoUpdate      bool      `mapstructure:"auto_update"`
		Verbose         bool      `mapstructure:"verbose"`
		FailedCommits   []string  `mapstructure:"failed_commits"`
		FailureCount    int       `mapstructure:"failure_count"`
		LastAttempt     time.Time `mapstructure:"last_attempt"`
	} `mapstructure:"update"`

	UI struct {
		Theme         string `mapstructure:"theme"`
		ScreenshotDir string `mapstructure:"screenshot_dir"`
		ShowReasoning bool   `mapstructure:"show_reasoning"`
	} `mapstructure:"ui"`

	DataDir string `mapstructure:"-"`

	Health struct {
		CrashCount int       `mapstructure:"crash_count"`
		LastCrash  time.Time `mapstructure:"last_crash"`
	} `mapstructure:"health"`

	Shell struct {
		ModifiedFiles []string `mapstructure:"modified_files"`
	} `mapstructure:"shell"`
}

// ConfigManager handles loading and saving configuration
type ConfigManager struct {
	v *viper.Viper
}

// NewConfigManager initializes the configuration system
func NewConfigManager() (*ConfigManager, error) {
	v := viper.New()

	// Determine the home directory
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("getting user home dir: %w", err)
	}

	dataDir := filepath.Join(home, ".vibeauracle")
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		return nil, fmt.Errorf("creating data directory: %w", err)
	}

	// Default configuration
	v.SetDefault("model.provider", "ollama")
	v.SetDefault("model.endpoint", "http://localhost:11434")
	v.SetDefault("model.name", "llama3")
	v.SetDefault("model.max_tokens", 4096)
	v.SetDefault("agent.mode", "auracle")
	v.SetDefault("agent.max_turns", 0)
	v.SetDefault("agent.context_budget", 16000)
	v.SetDefault("agent.max_observation_chars", 4000)
	v.SetDefault("agent.max_consecutive_errors", 8)
	v.SetDefault("agent.max_repeats", 3)
	v.SetDefault("agent.tool_timeout_seconds", 120)
	v.SetDefault("agent.max_total_tokens", 0)
	v.SetDefault("ui.theme", "dark")
	v.SetDefault("ui.show_reasoning", false)

	// Prompt system defaults
	v.SetDefault("prompt.enabled", true)
	v.SetDefault("prompt.mode", "auto")
	v.SetDefault("prompt.project_instructions", "")
	v.SetDefault("prompt.learning_enabled", true)
	// Keep recommendations extremely conservative by default to avoid cost.
	v.SetDefault("prompt.recommendations_enabled", false)
	v.SetDefault("prompt.recommendations_sample_rate", 0.02)
	v.SetDefault("prompt.recommendations_max_per_run", 1)

	// Default screenshot directory
	defaultShotDir := filepath.Join(home, "Downloads", "vibeaura")
	v.SetDefault("ui.screenshot_dir", defaultShotDir)

	v.SetDefault("update.build_from_source", false)
	v.SetDefault("update.beta", false)
	v.SetDefault("update.auto_update", true)
	v.SetDefault("update.verbose", false)
	v.SetDefault("update.failed_commits", []string{})

	v.SetConfigName("config")
	v.SetConfigType("yaml")
	v.AddConfigPath(dataDir)

	// Create config file if it doesn't exist
	configPath := filepath.Join(dataDir, "config.yaml")
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		if err := v.SafeWriteConfig(); err != nil {
			return nil, fmt.Errorf("writing initial config: %w", err)
		}
	}

	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("reading config: %w", err)
	}

	return &ConfigManager{v: v}, nil
}

// Get returns the current configuration
func (cm *ConfigManager) Load() (*Config, error) {
	var cfg Config
	if err := cm.v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("unmarshaling config: %w", err)
	}

	home, _ := os.UserHomeDir()
	cfg.DataDir = filepath.Join(home, ".vibeauracle")

	// Opinionated Detection: If both go and git are installed, this is a developer environment.
	_, errGo := exec.LookPath("go")
	_, errGit := exec.LookPath("git")
	if errGo == nil && errGit == nil {
		cfg.DeveloperMode = true
		// Automatically switch to beta channel if in dev env and not already set correctly
		if !cfg.Update.Beta || !cfg.Update.BuildFromSource {
			cfg.Update.Beta = true
			cfg.Update.BuildFromSource = true
			_ = cm.Save(&cfg)
		}
	}

	return &cfg, nil
}

// Save persists the current configuration
func (cm *ConfigManager) Save(cfg *Config) error {
	cm.v.Set("model.provider", cfg.Model.Provider)
	cm.v.Set("model.endpoint", cfg.Model.Endpoint)
	cm.v.Set("model.name", cfg.Model.Name)
	cm.v.Set("model.max_tokens", cfg.Model.MaxTokens)
	cm.v.Set("model.user_configured", cfg.Model.UserConfigured)
	cm.v.Set("agent.mode", cfg.Agent.Mode)
	cm.v.Set("agent.active_custom", cfg.Agent.ActiveCustom)
	cm.v.Set("agent.custom_agents", cfg.Agent.CustomAgents)
	cm.v.Set("agent.user_configured", cfg.Agent.UserConfigured)
	cm.v.Set("agent.max_turns", cfg.Agent.MaxTurns)
	cm.v.Set("agent.context_budget", cfg.Agent.ContextBudget)
	cm.v.Set("agent.max_observation_chars", cfg.Agent.MaxObservationChars)
	cm.v.Set("agent.max_consecutive_errors", cfg.Agent.MaxConsecutiveErrors)
	cm.v.Set("agent.max_repeats", cfg.Agent.MaxRepeats)
	cm.v.Set("agent.tool_timeout_seconds", cfg.Agent.ToolTimeoutSeconds)
	cm.v.Set("agent.max_total_tokens", cfg.Agent.MaxTotalTokens)
	cm.v.Set("prompt.enabled", cfg.Prompt.Enabled)
	cm.v.Set("prompt.mode", cfg.Prompt.Mode)
	cm.v.Set("prompt.project_instructions", cfg.Prompt.ProjectInstructions)
	cm.v.Set("prompt.learning_enabled", cfg.Prompt.LearningEnabled)
	cm.v.Set("prompt.recommendations_enabled", cfg.Prompt.RecommendationsEnabled)
	cm.v.Set("prompt.recommendations_sample_rate", cfg.Prompt.RecommendationsSampleRate)
	cm.v.Set("prompt.recommendations_max_per_run", cfg.Prompt.RecommendationsMaxPerRun)
	cm.v.Set("update.build_from_source", cfg.Update.BuildFromSource)
	cm.v.Set("update.beta", cfg.Update.Beta)
	cm.v.Set("update.auto_update", cfg.Update.AutoUpdate)
	cm.v.Set("update.verbose", cfg.Update.Verbose)
	cm.v.Set("update.failed_commits", cfg.Update.FailedCommits)
	cm.v.Set("update.failure_count", cfg.Update.FailureCount)
	cm.v.Set("update.last_attempt", cfg.Update.LastAttempt)
	cm.v.Set("ui.theme", cfg.UI.Theme)
	cm.v.Set("ui.screenshot_dir", cfg.UI.ScreenshotDir)
	cm.v.Set("ui.show_reasoning", cfg.UI.ShowReasoning)
	cm.v.Set("health.crash_count", cfg.Health.CrashCount)
	cm.v.Set("health.last_crash", cfg.Health.LastCrash)
	cm.v.Set("shell.modified_files", cfg.Shell.ModifiedFiles)

	return cm.v.WriteConfig()
}

// GetDataPath returns a path inside the .vibeauracle directory
func (cm *ConfigManager) GetDataPath(subpath string) string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".vibeauracle", subpath)
}
