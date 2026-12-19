package brain

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/nathfavour/vibeauracle/model"
	"github.com/nathfavour/vibeauracle/prompt"
	"github.com/nathfavour/vibeauracle/sys"
)

func (b *Brain) lookupSecret(vaultKey string, envKeys ...string) string {
	if vaultKey != "" && b.vault != nil {
		if v, err := b.vault.Get(vaultKey); err == nil {
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		}
	}
	for _, envKey := range envKeys {
		if envKey == "" {
			continue
		}
		if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
			return v
		}
	}
	return ""
}

func (b *Brain) providerKey(provider string) string {
	switch model.NormalizeProvider(provider) {
	case model.ProviderOpenRouter:
		return b.lookupSecret("openrouter_api_key", "OPENROUTER_API_KEY", "OPENROUTER_API")
	case model.ProviderBYOK:
		if key := b.lookupSecret("byok_api_key", "BYOK_API_KEY"); key != "" {
			return key
		}
		// Preserve keys stored by the old OpenAI integration as BYOK credentials.
		return b.lookupSecret("openai_api_key", "OPENAI_API_KEY")
	default:
		return ""
	}
}

func (b *Brain) endpointForProvider(provider string) string {
	provider = model.NormalizeProvider(provider)
	current := model.NormalizeProvider(b.config.Model.Provider)
	if provider == current {
		if ep := strings.TrimSpace(b.config.Model.Endpoint); ep != "" {
			return ep
		}
	}
	return model.DefaultEndpoint(provider)
}

// providerConfigFor builds a provider config map with endpoint and credentials.
func (b *Brain) providerConfigFor(provider, modelName string) (string, map[string]string, error) {
	normalized := model.NormalizeProvider(provider)
	if normalized == "" {
		return "", nil, fmt.Errorf("unsupported provider %q (supported: %s)", provider, strings.Join(model.SupportedProviders(), ", "))
	}
	if strings.TrimSpace(modelName) == "" && normalized == model.NormalizeProvider(b.config.Model.Provider) {
		modelName = b.config.Model.Name
	}
	if strings.TrimSpace(modelName) == "" {
		modelName = model.DefaultModel(normalized)
	}
	endpoint := b.endpointForProvider(normalized)
	configMap := map[string]string{
		"model":    modelName,
		"endpoint": endpoint,
		"base_url": endpoint,
	}
	if key := b.providerKey(normalized); key != "" {
		configMap["api_key"] = key
	}
	if b.config.Model.MaxTokens > 0 {
		configMap["max_tokens"] = strconv.Itoa(b.config.Model.MaxTokens)
	}
	return normalized, configMap, nil
}

// normalizeConfig migrates legacy providers and fills in safe defaults.
func (b *Brain) normalizeConfig() bool {
	changed := false
	raw := strings.ToLower(strings.TrimSpace(b.config.Model.Provider))
	normalized := model.NormalizeProvider(raw)
	if normalized == "" {
		if raw != "" {
			b.config.Model.Provider = model.ProviderOllama
			b.config.Model.Endpoint = model.DefaultEndpoint(model.ProviderOllama)
			b.config.Model.Name = model.DefaultModel(model.ProviderOllama)
			b.config.Model.UserConfigured = false
			changed = true
		} else {
			normalized = model.ProviderOllama
		}
	} else if b.config.Model.Provider != normalized {
		b.config.Model.Provider = normalized
		changed = true
	}

	provider := model.NormalizeProvider(b.config.Model.Provider)
	if strings.TrimSpace(b.config.Model.Endpoint) == "" {
		b.config.Model.Endpoint = model.DefaultEndpoint(provider)
		changed = true
	} else if provider != model.ProviderOllama && strings.TrimRight(b.config.Model.Endpoint, "/") == model.DefaultOllamaEndpoint {
		b.config.Model.Endpoint = model.DefaultEndpoint(provider)
		changed = true
	}
	if strings.TrimSpace(b.config.Model.Name) == "" {
		b.config.Model.Name = model.DefaultModel(provider)
		changed = true
	}
	if b.config.Agent.Mode == "" || b.config.Agent.Mode == "sdk" || b.config.Agent.Mode == "gemini" {
		b.config.Agent.Mode = "auracle"
		changed = true
	}
	return changed
}

