// Runs extension.js against a mock of the VS Code API, with the real alog
// binary (ALOG_BIN) and a real scratch project (ALOG_PROJECT).
// Skipped when those aren't set; see the Go test in cmd/alog for setup.
"use strict";
const test = require("node:test");
const assert = require("node:assert");
const Module = require("module");
const fs = require("fs");
const path = require("path");

const BIN = process.env.ALOG_BIN, ROOT = process.env.ALOG_PROJECT;

// ---- a minimal vscode mock ----
const answers = [];       // scripted replies to showWarningMessage / showInformationMessage
const shown = [];         // every message shown: {kind, text, detail}
const commands = {};
const decorations = [];   // last setDecorations call
const opened = [];
class EventEmitter { constructor() { this.fns = []; this.event = (fn) => this.fns.push(fn); } fire() { this.fns.forEach((f) => f()); } }
class Range { constructor(a, b) { this.start = a; this.end = b; } }
class MarkdownString { constructor(v) { this.value = v; } }
const doc = {
  uri: { scheme: "file", fsPath: path.join(ROOT || "/x", "app.go"), toString() { return "file://" + this.fsPath; } },
  version: 1, isDirty: false,
  getText() { return fs.readFileSync(this.uri.fsPath, "utf8"); },
  lineAt(l) { return { range: { end: { line: l, character: 99 } } }; },
  save: async () => true,
};
const editor = {
  document: doc, selections: [{}], selection: { active: { line: 1 }, start: { line: 1 }, end: { line: 1 } },
  setDecorations(_type, opts) { decorations.length = 0; decorations.push(...opts); },
};
const vscode = {
  EventEmitter, Range, MarkdownString,
  ThemeColor: class {}, ThemeIcon: class {}, TreeItem: class { constructor(l) { this.label = l; } },
  TreeItemCollapsibleState: { Expanded: 2 }, DecorationRangeBehavior: { ClosedClosed: 1 }, ConfigurationTarget: { Global: 1 },
  RelativePattern: class {},
  Uri: { parse: (s) => ({ toString: () => s }) }, // the real Uri may re-encode the #route; the page decodes it
  env: { openExternal: async (u) => { opened.push(String(u)); return true; } },
  workspace: {
    workspaceFolders: [{ uri: { fsPath: ROOT } }], textDocuments: [doc],
    getConfiguration: () => ({ get: (k, d) => (k === "path" ? BIN : d), update: async () => {} }),
    onDidChangeConfiguration: () => ({ dispose() {} }),
    createFileSystemWatcher: () => ({ onDidChange() {}, onDidCreate() {}, onDidDelete() {}, dispose() {} }),
  },
  window: {
    activeTextEditor: editor,
    createOutputChannel: () => ({ appendLine() {}, dispose() {} }),
    createTextEditorDecorationType: () => ({ dispose() {} }),
    registerTreeDataProvider: () => ({ dispose() {} }),
    onDidChangeTextEditorSelection: (fn) => { vscode._nudge = () => fn({ textEditor: editor }); return { dispose() {} }; },
    onDidChangeActiveTextEditor: () => ({ dispose() {} }),
    showWarningMessage: async (text, opts, ...items) => { shown.push({ kind: "warn", text, detail: opts && opts.detail, items }); return answers.shift(); },
    showInformationMessage: async (text, ...items) => { shown.push({ kind: "info", text, items }); return answers.shift(); },
    showErrorMessage: async (text) => { shown.push({ kind: "error", text }); },
    showQuickPick: async () => undefined,
  },
  commands: { registerCommand: (id, fn) => { commands[id] = fn; return { dispose() {} }; } },
};
const load = Module._load;
Module._load = function (req, ...rest) { return req === "vscode" ? vscode : load.call(this, req, ...rest); };

const wait = (ms) => new Promise((r) => setTimeout(r, ms));

