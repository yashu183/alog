# alog

Git history for agent work. alog snapshots your project after every agent turn and
records the prompt and decisions behind each change. It works with any agent. See [DESIGN.md](DESIGN.md).

## Use it in any project

```bash
# once per machine
npm i -g alog-memory                        # or, from this repo: go install ./cmd/alog
alog install vscode                         # editor extension (add --cursor for Cursor)

# once per project
cd ~/code/my-app
alog install claude-code                    # or: alog install cursor
```

With `go install`, put `~/go/bin` on your PATH (`echo 'export PATH="$HOME/go/bin:$PATH"' >> ~/.zshrc`).
Install with `npm i -g`, not `npx`: the hooks keep the binary's full path, and npx's cache can be cleared.

Then work with your agent as usual. Every turn becomes a checkpoint you can see in the editor
(line annotations, the Checkpoints view) and the web view (`alog web --open`).

Supported agents:

| Agent | How | What alog gets |
|---|---|---|
| Claude Code | `alog install claude-code` (hooks) | prompts, every tool call, the agent's words (transcript), turn boundaries |
| Cursor | `alog install cursor` (hooks) | prompts, tool calls, replies and thinking, turn boundaries |
| Anything else | `alog init`, then send events to `alog event` (see DESIGN.md) | whatever the agent sends |
| Any MCP-capable agent | `alog mcp` as an MCP server | decisions the agent logs itself (`log_decision`) |

## In your editor (VS Code / Cursor)

`alog install vscode` (or `--cursor`) adds:
- **Line annotation:** the current line shows which agent turn wrote it, e.g. `◆ claude-code · turn 7 · 2 h ago · “add rate limiting…”`.
  Hover for the full prompt, the session, the decisions and what was rejected, plus links:
  **Open in alog web** (a localhost link to that turn), **Why this line**, and **Restore to this checkpoint…**.
