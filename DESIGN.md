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
3. No model available: nothing is inferred, and the turn stays unextracted, so `alog extract` can read it
   once the model is there. The agent's final message is always stored as the summary.

Settings live in `.alog/config.json`:

```json
{"extract": {"provider": "auto", "model": "qwen3:8b", "url": "http://localhost:11434",
             "think": true, "timeout_seconds": 180, "background": true}}
```

`provider`: `auto` (the model if Ollama has it, else nothing), `ollama` or `off`. The keyword heuristic that
`auto` used to fall back to was removed: an old `"provider": "heuristic"` loads as `auto`, with a warning
shown once.

## Modes

`~/.alog/config.json` holds `"mode": "auto" | "manual"` (default `auto`), set with `alog mode auto|manual`.
Only alog's home config sets it.

- **auto:** today's behaviour. Claude checkpoints and decides as it goes, and Claude Code's hooks capture each turn.
- **manual:** nothing is saved until the user asks for a checkpoint. Each checkpoint is a decision point (below).
  - **MCP:** `checkpoint` takes a delta (add, modify, remove, questions, base, intent, branch name) and calls
    `SavePoint`. `decide` isn't offered, and neither is `log_decision` in projects. The mode is read when the
    MCP server starts.
  - **Instructions:** save only on an explicit request. Send `alternative` only on the user's explicit words
    ("keep this as an alternative"), never inferred. Any other change, however big, is just a change. Claude always offers a
    checkpoint at the end of a reply that moved something saveable (a decision, options, an open question, a side
    topic), and never when nothing moved. Desktop chat offers it as the line "alog: Checkpoint · Skip". Claude
    Code offers it with AskUserQuestion (header "alog", question "alog: save a checkpoint?", "Checkpoint" / "Skip"), and saves at once when the user says "checkpoint".
  - **Keyless first checkpoint:** a chat with no key (a new Desktop chat, a Code session with no folder) sends
    its first checkpoint without a key and with `graph` (a short name). alog starts that graph in the "Chats"
    space and returns the chat's key. Nothing is created before the user confirms a checkpoint.
  - **Claude Code hooks:** no turn is captured or distilled. The project's per-turn extraction is off, and its
    code snapshots go on. SessionStart gives the session a chat key on its folder's decision graph and prints
    that graph's context as `additionalContext`. UserPromptSubmit adds a short reminder to offer a checkpoint,
    because instructions read once at the start fade over a long session.
  - **Made at the first checkpoint:** a session start never makes a space or a graph. A folder with no graph
    yet gives the session no key, only its folder and session id. The first checkpoint the user confirms sends
    both (`folder`, `session`), alog makes the folder's graph and records the session's key, so a resume keeps it.
  - **Decision graph:** one per folder (the alog project root, else the folder), named "Decisions", in the
    home space named after the folder. `~/.alog/decision-graphs.json` maps folders to graphs and sessions to
    keys, so a resumed, cleared or compacted session keeps its key, and a new session starts at the selected
    direction. It is never in the project's code space (`.alog/brain`), so git branches, rewinds and code
    turns never touch it. A graph of that name the index doesn't hold is never taken over: the new one is
    "Decisions (2)". A session with no folder (Desktop Code tab scratch folders, the home folder) gets no key,
    and its first confirmed checkpoint starts a graph in "Chats".
- Claude Desktop and Claude Code read alog's instructions only when a session starts, so `alog mode` asks
  for a restart of both after a change.

## Decision points (manual mode)

A **point** (`kind: "point"`, `schema: 1`) is the complete state of the decisions at one checkpoint the user
asked for. One point read on its own says where things stand, so a chat needs no ancestor to know what holds.

```json
{"id": "n…", "parent": "n…", "kind": "point", "schema": 1, "title": "…", "summary": "…",
 "decisions": [{"id": "d…", "topic": "Pricing", "choice": "$29/month", "why": "…", "rejected": ["$15"],
                "by": "user"}],
 "open_questions": [{"id": "q…", "text": "Usage-based trial?"}],
 "supersedes": "n… (optional)", "created": "…"}
```

- **Claude proposes, alog decides.** A checkpoint (`brain.SavePoint`) carries only a delta against the chat's
  current point: decisions to add (no id), modify (by id) or remove (by id), and questions to add, reword or
  resolve. `base` names the point the delta was written against.
- **Merge:** start from the current point, apply the changes, then the explicit removals, then the additions.
  A decision or question the delta doesn't name is kept. Every id must be the current point's, named once, or
  the whole delta is refused. New ids come from alog (`d…`, `q…`). A modified decision keeps its id.
- **Placement**, never chosen by Claude:
  - nothing new (including a decision added again just as it is): no point is written;
  - the chat's first point: under its tip (a root in an empty graph);
  - only additions, or questions added, reworded or resolved: a child of the current point;
  - a decision modified or removed, with or without additions: a **copy** of the point where that decision
    was first set (going back from the current point, the last point that still holds it; the earliest such
    point when several decisions change). The copy is that point's child, holds the change and everything
    saved since (points are complete), and has `supersedes` set to the current point. The current point and
    the points between it and the copied point are **merged** into the copy and stay as history;
  - a change of a decision first set in the current point needs no copy: a child of the current point.
- **Merged points aren't branches.** Working out branches from the tree skips a leaf that a copy supersedes,
  so a merge never adds a branch (`derive`). Graphs whose branches were recorded before keep any such record.
