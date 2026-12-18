---
sidebar_position: 3
---

# Agentic Runtimes

VibeAuracle is a multi-engine orchestrator. You can switch the underlying agentic runtime depending on your needs using the `/agent` command.

## 🎨 Vibe Agent (`/agent /vibe`)

The **Vibe Agent** is our artisan internal loop. 

- **Unlimited Turns**: Runs until the task is complete by default (`agent.max_turns=0`), with bounded transcript compaction and observation truncation so long tasks stay cheap.
- **Weak-Model Rails**: Tolerant tool-call parsing and repair, tool-name/argument normalization with suggestions, schema validation, per-tool timeouts, repeat-call warnings and halts, and consecutive-failure budgets.
- **Transparency**: Every step of the thought process is visible in the TUI.
- **Best for**: System-intimate tasks where you want full control and visibility.

## 🔮 Auracle Agent (`/agent /auracle`)

The **Auracle Agent** is our default system-intimate agent loop, optimized for autonomous engineering tasks.

- **Autonomy**: Independently analyzes and improves your repository in a single autonomous run.
- **Unlimited Turns**: The inner agent loop continues across as many tool turns as the task needs, with configurable budgets and cheap-context compaction.
- **Weak-Model Rails**: Tolerant tool-call repair, name/argument normalization, repeat and error rails squeeze reliable work out of small open models.
- **Transparency**: Every step of the thought process is visible in the TUI.
- **Best for**: High-stakes engineering, complex refactoring, and autonomous tasks.

## 👤 Custom Agent (`/agent /custom`)

**Custom Agents** allow you to define specialized agent personas for specific workflows.

- **Personas**: Register experts with custom system prompts (e.g., "Go Performance Expert", "React Accessibility Specialist").
- **Focused Toolsets**: Restrict agents to a specific subset of tools for security and focus.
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
