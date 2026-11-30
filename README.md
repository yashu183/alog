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

The web view is read-only, listens on this machine only, and refreshes while agents work.
Keys: `/` search, `j` / `k` next and previous snapshot.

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

## Decisions, inferred automatically

After each turn, alog asks a local model what the agent decided, using the agent's own words.
It runs in the background, so the agent is never slowed down.

```bash
ollama pull qwen3:8b         # once (5 GB); without it alog falls back to a simple heuristic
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