- **Writes** go on the chat's bound branch: its tip moves (to the copy for a merge), and the head only when
  that branch is selected. Parked, abandoned, retired, unbound-and-behind chats are refused as for any write.
  A graph with nodes but no branch records gets its branches recorded first.
- **Stale and retried saves:** a delta whose `base` isn't the current point is refused as stale, unless it
  changes nothing against the current point. Then it's a retry of a save that already happened and reports
  "unchanged". Concurrent saves are serialized by the space lock, so one wins and the rest are stale or unchanged.
- **Catch-up (same direction only):** a chat bound to an open branch whose tip is behind that branch's latest
  point (another session saved first) gets a `CatchUpError`. alog moves only that chat's tip to the latest point
  and writes no node, branch or binding. The delta is not applied, and the MCP reply carries the latest context
  for Claude to work the change out again. Resending the old delta is refused as stale, so a stale session can't
  bring back what a replacement changed or removed. The same applies to a chat that started on an empty graph,
  while the graph has a single line. There is no catch-up for unbound chats on other lines, parked, abandoned
  or retired chats, across branches, or when the latest node isn't a point: those keep their existing errors.
- **Where a point came from:** a copy records `supersedes` (the latest point it merges). Every other point
  came from its parent.
- **Points are never edited** (`Edit` refuses them) and only `SavePoint` writes them. The superseded point stays
  exactly as it was. Writing a point marks the space as format 3, before the node, so an older binary refuses
  the space instead of reading points as ideas.
- **Branches only on request.** alog never starts a branch by itself: a change of any decision (the audience
  too, or most of them at once) is a copy as above. Only `intent: "alternative"` (the user asked to keep this
  as an alternative) starts a new live branch at the current point, saves the new point there as its child and
  binds the chat to it, all in one branches.json write. The original branch, its tip, the selected branch and
  the head are untouched. The branch is named after the first decision changed or added unless a name is
  given. `intent: "replace"` from older clients is a plain change.
