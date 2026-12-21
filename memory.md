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

### 2026-12-07: A chat with no key starts its own graph

- **Found in use:** a Claude Desktop Code-tab chat (no folder) had the alog connector and could see all its tools, but made zero calls. The design talk was lost.
  - The instructions assumed a graph already existed. The only line for a keyless chat was the passive "To start a new idea, call new_graph".
- **Decision: create silently.** When a keyless chat turns into real thinking (designing, planning, weighing options), Claude calls `spaces`, then `new_graph` in the fitting space (or a new one), then `checkpoint`. It doesn't ask first or announce it.
  - Rejected: asking once before creating. Chosen by the user so saving never depends on remembering to ask.
  - Guard against clutter: not for quick questions, lookups or one-off tasks, and never for a chat that already has a key.
- Only the MCP instructions and the `new_graph` description changed. The tools themselves didn't need to.

### 2026-12-07: Every flow saves (Code sessions anywhere, repos with no graph, chat mode)

- **Found in use:** after the instruction change and a Desktop restart, chat mode still made zero alog calls. Desktop's log shows alog connected and its 7 tools announced, and no `tools/call` ever.
  - So anything that waits for the model to decide to call alog is unreliable. Hooks are the only path the model can't skip, and only Claude Code has them.
- **Claude Code outside an alog project now saves to the memory graph** (`internal/capture`). Before, the hook dropped these events (`ErrNotInitialized`).
  - One graph per session, in a space named after the folder. Sessions with no folder (Desktop's scratch workspaces) go to the "Claude Code" space.
  - The graph is named after the first real prompt. A clash gets " (2)".
  - A checkpoint per turn: title from the prompt, summary "Asked: …" plus the reply (4000 chars max, redacted like every node).
  - A session gets a graph only once a reply reaches 400 characters, so quick questions stay out. After that, every turn is saved.
  - The session holds a normal chat key, so continuing from another node or forgetting the graph stops it saving. It never writes into the new branch.
  - The local model suggests decisions after each checkpoint, in a detached `alog capture-suggest` process. Problems go to `~/.alog/errors.log`.
  - Notifications (`<task-notification>`, `<agent-message …>`) and local commands aren't treated as prompts.
- **A project with no graph gets one on its first turn**, named after the project. Before, turns of an `alog init` project never reached the Memory tab until someone ran `alog graph new`.
  - If graphs exist but none is in use, nothing is started: that state comes from the user forgetting the current graph.
- **The MCP instructions now depend on the client.** `claude-code` (its real `clientInfo.name`, checked in the binary) is told the hooks save the session and not to call `new_graph`, `checkpoint` or `decide` unless asked. Other clients keep "start a graph yourself without asking".
  - Rejected: one set of instructions for everyone. In Claude Code, the model and the hooks would each make a graph for the same session.
- **Chat mode has no hooks, so it stays instruction-driven.** The reliable lever there is Desktop's personal preferences, which the model sees in every chat.
- **Desktop's Code tab puts a `<system-reminder>` block before the first prompt.** Capture strips those blocks (`CleanPrompt`). The first captured graph was titled `<system-reminder>` until this fix.
- **Decisions found by the local model are added automatically** (`brainmcp.AutoDecide`, used by MCP checkpoints and capture). The conversation already settled them, so asking the user again was a pointless step (user's call, 2026-12-07).
  - `"confirm": true` in the extract settings brings back the waiting suggestions. The Memory tab's "Look for decisions" button still shows suggestions for review, since the user starts it.
  - Repo code graphs stay one code node per user turn, with no decision nodes (user's call, 2026-12-07). A turn's decisions stay on its snapshot (Timeline, `alog show`), so every node in a code graph is a point the files can be rewound to.
  - Model quality (`qwen3:8b`) is accepted as is. A bad decision can be forgotten in the Memory tab.
- **Bug fixed: confirming a decision left the chat behind.** `ConfirmSuggestion` added the node at the head without moving the chat's tip, so the chat's next save failed with "behind". Chats at the old head now move to the new decision.
- Install: `alog install claude-code --global`.

### 2026-12-07: Capture distills each turn (no copies), and tracks who decided

- **Found in use:** capture copied "Asked: <prompt>" plus the reply into one node, titled with the prompt. The checkpoint prompt then read that copy, cut at 4000 chars, so later sections (error handling) never reached the model. It also asks for decisions "the PERSON made", which fits a brainstorm, not an agent's recommendations.
- **Now: the hook only queues the turn, and a background worker (`alog capture-work`) distills it** with qwen3:8b (`extract.Distill`, `internal/extract/distill.go`). The model reads the prompt, the full reply (up to 24k chars) and readable reasoning. Nothing of the reply is stored.
  - Output: graph name, a 3-7 word heading, a 2-3 sentence summary, open questions, and up to 8 decisions, one per topic. Each decision has topic, choice, why, rejected ("option: reason"), who (user or agent) and the source sentence.
  - Each decision becomes its own decision node titled "Topic: choice", chained after the checkpoint.
  - Without a model: a heading from the prompt and the reply's first paragraph as the summary. No made-up decisions.
- **Who decided** (`Choice.By`, user or agent, user's call): "user" only when the source sentence is in the person's message (checked in code, not trusted from the model). The model also gets the open agent proposals and says which ones the person accepted ("ok, go with that"). An accepted proposal becomes a user decision that revises the agent's. A new decision on the same topic revises the old one. An agent decision never overrules a user decision.
- **Reasoning:** Claude Code mostly keeps only a signature for thinking (370 of 3,283 recent blocks had text, and the Postgres session's was empty). So reasoning is read when present, but the reply is the main source.
- **Reasoning is off for distilling.** With it on, qwen3:8b looped on the real Postgres reply and never answered (4 and 10 minute timeouts), and the 50 s success earlier was luck. Without it, a turn takes 20-30 s.
  - The schema is written out by hand so fields come in the order evidence → why → choice. Go's map sorted "why" last, and the model then left it empty almost every time.
  - Distill gets at least 10 minutes, since other alog runs may be using Ollama, which answers one request at a time.
- **The web view shows who decided** (a "you decided" or "agent proposed" badge), "replaced" on revised decisions, and why / rejected / the source sentence when a node is clicked. Decision rows are indented under their checkpoint. Context packs say "Decided by the user" or "Proposed by the assistant, not yet confirmed".
- `alog capture-import <transcript.jsonl> [--cwd D]` rebuilds a past Claude Code session the same way. It was used to rebuild the Postgres graph.
- **Fixes after the first real session (SaaS strategy, Code tab):**
  - Who decided now follows only where the source sentence is (the person's message or the assistant's text). qwen3:8b had labelled the user's own stated direction as "agent".
  - The prompt asks for every choice the person states first (even tentative ones), then the assistant's, with at most one per topic from each side.
  - The agent's different choice on a topic the person decided is kept beside it as a proposal, not dropped. The person's new choice replaces their own earlier one, or the agent's proposal if they had none.
  - Capture checks repeats by topic and exact choice, not with `DecideAs`. Its word overlap took "Config format: TOML" for a repeat of "Config format: YAML".
  - `<pasted_content>` wrappers are stripped from prompts.
  - A "why" that narrates ("The user's stated…") is dropped in code.
- **Accepting a proposal marks it in place** (`Choice.ProposedBy` = agent, `By` = user, `Accepted` = the person's sentence). No new node, so nothing shows as "replaced" and topics don't appear twice. Found in use: qwen claimed the user accepted all 4 proposals, including Geography, which they never mentioned. Each acceptance copied the proposal into a new node, and the user's own new choices were stacked on top.
  - An acceptance counts only if qwen quotes a sentence from the person's message that shares a meaningful word with that proposal. A choice the person states on the same topic in the same message wins over accepting.
- **More code-side guards on qwen's answer:** a choice with a number not in the conversation is dropped ("$14,400/year" for "$144/year"). A choice must share a word with its quoted sentence, or it can't be credited to the person. A reason on the person's choice must share words with their message, or it's emptied.
- **Known limit:** qwen3:8b misses choices (in the SaaS turn 2 it missed "freelancer-focused" and the restated pricing) and misattributes some (the user's stack came out as "agent proposed" because its sentence didn't match). The guards stop wrong claims but can't add missing ones. qwen3:8b's reasons are often weak or invented, and choices are sometimes vague. The machine has 48 GB RAM, so a bigger model (qwen3:14b, qwen3:30b-a3b) is an option.
- Desktop chat checkpoints (MCP) still use the old checkpoint prompt with no "who". They have no reply to read, only Claude's checkpoint text. A project-local copy of the same hooks is then redundant and should be removed (`alog uninstall claude-code` in that project), so turns aren't recorded twice.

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

### 2026-12-04: Delete a space from the web view ✅
- **Why:** deleting a space's graphs left the space behind, empty. `new_graph` creates a space whenever Claude names a new one, so test chats leave empty spaces, and only the CLI could delete them (`alog space forget`).
- **The change:**
  - Each space header in the Memory tab has a ⋯ menu with "Delete space…". You confirm by typing the space's name. It calls `POST /api/space/{space}/forget`, with the same token, Origin and body checks as the other writes.
  - The graph menu now uses the same `rowMenu` helper.
- **Decided:** this repo's own space is only deleted once it has no graphs (409 otherwise). Each graph's code snapshots must be forgotten through the shadow repo, with its own refusals. Removing the folder would leave the snapshots behind.
- **Tests:** `internal/web/space_test.go` covers the token, a wrong name, deleting with a graph and a chat key, an empty space, a path in the ref, and the repo space refused until its graph is gone. A headless Chrome run deleted both spaces with a clean console.
- **Possible next:** have `new_graph` reuse an existing space when one fits (call `spaces` first), so chats stop making new ones.

### 2026-12-04: Decision capture without redundant nodes ✅
- **Why the "Scheduling SaaS" test made 10 nodes (12 with 2 confirmed suggestions):**
  - The v2 decisions restated v1 with no link to them, and the after-pivot checkpoint repeated all four.
  - Suggestions then promoted the project's framing sentence and a sentence *about* revisions, and both were confirmed.
- **Decided:**
  - **`decide` skips repeats** of a current decision on the chat's path. It returns "Already recorded as nX", which is not an error, so MCP clients keep working.
  - **`decide` takes `revises`** (an earlier decision's id), stored as an optional `revises` field on the new node.
    - It's validated: a current decision on the chat's path.
    - The context marks "Replaced by #N" and "Revises #M". The fingerprint doesn't cover `revises`, so no fingerprint changed.
  - **"Current"** means not revised by a later decision on the path. Repeats and suggestions are compared only against current decisions, so going back to an old choice isn't blocked.
  - **No automatic revision detection.** Without `revises`, a changed decision is recorded as new, the same as before. Telling "pricing changed" from "a second pricing decision" needs the agent, so the tool description asks for `revises`.
  - **The local model isn't asked after a checkpoint** when the chat recorded decisions since its previous checkpoint. "Look for decisions" in the web view still works.
  - **The model prompt** treats project framing, goals, the process and sentences about earlier decisions as "other".
  - **Suggestions are not compared against checkpoints**, although the request asked for it. Checkpoints hold proposals and questions, so a later real decision would be hidden. Only decisions are compared.
  - Tool descriptions and server instructions now say when to decide, when not to, and how to revise.
- **Not changed:** existing nodes (no merging or deleting), the web view's buttons, `alog node add`, and code nodes.
- **Tests:** `internal/brainmcp/capture_test.go`, through the MCP tools. It covers a repeat, discussing without changing, a new decision (and $59 vs $49), revising (history, context marks, invalid targets, going back to v1), brainstorming, and a checkpoint that sums up decisions. It passes 5 runs under the race detector.

### 2026-12-03: Memory quality fixes from the "SaaS from scratch" audit ✅
- **The audit** (read-only, of the Desktop test graph):
  - The 10 nodes are not accidental duplicates: 4 decisions, 4 revisions or replacements, and 2 checkpoints.
  - Problems found: the context presented replaced decisions as current, and the 6 waiting suggestions were repeats or broken.
- **The context header** now says that later decisions override earlier ones they explicitly replace or change, and that the rest still hold. The fingerprint is computed from the nodes only, so it didn't change (the real graph's is still `4f90bcf54befc021`).
- **Suggestions:**
  - The checkpoint title is no longer given to the model as a sentence.
  - The sentence splitter doesn't split after incl., e.g., i.e., vs., cf., approx., esp. or w.r.t. "etc." only joins when the text goes on in lowercase or with a number.
  - `Space.Suggest` drops a suggestion that repeats a decision on the path. It counts as a repeat when two thirds of its words, and every number and negation in it, are in one decision's title and choice.
- **Decided to err towards keeping:** a repeat left in costs a click on Dismiss, but a dropped decision is lost silently. So:
  - Rejected options aren't compared, so a suggestion that brings one back is kept.
  - The pricing sentence "…no free tier" is still suggested, because the decision says "Replace freemium" (no matching negation).
- **Not done yet, on purpose:** a `replaces` relation between decisions. The user wants to test the simpler fixes first.
- The 6 old suggestions in the real graph are left as they are. "Look for decisions" again, or Dismiss, clears them.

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

## 2026-12-07 — Attribution and narration checks (after the 8b vs 30b comparison)

- A decision credited to the person can't carry a concept only the assistant used ("Branded free plan" when they said "the free plan"). Its sentence then goes to acceptance resolution instead.
- The model sees all current decisions, both sides', plus the person's earlier messages, so "keep the proposed stack" can keep the person's own stack, which is confirmed in place with its sentence.
- An acceptance is resolved against every decision its sentence fits. It must use what sets one apart, else it falls to the person's own decision only when the others differ by assistant-only words, else nothing is guessed.
- Paraphrases with no shared word pass only when the model, asked about that one decision alone, says the sentence states it. A broad approval naming several accepts none.
- Narration is a participant doing something in the conversation, or "explicitly", anywhere in the text. Rejected options are checked one by one against the same speaker's rejecting sentences.
- The "is this sentence about the choice" word check stays exact. Stemming made "designers" match "design the config".

## 2026-12-07 — Multi-decision acceptance, causal reasons, record-based summaries

- The model only flags which of the person's sentences accept something. Each sentence is split into parts, and every earlier decision is checked against each part, so one sentence can accept several decisions, each citing it. An ambiguous part accepts nothing without cancelling the clear ones.
- A part that keeps something can't accept a decision that removes or defers the same thing, and the reverse ("retain the portal" vs "cut the portal").
- A reason needs explicit causal wording ("because", "since", "so that", "which is why"…) in the speaker's own sentence about the decision. It is stored in the source's own words. Adjacent sentences and shared vocabulary give no reason.
- The turn summary is built from validated records ("Pricing — $15/month (you confirmed).") plus up to two neutral sentences of the model's summary that touch no decision subject and narrate nothing.
- Restating the same choice while accepting it is a confirmation. Only a different stated choice blocks the acceptance.

## 2026-12-07 — Memory tab draws the graph

- The Memory tab has a Split · Full · List switch, remembered in the browser (alog.gview). Split draws the graph left to right with details beside it. Full draws it top-down across the page with details floating in it. List is the old indented list.
- The graph is cards and arrows (internal/web/static/gcanvas.js, plain SVG and HTML, no library). Inactive branches are dashed and faded, the head has a green ring.
- Cards drag, the background pans, pinch or Cmd-scroll zooms. Dragged positions are kept per graph and layout in localStorage only, never in the graph files. The tidy button resets them.
- Node details now say which node they follow, with a link.
- Designed through a preview mock (.preview-first/memory-graph, v1 and v2).

## 2026-12-08 — Same-meaning restatements confirm, summaries follow what was saved

- extract.SameDecision treats two decisions as the same when their numbers match exactly and every differing word is a topic word ("$15/month, $144/year" = "$15/month or $144/year", "Free plan limit: 2 clients" = "Free plan: Free plan for up to 2 clients"). A differing number or choice word is a genuine change.
- A person's restatement confirms the original node in place (or accepts it, if the agent proposed it), keeping the original wording and sentence and recording the new one. An agent restatement adds nothing.
- Capture plans every record's outcome (add, replace, confirm, accept, skip) before writing, then writes the checkpoint summary from those outcomes. New and changed decisions come first, then confirmations.

## 2026-12-08 — Named branches approved (design only, in DESIGN.md)

- Direction approved: named branch records over the existing parent tree, built in three phases (records and lifecycle, then parallel writes, then comparison).
- User decisions: selection records metadata with an optional reason and never creates a Direction decision. Chats stay isolated to their branch unless they opt in. No automatic merge, copies keep provenance.
- Key design choices: confirmations become facts anchored on the turn's node and apply only to paths containing it. All branch metadata lives in branches.json because older binaries drop unknown fields when they rewrite graph.json, chats.json or node files. A branch_seq in graph.json detects older-binary changes, which go to needs-review and are never auto-reconciled.

## 2026-12-08 — Branches phase 1 built (not installed)

- internal/brain/branches.go: branch records in branches.json (seq, head, prev_head, pending chat move, branches, confirmations, copies), graph.json branch_seq, <space>/format = 2.
- Graphs without records behave exactly as before. Branches are worked out on read and records are written only by alog branch commands.
- Confirmations are anchored on the turn's checkpoint and applied in Path. Capture no longer edits decision files.
- Needs-review: head first (keep-branches parks the other line, adopt-head selects graph.json's line), then missing tips (repoint or drop). No resolution deletes nodes.
- Phase 3 (comparison) not started.

## 2026-12-08 — Branches phase 2 built (not installed)

- User decisions: branch_from stays as it was (switch direction, the old chat stops). A separate explore creates a parallel live branch from any node and keeps the selection. Branch id is authoritative for chat-bound operations, tips are a fallback for legacy chats only, and ambiguity is refused.
- Chat bindings (key → branch id) and retired keys live in branches.json, because older binaries rewrite chats.json. A bound chat writes at its branch's tip, and only a selected branch moves the head.
- Unbound chats keep the old rule (they write only at the selected tip). Graphs without records are unchanged.
- Continue here, Make active and branch_from retire the chats of the line they leave. Select doesn't touch chats.
- Code sessions store their branch id in the session record. Turns extend that branch even when it is parked or abandoned, without changing its status. The prompt guard still requires the head's line, because the files on disk are the head's.
- No MCP tool lists branches, because branch names are other lines' node titles (isolation until phase 3).

## 2026-12-09 — Explore opens Claude Code for captured graphs

- Found in the live test: a Code-tab session opened from Explore saved its checkpoint on the explored branch through MCP, and the capture hook saved the same turn again in a new graph ("Freelancer SaaS product (5)").
- User decisions: Explore on a graph captured from Claude Code opens a Claude Code session, tracked on the explored branch of the same graph. Desktop-made graphs still open a Desktop chat. The duplicate graph must never be created.
- The capture hook adopts a known chat key from a session's first prompt. A turn where Claude saved with alog's checkpoint, decide or new_graph tools isn't captured again.
- The Code link uses the session's folder when it still exists, else no folder (scratch workspaces are deleted with their session). Whether Claude Desktop accepts claude://code/new with no folder is unverified.

## 2026-12-09 — Manual decision points: plan approved, phase 1 built

- Approved plan (feature/manual-checkpoints): auto and manual modes, point nodes holding the full decision snapshot, alog-owned delta merge and placement (additions → child, changes → superseding sibling), deterministic drift, Git feature branches kept apart from graph branches.
- User answers: points live in a separate decision graph in projects. On drift the current chat moves to the new branch automatically and is told, with no second confirmation. A SessionStart hook gives Claude Code sessions their folder's decision-graph key. Code snapshots continue in manual mode. Old "heuristic" configs load as auto with a one-time warning. Drift = a foundation decision changed, or at least half the decisions (and at least 3) changed. AutoDecide removal accepted. Git feature branches carry uncommitted changes.
- Phase 1 done: `mode` in ~/.alog/config.json (default auto, only the home config), `alog mode [auto|manual]` with the restart notice. The setting has no effect yet.
- Removed suggested decisions (brain/suggest.go, brainmcp/suggest.go with AutoDecide, extract/checkpoint.go, web routes and panel, extract.confirm). Shared helpers moved to brain/decisions.go. Forget deletes a leftover suggestions.json.
- Removed the heuristic extractor. Sentence splitting moved to extract/sentences.go. auto without a model now returns ErrNoModel and the turn stays unextracted (background runs don't log it).
- Auto-mode change beyond the approved removals: none. Capture never used suggestions.

## 2026-12-09 — Manual decision points: phase 2 (point core) built

- brain/points.go: `point` nodes (schema 1, decisions with stable d… ids and a foundation flag, open questions with q… ids, supersedes) and `SavePoint(gid, key, PointDelta)`.
- Placement is alog's: no change → nothing written; first point; additions or question changes → child; any decision modified or removed → superseding sibling (a new root when the first point changes).
- Writes reuse the branch machinery: `moveTo` (addOn now calls it) moves a tip down or sideways with the same pending-chat recovery. Format 3 is marked only when a point is written (markFormat takes the version).
- Retry rule: a stale base is refused unless the delta changes nothing against the current point (then "unchanged"), so a repeated save never makes a second point.
- Question-only changes make a child, never a replacement (they are progress, not changed decisions). Title or summary changes alone don't make a point.
- Known gap: a save stopped right after the node file is written leaves that point orphaned (on no branch). The retry writes a fresh one. Same as any interrupted write today.

## 2026-12-09 — Manual decision points: phase 3 (drift) built

- `DetectDrift`: a foundation decision modified or removed, or ≥ half of the decisions and ≥ 3 modified or removed (DriftMinChanged).
- `PointDelta.Intent`: continue (default, alog decides), replace (sibling on this branch even on drift), alternative (always a new branch).
- On drift alog starts a live branch at the current point's parent (history via "drift" or "alternative"), writes the point, binds the chat, one commit. Nothing else moves. No second confirmation (user adjustment A).
- moveTo's pending chats now take an explicit From, so a chat can move from its old tip on another branch.
- Branch name: the asked name, else "Topic: choice" of the changed foundation decision.

## 2026-12-09 — Manual decision points: phase 4 (integrations) built

- The phase 1–3 work had been stashed ("manual feat"). It was restored with `git stash apply`, so the stash is still there as a backup.
- MCP: `brainmcp.ToolsFor(home, open, mode)` and `InstructionsForMode(mode)`. In manual mode, checkpoint takes the delta and decide and log_decision are hidden. `cmd/alog/mcp.go` builds the server through `mcpServer(home, root, mode)`.
- Instructions: foundation only for audience and core premise. replace and alternative only on the user's explicit words. Desktop offers in text, Claude Code through AskUserQuestion.
- Hooks: manual mode skips capture and per-turn extraction (`configure` sets OnTurnEnd to nil), and code snapshots continue. SessionStart prints hookSpecificOutput.additionalContext with the key and context (`capture.StartManual`).
- Decision graph: "Decisions" in the home space named after the folder, never in `.alog/brain`. `~/.alog/decision-graphs.json` maps folders to graphs and sessions to keys. Scratch folders get no key.
- E2E tests in `cmd/alog/manual_test.go` drive cmdHook with real hook JSON and the MCP server over JSON-RPC as claude-code and claude-ai.
- Not verified live: the clientInfo name of Desktop's Code tab (assumed claude-code), AskUserQuestion behaviour, and SessionStart additionalContext reaching the model.

## 2026-12-09 — Same-direction catch-up for points

- `CatchUpError`: a bound chat behind its own open branch's latest point gets its tip moved there, with no write besides chats.json and the delta not applied. MCP replies with the latest context, and Claude must resend against it.
- Also covers a chat started on an empty graph (unrecorded graph, or a recorded one with a single branch).
- Never for unbound chats on other lines, parked, abandoned or retired chats, across branches or drift, or when the tip isn't a point.
- Tests: brain/catchup_test.go (child, replacement without bringing back $15 or Stack, empty graph, branch switch, drift, refusals, 6 concurrent sessions) and cmd/alog TestManualTwoSessionsCatchUp end to end.

## 2026-12-09 — Manual decision points: phase 5 (web view) built

- Points get their own rendering in alog web: ◈ cards with counts, a dashed orange "replaced by" arrow and a dotted purple "new direction from" arrow beside the tree edges, replaced points drawn as history.
- New node field `branched_from` (set by SavePoint on drift and alternative), because a drift point's parent is the old point's parent and doesn't say which sibling it left. It's in the fingerprint like `supersedes`.
- The node API's `point` view (internal/web/points.go) diffs each point against its predecessor: supersedes, then branched_from, then the parent point. It gives new, changed (with was) and same decisions, removed decisions, resolved questions, per-decision history along the line, and the drift reason recomputed with DetectDrift.
- Points have no Edit button. Record a decision and Pin a note are hidden at a point head, and the web API refuses them after a point (409), since a non-point tip would hide the point from the next checkpoint.
- The existing graph view, list view and auto-mode nodes are unchanged. Tests in internal/web/points_test.go, plus BranchedFrom assertions in brain/drift_test.go.
- Follow-up after review: several branches ending at one node show as one "⎇ N branches" label (names in the tooltip and in the details pane), a replaced point's own leaf line (implicit or derived, parked or abandoned) gets no branch label and is listed as history, and a new direction's card says which point it departed from.
- Open question for the user: whether an audience (foundation) change should drift by default or only on request.

## 2026-12-10 — Changes merge into a copy of the decision's origin (user's sketch)

- The user drew it: a change to a decision from point 1 makes a copy of 1, under 1, with the change and every later point merged in, giving one checkpoint.
- SavePoint: a modify or remove places the new point under the point where the earliest changed decision was first set (`decisionOrigin`), with `supersedes` = the current point. A decision first set in the current point gives a plain child.
- `derive` skips leaves superseded by a copy, so merges never add branches. The demo's checkpoints now give exactly 3 branches (main, agencies drift, flat price alternative). Extra branches in the user's review came from Make active and Explore clicks in the web view.
- Wording is "merged" / "merged into" / "copy of" in the MCP reply and the web view (badge on every merged point, not only the last).
- Tests: brain TestAChangeMergesEverythingSinceTheOrigin, TestTheDemoHasThreeBranches, TestAChangeOfTheCurrentPointFollowsIt, web TestPointViewOfADeepMerge, plus updated replacement tests.
- Head card style: green left border, full green border when opened.

## 2026-12-10 — No foundation, no drift: branches only on request

- User: "Dont have anything called foundation. If user says keep as an alternative - fine. create new branch." An audience change is just another decision.
- Removed `Foundation` from decisions and the MCP schema, `DetectDrift`, `Drift`, `DriftMinChanged`, and the node field `branched_from`. Every change, however big, is a copy + merge.
- `intent: "alternative"` is the only thing that branches. It now forks at the current point (a child of it, on a new live branch), not at its parent, so no dotted "new direction" line is needed: the fork is a solid edge. `intent: "replace"` from older clients is accepted as a plain change.
- Web: the purple "new direction" arrow, the foundation badge and the drift text are gone. The only dotted arrow left means "merged into".
- Demo now has 2 branches (main, Flat agency price). Tests: brain/alternative_test.go (replaces drift_test.go), TestTheDemoHasTwoBranches, updated web and cmd/alog tests.
- Next, awaiting the user's go: asides (a topic change for learning stays on a side branch) and sibling options (Claude suggests two things, two sibling points).

## 2026-12-10 — Side topics and options beside the line

- User: a topic change to learn something (".NET multi-tenant, then explain vertical slicing") should stay aside, and when Claude suggests two things they should be 2 sibling nodes. Both saved only when the user asks, like everything else.
- Aside: new node kind `aside` (title and summary, no decisions), `intent: "aside"`, a child of the chat's tip. Nothing moves. Immutable, SavePoint only.
- Options: `options` (2 to 6, sent alone) become complete option points (`option: true`, decisions by agent) under the current point. Nothing moves. `pick` moves the chat and its branch onto one (`advance`, split out of `moveTo`), and changes sent with it apply after.
- `derive` skips asides and unpicked options as leaves (`sideNode`), so neither is a branch. The context lists the current point's open options (with ids and what they add or change) and asides.
- Web: dimmed dashed cards, "option", "option · picked" and "side topic" badges, an option status in the point view (open or picked, a branch tip counts as picked). Display choice made by me (user didn't pick): dimmed on the canvas.
- Tests: brain/sides_test.go, web TestOptionAndAsideViews, cmd/alog TestManualAsideAndOptions. A mutation of the derive rule fails both brain tests.

## 2026-12-10 — Phase 6 dropped: alog never touches the project's git repo

- User: "Alog should not do anything to the current git repo." Phase 6 (`alog code branch create|list|switch`, a wrapper around git feature branches) is dropped, and so is the automatic per-git-branch alternative. Phase 7 (docs and full checks) remains.
- Today alog only reads the project repo (`shadow.ProjectHead`: current branch and HEAD). Snapshots live in a separate bare shadow repo.
- Flagged to the user: "Continue here" / "Make active" on a code node can write the project's files back to a snapshot (`shadow.Restore`, after a confirmation). It changes work-tree files, not git refs or commits. User decided to leave it as is.

## 2026-12-10 — Always offer a checkpoint, and no "use alog" anywhere

- User: Claude should always show the options (checkpoint or skip), not "may". In no surface should the user have to say "use alog" or start a graph.
- User's choices: offer when something moved (a decision settled, changed or dropped, options or a proposal, an open question, a side topic), not after every reply. In Claude Code, a clickable AskUserQuestion ("Checkpoint" / "Skip"). Desktop chat has no such tool: a last line "alog: Checkpoint · Skip".
- Claude Code: the UserPromptSubmit hook now adds a one-line reminder in manual mode (`capture.ManualReminder`), since session-start instructions fade.
- No folder (Desktop Code tab scratch, home) and new Desktop chats: user's option b. Nothing is created until the user confirms a checkpoint. Then `checkpoint` with no key and `graph` (a name) starts the graph in the "Chats" space and returns the key (`startUnkeyed`). Claude no longer calls spaces/new_graph for this.
- Desktop chat has no hooks, so the MCP instructions are the only lever. Suggested a backup line in Claude Desktop's personal preferences.
- Tests: updated TestManualClaudeCodeTerminal, TestManualDesktopCodeTab (keyless first checkpoint), TestManualDesktopChat.

## 2026-12-10 — The alog skill ships as a local plugin

- Claude Desktop's Plugins page has no upload, and it doesn't list loose skills in `~/.claude/skills`. It lists Claude Code plugins installed from marketplaces (Taste skill came from the GitHub marketplace Leonxlnx/taste-skill, cached in `~/.claude/plugins/cache`).
- So the skill moved from `skill.md` to `plugin/skills/alog-memory/SKILL.md`, with `plugin/.claude-plugin/plugin.json` and a repo marketplace `.claude-plugin/marketplace.json` (marketplace "alog", plugin "alog"). `claude plugin validate` passes.
- Install: `claude plugin marketplace add <repo>` then `claude plugin install alog@alog`, restart Desktop. Not yet confirmed that Desktop's Chat tab loads it.
- The skill is manual mode: offer "alog: Checkpoint · Skip" in Desktop chat (AskUserQuestion in Claude Code), keyless first checkpoint with `graph`, deltas only.

## 2026-12-11 — Folder graphs are made at the first checkpoint, and the question says alog

- User: running Claude Code in any folder made an empty space and "Decisions" graph (e.g. bind_tools_poc, 0 nodes). Make it only at the first checkpoint.
- SessionStart no longer makes anything. A folder without a graph gets no key, only its folder and session id (`agent-session`). The first confirmed checkpoint sends `folder` and `session`. `capture.FolderKey` makes the graph, issues the key and records it for the session, so a resume keeps it. Later sessions get keys at the start as before.
- User: the Code tab's question should show who asks. AskUserQuestion now uses header "alog" and question "alog: save a checkpoint?" (instructions, per-prompt reminder and skill).
- Checkpoint errors after a keyless start now always carry the new key (`checkpointError`).
- Tests: TestManualFolderGraphAtFirstCheckpoint, `seedFolder` for tests that need a key at the start.

## 2026-12-11 — Web URLs are plain paths

- User: remove the `#` from web URLs (e.g. `/#/g/chats/g7e13f410` is now `/g/chats/g7e13f410`).
- The page routes with the History API (`go`, `popstate`, one click handler for in-page links). The server serves index.html for `/g`, `/g/…`, `/s/…`, `/q/…`, `/why/…` (`pages`), and asset links are absolute.
- Old `#/…` links still work: the page turns them into paths on load. `alog web` prints `/g`, and the VS Code extension opens paths.
- Tests: web TestAppPathsServeThePage, extension tests updated. Checked in headless Chrome on the user's 7070 server.

## 2026-12-11 — A coloured legend, and magenta options

- User: the legend's icons had no colour, and options (blue) looked like the line and decision points. Mocked in `.preview-first/legend-colors` (v2), user chose option B.
- The legend is now three rows (Points, Lines, Branches), each key a small sample in its canvas colour: green head, blue path and points, grey dashed other lines, amber merges, branch pills.
- New theme tokens `--opt` / `--opt-soft` (magenta, light and dark). An open option has a magenta dashed card edge, pill and line to it (`isOpenOption`, `gn-opt`, `line opt`). A picked option keeps a magenta pill but sits on the line normally.
- `/g` in URLs kept for now: the user hasn't decided on renaming it to `/memory`.

## 2026-12-14 — A copy and its original are marked on the canvas

- User: a point that's a copy (a change copied the point where the decision was set and merged the rest) should be evident on the card, like "merged" is, with the original marked too, and no labels or rails. Mocked in `.preview-first/copy-marker` (v1 to v6), user chose D + G.
- The original and its copy share an amber top edge: dashed on the original (`gn-copysrc`), solid on the copy (`gn-copy`). `isCopy` = a point with `supersedes`, `isCopySource` = the copy's parent.
- Selection is a ring outside the card (outline, offset 3px), so the card keeps its own border. Green ring for the selected head, blue for other cards.
- The head's left edge is blue like any point (user disliked green inside green). The head is still marked by its green ◉ dot and branch pill.
- Legend: head (◉), selected head, original → copy, merged added or shortened.
- Follow-up: decision points lost their blue left edge (user: the ◈ icon already marks a point). Only merged points keep a left edge (dashed amber). The legend's "decision point" key is the ◈ icon.
- Arrowheads follow the line: the curve leaves the parent along the layout axis but arrives along the line's real direction (`curve()` in gcanvas.js), so a dragged card's arrow tilts with the line instead of staying square to the card.
- Cards now have one icon, inline at the start of the title, so the second title line and the meta line use the full width (mock `.preview-first/card-gutter`, user chose B). The ● line dot is gone. The icon's colour carries the state: green on the head, blue on the path, grey off it. A point off the path is a hollow ◇.
- Merged points no longer have an amber left edge, because it looked like the copy pair's amber top edges. A merged card gets a faint amber diagonal hatch, and its icon is git's merge glyph (an SVG, `mergeIcon()` in gcanvas.js). Amber edges now mean only "copy".
- Lines can be adjusted. Hover a line to see its handles: drag the middle dot to bend the line (the dot is filled once bent), drag an end dot to move that end to another side of its card (nearest of top, right, bottom, left), and double-click a dot to reset it. The ↺ Tidy button resets lines along with cards. This is kept per graph and layout in localStorage (`alog.gedge.<space>/<graph>.<dir>`), like card positions. Nothing goes into the graph. In the code: `curve`, `bezier`, `port` and `sideAt` in gcanvas.js. A bend moves both control points by 4/3 of the drag, so the curve's middle follows the pointer exactly.
- Every chip on a card (branch tip pills, then point badges like "merged" or "option") now sits in one row on the top-right corner (`.gn-chips`). Before, branch pills were top-left and badges bottom-right.
- The graph view switch is now Split and Full only. List was removed (an empty graph still shows its "Empty" message). Both views draw top to bottom ("TB"), so they share dragged card and line positions. Positions dragged in the old left-to-right split layout are not used.
- The alog-memory skill loads only when needed, not in every chat (user decision). Its description names the chats that should load it: comparisons, weighing a choice, planning, brainstorming, design, a draft shaped over several turns, and alog context or a checkpoint mention. It also names the chats that should not: quick facts, one-off tasks, casual chat, plain code fixes. Desktop Chat has no hooks, so this description is the only trigger. Rebuilt zip: ~/Downloads/alog-memory.zip.
- Desktop Chat offer is now clickable when possible: the skill tells Claude to use its clickable-choices tool (e.g. `ask_user_input`) with "alog: save a checkpoint?" and options Checkpoint / Skip. Only without such a tool does it fall back to the text line "alog: Checkpoint · Skip". Re-upload the zip to apply.
- Desktop Chat test (Dec 16): the description-only trigger missed three discussion chats. "Let's have a chat about…" hit the old "casual chat" exclusion, "I want to go with Pool" (a stated decision) was not a listed trigger, and "S24 or S25?" went straight to web search. The description now drops "casual chat", adds stated decisions, "should I" and "let's have a chat about", and runs "load this before answering". It is still Claude's judgement. The reliable add-on is a conditional personal-preference line (only for decision chats), so it does not load everywhere.
- A changed decision card shows what actually changed (`wasRows` in points.js). The old choice is struck out only if the choice changed. Otherwise it shows the old decider ("was agent proposed"), the old reason ("why was …") or the old topic. New rejected options get "(new)". Found when the phone chat turned Claude's S25 pick into the user's decision and the card read "was ~~Galaxy S25~~".
- When the user takes up the agent's proposal unchanged (same topic and choice, by agent → user), the decision is "accepted", not "changed" (`changeKind` in internal/web/points.go). The card shows only the green "you confirmed" badge (renamed from "you accepted" at the user's request), with no "was agent proposed" row. A new reason or new rejected options still show as "why was …" and "(new)". History lists a new version only when the choice or topic changes, not for a new reason.

## 2026-12-16 — Memory browser by where you worked

- The Memory tab is a browser: three folders (Desktop Chat, Code tab, Terminal), then spaces, then graphs, with a breadcrumb and an Icons/List switch (remembered in `alog.mview`). URLs are `/g`, `/g?in=<surface>` and `/g?in=<surface>&s=<space>`, and graphs stay `/g/<space>/<graph>`. Mocked in `.preview-first/memory-browser` (v4 approved).
- Nodes now record `surface` ("terminal" or "code-tab") from `CLAUDE_CODE_ENTRYPOINT` (`cli` is the terminal, anything else the Code tab), via `brain.EnvSurface()` in brainmcp and capture. `source` is unchanged, because chats are matched on it. Older Claude Code nodes count as Terminal. Nodes alog wrote itself (web, cli, model) say nothing.
- `/api/spaces` gives each graph `surfaces` and `updated`, and each space `surfaces` and `folder` (from the folder index, `capture.FolderSpaces`). A graph with no telling nodes is the Terminal's in a folder or repo space, and Desktop Chat's otherwise. A space shows in every folder its graphs belong to.
- Icons: a folder with the source's symbol centred on its front face, and the three-dot graph icon with a centred middle node (user rejected the tiny-canvas icon). They're built with createElementNS, because graph.js must never inject HTML (a test checks this).
- Not verified yet: whether Claude Code passes CLAUDE_CODE_ENTRYPOINT to MCP servers. If it doesn't, Code tab checkpoints show under Terminal.
- Timeline tab: same idea (source → project → sessions → turns) is mocked but deferred. The user wants to refine sessions vs chats first.

## 2026-12-17 — Timeline browser, every repo's timeline

- The Timeline tab opens `/t`, with the same folders as Memory. Desktop Chat is dimmed ("no turn timeline"). Code tab and Terminal list projects with sessions and turns. Projects are filed under Terminal for now, because turns don't record a surface yet.
- `GET /api/projects` lists this server's project plus every folder in the decision-graph index that has an `.alog` timeline. Timeline APIs (`log`, `show`, `patch`, `search`, `why`) take `?p=<root>`, but only a root from that list, never any other path (tested). The client keeps `?p=` on every timeline link and call (`withP` in app.js).
- A project's turn list has the breadcrumb Timeline › Terminal › project. Sessions vs chats inside a project is still unrefined (deferred by the user).
- The Code tab icon's brackets are centred in its window. Tiles no longer have a tooltip repeating their name.
- 2026-12-17: Timeline has a sessions level, per the user. Project → sessions (each named by its first prompt, with "N turns · ago", newest first, plus an "All turns" tile) → that session's turns. URLs are `/t?in=terminal&p=<root>` for the sessions and `/?sn=<session>` (plus `&p=` for another repo) for one session's turns. `withP` keeps `sn` on page links but not API calls. Sessions are grouped client-side from `/api/log`.
- 2026-12-17: Web paths renamed, per the user. `/timeline` (was `/t`) and `/memory`, `/memory?in=…&s=…`, `/memory/<space>/<graph>[/<node>]` (was `/g…`). Old `/t` and `/g…` links still load: route() rewrites them in place.

## 2026-12-17 — CLI cleanup

- Removed, per the user: `alog run`, `fork`, `extract` (and the background extraction after every turn: engine.OnTurnEnd, SetExtracted), `tree`, `node`, `open`. The web page and chat tools cover the graph commands. Old records with `fork_of` or inferred decisions still display.
- `alog --help` is grouped: Project history, Memory graphs, The web page, Setup, and "Used by other programs" (hook, mcp, event, context, capture-work/import). The user wanted the plumbing listed, not hidden.
- Kept `alog context` as plumbing. A Claude Code session opened from a code node runs it when its context is too long for the link (brain.CodeSeed), and that seed has no chat key for the MCP tool.
- Kept `branch review|resolve` pending the user's call. Nothing else unblocks a graph that needs review (saving is refused, and the web only shows a banner).
- Messages that named removed commands now point to alog web ("Continue here", "Forget").
- 2026-12-17 (cont.): User chose plain checkpoints for auto mode. internal/extract (the Ollama model) is deleted. Auto capture saves one checkpoint per turn: title from the prompt ("Continued from alog" for a seeded chat), summary from the reply's first paragraph. Config's `extract` section is gone (old files with it still load), and so is the deprecation-warning machinery. User kept `branch review|resolve`. `capture-import` is listed as a user command. README and DESIGN (roadmap item 16) are updated.
- 2026-12-17: Timeline hides Desktop Chat, per the user. Desktop chat has no hooks, so alog records no turns from it, only MCP tool saves into Memory. Timeline shows Code tab and Terminal, and an old `/timeline?in=desktop-chat` link falls back to the Timeline home. The side panel says where Desktop chats are and links to Memory.
- 2026-12-17: Canvas layout. A copy point sits one row below the last point it merges (layoutTree's depth = max(parent+1, supersedes+1)), in its own column. Saved card positions still win until Tidy.
- 2026-12-17: The Decisions graph needed review because this session's alog MCP server was an old build. It moved graph.json's head without updating branch records, for six checkpoints. Resolved with `alog branch resolve --adopt-head` (user's choice). Lesson: after installing a new alog, reconnect MCP (`/mcp`) before saving checkpoints, or save through the new binary (`alog mcp` script).
- 2026-12-17: Bug fixed in brain.SavePoint. When plain checkpoints (ideas, from an older build or auto mode) followed a point, the next point started from nothing ("first point"), because it only looked at the tip. Now it carries decisions from the nearest point on the path and attaches after the tip. Either id is accepted as the base (TestAPointAfterPlainCheckpointsCarriesDecisions). The Decisions graph's point nee0d7230 was saved before the fix with only 2 decisions. The user chose to leave it as is.
- 2026-12-17: One Memory folder per repo, per the user. The repo space (code history, in the repo's .alog) and the folder's decision space (~/.alog/spaces/<folder>) show as one folder, via folderGroups in graph.js. Inside are "Code history" (counted in turns) and "Decisions". Each graph keeps its own space in its URL. /api/spaces now gives the repo space its folder. "+ new graph" and the folder's ⋯ menu act on the decision space.
- 2026-12-17: Graph page header reworked (mock .preview-first/graph-page/v1). A breadcrumb Memory › where › folder replaces "← All memory" (where = the folder last browsed, kept in sessionStorage alog.memfrom, if the graph was made there). The legend sits behind a Legend button, a closable panel remembered in localStorage alog.legend (closed by default). Graph actions moved to the header: New chat from the head plus ⋯ (Record a decision, Pin a note, Forget graph). Node actions left the side panel: the user wanted both a bar above the selected card (Continue here, Explore, Make active, copy, ⋯ Edit/Forget) and a ⋯ menu on every card with a hint per action. nodeActions(n) builds them from g.data. A card action on another node selects it first, then runs from showNode (g.after). Repo graphs are titled "Code history" and counted in turns, as in the browser.
- 2026-12-17: Graph header follow-up, per the user. The graph name is on one line with its metadata (count, head) on the line below. The ⋯ buttons on cards, the card bar and the header are always boxed, and hover/open turns them accent (border, soft fill, text). "Forget graph" and the node's "Forget" lost their trailing dots.
- 2026-12-17: Rename graph added, per the user: POST /api/graph/{space}/{graph}/rename {name} (brain Space.Rename refuses blank names and another graph's name). It's in the graph page header ⋯ and the Memory browser's graph ⋯, not for repo (Code history) graphs. Also fixed forgetGraph: its confirm button was named go and shadowed go(), so forgetting from the graph page failed to navigate.
- 2026-12-17: Unselect a card on the graph page: a click on the empty canvas (not a pan) or Esc goes back to the graph overview. Esc is skipped while a menu, the legend, a form or the details panel has focus. Card hover look is in review as .preview-first/graph-page/v3 (grey border on every card always, hover options Lift, Accent border, Soft glow, Tint).
- 2026-12-17: Card hover built, the user's pick A + C from graph-page v3: every card has the --faint border always, hover lifts 2px with a deeper shadow, an accent border and a 4px --accent-soft halo (the head keeps its green ring inside it). No transform while dragging. Recorded as graph-page v4.
- 2026-12-17: The graph overview's Branches heading now counts and names the branches ("1: main", others with their state, e.g. "pricing (parked)") instead of the "each is one direction" hint, per the user.
- 2026-12-17: "◆ alog" in the top bar and the last step of every breadcrumb (graph page, Memory browser, Timeline) use the accent colour, per the user.
- 2026-12-17: Breadcrumb links turn white and bold on hover (not accent, which marks the current step). The repo name next to "◆ alog" in the top bar is gone, per the user. The tab title still uses it.
- 2026-12-18: Memory and Timeline homes rebuilt as option B from .preview-first/home v1 (the user's pick). homePage() in graph.js lays a full-width page (body.home): the places as cards, "Pick up where you left off" with the three newest as big cards (Memory: New chat from head or Start a chat, which opens the graph then runs open via g.then. Code history: Open. Timeline: Open), then "Earlier" rows, and the help folded in "How … works". The details pane is hidden on the home unless a form or message fills it (CSS :has). /api/spaces graphs carry head_title. The Timeline home reads every project's log for its sessions, and sessionsOf keeps each session's latest prompt.
- 2026-12-18: Fixes from the user. The turn list never scrolls sideways (a long effect badge overflowed it, so a trackpad swipe cut the text): .timeline overflow-x hidden and badges end in an ellipsis. The Timeline breadcrumb is sticky (46px) and the day headers stick under it. Home cards' buttons are all plain (only the first was primary). The home's Earlier list scrolls inside max(420px, 50vh).
- 2026-12-18: Breadcrumbs no longer start with "Memory ›" or "Timeline ›" (the top tabs say it), per the user. They start at the place (Terminal, Desktop Chat…). The places' pages (place, folder, project) are full width like the home (body.home), with no welcome in the details pane. spacesWelcome now just closes a form and reloads the page, and showFlash puts its message on the page when no form is open.
- 2026-12-18: The bare address / now opens the Timeline home, per the user. One project's turns moved to /?all (this project) or /?p=… (another), via allTurns() in app.js. The All turns tile and clearing a search use it.
- 2026-12-18: The places' pages (.mb under body.home) use the home's centred 1120px column, so the page doesn't widen when you click into a place.
- 2026-12-18: Homes load lazily, per the user. route() lays out the home (body.home plus a shimmer placeholder, homeSkeleton) before any data comes, so the split never shows while loading. Startup no longer loads the project's whole log up front, route loads it for turn pages only. The Timeline home shows its places at once, reads every project's log side by side (Promise.all) and fills the sessions in after.
- 2026-12-18: Home borders made consistent, per the user. Place cards, pick-up cards and the Earlier list all use var(--line). Places and cards share one hover (accent border plus the soft accent ring).
- 2026-12-18: Timeline rename, per the user. Projects and sessions get a ⋯ menu with Rename on their tiles (Terminal page and a project page). Names are labels only, kept in ~/.alog/names.json (root → name, root → session → name) by POST /api/rename (internal/web/names.go), never in the project. An empty name goes back to the default (folder name, or first prompt). /api/projects and /api/log return the given names (projects also carry folder, /api/log carries sessions). The home, crumbs and tiles all use them. The Memory folder of the same name is a separate space and is not renamed with it.
- 2026-12-18: Breadcrumbs start with a boxed ← (crumbBack in app.js) that goes up one step: session → project → Terminal → Timeline home, and graph → folder → place → Memory home. It is a link, not history.back(). Fix: an open ⋯ menu in List view was painted under the next row (each row's menu wrapper has a transform). .mb-item:has(.gpop:not([hidden])) now lifts the open row (z-index 20).
- 2026-12-18: The homes and places' pages fit the window, per the user. The page doesn't scroll, only its list does: Earlier (.h-grow, fills the space left, min 160px) on a home, and the tile grid or list (min 120px) on a place, folder or project page. "How … works" sits at the bottom. Very short windows still scroll the page as a fallback. The turn list and graph canvas are unchanged.
- 2026-12-18: Breadcrumbs (.mb-crumb, .gcrumb) align their items by centre, not baseline, so the ← box lines up with the text.
- 2026-12-19: A session's turns, built from .preview-first/turns v2 (the user's pick). A session's page (/?sn=…) and All turns (/?all, /?p=…) are full width like the homes (renderSessionPage): turns by day under sticky day headings, only the list scrolls, with a Rows / Cards switch (alog.tview, Rows by default). Opening a turn (/s/…) brings back the split. The list beside it has a "Turns N" header with a ⟨ fold button that folds it into a thin ⟩ Turns rail (body.t-closed, remembered in alog.tfold). The breadcrumb now ends with the session (or All turns): on a turn it links back to the list, and ← goes there too. Search results keep the old list. turnBadges() is shared by both lists. Also fixed: section headings in a turn showed a stray 0 (Steps (4)0) when they had no copy button.
- 2026-12-19: The turn list's fold control is a sidebar icon (a panel with its left side marked), from .preview-first/turns v3 option A (the user's pick). It is borderless at the right end of the "Turns N" header, and the rail shows the same icon. ← in the breadcrumb is the only back button (two boxed arrows read as two backs). The last breadcrumb step now shrinks with an ellipsis (.mb-crumb > :last-child).
- 2026-12-20: The All turns tile icon is redrawn in the chat icon's 52×44 box with the same filled accent style (a stack of list cards), so it lines up with the session tiles in Icons and List views.
- 2026-12-20: Every full-width page loads with a placeholder in its own shape (pageKind): the homes show places and cards, a place's or project's page shows tiles (or list rows, following Icons/List), and a session's page shows its turn rows (or cards). A refresh of the same address keeps the page as it is (timeline.dataset.url). Tile names in the Icons grid reserve two lines, so every tile's name and meta line up even when a name is one line (All turns).
- 2026-12-20: alog ships on npm as alog-memory (the user's pick, as plain alog is taken), the way esbuild does it: one package per platform (alog-memory-<os>-<cpu>, os and cpu set) holds the Go binary, and alog-memory lists them as optional dependencies, with bin/alog.js running the matching one. npm/build.mjs cross-builds 6 targets (CGO off, version from -X main.version) into dist/npm and can publish (platforms first). A v* tag publishes through .github/workflows/npm.yml with NPM_TOKEN. alog install warns when run from npx's cache, since hooks keep the binary's full path. The repo and every package are MIT (LICENSE), per the user.
- 2026-12-21: npm packaging changed to one package, per the user: alog-memory holds all 6 binaries in bin/<os>-<cpu>/ (21 MB packed) and bin/alog.js runs the matching one. The 7 per-platform packages meant 7 publishes and 7 security-key approvals per release. npm/build.mjs builds dist/npm/alog-memory and publishes it once (--otp= passes an authenticator code). The first try left 4 platform packages staged as 0.0.0-stage placeholders, never approved.
- 2026-12-21: feature/manual-checkpoints was merged into main (PR #1), per the user. main is now the manual-checkpoints line, and feature/automatic-extraction keeps the old local-model line. npm alog-memory is built from main as 1.0.0. README fixed for it: npm install in the Claude Code section, alog mcp serves log_decision and the memory-graph tools, the plugin marketplace comes from GitHub (yashu183/alog), and the skill can be uploaded as a zip in Claude Desktop.
