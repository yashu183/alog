# alog — git history for agent work

alog records what coding agents do in a project: a **snapshot of the code** after every turn,
the **prompt that caused it**, and the **decisions** the agent made along the way.
It works with any agent, stays local, and reads like `git log`.

```
$ alog log
◆ turn 7 · 2026-11-25 14:02 · claude-code · s_a1b2
│ ❯ can u add rate limiting to the login endpoint, keep it simple
│   • Token bucket in shared middleware — reusable across endpoints
│   • In-memory counters, no Redis — user asked to keep it simple
│     ⚠ revisit: if deployed multi-instance
│   src/middleware/ratelimit.ts +48 −0
│   src/routes/auth.ts +3 −1
│
◇ outside agent turns · 2026-11-25 13:58
│   src/routes/auth.ts +1 −1
```

## Goals

1. **Any agent.** The core knows nothing about specific agents. Adapters translate.
2. **Code and reasoning together.** Every snapshot links to the prompt and the decisions behind it.
3. **Per-turn snapshots now, per-tool soon.** The data model has steps from day one, so the switch is a config change, not a migration.
4. **Local first.** Everything lives in `.alog/` inside the project. Syncing and sharing come later.
5. **Never break the agent.** Hook commands always exit 0. Errors go to `.alog/errors.log`.

## Architecture

```
 Claude Code ─┐  hooks
 Cursor ──────┤  hooks
 Codex/Gemini ┤  hooks / notify            ┌───────────────────────────┐
 Aider ───────┤  wrapper        ──events──►│  alog core                │
 Any agent ───┤  `alog run -- <cmd>`       │  • event log (JSONL)      │
 Any MCP agent┘  log_decision tool         │  • shadow git repo        │
                                           │  • decision extractor     │
                                           │  • index (SQLite, later)  │
                                           └────────────┬──────────────┘
                                                        ▼
                                    CLI: log / show / why / rewind / fork
```

Capture methods, from most to least detail:

| Method | Gives us | Used for |
|---|---|---|
| Hook adapter | prompt, every tool call, turn boundaries, transcript path | Agents with hooks (Claude Code, Cursor, …) |
| MCP `log_decision` tool | structured decisions written by the agent itself | Any MCP-capable agent |
| `alog run -- <cmd>` | file snapshots; turns guessed from quiet periods | Everything else |

## The universal event

Every adapter emits these events, one JSON object each. `alog event` reads them from stdin.

```json
{"v":1,"id":"ev_…","ts":"2026-11-25T14:02:00Z","agent":"claude-code","session":"s_a1b2",
 "turn":7,"step":3,"kind":"tool_call","cwd":"/path/to/project","payload":{…}}
```

| kind | payload | effect |
|---|---|---|
| `session_start` | free-form | recorded only |
| `prompt` | `{"text": "…"}` | starts a turn (closes any open one first) |
| `turn_start` | `{"text": "…"}` optional | same as `prompt`, for agents with no prompt text |
| `tool_call` | `{"name": "Edit", "input": {…}}` | counted toward the turn; starts a turn if none is open |
| `tool_result` | `{"name": "Edit", "output": …}` | recorded only |
| `decision` | see below | attached to the open turn, or added to the last finished turn |
| `turn_end` | `{"summary": "agent's final message"}` | snapshots the turn |

`id`, `ts`, `v`, `turn` and `step` are filled in when missing. Only `agent`, `session` and `kind` are required.

### Decision record

```json
{"what": "In-memory counters, no Redis",
 "why": "user asked to keep it simple; single instance",
 "alternatives": [{"option": "Redis", "rejected_because": "new infra for a small feature"}],
 "confidence": "medium",
 "reversible": true,
 "files": ["src/middleware/ratelimit.ts"],
 "revisit": "if deployed multi-instance"}
```

## Snapshots: the shadow repo

A bare git repo at `.alog/repo` uses the project folder as its work tree. It never touches the
project's own `.git`. It follows the project's `.gitignore`, and `.alog/` is excluded.

Snapshots are taken at **turn start and turn end**:

```
turn 6 end ──[gap: edits by you or an untracked tool]──► turn 7 start ──[agent's edits]──► turn 7 end
```

- **Gap commit** (author `unattributed`, made only if something changed): edits made between turns. The agent is never blamed for them.
- **Turn commit** (author = agent name, always made, even with no file changes): the agent's edits.
  - Subject: first line of the prompt.
  - Body: full prompt, decisions (or the agent's summary if there are none), tool counts, `Alog-*` trailers.
  - **Git note** (`refs/notes/alog`): the full turn record as JSON. This is what `alog log` reads.

So plain `git --git-dir=.alog/repo log` is readable without alog.

Safety settings on every shadow git call: inherited `GIT_*` env vars removed, commit signing off,
hooks disabled, `--cleanup=verbatim` (so prompt lines starting with `#` survive), and the commit identity is set on every call.

## Storage layout

```
.alog/
  repo/                   shadow git repo (bare)
  events/<session>.jsonl  raw events, append-only: the source of truth
  sessions/<session>.json current state per session (open turn, counters)
  errors.log              errors from hook calls, which never fail loudly
  lock                    file lock; one writer at a time
  index.db                (later) SQLite search index, can be rebuilt from events
```

## Getting the reasoning

In order of preference:
1. `decision` events emitted by the agent (MCP `log_decision`).
2. At turn end, a small model reads the prompt, tool calls, transcript excerpt and diff, and emits
   `decision` events. These arrive *after* `turn_end`, so alog adds them to the last turn's note.
   The provider can be changed; it's optional.
3. No model available: the agent's final message is stored as the summary.

## Known limits (v0)

- **Two agents editing the same folder at once.** Per-turn snapshots can't separate them. Per-tool snapshots will fix this.
- **Irreversible side effects** (`git push`, deploys, database writes) are only recorded. They'll be flagged by tool and command patterns so `rewind` can warn.
- **Secrets in prompts or tool output.** Hiding them before writing is planned for step 4.
- **Nested git repos** in the project are stored as gitlinks, not their contents.
- **File locking is Unix only** for now.

## Roadmap

1. ✅ **Core:** event format, shadow repo, per-turn commits with the prompt, git notes, `init` / `event` / `log`
2. ✅ **Claude Code adapter:** `alog install claude-code` / `alog hook claude-code`; each turn records the project's git branch and HEAD (`git_before` / `git_after`)
3. ✅ **`alog show [ref]`** (prompt, decisions, summary, steps rebuilt from events, git, diff) and **`alog why <file>[:line[-end]]`** (blame on the shadow repo against the file on disk, grouped by snapshot, then the note)
4. Decision extraction (model plus a no-model fallback), hiding secrets
5. `alog run -- <cmd>` wrapper, Cursor adapter, MCP `log_decision` server
6. `rewind` / `fork`, flags for irreversible actions, the `snapshot = "step"` setting
7. SQLite index and search, web timeline view