- **Beside the line** (also only on the user's request), neither ever a branch (`derive` skips them as leaves):
  - **Aside** (`kind: "aside"`, `intent: "aside"`): a side topic that isn't a decision here, e.g. "explain
    vertical slicing" in a chat deciding a multi-tenant architecture. A title and a summary, no decisions, a
    child of the chat's tip. Nothing moves: chat, branch and head stay. Never edited, only SavePoint writes one.
  - **Options** (`options`, 2 to `MaxOptions`, sent alone): what Claude laid out. Each is a complete point
    (`option: true`), the current point merged with that option's changes, as Claude's proposal (`by: "agent"`
    unless set), a child of the current point. Nothing moves. All are checked before any is written.
  - **Pick** (`pick`: an option at the current point): the chat and its branch (and the head when selected)
    move onto it in one write (`advance`). Changes sent with the pick then apply after it as usual. The options
    not picked stay beside the line.
  - The context lists, under the current point, its options not picked yet (with ids and what each adds or
    changes) and its asides. The web view draws both dimmed and dashed, with "option", "option · picked" and
    "side topic" badges.
- **Context** shows the latest point on the path in full, with the ids a checkpoint names. Earlier points say
  their decisions are carried into it. The fingerprint covers point content, and paths without points keep
  their fingerprints.

## Hiding secrets

Every event payload is redacted before it is written: API keys and tokens (AWS, GitHub, `sk-…`, Slack,
Google, Stripe, JWT, Bearer), private key blocks, passwords in URLs, and `password=` / `api_key:` style
assignments. Replacements keep JSON valid. Notes and commit messages are built from redacted events, and
text sent to the model is redacted too. Snapshots hold the files as they are, so keep secret files gitignored.

## Memory graph: the agent's brain (stages 9–12 built)

alog grows from "history of a coding agent" into **the agent's brain**: a graph of what it remembers,
which you can see and manage. It works for ideation in Claude Desktop as well as for code.

### The model

Ideation in Claude Desktop is the main case, and it needs no repo, no git and no coding agent.
Code is one more kind of node, layered on top.

- **Space:** a container. It is either a topic for ideation (`~/.alog/spaces/<slug>/`, not tied to a folder)
  or a repo (`<repo>/.alog/brain/`, which also holds the code snapshots).
- **Graph:** one line of thinking inside a space, such as a feature or an idea. A space holds many graphs,
  each with its own root, head and active path. **A new feature or idea starts a new graph**, so it starts with no context.
  - **Context never crosses graphs.** It is built only by walking parent links, so another graph's nodes are unreachable,
    just like an inactive sibling.
  - **Copy into this graph** is the only way to carry something across. It makes an independent copy at the head,
    so nothing is shared live, and forgetting the original doesn't touch the copy.
  - **Repo spaces can link a graph to a git branch** (`alog graph new login --branch feature/login`). While that
    branch is checked out, code turns join that graph. Graphs aren't created for new branches automatically.
    Manual switching still works. Ideation spaces don't use git.
  - **Starting a new graph:** the Graph tab's "New graph" button, `alog graph new "<name>"`, or the MCP tool
    when you tell Claude "start a new idea".
  - **In a repo, code turns join the graph that's currently active.** Switching graphs never changes files.
    Only Continue or Make active on a *code* node restores files.
- **Node:** one checkpoint. Kinds:
  - `idea`: Claude's checkpoint of where the thinking is (title, summary, open questions)
  - `decision`: something **you** decided (the choice, the options rejected, why)
  - `note`: something you pinned by hand
  - `code`: a turn's code snapshot (the existing shadow commits)
- **Every node has one parent.** The graph is a tree.
- **Head:** the node you're working from. The **active path** is head and its ancestors, up to the root.
  Every node off that path is **inactive** (shown greyed out).

```
A ── B ── C        (inactive: not on the path)
      └── D  ◀ head      active path = A → B → D
```

### Operations

| Operation | What happens |
|---|---|
| **Continue from B** | Head moves to B, so C becomes inactive at once. A new chat is opened, seeded with the context of A → B. Its first checkpoint creates D under B. |
| **Make active C** | Head moves to C, so the path is A → B → C and D becomes inactive. Inactive nodes can always be made active again. |
| **Forget a graph** | Deletes the whole graph (the same as forgetting its root). |
| **Forget B** | Deletes B **and every node under it** (C and D). The UI lists exactly what will go and asks twice. Head moves to A if it was inside. Nothing deleted can come back. |
| **Edit B** | Corrects what B remembers. The old text isn't kept. |

### What forget deletes

Forgetting a node removes all of its content from disk:

- **Ideation:** the node files and the chat keys of chats at those nodes. A `suggestions.json` left by the
  removed suggested-decisions feature is deleted too, since it may quote them.
- **Code:** everything that recorded those turns.
  - **Which snapshots belong to a code node.** The shadow history is one straight line of full snapshots.
    Walking it oldest first, a commit belongs to the code node of the turn before it: the turn's own commit and the
    gaps after it. A rewind moves the ownership to its target's node. Everything owned by a forgotten node is dropped.
  - **Dropping is a re-parent.** The later commits are copied onto the commit before the dropped one. Their trees
    (the files) are byte-identical, and only their hashes change. Hashes in commit messages (a rewind's target) are
    updated, and step-snapshot chains based on a changed commit are rebased.
  - The forgotten turns' step refs are deleted.
  - The notes ref is rebuilt as one commit with no history, so old note blobs don't survive. Hashes inside notes are updated.
  - The turns' lines in `events/*.jsonl` are removed, sessions forget a last turn that was dropped, and `index.json` is deleted (it rebuilds).
  - Code nodes everywhere in the space are pointed at their snapshots' new hashes.
  - Then `git reflog expire --expire=now --all && git gc --prune=now`.
  - **Refused while the project's files are on that branch**: when the head is in the subtree, or the newest snapshot
    would be dropped. Make another node active (or rewind) first. Refused while an agent turn is open, too.
  - A decision extraction still running for a kept turn finds its turn again by session and number after the rewrite.
  - Plain `Space.Forget` refuses code nodes (`ErrHasCode`), so a path without the shadow repo can't half-forget them.

alog can't delete the chat itself on Anthropic's servers, or Claude Code's transcripts, so the UI and CLI say so.

### Guardrails (deterministic)

A model can't be trusted to "ignore C", so isolation comes from what alog serves and accepts, never from asking the model:

1. **Reads come only from the active path.** A node's context is built by walking parent links to the root. Siblings are never read, by construction. `context` refuses a node that isn't on the active path.
2. **A new chat for each new branch.** Moving to a node always starts a fresh chat seeded from that node's path, so no chat history from C can carry over.
3. **Chat keys.** Desktop runs one MCP server for every chat, so alog can't tell chats apart by connection.
   - Each chat alog starts gets a **key** bound to the node the chat is at.
     Keys are issued only in the seed of a new chat (opened by `alog open`, the UI, `open_graph` or `branch_from`)
     and by `new_graph` (a new, empty graph).
   - **Every MCP read and write needs the key.**
     A write succeeds only if the key's node is the head, and then the key moves to the new node.
     A read is refused once the key's node is off the active path.
     (On a graph with branch records, read "its branch's tip" and "its branch's line" for the head and the
     active path: see "Branches".)
   - **Tools that open a new chat never return its key or seed** to the calling chat.
     So a chat still holding C in its history can neither write into D's branch nor read it.
   - If two chats start from the same node, the first to save wins, and the other is behind.
     Making a chat's node active again lets that chat continue.
   - **Forgetting a node revokes the keys of chats at it or under it**, since their history holds forgotten content.
   - The CLI is the user acting directly, so it needs no key. It still only adds at the head.
4. **Code sessions are guarded.** Each session is bound to a node: the head when its first turn ends, then the node each of its turns creates (the binding is kept in its session record).
   - If that node goes off the active path (a rewind, Make active, Continue elsewhere), or is forgotten, or another graph becomes active, the session is *behind*.
   - Claude Code's `UserPromptSubmit` hook then blocks its next prompt (`{"decision": "block"}`), with a `claude://code/new` link that starts a new session from the head. The blocked prompt isn't recorded.
   - Setting `"guard": "warn"` in `.alog/config.json` lets it through with a message instead, and `"off"` turns it off.
   - Agents without the guard still have their turns recorded, under their own node (an inactive branch). The head stays where it is, so nothing reaches the active branch. A session whose node was forgotten is kept out of the graph.
5. **Fingerprints.** Every context pack carries the hash of its path's node ids and content. The node it creates records that hash, so you can always see exactly what went into it.
6. **Known gap:** Claude's own cross-chat memory sits outside alog. The docs and UI tell you to turn it off for spaces where isolation matters.

### Context pack

A context pack is what a new chat receives: Markdown built from the path, root first. For each node it gives the title, summary, decisions (with rejected options) and open questions. At the end it gives the space, node and fingerprint, and tells Claude how to checkpoint. The graph UI shows it as **What it remembers** for the selected node.

### Claude Desktop

- **`alog mcp`** is installed with `alog install claude-desktop` into `claude_desktop_config.json`, keeping a `.alog-backup` of the old file.
  - It serves the memory-graph tools in any folder, plus `log_decision` when started in a project alog tracks.
  - The server's instructions tell Claude when to checkpoint and when to decide.
- **The tools:**
  - `spaces`: names only, never content
  - `new_graph(space, name)`: creates the space if needed, and returns this chat's key
  - `open_graph(space, graph)`: opens a new chat at the head
  - `context(key)`
  - `checkpoint(key, title, summary, open_questions?)`
  - `decide(key, decision, rejected?, why?, title?, revises?)`
  - `branch_from(key, node)`: only to a node the chat has seen; it opens a new chat there
- **A node is created** when Claude checkpoints (the idea moved forward) or when something is newly decided.
  - Decisions are explicit: `decide`, or a button in the UI. Options, questions and brainstorming go in a checkpoint.
  - **A repeat isn't saved.** When `decide` repeats a *current* decision on the chat's path, no node is written.
    The reply names the existing one. A repeat means at least two thirds of its words are in that decision's
    title and choice, and so is every number and negation in it.
  - **A revision links back.** `decide` with `revises` set to an earlier decision's id stores `"revises"` on the new node.
    It must be a current decision on the chat's path. The earlier one stays, as history.
    - In the context it shows "Replaced by #N", and the new one shows "Revises #M".
    - "Current" means not revised by a later decision on the path, so going back to an old choice is a revision too.
    - `revises` is an informational link: parents, the head, the active path and fingerprints work as before.
  - Decisions come only from the chat's own `decide` calls: a checkpoint is never read for decisions.
- **New chat from a node:** `alog open [node]` moves the head there and opens `claude://claude.ai/new?q=<seed>`.
  Desktop prefills the message, and you review it and send.
  - The seed is the context pack plus the chat key, when it fits in 12,000 characters.
  - Otherwise it's a short message asking Claude to call `context` with the key.
  - `--print` gives the link, and `--seed` gives the text to paste anywhere.
- **For code nodes**, the link is `claude://code/new?q=<seed>&folder=<project>`, a new Claude Code session.
  It needs no key: alog's hooks bind it to the head when its first turn ends. A seed too long for the link asks the session to run `alog context`.

### Code as a graph

- **Each agent turn in a repo becomes a code node** in the graph that's active (the one following the git branch, else the one in use), when the repo has a memory space with a graph. A repo without one works exactly as before.
  - The node's title is the prompt's first line, its summary the agent's last message, and its snapshot the turn's commit.
  - It goes under the head when the session is on the active path, so the head moves forward with the work.
- **Rewind moves the head.** `alog rewind <turn>` puts the files back and makes that turn's node the head (and its graph the one in use).
  The nodes after it go inactive, and the next turn, from a new session, branches from it.
- **Make active or Continue on a code node puts the files back too** (a rewind: unsaved changes are saved first, and it's undoable).
  - The CLI shows the plan and asks.
  - The web page lists the files that change and needs an explicit confirmation (`"restore": true`), and refuses while an agent turn is open.
  - Continue from the head itself doesn't touch files.
- Continue from a code node opens a new Claude Code session (`claude://code/new`), not a Desktop chat.

### Graph UI

- A **Memory** tab in `alog web`, next to the timeline (which stays read-only).
  - `alog web` also runs outside a project, showing only the memory graphs.
  - The left side lists the spaces and graphs, then the selected graph's tree: a chain stays in one column and each fork indents its branches. The active path is highlighted and inactive nodes are greyed.
  - The right side shows the node, and **What it remembers**: the context pack a chat continuing from it would get, with the path and the fingerprint.
  - For an inactive node this is a *preview* (`Space.Preview`), shown only to the user. Chats still get context only through `Context`, which refuses inactive nodes.
  - The actions are Continue here, Make active, Edit and Forget, plus Record a decision and Pin a note at the head, and New space / New graph / Forget graph.
- **Decision points** (`internal/web/points.go`, `static/points.js`):
  - On the canvas a point is a ◈ card with its decision and open-question counts. Besides the tree edges,
    a dashed orange "merged into" arrow joins the latest merged point to its copy. Merged points are drawn as
    history (faded, with a "merged" badge). An alternative is an ordinary fork: its branch starts at the point
    it was kept from, with a solid edge.
  - The node API adds `point` for a point: for a copy, the point copied and the points merged; its predecessor (the merged point, or its parent point) and the relation, every decision marked new, changed (with what it was) or unchanged,
    the decisions removed and questions resolved since the predecessor, each decision's history along the
    point's line, and the copy it was merged into.
  - A point has no Edit action. The graph overview lists the branches and how each started (alternative,
    explore…). Record a decision and Pin a note are hidden when the head is a point, and the API
    refuses adding after a point: the chat's next checkpoint builds on the point it stands at.
- **Continue here** moves the head, issues a chat key and returns the `claude://` link and the seed.
  - The page shows them as an "Open in Claude Desktop" link and a "Copy the first message" button. The browser needs the user's click to open the link.
  - From a code node it puts the files back first (after confirmation) and opens a Claude Code session instead.
- **Writes are protected** by:
  - a per-run random token, required in the `X-Alog-Token` header on every POST. The page gets it from `GET /api/session`, which other sites can't read (same-origin policy, and no CORS);
  - a JSON body (a plain HTML form can't send one), unknown fields refused, at most 256 KB;
  - the Origin header, when sent, must be this server;
  - the existing Host and CSP checks.
- **Writes are checked against what the user saw:**
  - Adding a note or decision names the head the page showed, so a stale page can't add under a head that moved.
  - Forget sends the ids it listed to the user. If the subtree changed since, it's refused (409) and the page shows the new list.
  - Forgetting a node is two steps: the list of what goes, then typing `forget`. Forgetting a graph needs its name typed.

### Suggested decisions (removed)

The local model used to read each checkpoint and propose decisions (`suggestions.json`, the **Look for
decisions** panel, `extract.confirm`, added at once by default). It was removed: in auto mode decisions come
only from Claude's `decide` calls, and in manual mode from the checkpoints the user asks for. The safety net
for decisions Claude forgets to record is gone, by the user's choice.

## Branches: competing decision paths (phases 1 and 2 built)

Today a graph has one live line. Branches exist in the tree, but only the head's line can be written to:
moving the head ("Continue from", "Make active", `branch_from`) makes every other line inactive and stops
its chats. "Inactive" also can't tell a ruled-out idea from one that's only on hold. Named branches let
several lines be explored at once, each in its own chats, until one is selected. The parent-node tree
doesn't change: a branch is a name and a status on top of it.

### Decisions already made

- **Phased:** branch records and their lifecycle first, then parallel writes, then cross-branch comparison.
- **Selection invents nothing.** Selecting a branch is recorded in the branch metadata, with a reason only
  if you give one. No "Direction" decision is created.
- **Chats stay isolated.** A chat sees only its own branch. Other branches' decisions reach it only when
  explicitly asked for (phase 3), labelled as alternatives, never as current.
- **No merge.** You select one branch and copy individual decisions from others, with their provenance.

### The model

- **Branch:** a named pointer to a tip node, with the node it forked from, a status and a history of
  status changes. It owns no nodes. A node belongs to every branch whose tip it leads to.

```
A ── B ── C ── E        branch "agency"     (live)
      └── D ── F        branch "freelancer" (selected: F is the head)
```

- **Statuses:**

| Status | Meaning | Writes | Shown as |
|---|---|---|---|
| `selected` | the chosen direction. Exactly one per graph with nodes. Its tip is the head. | yes | solid, ◉ at the tip |
| `live` | explored in parallel, still a candidate | yes, from its own chats | solid, named at the tip |
| `parked` | on hold, not ruled out | refused | dashed |
| `abandoned` | ruled out, with your reason if you gave one | refused | dashed and faded, reason at the tip |

- **The head stays the selected branch's tip.** Everything that means "the graph's current state" keeps
  meaning that: `alog context` without a key, the Memory overview.
- A node is **active** when any live or selected branch passes through it. (`IsActive` and the code-session
  guard still mean the head's line: the project's files are the head's, so only that line can take code.)

### Operations

| Operation | What happens |
|---|---|
| **Explore an alternative from B** | Creates a `live` branch whose tip is B, and a chat bound to it. B may be any node: the head, another branch's tip, or a line nothing is on. The head doesn't move, and other branches keep their chats. (`alog branch explore`, "Explore from here" in the web view, the MCP `explore` tool.) |
| **Select D's branch** | Its tip becomes the head. The previously selected branch becomes `live`, never abandoned by itself. An optional reason is recorded. |
| **Park / abandon** | Status change, with an optional reason. Writes from its chats are refused from then on (see "Chats and lifecycle"). The selected branch can't be parked or abandoned: select another first. |
| **Resume** | `parked` or `abandoned` back to `live`. Nothing is rewritten. |
| **Continue from / Make active / `branch_from`** | Unchanged meaning: the head moves there, through a branch. If the node is the tip of exactly one branch (or of the selected one), that branch is selected. Otherwise a branch is created there and selected: none is guessed. The old selected line becomes `live`, so nothing is silently abandoned, but its chats are **retired**: they stop saving, as they always did. `branch_from` also retires the chat that called it, wherever it was. |
| **Forget** | Still deletes the subtree. Branches whose tip is inside it are listed in the confirmation and deleted with it. A branch whose fork point is deleted goes too. |
| **Copy a decision from another branch** | A new node on your branch, with provenance (below). Never a link. |

### Chats and lifecycle

- **A chat is bound to one branch, by id** (`bindings` in `branches.json`). The binding is authoritative:
  several branches can end at one node, so a bound chat is never resolved by its tip.
  - A write succeeds only if the chat's tip is its branch's tip, and the branch is `selected` or `live`.
    Then the branch's tip moves, and the head too if the branch is selected. No other branch moves.
  - `ErrBehind` keeps its meaning: someone else moved your branch.
  - A binding naming no branch (dropped, or a bad value) is refused (`ErrBranchGone`, also `ErrBehind`).
    It never falls back to the tip.
- **Who gets a binding:**
  - `explore`: the new chat, bound to the new branch, written to `branches.json` before the key exists.
  - A key issued on a graph with records (`open_graph`, Continue here, `branch_from`, `alog open`): the branch
    ending at its node, when that is the only one or the selected one. Otherwise it stays unbound.
  - Recording a graph's branches for the first time binds the chats at the head to the selected branch.
  - An unbound chat that writes is bound to the branch it wrote to.
- **Unbound chats keep today's rule:** they write only at the selected branch's tip. They are chats from
  before bindings, or from graphs without records. So a line left behind never starts taking writes from its
  old chats because it was resumed.
- **Graphs without records don't change at all:** the head rule, no `branches.json`, no bindings.
- **Parked or abandoned:** writes and reads are refused with a clear error ("this branch is parked: resume it
  to keep saving"). The keys are kept, not deleted. Capture sessions stop saving, as they do on `ErrBehind`
  (and stay stopped: a capture session that stopped doesn't restart).
  - Writes don't resume a branch by themselves. Capture runs in the background, so an old session would
    otherwise bring back a branch you parked without you knowing.
- **Resumed:** its bound chats can write again if their tip is still the branch's tip. A chat that's behind stays behind.
- **Selected:** nothing changes for chats. Selection is about the head, not about who can write. The chats of
  the branch selected before keep writing to it, now `live`, without moving the head.
- **Retired** chats (`retired_chats` in `branches.json`) never write or read again: Continue from, Make active
  and `branch_from` retire the chats they leave, so those keep today's "this chat stops saving".
- **Code turns** are bound to a branch too, by id, in the session record (`branch` in the session's state).
  - A session's first turn binds it to the selected branch. A session from before bindings binds to the
    selected branch while its node is on the head's line, else to the one branch ending at its node.
    Several unselected branches ending there means none is guessed.
  - A turn extends the session's branch while the session's node is on its line, **whatever its status**:
    the turn happened, and the code history of a parked or abandoned branch is kept with it. The status,
    reason and history don't change: a turn never resumes a branch. The head moves only for the selected branch.
  - This doesn't get around a closed branch: code turns only ever write code nodes, never decisions, and
    the branch's decision chats are still refused.
  - A session whose branch is gone, or whose node is off its branch's line, has its turn recorded under its
    node on no branch. The head stays.
  - The prompt guard still blocks any session off the head's line, since the files on disk are the head's.
    For a bound session it says why: its branch is parked, abandoned or gone.
  - A project's code session can't be started on an explored branch yet: Explore there opens a Claude Desktop chat.
- **Captured Claude Code graphs** (a chat key issued to `claude-code`) explore in a Claude Code session:
  - The link is `claude://code/new?q=<seed>`, with `&folder=` the session's folder when it still exists
    (a scratch workspace is removed with its session, so then no folder).
  - The seed carries the new branch's chat key and asks Claude not to save with alog's tools.
  - The capture hook adopts a known chat key from a session's first prompt (`chat key is `ak…``), so the
    session saves on that chat's branch in the same graph and never starts a graph of its own. An unknown key
    is ignored. This also covers any alog seed pasted into Claude Code.
  - A turn where Claude called `checkpoint`, `decide` or `new_graph` itself isn't captured again: it is
    already in the graph. Before this, the hook made a second graph ("… (5)") from the same turn.

### Confirmations never leak between branches

Confirming or accepting a decision currently edits the node in place (`accepted`, and `by` from agent to
you). On a node shared by two branches, that would leak: accepting Claude's proposal B while exploring
"agency" would make B yours on "freelancer" too. It's even possible today: confirm B on D's line, then make C
active.

- **A confirmation is a fact anchored on the node written in the same turn.** It records the node it
  confirms, your sentence, and whether it accepted an agent proposal.
- **It applies to a path only if the path contains its anchor.** This is the rule `revises` already
  follows, so it's correct for every fork, including forks made after the confirmation.
- **No anchor-only nodes in phase 1.** Every confirmation comes from capture, which always writes the turn's
  checkpoint first and anchors on it. No tool confirms without writing a node today.
  - If one is added later, it writes a `note` node as the anchor. `CurrentDecisions` keeps only `decision`
    nodes, so an anchor can never become a current decision, and it carries no choice of its own.
  - Anchoring on the chat's tip would leak, since that tip can be shared.
- **Current decisions on a path** are its current decisions with the confirmations of that path applied,
  in order. Nodes on disk are never edited by a confirmation again.
- **Confirmations live in `branches.json`, not in node files.** An older alog rewriting a node would
  otherwise drop them (see "Older alog binaries"). They're written there on graphs without branch records
  too: confirmations and copies alone don't make a graph "recorded".
- **`Path` applies them**, so context packs, current decisions, capture's repeat checks and the selected
  path in the web view all see them. The web view shows a node with the selected path's confirmations;
  a node off it is shown as its file holds it.
- **Forgetting the anchor or the decision deletes the confirmation**, since it holds your sentence.
- Confirmations already made in place stay as they are. They were made on graphs with one line.

### Replacements and provenance

- **`revises` can't cross branches.** On every write, the node it names must be an ancestor of the new node.
  Otherwise the write is refused. This is checked in `brain`, not only by callers.
- **Copies keep their provenance**, as a reference, not a relationship:
  - the source graph, branch and node id, and when it was copied,
  - kept in the branch metadata, and shown on the copy and on the original ("copied to agency").
- **A provenance reference never makes anything current or not current**, and survives the source being forgotten.
- `copied_from` on the node keeps a readable label ("Freelancer SaaS › freelancer"), which older binaries show.
- A copy starts with no `revises` and no confirmations. (`Copy` already dropped `revises`, through `Add`.
  The design said otherwise. Phase 1 adds the ancestor check in `brain` for every write.)
- Phase 1 records provenance on the copy's graph only. "Copied to …" on the original is not shown yet.

### Current decisions

- **For a chat:** its branch's path, with the path's confirmations applied. Nothing from other branches.
- **For the graph:** the selected branch, as today.
- **Across branches (phase 3):** for each topic, each live branch's current decision, compared with
  `SameDecision`: the same everywhere, different, or only on one branch.
  - It feeds a compare view in the UI.
  - It reaches a chat only on an explicit request (`context` with `alternatives`, `alog context --alternatives`),
    in a section marked "being explored on other branches, not current here".

### Storage

Nothing existing is migrated. One file is added, and one field is added to `graph.json`.

- **`graphs/<id>/branches.json`** holds:
  - the branches (id, name, tip, fork node, status, reason, status history),
  - the chat bindings (chat key → branch id) and the retired chat keys,
  - the chat move a write still has to make (`pending_chats`, with the branch that moved),
  - the confirmations and copy provenance,
  - `seq` (a counter raised on every change) and `head` (the head it last set).

  Older binaries never read or write it.
- **`graph.json` gets `branch_seq`:** the `seq` of the change that last wrote it.
  - An older alog rewrites `graph.json` without it, which is exactly how its changes are noticed.
- **Node files and `chats.json` don't change.** Branch metadata stays out of files older binaries rewrite,
  since they drop fields they don't know.
- **A graph without branch records** gets its branches worked out when it's read, and nothing is written:
  - the head's line is `selected`, named "main",
  - every other line is `abandoned` with no reason, named after its first node,
  - a worked-out branch's id comes from its first node, so it stays the same as the line grows,
  - records are written on the first branch command (`alog branch new|select|park|abandon|resume`).
  - Until then everything works exactly as before: Make active, Continue from, `branch_from` and capture only
    move the head. Lines left behind are shown as abandoned with no reason, as the old "inactive".
- **On a graph with records**, Make active, Continue from, `branch_from` and rewind go through branches.
  The line left behind becomes `live`.
- **A format marker** (`<space>/format`, holding `2`) is written when a space first gets branch records.
  An alog that finds a higher number refuses to open the space. It can't protect against binaries already
  installed.

### Consistency

- **Every branch change runs under the space lock**, as every write does now. Each check ("is this chat at
  its branch's tip?") and the write happen under it, so concurrent writers to the same or different
  branches can't interleave.
- **Write order for adding a node to a branch:**
  1. the node file (a crash here leaves an unreachable node, as now: harmless)
  2. `branches.json` with the new tip, `seq + 1` and the head it means to set (the decision point)
  3. `graph.json` with that head and `branch_seq = seq + 1`
  4. `chats.json` with the chat's tip
- **Reading checks `graph.json` against `branches.json`:**

| What it finds | Cause | What happens |
|---|---|---|
| same `seq`, same head | normal | nothing |
| `branch_seq` one behind, `branches.json` records the head it meant to set | this alog stopped between steps 2 and 3 | finish the change (set the head and `branch_seq`) and log it |
| chat tip one node behind its branch tip, that node being the chat's own | stopped between steps 2 and 4 | `branches.json` records the chat move still to make (`pending_chats`: key, from, to, seq). The next write from that chat, and only that chat, finishes it if nothing changed since |
| `branch_seq` missing, head unchanged | an older alog rewrote `graph.json` (a rename) | write `branch_seq` back and log it (the outcome is the same if it was an interrupted change that didn't move the head) |
| `branch_seq` missing, head changed | an older alog moved the head or added nodes | **needs review** (below) |
| a branch tip or fork node no longer exists | an older alog forgot nodes | **needs review** |

- **Needs review: nothing is guessed.**
  - The Memory tab and `alog branch` show what differs, for example: the head the branches say, the head
    graph.json says, and the nodes in between.
  - The Memory tab shows a banner with the problems. `alog branch review` shows them with the choices.
  - **The head first**, with one of:
    - `alog branch resolve --keep-branches`: the head goes back where the branches say. The line graph.json's
      head was on is recorded as a `parked` branch, with no reason, so both histories stay visible.
      Refused if the branches' head was itself forgotten.
    - `alog branch resolve --adopt-head`: graph.json's head becomes the selected branch's tip: a branch ending
      there, else the recorded branch it extends (the old binary added nodes after its tip), else a new branch.
      The branch selected before becomes `live`.
  - **Then each missing tip:** `alog branch resolve --repoint <branch> <node>` or `--drop <branch>` (the selected
    branch can only be repointed). Refused while the head is unresolved, so fixing a tip never moves the head silently.
  - **No resolution deletes or edits a node.**
  - Until it's resolved, every write that could move the head is refused: chat and CLI writes,
    copies, Make active, Continue from, and branch changes. Reads keep working.
  - **Code turns are still kept** during review: the turn happened, so its node is written off the head,
    and the head waits for you.
  - Even adding nodes at the head is reviewed, not fast-forwarded: in that state you see the old binary's
    nodes before they join a branch.
  - Writes to live branches are refused during review too: every chat write checks the graph first.

### Older alog binaries

An older binary can't be told to stop. It ignores `branches.json`, and the design keeps what it can do safe
and visible:

- It sees only the head's line as active. Every other branch, live or parked, looks inactive to it.
- **It can write only through chats whose tip is the head** (its own `ErrBehind` check). Chats on other branches stay refused.
- **What it changes is found and reviewed, never reconciled by itself:**
  - moving the head or adding at the head (`branch_seq` is gone),
  - forgetting nodes (a branch's tip or fork point is missing).
- **What it rewrites loses nothing:** confirmations, bindings and provenance aren't in the files it rewrites.
- **Its views under-claim:** confirmations made by the new binary aren't shown, so an accepted proposal looks
  like the agent's proposal. Nothing is shown as yours that wasn't.

### Phases

1. **Branch records and lifecycle.**
   - `branches.json`, `branch_seq` and the format marker.
   - Branches worked out for existing graphs.
   - Select, park, abandon and resume, with optional reasons.
   - Continue from / Make active through branches. Forget with branches.
   - Anchored confirmations, `revises` kept on one path, copy provenance (and the `Copy` fix).
   - The consistency checks and needs-review.
   - `alog branch list|new|select|park|abandon|resume`, branch names and statuses on the canvas.
   - Writes still go only to the selected branch.
2. **Independent chat bindings and parallel writes (built).**
   - Bindings in `branches.json`, writes to any live branch, the head moving only for the selected one.
   - Capture sessions and code sessions bound to their branch.
   - `branch_from` unchanged. A separate `explore` (MCP tool, `alog branch explore`, "Explore from here" in the
     web view) opens a chat on a new branch and keeps the current one.
   - No MCP tool lists branches: branch names come from node titles on other lines, which a chat must not
     see until phase 3's opt-in.
3. **Comparison.**
   - The compare view.
   - Opt-in alternatives in `alog context` and the MCP `context` tool.

### How each phase is tested

- **Leaks:** confirm a shared ancestor on one branch, then check every other branch's current decisions,
  including a branch forked later from before the confirmation.
- **Concurrency:** two processes writing to the same branch (one wins, the other is behind) and to different
  branches (both succeed, the head moves only for the selected one).
- **Interruption:** stop after each write step, read again, and check the recovery in the table above.
- **Older binaries:** rewrite `graph.json`, `chats.json` and node files the way the old structs do (unknown
  fields dropped, head moved, nodes forgotten), then check needs-review and that nothing is lost.
- **`revises` and provenance:** a `revises` across branches is refused. A copy keeps its provenance and starts
  with no `revises`.
- **Lifecycle:** parked or abandoned branches refuse writes. A resumed branch accepts them again from chats
  at its tip. Selection never changes another branch's status, except selected → live.
- **Existing graphs:** linear graphs behave exactly as now. The Demo graph shows D selected and C abandoned with no reason.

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
4. ✅ **Decision extraction** (`alog extract`, background after each turn, local model with exact-sentence evidence; the heuristic fallback was removed later) and **hiding secrets** before anything is stored
5. ✅ **`alog run -- <cmd>`** wrapper for any agent, **Cursor adapter**, **MCP `log_decision` server** (`alog mcp`)
6. ✅ **`alog rewind`** (saved first, undoable) / **`alog fork`** (git worktree + snapshot), **flags for actions outside the project**, the **`"snapshot": "step"`** setting with `turn.step` references
7. ✅ **Search index** (`.alog/index.json`, incremental, JSON instead of SQLite) with **`alog search`**, and the **`alog web`** timeline
8. ✅ **Editor extension** (VS Code / Cursor): who wrote this line, with prompt, session and decisions; localhost links; restore any checkpoint with two confirmations
9. ✅ **Graph core:** spaces, nodes, head and active path, make active, forget (whole subtree), context pack and fingerprint, CLI (`alog space`, `alog node`, `alog context`), with tests proving reads never leave the path
10. ✅ **Claude Desktop:** MCP tools with chat keys (`spaces`, `new_graph`, `open_graph`, `context`, `checkpoint`, `decide`, `branch_from`), `alog install claude-desktop`, and `claude://` links to start a new chat from a node
11. ✅ **Graph UI:** the Memory tab with the tree, What it remembers, Continue / Make active / Edit / Forget, token-protected writes, and suggested decisions from the local model to confirm
12. ✅ **Code as a graph:** rewind moves the head and the next turn branches from it, inactive code branches, true forget in the shadow repo (subtree, notes rewritten, events scrubbed, gc), and the Claude Code prompt guard
13. ✅ **Branches, phase 1:** branch records with selected, live, parked and abandoned states, selection with an optional reason, anchored confirmations, `revises` kept on one path, copy provenance, consistency checks and needs-review
14. ✅ **Branches, phase 2:** chats bound to branches by id, parallel writes to live branches, `explore` (MCP, CLI, web), capture and code sessions on their branch
15. **Branches, phase 3:** cross-branch comparison, and opt-in alternatives in a chat's context
16. ✅ **Cleanup (Dec 2026):** removed `alog run`, `fork`, `extract` (with the local model and the per-turn background job), `tree`, `node` and `open`. The web view and chat tools cover the graph commands, and auto mode saves a plain checkpoint per turn (the prompt as heading, the reply's opening as summary). `alog context` stays as plumbing for Claude Code seeds too long for a link. Sections above that describe these commands are history.
