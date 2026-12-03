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

### 2026-11-30: Step 4 decisions (decision extraction + hiding secrets)

- **Model: `qwen3:8b` on Ollama** (5.2 GB, text only). Qwen 3.6 (23 GB, multimodal) was oversized: the job is reading text and returning short JSON, no vision needed. `qwen3:4b` and `qwen3:14b` are the lighter and heavier options; the model is one setting.
- **Settings in `.alog/config.json`** (JSON, not TOML, to stay on the standard library), written with defaults by `alog init`: `provider` (`auto` = model if Ollama has it, else heuristic · `ollama` · `heuristic` · `off`), `model`, `url`, `think`, `timeout_seconds`, `background`.
- **Extraction runs in the background.** When a turn is snapshotted, alog starts a detached `alog extract --background <hash>` (own session via setsid), so the hook returns in ~0.2 s while the model takes ~40 s. Errors go to `.alog/errors.log`. `alog extract [ref] | --all [--force] [--dry-run] [--json] [--verbose] [--think] [--provider] [--model]` runs it by hand.
- **Input to the model:** the prompt, changed files with line counts, the tool steps, the diff (capped, marked "context only, never quote") and the agent's own text for the turn. For Claude Code that text comes from the transcript, picked by timestamp between the turn's start and end; sidechain (subagent) messages are skipped. Thinking blocks in the transcript are empty (signature only), so the reasoning lives in the agent's visible text.
- **Iterated on real turns from this session** (dry runs on turns 1, 7, 10, 14):
  - v1, free-text quotes: the model paraphrased quotes (all dropped by the evidence check), quoted the diff, and listed "implemented X" as decisions.
  - v2, **numbered sentences**: the agent text is sent as `[1] … [N]` and the model answers with a sentence number, so the evidence is always an exact sentence, by construction. **Fenced code blocks are left out** (a commit message I wrote was read as decisions).
  - v3, **the model labels each item** `choice` / `task` / `suggestion` / `other`, and only `choice` is kept. Small models classify better than they judge "is this a decision?" implicitly.
  - v4, **thinking on** (`think: true`): labels became right (suggestions and "implemented X" dropped, a narrative-only turn gave nothing instead of noise). Costs ~40 s instead of ~10 s, which is fine in the background. Default on.
  - **Dropped the model's `revisit`** (it made up conditions like "if git linking is not needed"). Agents can still log it themselves.
  - **A rejected option is kept only if the quoted sentence weighs two options** ("instead of", "rather than", "not", …). The model otherwise invented obvious opposites.
- **Inferred decisions are marked:** `source` (`model:qwen3:8b` or `heuristic`) and `evidence` (the exact sentence). Views show them as `◦` with "inferred by … from: “…”"; decisions the agent logged itself stay `•`. The note records `extracted` so `--all` skips done turns.
- **Re-running replaces only inferred decisions** and keeps the agent's own (`Engine.SetExtracted`). It targets the turn by hash, so it's correct even when a newer turn has already started. Each kept decision is also appended to the event log with its turn number.
- **No-model fallback (heuristic):** sentences with choice cues ("instead of", "rather than", "I'll use", "decided to", …), split into what/why at "because", "so that", etc. Crude but never invents: every decision is a real sentence.
- **Secrets are redacted before anything is stored:** every event payload is redacted in `Engine.Handle`, before the event log, notes and commit messages. Patterns: private key blocks, AWS, GitHub, `sk-…` (Anthropic/OpenAI), Slack, Google, Stripe, JWT, Bearer tokens, passwords in URLs, and `password=` / `api_key:` / `TOKEN=` style assignments (also inside JSON). Replacements keep JSON valid. Text sent to the model is redacted too.

### 2026-11-30: Step 5 decisions (`alog run`, Cursor, MCP)

- **Cursor hooks were checked against the current docs** (cursor.com/docs/agent/hooks): `.cursor/hooks.json` / `~/.cursor/hooks.json`, `{"version":1,"hooks":{event:[{"command","timeout"}]}}`, session id = `conversation_id`, common fields include `workspace_roots` and `transcript_path`.
- **alog never registers Cursor's permission hooks** (`preToolUse`, `beforeShellExecution`, `beforeMCPExecution`, `beforeReadFile`). Invalid or empty output blocks the action, and answering `"allow"` could skip the user's own approval. `postToolUse` / `postToolUseFailure` give the call and its result together, so each becomes a `tool_call` plus a `tool_result`.
- **`beforeSubmitPrompt` is answered with `{"continue":true}`**, printed before alog does any work, so an alog problem can't hold up a prompt.
- **New generic event `agent_message`** (`{text, thinking}`), fed by Cursor's `afterAgentResponse` and `afterAgentThought`. The latest reply becomes the turn's summary, and extraction reads all of them when the agent has no transcript alog can read. So extraction now works for any agent that reports its words, not just Claude Code.
- **Cursor's project hooks file is meant to be committed** (it has no local variant), but alog's command holds this machine's path. Install says so and suggests `--global`.
- **`alog run -- <cmd>`** for agents without hooks:
  - It polls a fingerprint of the work tree every 2 s (`git status` paths plus size and mtime). After changes, `--quiet` (default 10 s) of no change ends the turn and opens the next.
  - A turn is opened straight away at start, so the first edits are the agent's and not a gap.
  - New `turn_end` option `skip_if_unchanged`: a turn with no changes and no decisions is dropped and its number reused, so idle periods don't create empty turns.
  - Prompts aren't captured (interactive TUIs).
  - It initialises alog if needed, passes `ALOG_SESSION` / `ALOG_AGENT` / `ALOG_DIR` to the child, ignores Ctrl-C itself so it can record the last turn, and exits with the agent's exit code.