// ConfigureProvider stores credentials (when given), selects the provider and
// endpoint, and reinitializes the active model.
func (b *Brain) ConfigureProvider(provider, apiKey, endpoint, modelName string) error {
	normalized := model.NormalizeProvider(provider)
	if normalized == "" {
		return fmt.Errorf("unsupported provider %q (supported: %s)", provider, strings.Join(model.SupportedProviders(), ", "))
	}
	if key := strings.TrimSpace(apiKey); key != "" {
		switch normalized {
		case model.ProviderOpenRouter:
			if err := b.StoreSecret("openrouter_api_key", key); err != nil {
				return err
			}
		case model.ProviderBYOK:
			if err := b.StoreSecret("byok_api_key", key); err != nil {
				return err
			}
		}
	}
	prevProvider := model.NormalizeProvider(b.config.Model.Provider)
	b.config.Model.Provider = normalized
	if strings.TrimSpace(modelName) != "" {
		b.config.Model.Name = strings.TrimSpace(modelName)
	} else if prevProvider != normalized || strings.TrimSpace(b.config.Model.Name) == "" {
		b.config.Model.Name = model.DefaultModel(normalized)
	}
	if strings.TrimSpace(endpoint) != "" {
		b.config.Model.Endpoint = strings.TrimSpace(endpoint)
	} else if prevProvider != normalized || strings.TrimSpace(b.config.Model.Endpoint) == "" {
		b.config.Model.Endpoint = model.DefaultEndpoint(normalized)
	}
	b.config.Model.UserConfigured = true
	if err := b.cm.Save(b.config); err != nil {
		return fmt.Errorf("saving config: %w", err)
	}
	b.initProvider()
	return nil
}

// DiscoverModels fetches available models from all configured providers.
func (b *Brain) DiscoverModels(ctx context.Context) ([]ModelDiscovery, error) {
	var discoveries []ModelDiscovery
	active := model.NormalizeProvider(b.config.Model.Provider)

	for _, pName := range model.SupportedProviders() {
		key := b.providerKey(pName)
		if pName != model.ProviderOllama && key == "" && pName != active {
			continue
		}
		endpoint := b.endpointForProvider(pName)
		configMap := map[string]string{
			"endpoint": endpoint,
			"base_url": endpoint,
		}
		if key != "" {
			configMap["api_key"] = key
		}
		if strings.TrimSpace(b.config.Model.Name) != "" && pName == active {
			configMap["model"] = b.config.Model.Name
		}

		p, err := model.GetProvider(pName, configMap)
		if err != nil {
			continue
		}
		models, err := p.ListModels(ctx)
		if err != nil {
			continue
		}
		for _, m := range models {
			discoveries = append(discoveries, ModelDiscovery{
				Name:     m,
				Provider: pName,
			})
		}
	}

	return discoveries, nil
}

func (b *Brain) initProvider() {
	provider, configMap, err := b.providerConfigFor(b.config.Model.Provider, b.config.Model.Name)
	if err != nil {
		fmt.Printf("Error initializing provider %s: %v\n", b.config.Model.Provider, err)
		b.model = model.New(nil)
		b.syncRuntimeWiring()
		return
	}
	b.config.Model.Provider = provider

	p, err := model.GetProvider(provider, configMap)
	if err != nil {
		fmt.Printf("Error initializing provider %s: %v\n", provider, err)
		p = nil
	}

	b.model = model.New(p)

	// Wire usage callback
	b.model.SetUsageCallback(func(u model.Usage) {
		if b.OnUsage != nil {
			b.OnUsage(u)
		}
	})

	// Wire streaming callbacks globally for all providers
	b.model.SetStreamCallbacks(func(delta string) {
		if b.OnStreamDelta != nil {
			b.OnStreamDelta(delta)
		}
	}, func(full string) {
		if b.OnStreamDone != nil {
			b.OnStreamDone(full)
		}
	})

	b.syncRuntimeWiring()
}

