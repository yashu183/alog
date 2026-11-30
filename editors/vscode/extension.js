// alog for VS Code (and Cursor): shows which agent turn wrote the current
// line, with the prompt, session and decisions; links to the alog web view;
// and restores the project to any checkpoint after two confirmations.
//
// All data comes from the alog CLI (`alog why/log/rewind --json`), so the
// extension holds no history of its own.
"use strict";

const vscode = require("vscode");
const cp = require("child_process");
const fs = require("fs");
const os = require("os");
const path = require("path");
const f = require("./format.js");

/** @type {Map<string, {proc: cp.ChildProcess, url: Promise<string>}>} */
const webServers = new Map();
let decoration;
let output;

// ---------- the alog binary ----------

function alogBinary() {
  const configured = vscode.workspace.getConfiguration("alog").get("path");
  if (configured) return configured;
  // Editors started from the Dock don't get the shell's PATH: check the usual places.
  for (const p of [path.join(os.homedir(), "go", "bin", "alog"), "/opt/homebrew/bin/alog", "/usr/local/bin/alog"]) {
    if (fs.existsSync(p)) return p;
  }
  return "alog";
}

// run executes alog and resolves with stdout; it rejects with alog's message.
function run(args, { input, cwd } = {}) {
  return new Promise((resolve, reject) => {
    const child = cp.execFile(alogBinary(), args, { cwd, maxBuffer: 64 * 1024 * 1024, timeout: 60_000, env: { ...process.env, NO_COLOR: "1" } },
      (err, stdout, stderr) => {
        if (err) {
          const msg = (stderr || err.message || "").trim().replace(/^alog:\s*/, "");
          if (err.code === "ENOENT") return reject(new Error("alog isn't installed or not found. Set \"alog.path\" in settings."));
          return reject(new Error(msg));
        }
        resolve(stdout);
      });
    if (input !== undefined) child.stdin.end(input);
  });
}

async function runJSON(args, opts) {
  return JSON.parse(await run([...args, "--json"], opts));
}

// projectRoot finds the alog project containing a file: the nearest folder
// with .alog/repo/HEAD.
function projectRoot(file) {
  let dir = path.dirname(file);
  for (;;) {
    if (fs.existsSync(path.join(dir, ".alog", "repo", "HEAD"))) return dir;
    const up = path.dirname(dir);
    if (up === dir) return null;
    dir = up;
  }
}

function workspaceProjects() {
  return (vscode.workspace.workspaceFolders || [])
    .map((w) => w.uri.fsPath)
    .filter((p) => fs.existsSync(path.join(p, ".alog", "repo", "HEAD")));
}

// ---------- web view server, one per project ----------

function webURL(root) {
  if (webServers.has(root)) return webServers.get(root).url;
  const proc = cp.spawn(alogBinary(), ["web", "--port", "0", "--dir", root], { stdio: ["ignore", "ignore", "pipe"] });
  const url = new Promise((resolve, reject) => {
    let buf = "";
    const timer = setTimeout(() => reject(new Error("alog web didn't start")), 8000);
    proc.stderr.on("data", (d) => {
      buf += d.toString();
      const m = buf.match(/alog web: (http:\/\/\S+?)\/?\s/);
      if (m) { clearTimeout(timer); resolve(m[1]); }
    });
    proc.on("exit", (code) => { clearTimeout(timer); webServers.delete(root); reject(new Error(`alog web exited (${code}): ${buf.trim()}`)); });
    proc.on("error", (err) => { clearTimeout(timer); webServers.delete(root); reject(err); });
  });
  url.catch((err) => log(`web: ${err.message}`));
  webServers.set(root, { proc, url });
  return url;
}

// openWeb opens a page of the alog web view in the system's default browser
// (the page decodes its #route, so VS Code's URI encoding is harmless).
async function openWeb(root, route) {
  try {
    const base = await webURL(root);
    const ok = await vscode.env.openExternal(vscode.Uri.parse(`${base}/#${route || "/"}`));
    if (!ok) throw new Error(`couldn't open the browser for ${base}`);
  } catch (err) {
    vscode.window.showErrorMessage(`alog: ${err.message}`);
  }
}