- **`alog mcp`**: a hand-written MCP server (JSON-RPC 2.0, newline-delimited stdio, standard library only).
  - Supports `initialize` (echoes known protocol versions, else `2025-06-18`), `ping`, `tools/list` and `tools/call`.
  - The one tool is `log_decision`, with the full decision record as its schema. Its description tells the agent when to call it (real choices, not routine steps).
  - Errors come back as `isError` tool results, so the agent sees them. `source` and `evidence` are cleared, so an agent can't pass a decision off as inferred.
- **Which turn an MCP decision joins:** `ALOG_SESSION` if set, else the most recently active session with an open turn (within 2 hours), else the most recent session's last turn. Sessions now record `updated_at`, and `Store.Sessions()` lists them most recent first.
- **Shared adapter helpers moved to `internal/adapter/hookio`** (clipping, JSON settings read/write, quoting).

### 2026-11-30: Step 6 decisions (rewind, fork, effects, step snapshots)

- **Effects = tool calls that reach outside the project folder**, which restoring files can't undo.
  - Shell commands (`Bash`, Cursor `Shell`, …) are matched against ordered patterns: git push, git history rewrite (reset --hard, rebase, amend, branch -D, clean -f), publish, pull request, deploy, cloud write, database write, remote write (curl POST/PUT/-d, scp, rsync to host), delete outside the project (`rm` of `~` or `/` paths), system install, message.
  - Every MCP tool counts as "external tool", except alog's own.
  - Deliberately *not* flagged: `rm -rf build/`, a plain `git commit`, read-only `psql` / `curl`. Those stay in the project or only read.
  - Stored on the turn note (`effects`, with the step number), shown in red in `log` / `show`, and listed before a rewind.
- **`alog rewind <ref>` restores files, not the world.** It snapshots unsaved changes first (as a gap commit), so every rewind is undoable, and it prints the hash to undo with.
  - It writes back changed and deleted files and removes files that didn't exist then, including empty folders.
  - It records a `rewind` snapshot, never touches ignored files or `.git`, and only *mentions* when the project's HEAD was different then.
  - It asks for confirmation (`--yes` to skip; with no terminal it refuses rather than assuming yes), offers `--dry-run`, and refuses while any session has an open turn (`--force`).
- **`alog fork <ref> <dir>`.** In a git project whose old commit still exists, it creates a **detached `git worktree`** at the commit the snapshot was based on, exports the snapshot's files on top and removes files the snapshot lacked. Uncommitted work is visible as changes, and `git switch -c` keeps it as a branch. Otherwise it's a plain export (`--no-git` forces this).
  - The fork gets its own alog, with a baseline noting `fork_of`. It refuses a non-empty target or one inside the project.
- **Step snapshots live on a side ref** (`refs/alog/steps/<session>/<turn>`, via `write-tree` + `commit-tree` + `update-ref`), not on the main history.
  - So turn diffs, `alog log` stats and `alog why` blame are exactly as before, and step mode can be switched on and off freely.
  - Read-only tools (Read, Grep, Glob, LS, WebFetch, WebSearch, TodoWrite…) and steps that changed nothing get no snapshot.
  - Each step commit has a `step` note (with the git ref), and the turn note maps step to hash.
  - References: `7.3`, `<session>:7.3`. The error says which steps have snapshots.
