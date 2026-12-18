package model

import "strings"

const (
	ProviderOllama     = "ollama"
	ProviderOpenRouter = "openrouter"
	ProviderBYOK       = "byok"

	DefaultOllamaEndpoint     = "http://localhost:11434"
	DefaultOpenRouterEndpoint = "https://openrouter.ai/api/v1"
	DefaultBYOKEndpoint       = "https://api.openai.com/v1"

	DefaultOllamaModel     = "llama3"
	DefaultOpenRouterModel = "openrouter/auto"
	DefaultBYOKModel       = "gpt-4o-mini"
)

// SupportedProviders returns the provider names bundled with VibeAuracle.
func SupportedProviders() []string {
	return []string{ProviderOllama, ProviderOpenRouter, ProviderBYOK}
}

func IsSupportedProvider(name string) bool {
	return NormalizeProvider(name) != ""
}

// NormalizeProvider canonicalizes provider names. Legacy "openai" maps to BYOK.
func NormalizeProvider(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case ProviderOllama, "":
		return ProviderOllama
	case ProviderOpenRouter:
		return ProviderOpenRouter
	case ProviderBYOK, "openai":
		return ProviderBYOK
	default:
		return ""
	}
}

func DefaultEndpoint(provider string) string {
	switch NormalizeProvider(provider) {
	case ProviderOpenRouter:
		return DefaultOpenRouterEndpoint
	case ProviderBYOK:
		return DefaultBYOKEndpoint
	default:
		return DefaultOllamaEndpoint
	}
}

func DefaultModel(provider string) string {
	switch NormalizeProvider(provider) {
	case ProviderOpenRouter:
		return DefaultOpenRouterModel
	case ProviderBYOK:
		return DefaultBYOKModel
	default:
		return DefaultOllamaModel
	}
}
