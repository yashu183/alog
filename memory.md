# memory.md: project log for alog

A running record of what we decided, why, what's built, and what's next.
Newest entries go at the bottom of each section. Full technical design: [DESIGN.md](DESIGN.md).

---

## What we're building

**alog: git-style version history for everything a coding agent does.**

The starting idea: *"keep track of decisions that agents make while working on a session; maintain
checkpoints, basically git versioning for all the agent things it does."*

For every agent turn, alog records:
- **the code snapshot**: exactly what the project looked like after the turn
- **the prompt** that led the agent to make the change (shown like a commit message)
- **the decisions**: what the agent chose, why, what it rejected, what to revisit later

---

## Decisions

### 2026-11-25: Initial brainstorm

| # | Question | Decision | Why |
|---|---|---|---|
| 1 | Which agents? | **Any agent**, not just Claude Code | Must work with Cursor, Codex, Gemini, Aider, custom agents. The core knows nothing agent-specific; small adapters translate each agent's hooks or transcripts into one common event format. |
| 2 | What matters more, code or reasoning? | **Both equally.** Show the prompt that caused each change, like git history | Code without reasoning can't explain itself, and reasoning without code can't be checked. |
| 3 | How often to snapshot? | **Once per turn now; per tool call very soon** | Per turn is cleaner to read. The data model records `step` (tool-call number) from day one, so switching to per-tool is a setting change, not a migration. |
| 4 | Local or shared? | **Local for now** | Everything lives in `.alog/` in the project. Scaling and sharing come later. |
| 5 | Language? | **Go** (Claude's pick; you delegated it) | Starts in milliseconds (it runs on every hook call, soon on every tool call), installs as one file with no runtime, handles git, JSON, files and SQLite well, and cross-compiles easily. Rust was the runner-up; Go gets to a first version faster. |

### 2026-11-25: Design decisions made while building step 1

- **Snapshots live in a separate hidden git repo** (`.alog/repo`, a bare repo using the project folder as its work tree). It never touches the project's own `.git`, and you get diff, log, blame and branches for free.
- **Snapshot at turn start and turn end.** Changes made between turns are recorded as an *"outside agent turns"* (gap) commit, so the agent is never blamed for a human's edits.
- **Every turn gets a commit, even with no file changes.** Question-only turns ("what does this do?") still appear in history.
- **The commit message is the prompt.** The subject is the prompt's first line; the body has the full prompt, decisions, tool counts and `Alog-*` trailers, so plain `git log` on the hidden repo is readable without alog.
- **The full structured turn record is stored as a git note** (`refs/notes/alog`, JSON). `alog log` reads notes, not commit text.
- **Decisions can arrive after a turn ends.** They're added to that turn's note. This is what the planned automatic decision extraction needs, since it runs after the turn.
- **Hooks never break the agent.** `alog event` always exits 0 (unless `--strict`); errors go to `.alog/errors.log`. In folders without `.alog`, events are silently ignored, so a hook installed globally is safe.
- **The hidden repo is protected from the user's git config**: inherited `GIT_*` env vars removed, commit signing off, the user's hooks disabled, `--cleanup=verbatim` (so prompt lines starting with `#` aren't dropped), and the commit identity is set on every call.
- **One file lock per project** serialises all writers, since every session shares one hidden repo.
- **Raw events are the source of truth** (`.alog/events/<session>.jsonl`, append-only). Anything else (indexes, views) can be rebuilt from them.
- **Decisions are captured three ways**, in order of preference: (1) the agent calls a `log_decision` MCP tool, (2) a small model extracts them at turn end (provider is configurable, optional), (3) with no model, the agent's final message is kept as the summary.
- **Standard library only** (no third-party Go dependencies) for now.

---

## Why snapshots? (the purpose, in short)

A snapshot is the exact state of the code at a moment in time. alog needs them because:
1. **They show what a turn actually changed.** Diff turn-start against turn-end and you get the agent's real changes, including ones made by shell commands (`sed`, codegen, `npm install`) that no tool-call log would show.
2. **They make attribution honest.** Comparing snapshots separates the agent's edits from yours.
3. **They link reasoning to code.** A decision is attached to a specific commit, so `alog why file:line` can go from a line, to the turn that wrote it, to the prompt and decision.
4. **They make undo and branching possible.** `rewind` / `fork` need a real saved state to go back to.
5. **They work with any agent.** alog doesn't need to understand every agent's tools; it just looks at the files.

### Why not just use the project's own git? (asked 2026-11-25)

Snapshots *are* git commits, just in alog's hidden repo instead of yours:
- **Agents work between your commits.** You might commit once after 5 turns. If turn 3 broke something, your git can't show or restore the state after turn 2.
- **Committing into your repo would interfere with your work**: your branch, what you've staged, your pre-commit hooks, your PRs.
- **Not every folder is in git.**
- **Your git doesn't know who did what.** Every commit is yours, even if it mixes your edits with the agent's.

→ **Your git = releases you curate. alog's git = an automatic record of every turn.**

**Decision:** link the two. Each turn records the project's branch and `HEAD` commit, so alog can say "turn 7 happened on `feature/x` at `a1b2c3d`", and later which turns ended up in which real commit. Planned for step 2.
**Considered for later:** storing alog commits inside the project repo under `refs/alog/*` (shared storage, hidden from branches and normal pushes). Deferred: more complex, and it doesn't work for folders without git.

### 2026-11-25: Step 2 decisions (Claude Code adapter + git link)

- **Checked the adapter against the official hook docs** (code.claude.com/docs/en/hooks) instead of memory. Key facts: `Stop` carries `last_assistant_message`; tool output is in `tool_response`; there's a `tool_use_id`; stdout from `UserPromptSubmit` / `SessionStart` is **injected into the agent's context**; settings edits are picked up live.
- **Hook mapping:** `SessionStart`→session_start, `UserPromptSubmit`→prompt, `PreToolUse`→tool_call, `PostToolUse` / `PostToolUseFailure`→tool_result, `Stop`→turn_end, `SessionEnd`→turn_end (closes a turn interrupted without a Stop). Other hooks are ignored.
- **`alog hook` never prints to stdout and always exits 0.** Stdout would pollute the agent's context, and a failing hook could block the agent. Errors go to stderr and `.alog/errors.log`.
- **The turn summary comes from `last_assistant_message`**, falling back to the last assistant text in the transcript (the transcript format isn't a stable API, so it's best effort).
- **Tool input and output are clipped to 4 KB per event** (a preview plus the byte count). Snapshots already hold the real file contents; the event log shouldn't duplicate whole files.
- **`alog install claude-code` writes `.claude/settings.local.json` by default**, not `settings.json`: the hook command holds this machine's path to alog, so it shouldn't be committed. `--shared` and `--global` are available. Install is idempotent, keeps all other settings and hooks, and refuses to touch invalid JSON.
- **Backups (`.bak`) only for `--global`.** Inside a project, alog's own history already holds the previous settings file.
- **Install writes the settings before the baseline snapshot**, so alog's own edit isn't shown as a change outside agent turns (a bug found in the end-to-end test, fixed).
- **Git link:** each turn records `git_before` / `git_after` (the project's branch and HEAD). `alog log` shows `main@a1b2c3d`, plus `⎇ HEAD moved X → Y` when the agent committed or switched branch. Gap and baseline commits record it too. Also added to the commit trailers (`Alog-Git-Branch`, `Alog-Git-Head`).
- **alog is installed at `~/go/bin/alog`** (`go install ./cmd/alog`) and hooked into *this* repo, so alog now records its own development. After code changes, re-run `go install ./cmd/alog` so the hooks use the new build.

### 2026-11-30: Step 3 decisions (`alog show` / `alog why`)

- **How you name a turn:** blank = latest turn, `7` = turn 7 of the most recent session, `a1b2:7` = turn 7 of the session whose id starts with `a1b2`, `3f2a1b9` = any snapshot hash (including gap and baseline). Turn numbers restart in every session, so a bare number means the latest session, and an ambiguous session prefix is an error that lists the matches.
- **`alog log` now prints each snapshot's short hash** (like git), so you can copy it into `alog show` / `alog why`.
- **`alog show` rebuilds the turn's steps from the event log**: tool name plus a short label (file path relative to the project, command, pattern, URL…), and failed steps are marked ✗ with the error. Diff by default, `--stat` for files only, `--json` for tools and agents. The baseline only gets the file list, since its diff would be the entire project.
- **`alog why` blames the file as it is on disk now**, not the last snapshot, so lines changed after the last snapshot show as *"not recorded yet"* instead of being wrongly attributed. Lines are grouped by the snapshot that last changed them, and each group says why: an agent turn (prompt plus decisions), outside agent turns, or baseline (with a hint to use `git blame` for older history).
- **Only decisions that list the file in `files` are shown** (matched relative or absolute). If none list it, all of the turn's decisions are shown.
- **`alog why <file>` with no line** lists every snapshot that touched the file.
- **Flags can come before or after arguments** (`alog show 3f2a --stat`); Go's standard flag parser stops at the first argument, so a small wrapper handles this.
- **Snapshots are always described whole**, even when reached through one file (an earlier version said "baseline · 1 file", found in the demo and fixed).

---

## Progress

### 2026-11-25: Step 1 (core) ✅ done and verified
- Wrote `DESIGN.md` and `README.md`.
- Installed Go 1.27.4 with Homebrew (it wasn't on the machine).
- Built: `alog init`, `alog event`, `alog log`, `alog version`.
- Packages: `cmd/alog`, `internal/{event, record, shadow, store, engine, view}`.
- **Verification:** `go vet` clean, `gofmt` clean, 7 tests passing (turn lifecycle, gap attribution, turns with no changes, late decisions, an unfinished turn closed by a new prompt, `.gitignore` respected and `.alog/` excluded, invalid events rejected). An end-to-end demo with two agents (claude-code, cursor) produced the expected history.
- **Bug found in the demo and fixed:** alog's own `.alog/` addition to `.gitignore` showed up as a gap commit. It now runs before the baseline snapshot.

### 2026-11-25: Step 2 (Claude Code adapter + git link) ✅ done and verified
- New: `internal/adapter/claudecode` (translating hook input, reading the transcript fallback, install/uninstall), and the commands `alog hook`, `alog install`, `alog uninstall`.
- **Verification:** `go vet` and `gofmt` clean; 15 tests passing (6 adapter, 9 engine), covering hook translation, clipping, the transcript fallback, install that keeps the user's own hooks and settings, idempotent reinstall, uninstall, invalid JSON refused, path quoting, and git before/after with an agent commit.
- An end-to-end simulated Claude Code session in a scratch repo produced the expected log, including `⎇ HEAD moved`. `UserPromptSubmit` printed nothing to stdout; garbage input exited 0 with a stderr message.
- Installed into this repo (`.claude/settings.local.json`, now in `.gitignore`).

### 2026-11-30: Step 3 (`alog show` / `alog why`) ✅ done and verified
- New: `internal/history` (finding turns from a reference, rebuilding steps, blame grouped by snapshot, path and line-range parsing), `internal/view/show.go`, `internal/view/why.go`. Shadow repo gained `Entry`, `ResolveCommit`, `Patch`, `Blame`, `LogWith` (path filter). `store.ReadEvents`, `record.Parse`.
- **Verification:** `go vet` and `gofmt` clean, 22 tests passing (6 adapter, 9 engine, 7 history), covering every way to name a turn, ambiguous and missing references, rebuilt steps with errors and relative paths, blame split across baseline / turn / gap / not-yet-recorded, filtering decisions by file, file:line parsing, paths relative to cwd, and paths outside the project refused.
- An end-to-end demo with the real binary produced the expected output. Run on this repo's own history (`alog show 1`), it rebuilt the step 2 turn with all 7 real tool calls. `errors.log` is empty.

---

## Known limits / open issues
- Two agents editing the same folder at once can't be told apart with per-turn snapshots. Per-tool snapshots will fix this.
- Irreversible side effects (`git push`, deploys, DB writes) are only recorded, not yet flagged.
- Secrets in prompts or tool output aren't hidden yet (planned for step 4).
- File locking is Unix only; Windows is a TODO.
- Nested git repos inside a project are stored as gitlinks, not their contents.
- Go module path is a placeholder `alog`; rename it when publishing.
- `alog install` rewrites the settings JSON with keys sorted alphabetically (Go maps), so the user's key order isn't preserved. Content is preserved.
- Subagent tool calls (Claude Code `Task`) are counted in the parent turn; they aren't recorded as separate steps yet.
- Hooks must be reinstalled (or `go install` re-run) if the alog binary moves.
- `~/go/bin` isn't on PATH on this machine, so run alog as `~/go/bin/alog` or add `export PATH="$HOME/go/bin:$PATH"` to `~/.zshrc`. The hooks use the absolute path, so they work either way.
- Edits the agent makes outside the project (e.g. `~/.claude/CLAUDE.md`) aren't snapshotted. The tool call is still recorded as a step.
- `alog why` follows lines within a file but not across renames or moves (no `git blame -C` yet).
- Resolving references and `why <file>` scan the history in git on every call, which is fine for now. The SQLite index (step 7) will speed this up for large histories.

---

## Next steps (roadmap)
1. ✅ Core: event format, hidden repo, per-turn commits, notes, `init` / `event` / `log`
2. ✅ Claude Code adapter (`alog hook` / `install` / `uninstall`), the project's git branch and `HEAD` recorded on each turn, alog used on this repo itself
3. ✅ `alog show <turn>`, `alog why <file>:<line>`
4. ⏭ Decision extraction (model plus a no-model fallback), hiding secrets
5. `alog run -- <cmd>` universal wrapper, Cursor adapter, MCP `log_decision` server
6. `rewind` / `fork`, flags for irreversible actions, the `snapshot = "step"` setting
7. SQLite index and search, web timeline view
