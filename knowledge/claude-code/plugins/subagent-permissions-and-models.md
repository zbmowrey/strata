---
id: subagent-permissions-and-models
title: "Subagent permission mode and model precedence"
summary: "Plugin agents ignore permissionMode/hooks/mcpServers; mode inherits from auto/acceptEdits parents; Agent model param wins."
type: fact
tags: [claude-code, plugins, subagents, permissions]
status: active
trust: observed
created: 2026-11-28
updated: 2026-11-28
sources:
  - { kind: session, ref: "17c2c802-c35e-441e-b738-5a19d648a2dc", at: 2026-11-14 }
  - { kind: url, ref: "https://code.claude.com/docs/en/sub-agents", at: 2026-11-14 }
---
From the Claude Code docs (sub-agents, permission modes), read through a summarizing fetch on
2026-11-14:
- **Ignored frontmatter.** Plugin agents ignore `permissionMode`, `hooks` and `mcpServers`.
- **Permission mode.** A subagent inherits the parent's mode when the parent runs in acceptEdits,
  auto or bypass. A frontmatter `permissionMode` applies only under a default or dontAsk parent.
- **Model precedence:**
  1. the Agent tool's `model` parameter
  2. the frontmatter `model`
  3. `CLAUDE_CODE_SUBAGENT_MODEL`
  4. the parent's model

  `CLAUDE_CODE_SUBAGENT_MODEL_FORCE=1` overrides both of the first two.
- **Strata's gardener.** `plugin/agents/gardener.md` has since moved to Opus (D-032); before that
  it used `model: inherit`.
- **Unresolved.** The docs say a background subagent's permission prompt appears in the main
  session. [[background-agent-no-permission-prompts]] saw it denied instead.