// ---------- line annotation and hover ----------

const cache = new Map(); // "uri@version:line" -> origin | null
let pending;

function cmdUri(command, args) {
  return `command:${command}?${encodeURIComponent(JSON.stringify(args))}`;
}

async function annotate(editor) {
  if (!editor || !decoration) return;
  const enabled = vscode.workspace.getConfiguration("alog").get("lineAnnotations", true);
  const doc = editor.document;
  if (!enabled || doc.uri.scheme !== "file" || editor.selections.length !== 1) {
    editor.setDecorations(decoration, []);
    return;
  }
  const root = projectRoot(doc.uri.fsPath);
  if (!root) { editor.setDecorations(decoration, []); return; }
  const line = editor.selection.active.line;
  const rel = path.relative(root, doc.uri.fsPath).split(path.sep).join("/");
  if (rel.startsWith("..") || rel.startsWith(".alog/")) { editor.setDecorations(decoration, []); return; }

  const key = `${doc.uri}@${doc.version}:${line}`;
  let origin = cache.get(key);
  if (origin === undefined) {
    try {
      const data = await runJSON(["why", `${rel}:${line + 1}`, "--stdin", "--dir", root], { input: doc.getText(), cwd: root });
      origin = Array.isArray(data) ? data[0] || null : null;
    } catch {
      origin = null; // not in history yet, binary file, etc.: show nothing
    }
    if (cache.size > 500) cache.clear();
    cache.set(key, origin);
  }
  // The user may have moved on while alog ran.
  if (vscode.window.activeTextEditor !== editor || editor.selection.active.line !== line) return;
  if (!origin) { editor.setDecorations(decoration, []); return; }

  // Command links, not http links: the commands open the system browser.
  const links = {
    open: origin.snapshot ? cmdUri("alog.openCheckpoint", [root, origin.snapshot.hash]) : undefined,
    why: cmdUri("alog.openWhy", [root, `${rel}:${line + 1}`]),
    restore: origin.snapshot ? cmdUri("alog.restore", [root, origin.snapshot.hash]) : undefined,
  };
  const md = new vscode.MarkdownString(f.hover(origin, rel, line + 1, links), true);
  md.isTrusted = { enabledCommands: ["alog.restore", "alog.openCheckpoint", "alog.openWhy"] };
  md.supportHtml = false;

  const end = doc.lineAt(line).range.end;
  editor.setDecorations(decoration, [{
    range: new vscode.Range(end, end),
    hoverMessage: md,
    renderOptions: { after: { contentText: " " + f.annotation(origin) } },
  }]);
}

function scheduleAnnotate(editor) {
  clearTimeout(pending);
  pending = setTimeout(() => annotate(editor).catch((err) => log(`annotate: ${err.message}`)), 250);
}

// ---------- checkpoints view ----------

class Checkpoints {
  constructor() {
    this.changed = new vscode.EventEmitter();
    this.onDidChangeTreeData = this.changed.event;
  }
  refresh() { this.changed.fire(); }

  async getChildren(el) {
    const roots = workspaceProjects();
    if (!el) {
      if (roots.length === 1) return this.items(roots[0]);
      return roots.map((root) => ({ root, folder: true }));
    }
    if (el.folder) return this.items(el.root);
    return [];
  }

  async items(root) {
    try {
      const items = await runJSON(["log", "-n", "300", "--dir", root], { cwd: root });
      return items.map((item) => ({ root, item }));
    } catch (err) {
      return [{ root, error: err.message }];
    }
  }