- **Config gained `"snapshot": "turn" | "step"`** (default `turn`: per-step costs a few git calls per tool call). `configure()` in main applies it plus background extraction to every engine that handles agent events.
- **Found and fixed in testing:** for a step target, the rewind warning listed effects from before the step (step commits aren't on the main history). It now stops at the step's own turn and keeps only its later steps.

### 2026-11-30: Step 7 decisions (search index, web view)

- **No SQLite (for now).** Go's standard library has no SQLite driver. cgo (mattn) needs a C toolchain to install, and the pure-Go port (modernc) adds about 10 MB and many modules to a tool with zero dependencies. The index only has to make search instant without re-reading git, and a JSON cache searched in memory does that for tens of thousands of turns. It's a cache, so SQLite can replace it later with no migration.
- **`.alog/index.json` stays correct cheaply.**
  - Unchanged HEAD and notes ref: nothing to do.
  - New snapshots: read with `git log <old head>..HEAD`.
  - Notes changed later (background extraction amends old turns): `git diff-tree` between the old and new notes ref lists exactly which commits to re-read, using a new `LogOptions.Hashes` (`--no-walk`).
  - Format change, broken file, or HEAD not descending from the cached head: full rebuild.
  - Write failures are ignored (the result is still correct).
- **Search:** every word must appear (AND, case-insensitive), `"phrases"` stay whole, and fields are weighted (prompt and decisions 3, files and flagged actions 2, summary and agent 1). Ranked by score, ties newest first.
  - Decisions are searchable by rejected options, revisit notes and evidence too.
  - Filters: `file:`, `agent:`, `session:`, `kind:`, `is:effect`, `is:inferred`, `is:logged`.
  - Whitespace is collapsed before matching, so snippet positions are right.
- **`alog web`:** `net/http` plus embedded static files (vanilla JS, no build step, no CDN). Light and dark follow the system. Hash routes (`#/s/<hash>`, `#/q/<query>`, `#/why/<spec>`) make views linkable. It polls `/api/log` every 5 s (a "live" dot), and `j` / `k` / `/` work as keys.
- **Web security:** binds 127.0.0.1 only, GET/HEAD only, and a Host header check against DNS rebinding.
  - CSP with no inline script, plus nosniff, no-referrer and no-store.
  - `why` paths are joined under the project root, and `../` or absolute paths outside are refused.
  - Recorded text (prompts, diffs) is inserted only with `textContent`, and a test fails if `app.js` ever uses `innerHTML`.
  - The diff is cut at 400 KB.
- **Checked the page in headless Chrome** with this repo's history. The `•` / `◦` glyphs that tell logged and inferred decisions apart in the terminal looked identical at web sizes, so the web view uses words instead ("2 logged" / "3 inferred" badges, an "inferred" tag and a dashed border on inferred cards). The "why" view now shows only the decisions about that file, like the CLI.

### 2026-11-30: Step 8 decisions (editor extension)

- **What the user asked for** (with a screenshot of a GitLens-style blame on a line in VS Code):
  - The same thing for agent history: the user prompt and session details on the line.
  - A localhost link that opens the web view with the decisions.
  - Checkpoints for all file changes, where clicking one restores to that point and asks a second time even after the click.
- **VS Code extension, which works in Cursor too** (VS Code is installed here). It's plain JS with zero npm dependencies. The formatting (`format.js`) is kept free of the VS Code API, so Node can test it.
- **The CLI is the only data source.** The extension shells out to `alog why --json --stdin`, `alog log --json` and `alog rewind --dry-run/--yes --json`. Three CLI additions came with this:
  - `why --stdin` (blame against the editor's unsaved buffer via `git blame --contents -`)
  - `log --json` (from the index)
  - `rewind --json`, with the plan and the result restructured into `planRewind` / `printPlan`.
- **The annotation is a decoration at the end of the line**, with its `hoverMessage` as the card (the GitLens approach), so hovering the code itself doesn't pop it up.
- **Hover safety:** recorded text is Markdown-escaped (a prompt containing `[x](javascript:…)` stays text, which is tested), and command links are trusted only for `alog.restore` and `alog.openCheckpoint`.
- **Real localhost links:** the extension starts one `alog web --port 0` per tracked workspace folder and reads the URL from its output. Hovers show the actual `http://127.0.0.1:<port>/#/s/<hash>` link, plus a "Why this line" link.
- **Restore asks twice, as requested.**
  1. The first modal shows the plan: files with restore/revert/delete, unsaved work saved first, pushes or deploys since then that can't be undone, a working agent, and the git note.
  2. The second asks "Are you sure? N files will be overwritten or deleted".
  - Unsaved editors are saved first, so they're inside the safety checkpoint.
  - `--force` is passed only if the user was shown the working-agent warning.
  - The result notification has Undo, which goes through the same two confirmations.
- **Install without npm or the marketplace:** the extension files are embedded in the Go binary, `alog install vscode` builds the `.vsix` (zip, `[Content_Types].xml` and `extension.vsixmanifest`) and runs `code --install-extension`. `--cursor` targets Cursor, `--vsix FILE` only writes the package, and `alog uninstall vscode` removes it.
- **Testing the extension without downloading VS Code:** `extension.test.js` loads `extension.js` against a mock `vscode` module, with the real alog binary and a real project. It covers the annotation and hover, cancelling at the second confirmation (files untouched), confirming twice (restored), and Undo (asked twice again, files back). `go test ./editors/vscode` builds alog and runs it, and skips it without Node.
  - That test caught a real bug: multi-line prompts were collapsed onto one line in the hover.

### 2026-11-30: Step 8 follow-up (Markdown in the web view, browser links)

- **The web view renders Markdown** (asked for: prompts and summaries were plain text).
  - `static/md.js` is a small parser written for alog, with no library. It returns an AST of plain objects, and `app.js` builds DOM nodes from it with `textContent`, so recorded text still can never inject HTML or script.
  - Covers headings (shifted down two levels to sit under the page's own), paragraphs, bold, italic, strikethrough, inline and fenced code, nested lists, quotes, GFM tables with alignment, rules, links and bare URLs.
  - Only `http(s)` and `mailto` links become links (`javascript:` / `data:` / relative stay text). They open in a new tab with `noopener noreferrer`.
  - Used for prompts, agent summaries, decision text and evidence, and timeline titles.
  - The server test now also checks that `md.js` never uses `innerHTML` / `outerHTML` / `insertAdjacentHTML`.
- **Bug caught on real data:** the stage 8 turn's summary froze the page. The parser's shared sticky regexes were reused by the recursive parse inside `**bold**`, which reset their `lastIndex`, so the outer loop went backwards forever.
  - Fixed by saving the match end before recursing, and always moving forward.
  - Found by bisecting the real summary down to one line in a worker with a timeout. A regression test was added, and every prompt, summary and decision in this repo (194 texts) now parses, in 170 ms total.
- **Hover links open the system browser** (asked for: the links should work in external browsers, without the raw URL at the bottom).
  - The hover's "Open in alog web" and "Why this line" are now `command:` links (`alog.openCheckpoint`, the new `alog.openWhy`), which call `vscode.env.openExternal`. Before, they were plain http links, which VS Code may route elsewhere.
  - The printed URL is gone, and the links have tooltips.
  - The extension test clicks them and checks the localhost URLs that reach the browser.

- **Harness messages render as cards** (asked for: a raw `<task-notification>` prompt). Claude Code sends background-task results (`<task-notification>…`) and subagent reports (`<agent-message from=…>`) as prompts.
  - The page recognises a prompt that is one XML-like message and shows a card: "Background task finished" with a status pill and the summary as the headline, the other fields as a small table, and "Report from a subagent" with the harness preamble as a faint note and the report as Markdown.
  - The section is titled "Message: sent by the agent's tooling, not typed by a person".
  - Timeline and why titles use short labels (`⚙ <summary>`, `↩ Report from a subagent`).
  - Parsing is regex-based and only reads text: nothing is ever treated as HTML.
- **Light theme with a switch** (Auto, Light, Dark; ◐ ☀ ☾ in the header).
  - `theme.js` loads before the CSS paints (no flash, no inline script, so the CSP is unchanged), sets `data-theme`, remembers the choice in localStorage, and follows the system in Auto.
  - The light palette was redone with soft shadows on cards, and `color-scheme` is set so native controls match.
- **Copy as Markdown** wherever it's useful:
  - the whole snapshot (one Markdown document with prompt, decisions, flagged actions, summary, steps, files and the diff in a ```diff block, ready for a PR or ticket);
  - the checkpoint hash, the prompt (raw), each decision, all decisions, the summary, the flagged commands, the whole diff, and each file's diff (the button sits in the file header without folding it).
  - It uses `navigator.clipboard` (127.0.0.1 is a secure context), with a textarea fallback, and shows "Copied" briefly.
- Checked in headless Chrome, dark and light (`--blink-settings=preferredColorScheme=1`), on real turns. That caught a border drawn around every line inside code blocks, now fixed.
- **Copy buttons show only on hover** (asked for). Each section (heading plus content) is now one `<section class="sec">`.
  - A section's button appears while it is hovered. Decision cards, notification cards and file diffs show their own.
  - They are also shown on keyboard focus and right after copying, and always on touch screens (`hover: none`).
- **Diffs copy as a patch** (asked for): plain `git` patch text with no Markdown fences, for the whole snapshot and per file. There's also a **Download .patch** link, served by the new `/api/patch/{ref}` as `alog-<hash7>.patch` (attachment).
  - The whole-turn "Copy as Markdown" keeps a ```diff block, since that is a Markdown document.
  - Verified that the downloaded patch reverses cleanly with `git apply -R` (a modified, a deleted and an added file).
### 2026-12-03: Direction change: alog becomes the agent's brain (memory graph)

The user's brief:
- Checkpoints aren't only for coding agents. **Ideation** (e.g. in Claude Desktop) needs them too, and everything the user decides should be a checkpoint.
- History is a **graph**. If you go A → B → C and then back to B to ideate D, a branch forms: A → B → D is active and C is disabled.
- **Forget:** deleting a node clears that context completely.
- **Guardrail:** while working in D, nothing from C may be used, and this must be a deterministic check.
- Start a **new Claude Desktop chat from any node**.
- Show what the agent remembers, and let the user manage what it remembers and how the thinking evolves.
- Keep the current coding dashboard.

Decisions (user answers to my questions):
1. **A node is a checkpoint or decision**, not every message. Claude checkpoints when the idea moves forward, and the user can pin a node by hand.
2. **Decisions are explicit** (`decide`, or a UI button), **plus local-model suggestions** the user confirms.
3. **Forgetting a node deletes all its children.** They were built on its content.
4. **An inactive branch can be made active again.** A deleted node can never come back.
5. **Code rewinds become real branches** in the same graph.
6. **The graph is a new tab in `alog web`.** The coding timeline stays.

My design calls (details in DESIGN.md, "Memory graph"):
- **Guardrails come from what alog serves and accepts, not from asking the model.**
  - Context is built only by walking parent links.
  - `context` refuses nodes off the active path.
  - Writes must name a parent that is the head.
  - Moving to a node always starts a fresh chat, since a chat's own history can't be edited.
  - Each context pack carries a fingerprint (hash of its path).
  - A Claude Code session bound to an inactive branch is blocked at `UserPromptSubmit`.
- **Claude Desktop** works through MCP (it has no hooks): the tools `spaces`, `context`, `checkpoint` and `decide`.
  - New chats open with `claude://claude.ai/new?q=<seed>`.
  - Desktop prefills the seed, and the user reviews and sends it. The text is capped near 14k characters.
  - Code nodes use `claude://code/new?q=…&folder=…`.
  - Source: support.claude.com article 14729294, "Open Claude Desktop with a link".
- **Ideation spaces live in `~/.alog/spaces/<slug>/`**, with one file per node, so forgetting is a real file delete. There's no append-only log for spaces, since that would keep forgotten text.
- **Forget in a code project** must also:
  - rewrite the `refs/notes/alog` history (notes keep old blobs otherwise);
  - scrub the event JSONL and index;
  - then expire the reflog and run gc.
- **What alog can't do:**
  - delete the chat on Anthropic's servers (the UI says so);
  - control Claude's own cross-chat memory (advise turning it off).

- **Spaces hold many graphs** (follow-up, user said yes to all).
  - A graph is one feature or idea, with its own root and head, and a new one starts with no context.
  - Context never crosses graphs, by the same parent-walk rule.
  - "Copy into this graph" makes an independent copy.
  - In repo spaces, a graph can link to a git branch.
  - New graphs come from the UI, the CLI or MCP.
- **User's caution:** this is not only for coding agents. Ideation in Claude Desktop must work as is, with no repo or git needed. Code is a layer on top.

### 2026-12-03: Step 10 decisions (Claude Desktop)

- **Found a hole in my own design: Desktop runs one MCP server for all its chats**, so "the parent must be the head" isn't enough. An old chat (with C in its history) could call `context`, learn the head's id, and write under D.
  - **Fix: chat keys.** alog issues a key only to a chat it starts (in a new chat's seed) or from `new_graph`.
  - Each key is bound to that chat's node, and every MCP read and write needs it.
  - A write needs the key's node to be the head. A read is refused once the key's node is off the active path.
  - Tools that open a new chat never return its key or seed to the caller, so an old chat can't borrow access.
  - Forget revokes the keys at forgotten nodes.
- **No `tree` MCP tool.** It would show inactive branch titles to the chat. `spaces` lists names and counts only.
- **No `new_space` tool.** `new_graph` creates the space when needed.
- **`branch_from` only goes to nodes in the chat's own history.** A chat can't jump into a branch it never saw.
- **`log_decision` is offered only when `alog mcp` starts inside a project alog tracks.** Desktop starts it outside any project, so it would only fail there.
- **Seeds:** the full context pack plus the key when it fits in 12,000 characters (Desktop truncates `q` near 14k), otherwise a short message asking Claude to call `context`.
  - The pack itself no longer ends with tool instructions: the seed adds them.
- **`alog install claude-desktop`** writes `mcpServers.alog` and keeps other settings.
  - The previous file is saved as `.alog-backup`, and invalid JSON is left alone.
  - Claude Desktop isn't installed on this Mac yet, so nothing was installed for real.

### 2026-12-03: Step 11 decisions (Graph UI)

- **Suggestions are not nodes.** The `Suggested` flag on nodes was dropped.
  - A suggested node would have to sit in the tree, move the head and enter the context before anyone confirmed it.
  - Suggestions live in the graph's `suggestions.json` instead, tied to the checkpoint they were read from.
- **Confirming needs the source checkpoint on the active path.** Otherwise a decision read from inactive C could be added under D, leaking C into the active branch.
- **No heuristic fallback for suggestions.** Checkpoint summaries are mostly ideas, so the pattern heuristic would only make noise to dismiss. Model or nothing.
- **Suggestions run in the MCP server in the background** after each checkpoint, plus a "Look for decisions" button. Settings come from `~/.alog/config.json` (or the repo's).
- **The page shows inactive nodes' content and what they would remember** (`Space.Preview`). The user owns the graph. Isolation is about chats, and they only get context through keys and seeds.
- **Token from `GET /api/session`, not in the URL.** Other sites can't read it (same-origin, no CORS), and the custom header plus JSON body rule out form CSRF.
- **Writes carry what the user saw:** the head for adds, the exact id list for Forget (409 if it changed).
- **The browser opens `claude://`, not the server.** The page shows an "Open in Claude Desktop" link and a copy button. The server can't know if the click happened, and the seed stays usable without Desktop.
- **`alog web` runs outside a project** (Memory tab only), since ideation needs no repo.
- **The tab is called Memory**, not Graph, because that's what it shows the user.

### 2026-12-03: Step 12 decisions (code as a graph)

- **The shadow history stays one straight line.** Branches live only in the memory graph, which maps code nodes to snapshots.
  - Rewind keeps working as before (a new commit), and nothing else in alog had to learn about branches.
- **Forget drops commits by re-parenting.** Each snapshot is a full tree, so the later commits keep byte-identical files and only their hashes change.
  - Ownership: walking oldest first, a commit belongs to the code node of the turn before it, and a rewind moves ownership to its target.
  - So the gap saved by a rewind (which holds the abandoned branch's files) goes with that branch.
- **Forget refuses while the files on disk are on that branch** (the head is in the subtree, or the newest snapshot would be dropped).
  - The alternative, rewinding automatically, would have to save the current files first, and that save would itself hold the content being forgotten.
- **Plain `Space.Forget` refuses code nodes** (`ErrHasCode`), so no code path can delete the nodes and leave the snapshots behind.
- **A session is bound to a node in its session record**, set when its turn ends, not when its prompt arrives.
  - A session with no node yet is never blocked: it starts at the head.
- **Sessions without the guard (Cursor, `alog run`, `guard: off`) go on their own branch** when behind. Their turns are recorded, but the head never moves, so nothing reaches the active branch.
  - A session whose node was forgotten stays out of the graph: it built on deleted content.
- **The guard blocks with `{"decision": "block", "reason": …}`** and the reason carries a `claude://code/new` link seeded from the head. The blocked prompt isn't recorded.
- **Code sessions get no chat key.** The hooks bind them, so the seed is just the context.
- **The web view needs an explicit `"restore": true`** to move files. The page shows the files that change first. Continue from the head itself never touches files.
- **Graphs follow a git branch only if created with `--branch`.** A new branch doesn't create a graph automatically, since that would surprise people who branch a lot.
- **Found during the end-to-end run:** a background extraction still running when a forget rewrote the history failed on the kept turn's old hash.
  - `SetExtractedTurn` now finds the turn again by session and number, or saves nothing if it was forgotten.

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

### 2026-11-30: Step 4 (decision extraction + hiding secrets) ✅ done and verified
- New: `internal/redact`, `internal/config`, `internal/extract` (input gathering, Ollama client, model prompt and schema, heuristic, text helpers), `claudecode.TurnText`, `Engine.OnTurnEnd` and `Engine.SetExtracted`, `alog extract`, `cmd/alog/detach_*.go`. Events: `turn_end` carries `transcript`; decisions gained `source` and `evidence`; notes gained `extracted`.
- **Verification:** `go vet` and `gofmt` clean, all tests passing (adapter 8, config 1, engine 11, extract 7, history 7, redact 2). The extractor is tested against a fake Ollama server (kind filter, sentence bounds, evidence, file matching, the contrast rule, code blocks left out, thinking flag, bad JSON, missing model, fallback when Ollama is down).
- End-to-end in a scratch repo: the hook returned in 0.19 s, the background run saved the decision with its evidence, and a GitHub token in the prompt was redacted everywhere (0 copies in the event log).
- Installed the new build and ran `alog extract --all` on this repo's own history: 15 turns, no errors. Good results on design-heavy turns (turn 1: five correct choices with reasons, turn 7: two choices the first dry run missed), and nothing on trivial turns. Weak spot: it sometimes lists the user's own instructions (turn 6, the commit-message rules) as the agent's choices.

### 2026-11-30: Step 5 (`alog run`, Cursor adapter, MCP `log_decision`) ✅ done and verified
- New: `internal/adapter/cursor` (translate + install), `internal/adapter/hookio`, `internal/mcp`, `cmd/alog/run.go`, `cmd/alog/mcp.go`, `shadow.Fingerprint`, `store.Sessions`, the `agent_message` event, and `turn_end.skip_if_unchanged`.
- **Verification:** `go vet` and `gofmt` clean, all tests passing in 9 packages (new: cursor adapter 3, MCP 1 covering the whole protocol exchange, session picking 1, engine 3 more).
- **End-to-end `alog run`:** a scripted agent made two bursts of edits and called `alog mcp` in between. Result: two turns split by the quiet period, the MCP decision on turn 1, the agent's exit code (3) passed through, and an empty errors.log.
- **End-to-end Cursor:** real-shaped payloads for every hook through `alog hook cursor`.
  - `{"continue":true}` came back for the prompt, and every hook exited 0.
  - Recorded: the prompt (API key redacted), the Write step, the reply as the summary, and the snapshot.
  - The heuristic extracted the decision from the `agent_message` text.


### 2026-11-30: Step 6 (rewind, fork, effects, step snapshots) ✅ done and verified
- New: `internal/effects`, `internal/engine/rewind.go` (step snapshots, `Rewind`, `OpenTurns`, `EffectsSince`), `cmd/alog/rewind.go` (`rewind`, `fork`), and shadow `SnapshotSide`, `Files`, `Restore`, `Export`, `Diff`, `Dirty`, `Head`, `ProjectGit`. Notes gained `effects`, `step_snapshots`, `step` / `tool`, `target` and `fork_of`, plus the kinds `rewind` and `step`.
- **Verification:** `go vet` and `gofmt` clean. All tests pass: effects has 24 cases, flagged and not; engine adds effects on a turn, step snapshots (read-only and no-change steps skipped, main history unchanged, chaining), rewind plus undo (nested folders removed, ignored files kept), fork origin, and effects since a turn / a step; history adds step references.
- **End-to-end in a scratch git repo:** a turn with 2 file steps and a `git push` showed `⚠ git push (step 3)`. `alog show 1.2` showed only that step's diff.
  - Rewind to `1.1` (dry run, then real) warned about the push, saved the unsaved edit and deleted `lib/x.txt`.
  - Rewind to the baseline restored a deleted file and removed a new one. The undo brought everything back, including the unsaved edit.
  - `alog fork 1 ../try2` made a detached worktree at the right commit with the turn's changes uncommitted (`M app.txt`, `D gone.txt`, `?? new.txt`), and the fork's baseline shows `forked from …@f6267b7`.

### 2026-11-30: Step 7 (search index, web view) ✅ done and verified
- New: `internal/index` (cache plus search), `internal/web` (server plus embedded `static/` page), `internal/view/search.go`, `alog search`, `alog web`. Shadow gained `RefHash`, `IsAncestor`, `NotesChanged` and `LogOptions.Hashes`.
- **Verification:** `go vet` and `gofmt` clean, all tests passing.
  - Index: incremental add, a note changed later, a broken cache, a rewind.
  - Search: 11 queries covering phrases, rejected options, filters and flagged actions, plus snippets and query parsing.
  - Web: every endpoint, path traversal refused, foreign Host 403, POST 405, the CSP header, and no `innerHTML` in `app.js`.
- **On this repo's real history:** `alog search extraction` found the right turns with snippets, and `.alog/index.json` was about 70 KB for 22 turns.
  - `alog web` served the timeline. A foreign Host got 403.
  - Headless Chrome screenshots of a turn, a search and a `why` range looked right, after the glyph fix above.

### 2026-11-30: Step 8 (editor extension) ✅ done and verified
- New: `editors/vscode` (`package.json`, `extension.js`, `format.js`, `media/alog.svg`, README, `vsix.go` to embed and package it, and tests), `cmd/alog/editor.go` (`alog install|uninstall vscode`), `why --stdin`, `log --json`, `rewind --json`.
- **Verification:** `go vet` and `gofmt` clean, all Go tests passing, and the Node tests pass (formatting 4, extension flow 1, run from `go test`).
  - The CLI's JSON was checked by hand in a scratch project. `why --stdin` with a line inserted above still found the right turn.
- **Installed into this machine's VS Code** (`alog-local.alog@0.1.0`). Not yet seen in a live window: needs a reload of the open VS Code window.

### 2026-12-03: Step 9 (memory graph core) ✅ done and verified
- **`internal/brain`:** spaces (`~/.alog/spaces/<slug>`, or `<repo>/.alog/brain`), graphs and nodes, one JSON file per node.
  - Head and active path. `Add` only accepts the head as the parent (`StaleError` says why).
  - `Activate`, `Edit` (the old text is overwritten), `Subtree` and `Forget` (children first, and the head moves to the parent if it was deleted).
  - `ForgetGraph`, `Remove` (space), `Copy` (an independent copy at the destination head) and `GraphForBranch`.
  - Text is redacted, and ids are checked so references can't name paths outside the graph.
- **`Context` builds the pack by walking parent links from a node on the active path.** It refuses inactive nodes, and gives Markdown plus a 16-hex fingerprint of the path's content.
- **CLI:** `alog space`, `graph`, `node`, `tree` and `context`.
  - The space comes from `--space`, then `$ALOG_SPACE`, then the repo alog tracks.
  - Forget asks you to type `forget`, or takes `--yes`.
- **Tests:**
  - the user's A → B → C, back to B, D example, and C made active again;
  - stale writes rejected;
  - context equal to exactly the path on 20 random trees;
  - no context across graphs;
  - forget leaves none of the text anywhere in the space;
  - independent copies, a fingerprint that changes on edit, redaction, and path escapes.
- Tried end to end with the CLI in a scratch `ALOG_HOME`.

### 2026-12-03: Step 10 (Claude Desktop) ✅ done and verified
- **New and changed code:**
  - `internal/brain/chats.go`: `IssueKey`, `FindKey`, `AddAs`, `ContextFor`, `BranchFrom`, and dropping keys on forget.
  - `internal/brain/seed.go`: `Seed` and `NewChatURL`.
  - `internal/brainmcp`: the seven tools and their instructions.
  - `internal/mcp` now serves any list of tools.
  - `internal/adapter/desktop` (config install), and `alog open` and `alog install|uninstall claude-desktop` in the CLI.
- **Tests:**
  - **The Desktop flow over JSON-RPC:** A → B → C, then `branch_from` B.
    - The seed holds A and B but not C, and the new key never reaches the old chat.
    - The old chat can't save or read, and the new chat builds D without C.
    - `spaces` shows no content, `open_graph` returns no key, and made-up keys get nothing.
  - Two chats at one node, forget revoking keys, seeds falling back to the short form, the URL round-tripping, and the config installer keeping other servers.
- Smoke-tested the real binary over stdio, plus `alog open --seed` / `--print` and `install --config`.

### 2026-12-03: Step 11 (Graph UI) ✅ done and verified
- **New and changed code:**
  - `internal/brain/suggest.go`: `Suggest`, `Suggestions`, `ConfirmSuggestion`, `DismissSuggestion`, `Preview`, and Forget dropping suggestions.
  - `internal/extract/checkpoint.go`: `FromCheckpoint` and `RunCheckpoint` (grounded in the checkpoint's sentences).
  - `internal/brainmcp/suggest.go`: `LocalModel`, run in the background after `checkpoint`.
  - `internal/web/graph.go`: the graph API. `server.go`: the token, the POST checks, `/api/session`, and no project needed.
  - `static/graph.js` and the Memory tab, plus `post` and tab routing in `app.js`.
- **Tests:**
  - brain: confirm refused from an inactive checkpoint, secrets redacted, forget dropping suggestions, preview equal to context on the active path.
  - extract: only grounded decisions kept, invented rejected options dropped, no model means `ErrNoModel`.
  - web: no token, a wrong token, a foreign Origin and a form POST are all refused. The A → B → C example: Continue from B, then a chat writes D, all through the API.
    - The seed has B but not C. Edit changes the fingerprint, a stale add is refused, and Forget with an outdated list is refused.
    - Forget revokes the chat key, and Forget graph needs the name.
- **Checked in headless Chrome** (scratch `ALOG_HOME`, the real binary, light and dark):
  - the spaces list, the branched tree, an inactive node's preview, Continue (the head moved and the link was ready), Make active, Confirm, Edit, and the two-step Forget.
  - **Real qwen3:8b on "Seat pricing"** found 2 sensible decisions with their sentences.
  - After forgetting 5 nodes, no text from them was left on disk, and the chat key and suggestion files were gone. The console was clean.
  - In this repo, the timeline was unchanged and both tabs showed.

### 2026-12-03: Step 12 (code as a graph) ✅ done and verified
- **New and changed code:**
  - `internal/shadow/rewrite.go`: `Drop` (re-parent the main line, rebase step chains, delete refs, rebuild notes with hashes updated) and `Purge` (reflog expire, gc).
  - `internal/engine/graph.go`: turns linked as code nodes, `CheckSession`, `moveHeadTo` (on rewind), `ActivateNode`, `ForgetNodes`, `ForgetGraph`, and `purge` (ownership walk, events, sessions, index).
  - `internal/brain/code.go`: `AddCode` (adds off the head for sessions that are behind), `NodeBySnapshot`, `CodeNodes`, `RemapSnapshots`, `ErrHasCode`, and `ForgetCode` / `ForgetGraphCode`.
  - `brain.CodeSeed` and `NewCodeURL`, the `guard` setting, the session's `graph` / `node`, and `Store.ReplaceEvents`.
  - CLI: the prompt guard in `alog hook claude-code`. `node use`, `open` and `graph forget` / `node forget` handle code nodes. `rewind` reports the head. `open --code`.
  - Web: restore plans, `restore: true`, Claude Code links, and forget through the engine.
- **Tests:**
  - shadow: drop and purge leave no trace of the forgotten file or prompt in any object, keep D's tree identical, notes follow their commits, and a kept step chain is rebased.
  - engine: the A → B → C example in code, with rewind to B, s1 behind, s2 writing D from B, s1 without the guard writing E on its own branch, and Make active C restoring its file.
    - Forget is refused while the files are on C. After going back to D, forget C clears objects, notes, events, the session's last turn and the index, D still resolves, and s1 stays blocked and out of the graph.
  - engine: extraction finishing after a forget saves on the right turn, or nothing.
  - cmd: the guard's block JSON (with a seed of A only, and the right folder), new sessions never blocked, and warn mode.
  - web: restore needs confirmation, Continue gives a `claude://code/new` link without B's content, forget through the engine, and forgetting the branch on disk gets 409.
- **End to end with the real binary** in a scratch git repo, with Claude-Code-shaped hook payloads:
  - three turns, then `alog rewind 2`: the head moved and the tree showed the inactive turn.
  - The old session's next prompt got the block JSON (and wasn't recorded), and a new session branched from turn 2.
  - In headless Chrome: the code node page, the restore confirmation listing `revert store.go`, and forget through the UI.
  - Afterwards the Redis file was in 0 shadow objects and the kept turn's file in 1. The cookies node now points at its rewritten snapshot.

---

## Known limits / open issues
- Two agents editing the same folder at once can't be told apart with per-turn snapshots. Per-tool snapshots will fix this.
- Effects are flagged by command patterns: a custom deploy script or an unusual CLI isn't caught, and a flagged command may have failed (the flag doesn't check the result).
- `alog rewind` restores files only. Databases, remotes and deploys stay as they are (it warns about the flagged ones). A rewind under `--force` while an agent works will confuse that agent's next snapshot.
- `alog fork` in a git project adds a worktree to the user's repo (`git worktree remove` to clean up). If the old commit was garbage-collected, it falls back to a plain copy.
- Secret redaction is pattern-based: unusual secret formats get through, and code that names a variable `token` or `password` can be over-redacted in the event log (the snapshot keeps the real file). Files with secrets that aren't gitignored (e.g. a committed `.env`) are still snapshotted as they are.
- Extraction quality depends on the agent explaining itself. A turn that only narrates ("Now the views…") gives few or no decisions. `qwen3:8b` sometimes picks a nearby sentence as evidence, or calls a strong suggestion a choice.
- Extraction reads the agent's words from the Claude Code transcript, or from `agent_message` events (Cursor). Agents under `alog run` give no text, so only MCP-logged decisions appear for them.
- `alog run` can't tell an agent's edits from yours made at the same time, and it captures no prompts. A turn boundary is a guess from quiet periods, so a slow agent may be split into several turns (raise `--quiet`).
- The Cursor adapter was built from the docs and tested with simulated payloads, not yet in a live Cursor session.
- MCP decisions join the most recently active open turn. With two agents active at once in one project, a decision can land on the wrong one, unless the agent runs under `alog run` (`ALOG_SESSION`).
- Each background extraction is a separate process. Many quick turns in a row queue up in Ollama, and each holds the model for ~40 s with thinking on.
- File locking is Unix only; Windows is a TODO.
- Nested git repos inside a project are stored as gitlinks, not their contents.
- Go module path is a placeholder `alog`; rename it when publishing.
- `alog install` rewrites the settings JSON with keys sorted alphabetically (Go maps), so the user's key order isn't preserved. Content is preserved.
- Subagent tool calls (Claude Code `Task`) are counted in the parent turn; they aren't recorded as separate steps yet.
- Hooks must be reinstalled (or `go install` re-run) if the alog binary moves.
- `~/go/bin` isn't on PATH on this machine, so run alog as `~/go/bin/alog` or add `export PATH="$HOME/go/bin:$PATH"` to `~/.zshrc`. The hooks use the absolute path, so they work either way.
- Edits the agent makes outside the project (e.g. `~/.claude/CLAUDE.md`) aren't snapshotted. The tool call is still recorded as a step.
- `alog why` follows lines within a file but not across renames or moves (no `git blame -C` yet).
- Resolving references and `why <file>` still read git on every call; only search and the web timeline use the index. Fine for now, and easy to move onto the index if histories get large.
- Search is substring matching with simple weights: no stemming, typo tolerance or relevance model. SQLite FTS would add those if needed.
- Claude Code reports background-task and subagent notifications (`<task-notification>`, `<agent-message …>`) as prompts, so they show as turns with that text as the prompt. They're real turns (the agent acted on them), but they could be labelled better.
- The timeline in the web view is read-only on purpose: no rewind or fork buttons. Restoring happens in the CLI or the editor extension, which both confirm (the extension twice). Only the Memory tab writes.
- "Look for decisions" holds the request open while the model runs (up to the extract timeout, ~1 min with thinking on). Background suggestions after an MCP checkpoint are lost if Claude Desktop quits mid-run.
- The page can't tell whether Claude Desktop actually opened the `claude://` link. The head has already moved by then, which is the point of Continue.
- `claude://code/new?q=…&folder=…` comes from the support article, not tried in a live Claude Code (not installed on this Mac). Running `claude` in the folder works as a fallback, since new sessions start at the head.
- Forget can't reach content outside alog: Claude Code's transcripts, the agent's memory, or files the agent copied elsewhere. If a file from a forgotten branch was copied by hand into the active branch, it stays (it's part of the kept snapshots).
- Forgetting rewrites every later snapshot's hash. Old hashes in notes you copied elsewhere, the editor extension's open views, or a fork's baseline (`forked from …@hash`) stop resolving.
- Cursor and `alog run` have no prompt guard: their turns after a rewind go on their own inactive branch, but the agent itself isn't stopped.
- With two sessions working at once on the same graph, each turn goes under the head at the time, so their turns interleave in one line (same limit as the shared folder).
- The extension was tested against a mocked VS Code API, not yet in a live window. Each tracked workspace folder starts one `alog web` process while the window is open.
- The line annotation runs `alog why` (one `git blame` of a line) per cursor move after 250 ms, cached per document version. Fine for normal files, but it may lag on huge files.

---

## Next steps (roadmap)
1. ✅ Core: event format, hidden repo, per-turn commits, notes, `init` / `event` / `log`
2. ✅ Claude Code adapter (`alog hook` / `install` / `uninstall`), the project's git branch and `HEAD` recorded on each turn, alog used on this repo itself
3. ✅ `alog show <turn>`, `alog why <file>:<line>`
4. ✅ Decision extraction (model plus a no-model fallback), hiding secrets
5. ✅ `alog run -- <cmd>` universal wrapper, Cursor adapter, MCP `log_decision` server
6. ✅ `rewind` / `fork`, flags for irreversible actions, the `snapshot = "step"` setting
7. ✅ Search index (JSON, not SQLite) with `alog search`, and the `alog web` timeline
8. ✅ Editor extension (VS Code / Cursor): line annotation with prompt, session and decisions, localhost links, a Checkpoints view, restore with two confirmations
9. ✅ Graph core: spaces, nodes, head and active path, make active, forget (subtree), context pack and fingerprint, CLI, path-isolation tests
10. ✅ Claude Desktop: MCP `spaces` / `context` / `checkpoint` / `decide` with write guards, `alog install claude-desktop`, `claude://` new-chat links
11. ✅ Graph UI: Memory tab, What it remembers, Continue / Make active / Edit / Forget, token-protected writes, confirm suggested decisions
12. ✅ Code as a graph: rewind branches, inactive code branches, true forget in the shadow repo, Claude Code prompt guard
