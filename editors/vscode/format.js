// Pure formatting for the alog extension: no VS Code API here, so it can be
// tested with plain Node (see format.test.js).
"use strict";

const ICON = { turn: "◆", gap: "◇", baseline: "○", rewind: "↺", step: "▸" };

function short(h, n = 7) { return (h || "").slice(0, n); }

function firstLine(s) { return (s || "").trim().split("\n")[0].trim(); }

function clip(s, n) {
  s = (s || "").replace(/\s+/g, " ").trim();
  return s.length > n ? s.slice(0, n - 1) + "…" : s;
}

// ago turns a date into "just now", "5 min ago", "3 h ago", "2 days ago" or a date.
function ago(date, now = new Date()) {
  const d = new Date(date);
  const s = Math.max(0, (now - d) / 1000);
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`;
  if (s < 86400 * 14) return `${Math.floor(s / 86400)} ${Math.floor(s / 86400) === 1 ? "day" : "days"} ago`;
  return d.toISOString().slice(0, 10);
}

function duration(start, end) {
  if (!start || !end) return "";
  const s = Math.round((new Date(end) - new Date(start)) / 1000);
  if (s < 90) return `${s}s`;
  if (s < 5400) return `${Math.round(s / 60)} min`;
  return `${(s / 3600).toFixed(1)} h`;
}

function title(n) {
  switch (n.kind) {
    case "turn": return `Turn ${n.turn}`;
    case "gap": return "Edited outside agent turns";
    case "baseline": return "Baseline";
    case "rewind": return `Restored to ${short(n.target)}`;
    case "step": return `Turn ${n.turn} · step ${n.step}`;
    default: return "Snapshot";
  }
}

// annotation is the faint text shown at the end of the current line.
function annotation(origin, now) {
  if (!origin) return "";
  if (origin.uncommitted) return "● changed since the last checkpoint (not recorded yet)";
  const n = origin.record || {};
  const when = ago(origin.snapshot.date, now);
  switch (n.kind) {
    case "turn": {
      const prompt = firstLine(n.prompt);
      return `◆ ${n.agent || "agent"} · turn ${n.turn} · ${when}` + (prompt ? ` · “${clip(prompt, 70)}”` : "");
    }
    case "gap": return `◇ edited outside agent turns · ${when}`;
    case "baseline": return `○ already there when alog started · ${when}`;
    case "rewind": return `↺ restored by a rewind · ${when}`;
    default: return `· ${short(origin.snapshot.hash)} · ${when}`;
  }
}

// relevant keeps decisions that name path in their files, or all of them when
// none do (the same rule as `alog why`).
function relevant(decisions, path) {
  const hits = (decisions || []).filter((d) => (d.files || []).some((f) => f === path || f.endsWith("/" + path) || path.endsWith("/" + f)));
  return hits.length ? hits : decisions || [];
}

// escapeMd makes recorded text safe to put inside Markdown: prompts and
// decisions are data, never formatting or links.
function escapeMd(s) {
  return (s || "").replace(/[\\`*_{}\[\]()#+\-.!|<>~&]/g, "\\$&");
}

function gitLabel(g) {
  if (!g) return "";
  return `${g.branch || "detached"}${g.head ? "@" + short(g.head) : ""}`;
}