// syncRuntimeWiring keeps the prompt system and memory embedder aligned with the active provider.
func (b *Brain) syncRuntimeWiring() {
	if b.prompts != nil {
		var promptModel prompt.Model
		if b.model != nil {
			promptModel = b.model
		}
		b.prompts.SetModel(promptModel)
	}

	if b.memory != nil {
		var provider model.Provider
		if b.model != nil && model.NormalizeProvider(b.config.Model.Provider) == model.ProviderOllama {
			provider = b.model.Provider()
		}
		// Remote providers must never be used as a silent background embedder:
		// recall/indexing would spend BYOK credits on every prompt and commit.
		b.memory.SetEmbedder(provider)
	}
}

// SetModel updates the active model and provider
func (b *Brain) SetModel(provider, name string) error {
	normalized := model.NormalizeProvider(provider)
	if normalized == "" {
		return fmt.Errorf("unsupported provider %q (supported: %s)", provider, strings.Join(model.SupportedProviders(), ", "))
	}
	if strings.TrimSpace(name) == "" {
		name = model.DefaultModel(normalized)
	}
	if normalized != model.NormalizeProvider(b.config.Model.Provider) || strings.TrimSpace(b.config.Model.Endpoint) == "" {
		b.config.Model.Endpoint = model.DefaultEndpoint(normalized)
	}
	b.config.Model.Provider = normalized
	b.config.Model.Name = name
	b.config.Model.UserConfigured = true

	if err := b.cm.Save(b.config); err != nil {
		return fmt.Errorf("saving config: %w", err)
	}

	b.initProvider()
	return nil
}

func (b *Brain) GetConfig() *sys.Config {
	return b.config
}

// Config is an alias for GetConfig
func (b *Brain) Config() interface{} {
	return b.config
}

// UpdateConfig updates the brain's configuration and persists it
func (b *Brain) UpdateConfig(cfg *sys.Config) error {
	b.config = cfg
	b.normalizeConfig()
	if err := b.cm.Save(b.config); err != nil {
		return fmt.Errorf("saving config: %w", err)
	}
	b.initProvider()
	return nil
}

func (b *Brain) autodetectBestModel() {
	// Only autodetect if not explicitly configured by user
	if b.config.Model.UserConfigured {
		return
	}
	if model.NormalizeProvider(b.config.Model.Provider) != model.ProviderOllama {
		return
	}
	if b.config.Model.Name != model.DefaultOllamaModel && b.config.Model.Name != "" && b.config.Model.Name != "none" {
		return
	}

	ctx := context.Background()
	discoveries, err := b.DiscoverModels(ctx)
	if err != nil || len(discoveries) == 0 {
		return
	}

	for _, d := range discoveries {
		name := strings.ToLower(d.Name)
		if strings.Contains(name, "llama") || strings.Contains(name, "qwen") ||
			strings.Contains(name, "deepseek") || strings.Contains(name, "phi") {
			_ = b.SetModel(d.Provider, d.Name)
			return
		}
	}

	_ = b.SetModel(discoveries[0].Provider, discoveries[0].Name)
}

// PullModel requests a model download (currently only supported by Ollama)
func (b *Brain) PullModel(ctx context.Context, name string) error {
	provider, configMap, err := b.providerConfigFor(model.ProviderOllama, name)
	if err != nil {
		return err
	}
	p, err := model.GetProvider(provider, configMap)
	if err != nil {
		return err
	}

	// Dynamic check for PullModel capability
	if puller, ok := p.(interface {
		PullModel(ctx context.Context, name string, cb func(any)) error
	}); ok {
		return puller.PullModel(ctx, name, nil)
	}

	return fmt.Errorf("provider '%s' does not support pulling models", p.Name())
}
