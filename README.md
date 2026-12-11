# alog

Git history for agent work. alog snapshots your project after every agent turn and
records the prompt and decisions behind each change. It works with any agent. See [DESIGN.md](DESIGN.md).

## Use it in any project

```bash
# once per machine
go install ./cmd/alog                       # from this repo; puts alog in ~/go/bin
echo 'export PATH="$HOME/go/bin:$PATH"' >> ~/.zshrc
alog install vscode                         # editor extension (add --cursor for Cursor)
ollama pull qwen3:8b                        # optional: decisions inferred by a local model

# once per project
cd ~/code/my-app
alog install claude-code                    # or: alog install cursor · or: alog init + alog run -- <agent>
```

Then work with your agent as usual. Every turn becomes a checkpoint you can see in the editor
(line annotations, the Checkpoints view) and the web view (`alog web --open`).

Supported agents:

| Agent | How | What alog gets |
|---|---|---|
| Claude Code | `alog install claude-code` (hooks) | prompts, every tool call, the agent's words (transcript), turn boundaries |
| Cursor | `alog install cursor` (hooks) | prompts, tool calls, replies and thinking, turn boundaries |
| Anything else (Aider, Codex CLI, Gemini CLI, scripts…) | `alog run -- <command>` | file checkpoints, turns guessed from quiet periods (no prompts) |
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
go install ./cmd/alog          # puts alog in ~/go/bin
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

## Record any other agent

```bash
alog run -- aider              # or codex, gemini, your own script…
alog run --agent bot --quiet 20s -- ./my-agent.sh
```

With no hooks to listen to, alog watches the files: a turn starts when files begin to change
and is snapshotted once they've been quiet for `--quiet` (default 10s). Prompts aren't captured this way.

## Let the agent log its own decisions (MCP)

`alog mcp` is an MCP server with one tool, `log_decision`. Agents that call it record their
decisions as they make them, with reasons and rejected options. These show as `•` (inferred ones are `◦`).

```bash
claude mcp add alog -- ~/go/bin/alog mcp          # Claude Code
# Cursor: add {"mcpServers": {"alog": {"command": "/path/to/alog", "args": ["mcp"]}}} to .cursor/mcp.json
```

The decision joins the agent's open turn (under `alog run`, its own session).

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
alog search '"token bucket"' file:src/ agent:cursor is:inferred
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
alog fork 7 ../try-redis     # a new working copy at turn 7 (a git worktree in git projects)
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
alog tree             # ● Add a login form → ● Validate the password ┬ ○ Store sessions in Redis
                      #                                           └ ◉ Store sessions in cookies
alog node use <id>    # make another turn active: its files come back (it shows what changes, and asks)
alog node forget <id> # delete that branch: its snapshots, notes, events and index entries, for good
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
alog space new "Startup ideas" && export ALOG_SPACE="Startup ideas"
alog graph new pricing                       # a new graph starts with no context
alog node add "Freemium model" --summary "Free for individuals, paid for teams"
alog node add --decide "Charge per seat" --rejected "usage-based" --why "predictable bills"
alog node add "Enterprise tier" --question "Is 3x too steep?"
alog node use <seat-pricing id>              # go back: "Enterprise tier" goes inactive
alog node add "Team bundles"                 # branches from there
alog tree
#   ● n8a4988a6  Freemium model  idea
#   └─● n31b6fa1d  Seat-based pricing  decision
#     ├─○ n21973941  Enterprise tier  idea · inactive
#     └─◉ n9b787bcb  Team bundles  idea · head
alog context | pbcopy                        # what a new chat from the head knows
alog node forget <id>                        # deletes it and everything under it, for good
```

- **The isolation rules hold by construction:**
  - Context only ever comes from the active path: the head and its ancestors.
  - Inactive branches and other graphs are never read. `alog context <inactive node>` is refused.
  - A new node must name the head as its parent, so a stale chat can't write into a branch it isn't on.
- **Branches can come back:** `alog node use <id>` makes any branch active again.
- **Forgotten nodes can't:** forgetting deletes the files, and nothing is kept.
- **Copying across graphs:** `alog node copy <id> --to <graph>` brings a decision into another graph as an independent copy.

### In Claude Desktop

```bash
alog install claude-desktop        # then restart Claude Desktop
```

The alog skill (`plugin/skills/alog-memory/SKILL.md`) makes Claude offer "Checkpoint · Skip" in Desktop chats. Desktop lists
plugins installed for Claude Code, so install it as one from this repo, then restart Desktop:

```bash
claude plugin marketplace add /path/to/decision-log
claude plugin install alog@alog
```

- **Start a graph:** in any chat, say *"start a new alog graph called pricing in my Startup ideas space"*.
  - Claude then saves checkpoints as the idea moves forward, and records your decisions.
- **Go back:** say *"go back to the seat-pricing point"*.
  - alog opens a new chat there, prefilled with what was remembered up to that point. Review it and send.
  - The old chat can't save or read any more.
- **From the terminal:** `alog open <node>` starts a new chat from any node.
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

## Decisions, inferred automatically

After each turn, alog asks a local model what the agent decided, using the agent's own words.
It runs in the background, so the agent is never slowed down.

```bash
ollama pull qwen3:8b         # once (5 GB); without it no decisions are inferred
alog show                    # ◦ inferred decisions, each with the sentence it came from
alog extract 7 --dry-run     # try it on one turn without saving
alog extract --all           # fill in turns recorded before the model was set up
```

Settings (model, thinking, provider, background) are in `.alog/config.json`.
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