test("extension against a real project", { skip: !BIN || !ROOT }, async () => {
  const ext = require("./extension.js");
  const ctx = { subscriptions: [] };
  ext.activate(ctx);
  try {
    // 1. The annotation on line 2 names the turn and its prompt; the hover has
    //    the prompt, decisions, a localhost link and a restore link.
    for (let i = 0; i < 150 && !decorations.length; i++) {
      await wait(100);
      if (i % 10 === 9) vscode._nudge && vscode._nudge(); // redraw, as a cursor move would
    }
    assert.strictEqual(decorations.length, 1, "annotation shown");
    const d = decorations[0];
    assert.match(d.renderOptions.after.contentText, /◆ claude-code · turn 1 · .* · “make b bold”/);
    const md = d.hoverMessage.value;
    assert.match(md, /> make b bold/);
    assert.match(md, /Uppercase b/);
    assert.match(md, /\[\$\(globe\) Open in alog web\]\(command:alog\.openCheckpoint\?/);
    assert.match(md, /\[\$\(search\) Why this line\]\(command:alog\.openWhy\?/);
    assert.match(md, /\(command:alog\.restore\?/);
    assert.ok(!/https?:\/\//.test(md), "no raw URL in the card");
    assert.deepStrictEqual(d.hoverMessage.isTrusted, { enabledCommands: ["alog.restore", "alog.openCheckpoint", "alog.openWhy"] });

    // Clicking the links opens the system browser on the localhost page.
    const linkArgs = (cmd) => JSON.parse(decodeURIComponent(md.match(new RegExp(`command:${cmd}\\?([^)\\s]+)`))[1]));
    await commands["alog.openCheckpoint"](...linkArgs("alog.openCheckpoint"));
    await commands["alog.openWhy"](...linkArgs("alog.openWhy"));
    assert.match(opened[0], /^http:\/\/127\.0\.0\.1:\d+\/#\/s\/[0-9a-f]{40}$/);
    assert.match(opened[1], /^http:\/\/127\.0\.0\.1:\d+\/#\/why\/app\.go(%3A|:)2$/);
    opened.length = 0;

    // 2. The restore link's arguments, as VS Code would pass them.
    const args = JSON.parse(decodeURIComponent(md.match(/command:alog\.restore\?([^)\s]+)/)[1]));
    const baseline = JSON.parse(require("child_process").execFileSync(BIN, ["log", "--json", "--dir", ROOT])).pop().hash;

    // 3. Cancel at the second confirmation: nothing changes.
    answers.push("Restore…", undefined);
    await commands["alog.restore"](ROOT, baseline);
    assert.strictEqual(shown.filter((s) => s.kind === "warn").length, 2, "asked twice");
    assert.match(shown[0].text, /Restore .* to the baseline/);
    assert.match(shown[0].detail, /1 file will change:\n  revert  app\.go/);
    assert.match(shown[1].text, /^Are you sure\? 1 file/);
    assert.strictEqual(fs.readFileSync(path.join(ROOT, "app.go"), "utf8"), "a\nB!\nc\n", "cancelled: unchanged");

    // 4. Confirm twice: restored, and the notification offers Undo.
    shown.length = 0;
    answers.push("Restore…", "Yes, restore", undefined);
    await commands["alog.restore"](ROOT, baseline);
    assert.strictEqual(fs.readFileSync(path.join(ROOT, "app.go"), "utf8"), "a\nb\nc\n", "restored");
    const done = shown.find((s) => s.kind === "info");
    assert.match(done.text, /restored the baseline .*1 file changed/);
    assert.deepStrictEqual(done.items, ["Undo", "Open in alog web"]);

    // 5. Restore to turn 1, then press Undo on the notification: Undo asks
    //    twice too, and puts the files back as they were (the baseline).
    shown.length = 0;
    answers.push("Restore…", "Yes, restore", "Undo", "Restore…", "Yes, restore", undefined);
    await commands["alog.restore"](ROOT, args[1]); // turn 1's checkpoint, from the hover link
    assert.strictEqual(shown.filter((s) => s.kind === "warn").length, 4, "restore and undo each asked twice");
    assert.strictEqual(fs.readFileSync(path.join(ROOT, "app.go"), "utf8"), "a\nb\nc\n", "undo went back");

    // 6. The arguments from the hover link point at turn 1, as shown.
    assert.strictEqual(args[0], ROOT);

    // 7. Opening a checkpoint opens the localhost URL.
    await commands["alog.openCheckpoint"](ROOT, baseline);
    assert.match(opened[0], /^http:\/\/127\.0\.0\.1:\d+\/#\/s\/[0-9a-f]{40}$/);
  } finally {
    ext.deactivate();
  }
});
