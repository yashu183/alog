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
