# alog

Git history for agent work. alog snapshots your project after every agent turn and
records the prompt and decisions behind each change. It works with any agent. See [DESIGN.md](DESIGN.md).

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
