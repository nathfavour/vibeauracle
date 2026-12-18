---
sidebar_position: 6
---

# Configuration

VibeAuracle is designed to be flexible and secure. Configuration is managed via the CLI and stored in `~/.vibeauracle/config.yaml`.

## Managing Config

Use the `config` command to view or update settings:

```bash
# List all settings
vibeaura config

# Change a provider
vibeaura config model.provider byok

# Enable beta updates
vibeaura config update.beta true
```

## Authentication

We provide a specialized `/auth` command in the TUI to manage credentials securely in our vault.

| Provider | Command | Requirement |
|----------|---------|-------------|
| **Ollama** | `/auth /ollama <endpoint>` | Local Ollama running |
| **OpenRouter** | `/auth /openrouter <api-key> [endpoint]` | OpenRouter API Key |
| **BYOK** | `/auth /byok <api-key> [endpoint]` | API Key for any OpenAI-compatible endpoint |

## Auto-Configuration

VibeAuracle features **Zero-Config Onboarding**:
1. It defaults to local Ollama with automatic model discovery.
2. If you haven't manually locked in a provider, it prefers capable local models when available.
3. If you manually switch provider or model, the system honors your choice and stops auto-switching.