  getTreeItem(el) {
    if (el.folder) {
      const t = new vscode.TreeItem(path.basename(el.root), vscode.TreeItemCollapsibleState.Expanded);
      t.iconPath = new vscode.ThemeIcon("root-folder");
      t.tooltip = el.root;
      return t;
    }
    if (el.error) {
      const t = new vscode.TreeItem(`alog: ${el.error}`);
      t.iconPath = new vscode.ThemeIcon("warning");
      return t;
    }
    const { item, root } = el;
    const n = item.record || {};
    const t = new vscode.TreeItem(f.treeLabel(item));
    t.description = f.treeDescription(item);
    t.iconPath = new vscode.ThemeIcon({ turn: "git-commit", gap: "person", baseline: "circle-outline", rewind: "history" }[n.kind] || "circle-small",
      (n.effects || []).length ? new vscode.ThemeColor("problemsWarningIcon.foreground") : undefined);
    const tip = new vscode.MarkdownString(f.hover({ snapshot: item, record: n }, "", 0, {}), true);
    t.tooltip = tip;
    t.contextValue = "checkpoint";
    t.command = { command: "alog.openCheckpoint", title: "Open in alog web", arguments: [root, item.hash] };
    return t;
  }
}

// ---------- restore (two confirmations) ----------

async function restore(root, hash) {
  if (!root || !hash) return;
  let plan;
  try {
    plan = await runJSON(["rewind", hash, "--dry-run", "--dir", root], { cwd: root });
  } catch (err) {
    return vscode.window.showErrorMessage(`alog: ${err.message}`);
  }
  if (plan.nothing_to_do) {
    return vscode.window.showInformationMessage(`alog: the files already match ${plan.description}.`);
  }

  // First confirmation: what will happen.
  const first = await vscode.window.showWarningMessage(
    `Restore ${path.basename(root)} to ${plan.description}?`,
    { modal: true, detail: f.confirmDetail(plan) },
    "Restore…");
  if (first !== "Restore…") return;

  // Second confirmation, on purpose: files on disk are about to change.
  const n = plan.changes.length;
  const second = await vscode.window.showWarningMessage(
    `Are you sure? ${n} ${n === 1 ? "file" : "files"} in ${path.basename(root)} will be overwritten or deleted.`,
    { modal: true, detail: "This is the second confirmation. Your current state is kept as a checkpoint, and you can undo this from the notification or the Checkpoints view." },
    "Yes, restore");
  if (second !== "Yes, restore") return;

  // Unsaved editors would fight the files on disk: save them, so they are part
  // of the checkpoint taken before restoring.
  for (const doc of vscode.workspace.textDocuments) {
    if (doc.isDirty && doc.uri.scheme === "file" && !path.relative(root, doc.uri.fsPath).startsWith("..")) await doc.save();
  }

  let res;
  try {
    const args = ["rewind", hash, "--yes", "--dir", root];
    if (plan.open_turns.length) args.push("--force"); // the user was told and confirmed twice
    res = await runJSON(args, { cwd: root });
  } catch (err) {
    return vscode.window.showErrorMessage(`alog: restore failed: ${err.message}`);
  }
  cache.clear();
  checkpoints.refresh();
  scheduleAnnotate(vscode.window.activeTextEditor);
  const changed = res.written.length + res.deleted.length;
  const choice = await vscode.window.showInformationMessage(
    `alog: restored ${plan.description} (${changed} ${changed === 1 ? "file" : "files"} changed).`, "Undo", "Open in alog web");
  if (choice === "Undo") return restore(root, res.undo);
  if (choice === "Open in alog web") return openWeb(root, `/s/${res.snapshot}`);
}

async function pickCheckpoint(root) {
  const items = await runJSON(["log", "-n", "300", "--dir", root], { cwd: root });
  const pick = await vscode.window.showQuickPick(items.map((item) => ({
    label: f.treeLabel(item), description: f.treeDescription(item), detail: item.hash.slice(0, 7), hash: item.hash,
  })), { placeHolder: "Restore the project to which checkpoint?", matchOnDescription: true });
  return pick && pick.hash;
}

function activeRoot() {
  const ed = vscode.window.activeTextEditor;
  const fromEditor = ed && ed.document.uri.scheme === "file" ? projectRoot(ed.document.uri.fsPath) : null;
  return fromEditor || workspaceProjects()[0] || null;
}

// ---------- activation ----------

let checkpoints;

function log(msg) { if (output) output.appendLine(msg); }

