# alog for VS Code and Cursor

Shows which agent turn wrote the line you're on, with the prompt, session and decisions behind it.
Click through to the alog web view, or restore the project to any checkpoint.

- **Line annotation:** at the end of the current line, `◆ claude-code · turn 7 · 2 h ago · “add rate limiting…”`.
  Hover over it for the full prompt, the session, the decisions (and what was rejected), flagged actions,
  and links: *Open in alog web* (a localhost link), *Why this line*, *Restore to this checkpoint…*.
- **Checkpoints view** (alog icon in the activity bar): every turn, newest first. Click one to open it in the
  web view. The ↺ button restores it.
- **Restore asks twice.** First it shows what will change: files, flagged actions such as pushes, and a working agent.
  Then it asks again. Your current state is saved as a checkpoint first, and the notification offers Undo.

Needs the `alog` CLI, and a project tracked by alog (`alog install claude-code`, `alog install cursor` or `alog init`).
Install with `alog install vscode` (or `alog install vscode --cursor` for Cursor).