// hover builds the Markdown card for a line: who wrote it, the prompt, the
// session, the decisions, and links to the web view and to restore.
// links: command URIs for { open, why, restore }. They are commands, not http
// links, so the extension opens the system's browser (vscode.env.openExternal)
// instead of whatever the editor would do with a localhost URL.
function hover(origin, path, line, links, now) {
  const out = [];
  if (!origin) return "";
  if (origin.uncommitted) {
    out.push("**● Not recorded yet**", "", "This line changed after the last checkpoint. alog records it at the next agent turn (or as an edit outside agent turns).");
    return out.join("\n");
  }
  const n = origin.record || {};
  const e = origin.snapshot;
  const head = `**${ICON[n.kind] || ""} ${escapeMd(title(n))}**` + (n.agent ? ` · ${escapeMd(n.agent)}` : "");
  out.push(head, "");

  const meta = [];
  if (n.session) meta.push(`session \`${short(n.session, 12)}\``);
  meta.push(escapeMd(new Date(e.date).toLocaleString()));
  const dur = duration(n.started_at, n.ended_at);
  if (dur) meta.push(dur);
  if (n.git_after) meta.push(`git \`${gitLabel(n.git_after)}\``);
  meta.push(`checkpoint \`${short(e.hash)}\``);
  out.push(meta.join(" · "), "");

  if (n.kind === "turn") {
    const prompt = (n.prompt || "").trim();
    out.push("**Prompt**", "");
    if (prompt) {
      const cut = prompt.length > 600 ? prompt.slice(0, 599) + "…" : prompt;
      const lines = cut.split("\n").slice(0, 12).map((l) => l.trim()).filter(Boolean);
      out.push(lines.map((l) => "> " + escapeMd(l)).join("  \n"), "");
    } else {
      out.push("_no prompt captured_", "");
    }
    const ds = relevant(n.decisions, path);
    if (ds.length) {
      out.push("**Decisions**", "");
      for (const d of ds.slice(0, 6)) {
        let item = `- ${escapeMd(clip(d.what, 140))}`;
        if (d.why) item += ` — _${escapeMd(clip(d.why, 160))}_`;
        for (const a of d.alternatives || []) item += `  \n  rejected: ${escapeMd(clip(a.option, 80))}` + (a.rejected_because ? ` (${escapeMd(clip(a.rejected_because, 100))})` : "");
        if (d.revisit) item += `  \n  ⚠ revisit: ${escapeMd(clip(d.revisit, 120))}`;
        if (d.source) item += `  \n  _inferred by ${escapeMd(d.source.replace(/^model:/, ""))} from what the agent wrote_`;
        out.push(item);
      }
      if (ds.length > 6) out.push(`- … ${ds.length - 6} more`);
      out.push("");
    } else if (n.summary) {
      out.push("**Agent summary**", "", escapeMd(clip(n.summary, 300)), "");
    }
    for (const fx of n.effects || []) {
      out.push(`⚠ step ${fx.step} reached outside the project: **${escapeMd(fx.label)}** \`${clip(fx.detail, 80).replace(/`/g, "'")}\``);
    }
    if ((n.effects || []).length) out.push("");
  } else if (n.kind === "gap") {
    out.push("Written between agent turns: by a person, another tool, or an agent alog isn't tracking.", "");
  } else if (n.kind === "baseline") {
    out.push("Already there when alog started tracking this project. Use `git blame` for older history.", "");
  }

  const actions = [];
  if (links.open) actions.push(`[$(globe) Open in alog web](${links.open} "Open this turn in your browser")`);
  if (links.why) actions.push(`[$(search) Why this line](${links.why} "Open this line's history in your browser")`);
  if (links.restore) actions.push(`[$(history) Restore to this checkpoint…](${links.restore} "Asks twice before changing any file")`);
  out.push(actions.join(" · "));
  return out.join("\n");
}

// confirmDetail is the body of the first restore confirmation.
function confirmDetail(plan, max = 8) {
  const lines = [];
  lines.push(`${plan.changes.length} ${plan.changes.length === 1 ? "file" : "files"} will change:`);
  for (const c of plan.changes.slice(0, max)) lines.push(`  ${c.action.padEnd(7)} ${c.path}`);
  if (plan.changes.length > max) lines.push(`  … and ${plan.changes.length - max} more`);
  lines.push("");
  lines.push(plan.unsaved
    ? "Your current changes (including unsaved editors) are saved as a checkpoint first, so you can undo this."
    : "The current state is a checkpoint already, so you can undo this.");
  if (plan.effects.length) {
    lines.push("", "⚠ These happened after that point. Restoring files can't undo them:");
    for (const fx of plan.effects.slice(0, 6)) lines.push(`  turn ${fx.turn} step ${fx.step} · ${fx.label}: ${clip(fx.detail, 70)}`);
  }
  if (plan.open_turns.length) {
    const t = plan.open_turns.map((s) => `${s.agent} turn ${s.turn}`).join(", ");
    lines.push("", `⚠ An agent is working right now (${t}). Restoring under it can confuse its next steps.`);
  }
  if (plan.git_then) lines.push("", `Note: your git is at ${short(plan.git_now)} but was at ${short(plan.git_then)} then. alog doesn't touch .git.`);
  return lines.join("\n");
}

// treeLabel / treeDescription describe a checkpoint in the sidebar.
function treeLabel(item) {
  const n = item.record || {};
  if (n.kind === "turn") {
    const p = firstLine(n.prompt);
    return `Turn ${n.turn} · ${p ? clip(p, 60) : "no prompt"}`;
  }
  return title(n);
}

function treeDescription(item, now) {
  const n = item.record || {};
  const bits = [];
  if (n.agent) bits.push(n.agent);
  bits.push(ago(item.date, now));
  const dec = (n.decisions || []).length;
  if (dec) bits.push(`${dec} ${dec === 1 ? "decision" : "decisions"}`);
  if ((n.effects || []).length) bits.push("⚠");
  return bits.join(" · ");
}

module.exports = { annotation, hover, confirmDetail, treeLabel, treeDescription, relevant, escapeMd, ago, title, short, firstLine, clip };