function activate(context) {
  output = vscode.window.createOutputChannel("alog");
  decoration = vscode.window.createTextEditorDecorationType({
    after: { color: new vscode.ThemeColor("editorCodeLens.foreground"), fontStyle: "italic", margin: "0 0 0 2em" },
    rangeBehavior: vscode.DecorationRangeBehavior.ClosedClosed,
  });
  checkpoints = new Checkpoints();

  const need = (fn) => async (...args) => {
    const root = activeRoot();
    if (!root) return vscode.window.showWarningMessage("alog isn't tracking this workspace. Run `alog install claude-code` (or `alog init`) in the project first.");
    return fn(root, ...args);
  };

  context.subscriptions.push(
    output, decoration,
    vscode.window.registerTreeDataProvider("alog.checkpoints", checkpoints),
    vscode.window.onDidChangeTextEditorSelection((e) => scheduleAnnotate(e.textEditor)),
    vscode.window.onDidChangeActiveTextEditor((ed) => scheduleAnnotate(ed)),
    vscode.workspace.onDidChangeConfiguration((e) => { if (e.affectsConfiguration("alog")) { cache.clear(); scheduleAnnotate(vscode.window.activeTextEditor); } }),

    vscode.commands.registerCommand("alog.restore", async (a, b) => {
      // From a hover link: (root, hash). From the tree: (element).
      if (a && a.item) return restore(a.root, a.item.hash);
      if (typeof a === "string" && typeof b === "string") return restore(a, b);
      const root = activeRoot();
      if (!root) return;
      const hash = await pickCheckpoint(root).catch((err) => vscode.window.showErrorMessage(`alog: ${err.message}`));
      if (typeof hash === "string") return restore(root, hash);
    }),
    vscode.commands.registerCommand("alog.openCheckpoint", (a, b) => {
      if (a && a.item) return openWeb(a.root, `/s/${a.item.hash}`);
      if (typeof a === "string" && typeof b === "string") return openWeb(a, `/s/${b}`);
    }),
    vscode.commands.registerCommand("alog.openTimeline", need((root) => openWeb(root, "/"))),
    vscode.commands.registerCommand("alog.openWhy", (root, spec) => {
      if (typeof root === "string" && typeof spec === "string") return openWeb(root, `/why/${encodeURIComponent(spec)}`);
    }),
    vscode.commands.registerCommand("alog.whyLine", need((root) => {
      const ed = vscode.window.activeTextEditor;
      if (!ed) return openWeb(root, "/");
      const rel = path.relative(root, ed.document.uri.fsPath).split(path.sep).join("/");
      const a = ed.selection.start.line + 1, b = ed.selection.end.line + 1;
      return openWeb(root, `/why/${encodeURIComponent(a === b ? `${rel}:${a}` : `${rel}:${a}-${b}`)}`);
    })),
    vscode.commands.registerCommand("alog.refresh", () => { cache.clear(); checkpoints.refresh(); scheduleAnnotate(vscode.window.activeTextEditor); }),
    vscode.commands.registerCommand("alog.toggleAnnotations", async () => {
      const cfg = vscode.workspace.getConfiguration("alog");
      await cfg.update("lineAnnotations", !cfg.get("lineAnnotations", true), vscode.ConfigurationTarget.Global);
    }),
  );

  // New checkpoints (and decisions added later) refresh the view and the annotations.
  for (const root of workspaceProjects()) {
    const watcher = vscode.workspace.createFileSystemWatcher(new vscode.RelativePattern(root, ".alog/repo/refs/**"));
    let t;
    const changed = () => { clearTimeout(t); t = setTimeout(() => { cache.clear(); checkpoints.refresh(); scheduleAnnotate(vscode.window.activeTextEditor); }, 500); };
    watcher.onDidChange(changed); watcher.onDidCreate(changed); watcher.onDidDelete(changed);
    context.subscriptions.push(watcher);
    webURL(root); // start it now, so hovers can show the real localhost link
  }
  scheduleAnnotate(vscode.window.activeTextEditor);
}

function deactivate() {
  for (const { proc } of webServers.values()) proc.kill();
  webServers.clear();
}

module.exports = { activate, deactivate };
