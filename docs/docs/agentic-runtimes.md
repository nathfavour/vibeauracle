---
sidebar_position: 3
---

# Agentic Runtimes

VibeAuracle is a multi-engine orchestrator. You can switch the underlying agentic runtime depending on your needs using the `/agent` command.

## 🎨 Vibe Agent (`/agent /vibe`)

The **Vibe Agent** is our artisan internal loop. 

- **Transparency**: Every step of the thought process is visible in the TUI.
- **Loop Detection**: Features a custom heuristic loop detector that prevents runaway agent executions.
- **Customizability**: Uses our own internal prompt layering and tool selection heuristics.
- **Best for**: System-intimate tasks where you want full control and visibility.

## 🔮 Auracle Agent (`/agent /auracle`)

The **Auracle Agent** is our default system-intimate agent loop, optimized for autonomous engineering tasks.

- **Autonomy**: Independently analyzes and improves your repository.
- **Transparency**: Every step of the thought process is visible in the TUI.
- **Loop Detection**: Features a custom heuristic loop detector that prevents runaway agent executions.
- **Best for**: High-stakes engineering, complex refactoring, and autonomous tasks.

## 👤 Custom Agent (`/agent /custom`)

**Custom Agents** allow you to define specialized agent personas for specific workflows.

- **Personas**: Register experts with custom system prompts (e.g., "Go Performance Expert", "React Accessibility Specialist").
- **Focused Toolsets**: (Coming Soon) Restrict agents to specific subsets of tools for security and focus.
- **Usage**:
    - List: `/agent /custom /list`
    - Add: `/agent /custom /add <name> <prompt>`
    - Switch: `/agent /custom /use <name>`

## Switching Runtimes

You can toggle between engines on the fly in the TUI:
```bash
/agent /auracle
/agent /vibe
```
VibeAuracle intelligently remembers your manual choice and won't override it with auto-defaults.
