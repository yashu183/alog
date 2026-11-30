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
                                           │  • search index (JSON)    │
                                           └────────────┬──────────────┘
                                                        ▼
                         CLI: log / show / why / search / rewind / fork · web view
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
| `agent_message` | `{"text": "…", "thinking": false}` | the latest reply becomes the turn's summary; extraction reads all of them |
| `session_start` | free-form | recorded only |
| `prompt` | `{"text": "…"}` | starts a turn (closes any open one first) |
| `turn_start` | `{"text": "…"}` optional | same as `prompt`, for agents with no prompt text |
| `tool_call` | `{"name": "Edit", "input": {…}}` | counted toward the turn; starts a turn if none is open |
| `tool_result` | `{"name": "Edit", "output": …}` | recorded only |
| `decision` | see below | attached to the open turn, or added to the last finished turn |
| `turn_end` | `{"summary": "…", "transcript": "path", "skip_if_unchanged": false}` | snapshots the turn; with `skip_if_unchanged`, a turn with no changes and no decisions is dropped |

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

## Adapters

- **Claude Code** (`alog install claude-code`): `SessionStart`, `UserPromptSubmit`, `PreToolUse`, `PostToolUse`,
  `PostToolUseFailure`, `Stop`, `SessionEnd`. The hook prints nothing (stdout would enter the agent's context).
  Extraction reads the agent's words from its transcript.
- **Cursor** (`alog install cursor`, `.cursor/hooks.json`): `sessionStart`, `beforeSubmitPrompt`, `postToolUse`,
  `postToolUseFailure`, `afterAgentThought`, `afterAgentResponse`, `stop`, `sessionEnd`. Session = `conversation_id`.
  - Thoughts and replies become `agent_message` events, which extraction reads.
  - `beforeSubmitPrompt` is answered with `{"continue":true}`.
  - **Permission hooks** (`preToolUse`, `beforeShellExecution`, `beforeReadFile`, …) are never used.
    Empty output blocks the action, and answering `allow` could skip the user's own approval prompts.
- **Anything else** (`alog run -- <cmd>`): alog polls a fingerprint of the work tree (changed paths, sizes, mtimes).
  - The first change opens activity. After `--quiet` with no change, the turn is snapshotted and the next one opens.
  - Turns with no changes and no decisions are dropped.
  - The child gets `ALOG_SESSION`, `ALOG_AGENT` and `ALOG_DIR`. Its exit code is passed through, and Ctrl-C goes to the agent.
- **MCP** (`alog mcp`): a stdio JSON-RPC server with one tool, `log_decision` (the decision record below).
  It attaches to `ALOG_SESSION` if set, else the most recently active session with an open turn (within 2 hours),
  else the most recent session's last turn.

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

## Rewind, fork and step snapshots

- **Effects.** Each `tool_call` is checked against patterns for actions that reach outside the project:
  git push or history rewrites, publishing, PRs, deploys, cloud writes, database writes, remote HTTP writes,
  deletes outside the project, system installs, and any MCP tool except alog's own.
  Matches are stored on the turn (`effects`), shown in `log` / `show`, and listed before a rewind.
- **`alog rewind <ref>`** (under the lock):
  1. Snapshot unrecorded changes as a gap commit, so the rewind can itself be rewound.
  2. `checkout <target> -- .` in the shadow repo, then delete files the current snapshot has and the target lacks
     (empty folders too).
  3. Commit a `rewind` snapshot (note `target`).
  - Ignored files and the project's `.git` are never touched. If the project's HEAD differs from then, alog
    only says so.
  - It refuses while a session has an open turn, unless `--force` is given.
- **`alog fork <ref> <dir>`**: in a git project whose commit from then still exists, a detached
  `git worktree` at that commit with the snapshot's files exported on top. Files the snapshot lacks are removed.
  Otherwise it's a plain export. The fork gets its own alog with a baseline note `fork_of: "<dir>@<hash>"`.
- **`"snapshot": "step"`**: after each `tool_result` (except read-only tools), `git add --all`, `write-tree`, and if the
  tree changed, `commit-tree` chained after the previous step (or the turn's start). It's kept on
  `refs/alog/steps/<session>/<turn>`, so the main history, turn diffs and blame are unchanged.
  The turn's note maps step → snapshot (`step_snapshots`), and each step commit has a `step` note.
  `7.3` / `<session>:7.3` resolve to it.

## Search index and web view

- **Index:** `.alog/index.json`, a cache of the main history (hash, date, file stats, parsed note). It is not SQLite:
  Go has no standard-library SQLite driver, and cgo or a pure-Go port would be the project's first dependency.
  A JSON cache searched in memory handles tens of thousands of turns in milliseconds. It can be swapped for
  SQLite later without changing callers.
  - It's rebuilt on a format change or when HEAD isn't a descendant of the cached head.
  - Otherwise new snapshots come from `git log <old>..HEAD`.
  - Notes changed later (extraction) are found by `diff-tree` of the old and new `refs/notes/alog`, and only those are re-read.
  - Deleting the file is always safe.
- **Search** (`alog search`, `/api/search`): every word must appear (case-insensitive) in some field.
  Fields and weights: prompt 3, decision (what, why, rejected options, revisit, evidence) 3, file path 2,
  flagged action 2, summary 1, agent 1. `"phrases"` are kept whole.
  Filters: `file:`, `agent:`, `session:`, `kind:`, `is:effect`, `is:inferred`, `is:logged`.
  Results are ranked by score, with ties staying newest first, and carry snippets of the matched fields.
- **Web** (`alog web`): `net/http`, with HTML, CSS and JS embedded (no build step, no outside requests).
  - JSON API: `/api/log`, `/api/show/{ref}`, `/api/search?q=`, `/api/why?spec=`.
  - Security:
    - It binds 127.0.0.1 and answers only GET.
    - A Host check (only `127.0.0.1:<port>` / `localhost:<port>`) blocks DNS rebinding.
    - It sends a strict CSP (no inline script, `connect-src 'self'`) and nosniff.
    - `why` paths are resolved inside the project.
    - The page inserts recorded text with `textContent` only.
  - The page polls `/api/log` every 5 s, so it stays live while agents work.
  - Prompts, summaries and decisions render as Markdown through `md.js`, a small parser that returns an AST. The page builds
    DOM from it with `textContent`, and only `http(s)` / `mailto` links are kept.

## Editor extension (VS Code / Cursor)

`editors/vscode` is plain JavaScript with no dependencies, embedded in the binary. `alog install vscode` packages it
as a `.vsix` in Go (zip plus manifest) and installs it with the editor's own CLI.
All data comes from the CLI, so the extension holds no history of its own.

- **Line annotation:** on cursor move (debounced 250 ms), it runs `alog why <file>:<line> --stdin --json` with the editor's buffer
  on stdin. Blame runs against the unsaved text (`git blame --contents -`), so line numbers stay right while typing.
  Results are cached by document version and line. The decoration sits at the end of the line, and its `hoverMessage` is the card.
- **Hover card:**
  - Contents: kind and turn, agent, session, time and duration, git ref, checkpoint hash, the prompt, the decisions about
    this file (or all of them), and flagged actions.
  - Recorded text is Markdown-escaped, so a prompt can't inject links.
  - Links are commands: `alog.openCheckpoint` and `alog.openWhy` open that turn, or the line's `why` page, in the system
    browser (`vscode.env.openExternal` on the project's own `alog web --port 0`), and `alog.restore` restores.
    Only these three commands are trusted in the hover.
- **Checkpoints view:** `alog log --json`, refreshed when `.alog/repo/refs` changes.
- **Restore:**
  1. `alog rewind <hash> --dry-run --json` gives a plan (changes, unsaved work, effects since then, open turns, git).
  2. Modal 1 shows the plan. Modal 2 asks "Are you sure?".
  3. Unsaved editors in the project are saved, so they're part of the checkpoint taken first.
  4. `alog rewind --yes --json` runs, with `--force` only when the user was warned about a working agent.
  5. The notification offers Undo, which asks twice again.

## Storage layout

```
.alog/
  repo/                   shadow git repo (bare)
  events/<session>.jsonl  raw events, append-only: the source of truth
  sessions/<session>.json current state per session (open turn, counters)
  errors.log              errors from hook calls, which never fail loudly
  lock                    file lock; one writer at a time
  index.json              search cache of the history, rebuilt from git whenever needed
  config.json             settings: snapshot mode, decision extraction
```

## Getting the reasoning

In order of preference:
1. `decision` events emitted by the agent (MCP `log_decision`).
2. After each turn, `alog extract` runs in the background (a detached process, so the hook returns at once).
   A local model (default `qwen3:8b` on Ollama) reads the prompt, changed files, tool steps, the diff
   and the agent's own text from its transcript.
   - The agent text is sent as numbered sentences. The model answers with a sentence number, so each
     inferred decision's `evidence` is an exact sentence the agent wrote, never a paraphrase.
   - The model labels each candidate `choice`, `task`, `suggestion` or `other`, and only choices are kept.
   - A rejected option is kept only if the quoted sentence really weighs two options.
   - Inferred decisions carry `source` (`model:<name>`) and replace earlier inferred ones on a re-run.
     Decisions the agent logged itself are never touched.
3. No model available: a heuristic keeps sentences with choice cues ("instead of", "I'll use"…), with `source: heuristic`.
   The agent's final message is always stored as the summary.

Settings live in `.alog/config.json`:

```json
{"extract": {"provider": "auto", "model": "qwen3:8b", "url": "http://localhost:11434",
             "think": true, "timeout_seconds": 180, "background": true}}
```

`provider`: `auto` (the model if Ollama has it, else the heuristic), `ollama`, `heuristic` or `off`.

## Hiding secrets

Every event payload is redacted before it is written: API keys and tokens (AWS, GitHub, `sk-…`, Slack,
Google, Stripe, JWT, Bearer), private key blocks, passwords in URLs, and `password=` / `api_key:` style
assignments. Replacements keep JSON valid. Notes and commit messages are built from redacted events, and
text sent to the model is redacted too. Snapshots hold the files as they are, so keep secret files gitignored.

## Known limits (v0)

- **Two agents editing the same folder at once.** Per-turn snapshots can't separate them. Per-tool snapshots will fix this.
- **Irreversible side effects** are flagged by command patterns, so unusual commands (a custom deploy script) aren't caught.
- **Secrets** are found by pattern, so unusual formats can get through. Files are snapshotted as they are.
- **Nested git repos** in the project are stored as gitlinks, not their contents.
- **File locking is Unix only** for now.

## Roadmap

1. ✅ **Core:** event format, shadow repo, per-turn commits with the prompt, git notes, `init` / `event` / `log`
2. ✅ **Claude Code adapter:** `alog install claude-code` / `alog hook claude-code`; each turn records the project's git branch and HEAD (`git_before` / `git_after`)
3. ✅ **`alog show [ref]`** (prompt, decisions, summary, steps rebuilt from events, git, diff) and **`alog why <file>[:line[-end]]`** (blame on the shadow repo against the file on disk, grouped by snapshot, then the note)
4. ✅ **Decision extraction** (`alog extract`, background after each turn, local model with exact-sentence evidence, heuristic fallback) and **hiding secrets** before anything is stored
5. ✅ **`alog run -- <cmd>`** wrapper for any agent, **Cursor adapter**, **MCP `log_decision` server** (`alog mcp`)
6. ✅ **`alog rewind`** (saved first, undoable) / **`alog fork`** (git worktree + snapshot), **flags for actions outside the project**, the **`"snapshot": "step"`** setting with `turn.step` references
7. ✅ **Search index** (`.alog/index.json`, incremental, JSON instead of SQLite) with **`alog search`**, and the **`alog web`** timeline
8. ✅ **Editor extension** (VS Code / Cursor): who wrote this line, with prompt, session and decisions; localhost links; restore any checkpoint with two confirmations
