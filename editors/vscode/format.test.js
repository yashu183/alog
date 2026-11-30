"use strict";
const test = require("node:test");
const assert = require("node:assert");
const f = require("./format.js");

const now = new Date("2026-11-30T12:00:00Z");
const turn = {
  snapshot: { hash: "3f2a1b9c0000000000000000000000000000abcd", date: "2026-11-30T09:00:00Z" },
  record: {
    kind: "turn", agent: "claude-code", session: "be0ee2ec-206b-4524", turn: 7,
    prompt: "add rate limiting [click](javascript:alert(1)) *now*\nsecond line",
    started_at: "2026-11-30T08:54:00Z", ended_at: "2026-11-30T09:00:00Z",
    git_after: { branch: "main", head: "e4f5a6b7c8" },
    decisions: [
      { what: "Token bucket", why: "reusable", files: ["src/limit.ts"], alternatives: [{ option: "Redis", rejected_because: "new infra" }] },
      { what: "Unrelated", files: ["other.ts"], source: "model:qwen3:8b" },
    ],
    effects: [{ step: 4, label: "git push", detail: "git push origin main" }],
  },
};

test("annotation", () => {
  assert.strictEqual(f.annotation(turn, now), "◆ claude-code · turn 7 · 3 h ago · “add rate limiting [click](javascript:alert(1)) *now*”");
  assert.match(f.annotation({ uncommitted: true }), /not recorded yet/);
  assert.match(f.annotation({ snapshot: turn.snapshot, record: { kind: "gap" } }, now), /^◇ edited outside agent turns/);
  assert.strictEqual(f.annotation(null), "");
});

test("hover escapes recorded text and links actions", () => {
  const md = f.hover(turn, "src/limit.ts", 12, { open: "command:alog.openCheckpoint?%5B%5D", why: "command:alog.openWhy?%5B%5D", restore: "command:alog.restore?%5B%5D" }, now);
  assert.ok(!md.includes("[click](javascript"), "prompt text must not become a link");
  assert.ok(md.includes("\\[click\\]\\(javascript:alert\\(1\\)\\)"));
  assert.ok(md.includes("> add rate limiting") && md.includes("> second line"));
  assert.ok(md.includes("Token bucket") && !md.includes("Unrelated"), "only decisions about this file");
  assert.ok(md.includes("rejected: Redis"));
  assert.ok(md.includes("session `be0ee2ec-206`") && md.includes("git `main@e4f5a6b`") && md.includes("6 min"));
  assert.ok(md.includes("**git push**"));
  assert.ok(md.includes("[$(globe) Open in alog web](command:alog.openCheckpoint?%5B%5D "));
  assert.ok(md.includes("[$(search) Why this line](command:alog.openWhy?%5B%5D "));
  assert.ok(md.includes("[$(history) Restore to this checkpoint…](command:alog.restore?%5B%5D "));
  assert.ok(!md.includes("http://"), "no raw URL in the card");
});

test("confirmDetail", () => {
  const plan = {
    changes: [{ action: "revert", path: "a.go" }, { action: "delete", path: "b.go" }],
    unsaved: true, effects: [{ turn: 9, step: 2, label: "deploy", detail: "kubectl apply -f k8s" }],
    open_turns: [{ agent: "claude-code", session: "s", turn: 23 }], git_now: "aaaaaaa1", git_then: "bbbbbbb2",
  };
  const d = f.confirmDetail(plan);
  assert.match(d, /^2 files will change:/);
  assert.match(d, /revert  a\.go/);
  assert.match(d, /saved as a checkpoint first/);
  assert.match(d, /turn 9 step 2 · deploy/);
  assert.match(d, /agent is working right now \(claude-code turn 23\)/);
  assert.match(d, /doesn't touch \.git/);
});

test("tree", () => {
  const item = { hash: "x", date: "2026-11-30T11:58:00Z", record: turn.record };
  assert.strictEqual(f.treeLabel(item), "Turn 7 · add rate limiting [click](javascript:alert(1)) *now*");
  assert.strictEqual(f.treeDescription(item, now), "claude-code · 2 min ago · 2 decisions · ⚠");
  assert.strictEqual(f.treeLabel({ record: { kind: "gap" } }), "Edited outside agent turns");
});