- **Checkpoints view** (alog icon in the activity bar): every turn, newest first. Click one to open it, or press ↺ to restore.
- **Restore asks twice:** first what will change (files, pushes or deploys that can't be undone, a working agent), then
  "Are you sure?". The current state is kept as a checkpoint, and the notification offers **Undo**.

## Build

```bash
go build -o alog ./cmd/alog
go test ./...
```

## Record Claude Code sessions

```bash
npm i -g alog-memory           # or: go install ./cmd/alog
cd /some/project
alog install claude-code       # alog init + hooks in .claude/settings.local.json
# ... use Claude Code as usual ...
alog log
```

`--shared` writes the committed `.claude/settings.json`, and `--global` writes `~/.claude/settings.json`
(then run `alog init` in each project you want recorded). `alog uninstall claude-code` removes the hooks.

## Record Cursor

```bash
alog install cursor            # hooks in .cursor/hooks.json (or --global for ~/.cursor/hooks.json)
```

alog uses only Cursor's observing hooks, never the ones that can allow or block an action.

## Let the agent log its own decisions (MCP)

`alog mcp` is an MCP server. Its `log_decision` tool lets agents record their decisions as they make them,
with reasons and rejected options. These show as `•`. It also serves the memory-graph tools (see below).

```bash
claude mcp add alog -- "$(command -v alog)" mcp   # Claude Code
# Cursor: add {"mcpServers": {"alog": {"command": "/path/to/alog", "args": ["mcp"]}}} to .cursor/mcp.json
```

The decision joins the agent's open turn.

## Explore the history

```bash
alog log                     # every turn: hash, prompt, decisions, files
alog show                    # latest turn in full: prompt, decisions, steps, diff
alog show 7 --stat           # turn 7 of the latest session, files only
alog show a1b2:7             # turn 7 of session a1b2…
alog show 3f2a1b9 --json     # any snapshot by hash, as JSON
alog why src/auth.js:42      # which turn, prompt and decision wrote line 42
alog why src/auth.js:10-20   # a range, grouped by the turn that wrote each part
alog why src/auth.js         # every snapshot that touched the file
```

## Search and browse

```bash
alog search rate limit                # words in prompts, decisions, rejected options, files…
alog search '"token bucket"' file:src/ agent:cursor is:logged
alog search is:effect                 # every turn that pushed, deployed, wrote to a database…
alog web --open                       # timeline in your browser at http://127.0.0.1:7070
```

The web view listens on this machine only, and refreshes while agents work. The timeline is read-only.
Keys: `/` search, `j` / `k` next and previous snapshot (or node, in the Memory tab).

## Go back, or branch off

```bash
alog rewind 7 --dry-run      # what would change, and what can't be undone (pushes, deploys…)
alog rewind 7                # put the files back as they were after turn 7
alog rewind <hash>           # undo a rewind: it prints the hash to go back to
```

`rewind` saves the current state first and never touches your `.git` or ignored files. It refuses
while an agent turn is open (`--force` to override). Calls that reach outside the project are flagged
in `log` and `show` (`⚠ git push`, `deploy`, `database write`, external MCP tools…).

For finer steps, set `"snapshot": "step"` in `.alog/config.json`: every tool call that changes files
gets its own snapshot, reachable as `alog show 7.3` / `alog rewind 7.3`.

### Code as a graph

Start a graph in the repo (`alog graph new login`, or **New graph** in the web view's Memory tab). From then on,
each agent turn is a node in it, and going back makes a real branch:

```bash
alog rewind 2         # files back to turn 2, which becomes the head: later turns go inactive
alog web --open       # Memory tab: the tree, Continue here (files come back first), Forget
```

- **The guard:** a Claude Code session whose turn is no longer on the active path is stopped at its next prompt.
  It gets a link to a new session from the head, so its old context can't leak into the new branch.
  Set `"guard": "warn"` in `.alog/config.json` to only warn.
- **Forget** refuses while the files on disk are on the branch being forgotten. Make another node active first.
  alog can't delete Claude Code's own transcripts (`~/.claude/projects`), so delete those sessions there if needed.

## Memory graph: what the agent remembers

For ideation as much as code. A **space** is a topic (or this repo).
It holds **graphs**, one per idea or feature. A graph is a tree of checkpoints:

```bash
alog space new "Startup ideas"               # or let Claude make one
alog graph new pricing --space "Startup ideas"
alog web --open                              # the Memory tab: the tree, what each node remembers
```

Checkpoints and decisions come from your chats (Claude Desktop, the Code tab, the terminal) and from the web view.

- **The isolation rules hold by construction:**
  - Context only ever comes from the active path: the head and its ancestors.
  - Inactive branches and other graphs are never read. Context for an inactive node is refused.
  - A new node must name the head as its parent, so a stale chat can't write into a branch it isn't on.
- **Branches can come back:** **Continue here** in the web view makes any branch active again.
- **Forgotten nodes can't:** forgetting deletes the files, and nothing is kept.

### In Claude Desktop

```bash
alog install claude-desktop        # then restart Claude Desktop
```

The alog skill (`plugin/skills/alog-memory/SKILL.md`) makes Claude offer "Checkpoint · Skip" in Desktop chats. Desktop lists
plugins installed for Claude Code, so install it as one from GitHub, then restart Desktop:

```bash
claude plugin marketplace add yashu183/alog
claude plugin install alog@alog
```

Without Claude Code, zip the `plugin/skills/alog-memory` folder and upload it as a skill in Claude Desktop's settings.

- **Start a graph:** in any chat, say *"start a new alog graph called pricing in my Startup ideas space"*.
  - Claude then saves checkpoints as the idea moves forward, and records your decisions.
- **Go back:** say *"go back to the seat-pricing point"*.
  - alog opens a new chat there, prefilled with what was remembered up to that point. Review it and send.
  - The old chat can't save or read any more.
- **From the web view:** **Continue here** starts a new chat from any node.
- **How chats are kept apart:** every chat alog starts gets a private **chat key**, bound to where that chat is.
  Without the right key, a chat can't read or write a branch, so nothing from another branch can leak in.
- **One setting to change:** Claude's own memory sits outside alog, so turn it off where isolation matters.

### In the web view

`alog web --open` has a **Memory** tab next to the timeline. It works anywhere, even outside a project.

- **The tree:** ◉ the head, ● the active path, ○ inactive branches (greyed).
- **What it remembers:** for any node, exactly what a chat continuing from there would get.
- **Continue here:** the head moves there, and a new Claude Desktop chat is ready to open, with only that path as context.
  From a code node, the files go back first (it lists them and asks) and a new Claude Code session opens instead.
- **Make active**, **Edit** (the old text isn't kept), and **Forget** (it lists everything that goes, then asks you to type `forget`).
- **Record a decision** or **Pin a note** at the head.

### Auto and manual modes

`alog mode` shows how conversations are saved, and `alog mode auto|manual` changes it (in `~/.alog/config.json`):

- **auto** (the default): Claude saves checkpoints and decisions as you go, and Claude Code's hooks capture each turn.
- **manual:** nothing is saved until you say "checkpoint". Claude offers one whenever a reply moves something
  (a line "alog: Checkpoint · Skip" in Claude Desktop chat, "Checkpoint" / "Skip" buttons in Claude Code). A chat
  or session with no graph yet starts one in the "Chats" space at its first checkpoint, so you never say "use alog". Each checkpoint is a decision point holding every current
  decision. alog decides where it goes: additions follow the last point, and a change copies the point where
  that decision was set, merging everything since (the merged points stay as history). A branch starts only
  when you say "keep this as an alternative". Side topics ("save this" after a detour to learn something) and
  options Claude laid out are saved beside the line, and picking an option moves the line onto it. Each folder
  gets one "Decisions" graph that every Claude Code session in it shares. Code snapshots go on as before.

Restart Claude Desktop and any open Claude Code sessions after changing it: they read alog's instructions only when they start.

## Secrets

Secrets such as API keys and tokens are redacted before anything is written.

## Try it by hand

```bash
cd /some/project
alog init

echo '{"agent":"demo","session":"s1","kind":"prompt","payload":{"text":"add a README"}}' | alog event
echo "# hello" > README.md
echo '{"agent":"demo","session":"s1","kind":"tool_call","payload":{"name":"Write"}}' | alog event
echo '{"agent":"demo","session":"s1","kind":"decision","payload":{"what":"Short README for now","why":"project is tiny"}}' | alog event
echo '{"agent":"demo","session":"s1","kind":"turn_end","payload":{"summary":"Added README.md"}}' | alog event

alog log
```

The shadow history is a normal git repo, so the git tools you already know work on it:

```bash
git --git-dir=.alog/repo log --stat
git --git-dir=.alog/repo notes --ref=alog show HEAD
```

## Publish to npm

The npm package `alog-memory` holds a prebuilt binary for macOS, Linux and Windows (arm64 and x64), in
`bin/<os>-<cpu>/`, and `npm/alog-memory/bin/alog.js` runs the one for the machine. It's about 21 MB.

```bash
node npm/build.mjs 0.2.0                       # build into dist/npm/alog-memory
node npm/build.mjs 0.2.0 --publish --dry-run   # check what would be published
node npm/build.mjs 0.2.0 --publish             # publish (needs npm login)
```

Pushing a tag like `v0.2.0` does the same in GitHub Actions (`.github/workflows/npm.yml`), with an `NPM_TOKEN` secret.
