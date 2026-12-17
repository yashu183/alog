// alog web view. Everything recorded (prompts, decisions, diffs) is inserted
// with textContent, never as HTML.
"use strict";

const $ = (id) => document.getElementById(id);
const timeline = $("timeline"), detail = $("detail");
let items = [], selected = "", headSeen = "";
// session: what this server shows (timeline: a project is open) and the
// token every write needs.
let session = { timeline: true, token: "" };

// el("div", {class: "x"}, "text", child, …): strings become text nodes.
function el(tag, attrs, ...kids) {
  const n = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === "class") n.className = v;
    else n.setAttribute(k, v);
  }
  for (const k of kids.flat(Infinity)) {
    if (k === undefined || k === null || k === false) continue;
    n.append(k instanceof Node ? k : document.createTextNode(String(k)));
  }
  return n;
}

// ---------- Markdown (see md.js: an AST of plain objects, built with textContent) ----------

function mdInline(nodes) {
  return nodes.map((n) => {
    switch (n.t) {
      case "text": return document.createTextNode(n.v);
      case "code": return el("code", {}, n.v);
      case "strong": return el("strong", {}, mdInline(n.c));
      case "em": return el("em", {}, mdInline(n.c));
      case "del": return el("del", {}, mdInline(n.c));
      case "a": return el("a", { href: n.href, target: "_blank", rel: "noopener noreferrer" }, mdInline(n.c));
      default: return document.createTextNode("");
    }
  });
}

function mdBlocks(nodes) {
  return nodes.map((b) => {
    switch (b.t) {
      case "p": return el("p", {}, mdInline(b.c));
      case "h": return el("h" + Math.min(6, b.level + 2), {}, mdInline(b.c)); // keep them below the page's own headings
      case "hr": return el("hr", {});
      case "pre": return el("pre", { class: "code" }, el("code", { "data-lang": b.lang || null }, b.v));
      case "quote": return el("blockquote", {}, mdBlocks(b.c));
      case "ul": case "ol":
        return el(b.t, { start: b.t === "ol" && b.start !== 1 ? String(b.start) : null },
          b.items.map((it) => el("li", {}, Array.isArray(it) && it.length && it[0].t && "c" in it[0] && ["p", "ul", "ol", "pre", "quote", "h", "table", "hr"].includes(it[0].t) ? mdBlocks(it) : mdInline(it))));
      case "table":
        return el("div", { class: "table-wrap" }, el("table", {},
          el("thead", {}, el("tr", {}, b.head.map((c, i) => el("th", { style: null, class: b.align[i] ? "al-" + b.align[i] : null }, mdInline(c))))),
          el("tbody", {}, b.rows.map((r) => el("tr", {}, r.map((c, i) => el("td", { class: b.align[i] ? "al-" + b.align[i] : null }, mdInline(c))))))));
      default: return document.createTextNode("");
    }
  });
}

const markdown = (text) => el("div", { class: "md" }, mdBlocks(md.parse(text || "")));
const mdLine = (text) => mdInline(md.inline(text || ""));

// ---------- prompts the agent's harness sent (task notifications, subagent reports) ----------

// parseTagged recognises prompts that are one XML-like message, e.g.
// <task-notification><status>failed</status>…</task-notification>. These come
// from the agent's tooling, not from a person. Returns null for normal prompts.
function parseTagged(text) {
  const m = (text || "").trim().match(/^<([a-zA-Z][\w-]*)((?:\s+[\w-]+="[^"]*")*)\s*>([\s\S]*?)(?:<\/\1>\s*)?$/);
  if (!m) return null;
  const attrs = {};
  for (const a of m[2].matchAll(/([\w-]+)="([^"]*)"/g)) attrs[a[1]] = a[2];
  const fields = [];
  const body = m[3].replace(/<([a-zA-Z][\w-]*)>([\s\S]*?)<\/\1>/g, (_, name, value) => { fields.push({ name, value: value.trim() }); return ""; });
  return { tag: m[1], attrs, fields, body: dedent(body).trim() };
}

function dedent(s) {
  const lines = s.split("\n");
  const ind = Math.min(...lines.filter((l) => l.trim()).map((l) => l.match(/^ */)[0].length));
  return Number.isFinite(ind) && ind > 0 ? lines.map((l) => l.slice(ind)).join("\n") : s;
}

const field = (t, name) => (t.fields.find((f) => f.name === name) || {}).value || "";
const TAG_TITLES = { "task-notification": "Background task finished", "agent-message": "Report from a subagent" };
const humanTag = (tag) => TAG_TITLES[tag] || tag.replace(/[-_]+/g, " ").replace(/^./, (c) => c.toUpperCase());

// promptTitle is the one-line label for the timeline and search.
function promptTitle(prompt) {
  const t = parseTagged(prompt);
  if (!t) return null;
  if (t.tag === "task-notification") {
    const status = field(t, "status");
    return `⚙ ${field(t, "summary") || "Background task finished"}${status && !field(t, "summary").toLowerCase().includes(status) ? " · " + status : ""}`;
  }
  if (t.tag === "agent-message") return `↩ Report from a subagent${t.attrs.from ? " · " + t.attrs.from.slice(0, 7) : ""}`;
  return `✉ ${humanTag(t.tag)}`;
}

function statusPill(status) {
  if (!status) return null;
  const cls = /^(completed|success|succeeded|done|ok)$/i.test(status) ? "ok" : /^(failed|error|killed|timeout|cancelled)$/i.test(status) ? "bad" : "run";
  return el("span", { class: "pill " + cls }, status);
}

// promptView renders a prompt: Markdown, or a card for a harness message.
function promptView(prompt) {
  const t = parseTagged(prompt);
  if (!t) return el("div", { class: "prompt-box" }, markdown(prompt.trim()));
  const summary = field(t, "summary");
  const rest = t.fields.filter((f) => f.name !== "summary" && f.name !== "status");
  let body = t.body, note = "";
  // Subagent reports start with a fixed preamble from the harness; show it as a note.
  const pre = body.match(/^\[[^\]]+\][\s\S]*?(The report follows:)\s*/);
  if (pre) { note = pre[0].replace(/\s+/g, " ").trim(); body = body.slice(pre[0].length); }
  return el("div", { class: "notice" },
    el("div", { class: "notice-head" },
      el("span", { class: "kind" }, humanTag(t.tag)),
      statusPill(field(t, "status")),
      t.attrs.from && el("span", { class: "from" }, `from ${t.attrs.from}`),
      el("span", { class: "actions" }, copyButton(() => prompt.trim(), "Copy raw"))),
    el("div", { class: "notice-body" },
      summary && el("div", { class: "notice-summary" }, mdLine(summary)),
      note && el("div", { class: "notice-note" }, note),
      body && markdown(body),
      rest.length > 0 && el("dl", { class: "fields" }, rest.map((f) => [el("dt", {}, f.name.replace(/-/g, " ")), el("dd", {}, f.value)]))));
}

// ---------- copy to clipboard (plain Markdown) ----------

async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    const ta = el("textarea", { style: null });
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.className = "offscreen";
    document.body.append(ta);
    ta.select();
    document.execCommand("copy");
    ta.remove();
  }
}

function copyButton(getText, label = "Copy", title) {
  const b = el("button", { class: "copy", type: "button", title: title || "Copy as Markdown" }, label);
  b.addEventListener("click", async (ev) => {
    ev.preventDefault();
    ev.stopPropagation(); // inside <summary>: don't fold the diff
    await copyText(getText());
    b.classList.add("done");
    b.lastChild.textContent = "Copied";
    setTimeout(() => { b.classList.remove("done"); b.lastChild.textContent = label; }, 1400);
  });
  return b;
}

function decisionMarkdown(d) {
  const out = [`- **${d.what}**` + (d.why ? ` — ${d.why}` : "")];
  for (const a of d.alternatives || []) out.push(`  - rejected: ${a.option}${a.rejected_because ? ` (${a.rejected_because})` : ""}`);
  const meta = [d.confidence && `confidence: ${d.confidence}`, d.reversible != null && `reversible: ${d.reversible ? "yes" : "no"}`,
    (d.files || []).length && `files: ${d.files.map((f) => "`" + f + "`").join(", ")}`].filter(Boolean);
  if (meta.length) out.push(`  - ${meta.join(" · ")}`);
  if (d.revisit) out.push(`  - ⚠ revisit: ${d.revisit}`);
  if (d.evidence) out.push(`  - inferred by ${(d.source || "").replace(/^model:/, "")} from: “${d.evidence}”`);
  return out.join("\n");
}

// turnMarkdown is the whole snapshot as a Markdown document, for pasting into
// a PR description, a ticket or a chat.
function turnMarkdown(t, patch) {
  const n = t.record || {}, e = t.snapshot;
  const out = [`## ${title(n)}${n.agent ? " · " + n.agent : ""}`, ""];
  const meta = [`checkpoint \`${short(e.hash)}\``, new Date(e.date).toLocaleString()];
  if (n.session) meta.push(`session \`${short(n.session, 12)}\``);
  if (n.git_after) meta.push(`git \`${n.git_after.branch || "detached"}${n.git_after.head ? "@" + short(n.git_after.head) : ""}\``);
  out.push(meta.join(" · "), "");
  if (n.prompt) out.push("### Prompt", "", n.prompt.trim(), "");
  if ((n.decisions || []).length) out.push("### Decisions", "", ...n.decisions.map(decisionMarkdown), "");
  if ((n.effects || []).length) out.push("### Reached outside the project", "", ...n.effects.map((f) => `- step ${f.step} · ${f.label}: \`${f.detail}\``), "");
  if (n.summary) out.push("### Agent summary", "", n.summary.trim(), "");
  if ((t.steps || []).length) out.push("### Steps", "", ...t.steps.map((s) => `${s.step}. ${s.tool}${s.detail ? " `" + s.detail + "`" : ""}${s.error ? " — failed: " + s.error : ""}`), "");
  if ((e.files || []).length) out.push("### Files", "", ...e.files.map((f) => `- \`${f.path}\` ${f.binary ? "(binary)" : `+${f.added} −${f.deleted}`}`), "");
  if (patch) out.push("### Diff", "", "```diff", patch.trimEnd(), "```", "");
  return out.join("\n").trimEnd() + "\n";
}

// tlp is the project the Timeline shows: its root, from the page's ?p=,
// or "" for this server's own. withP carries it on timeline links and calls.
// tsn is the session the turn list is narrowed to ("" for all of them).
let tlp = "", tlpLoaded = null, tsn = "";
function withP(path) {
  const q = new URLSearchParams();
  if (tlp) q.set("p", tlp);
  if (tsn && !path.startsWith("/api/")) q.set("sn", tsn);
  const qs = q.toString();
  return qs ? `${path}${path.includes("?") ? "&" : "?"}${qs}` : path;
}

async function api(path) {
  const r = await fetch(path, { headers: { Accept: "application/json" } });
  const data = await r.json().catch(() => ({ error: r.statusText }));
  if (!r.ok) throw new Error(data.error || r.statusText);
  return data;
}

// post sends a write. The token proves the request comes from this page.
async function post(path, body) {
  const r = await fetch(path, {
    method: "POST",
    headers: { Accept: "application/json", "Content-Type": "application/json", "X-Alog-Token": session.token },
    body: JSON.stringify(body || {}),
  });
  const data = await r.json().catch(() => ({ error: r.statusText }));
  if (!r.ok) throw new Error(data.error || r.statusText);
  return data;
}

const short = (h, n = 7) => (h || "").slice(0, n);
const firstLine = (s) => (s || "").trim().split("\n")[0];
const dayFmt = new Intl.DateTimeFormat(undefined, { weekday: "short", month: "short", day: "numeric", year: "numeric" });
const timeFmt = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit" });
const fullFmt = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });
const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;
const ICON = { turn: "◆", gap: "◇", baseline: "○", rewind: "↺", step: "▸" };

function title(n) {
  switch (n.kind) {
    case "turn": return `Turn ${n.turn}`;
    case "gap": return "Outside agent turns";
    case "baseline": return n.fork_of ? "Baseline (fork)" : "Baseline";
    case "rewind": return `Rewound to ${short(n.target)}`;
    case "step": return `Turn ${n.turn} · step ${n.step}`;
    default: return "Snapshot";
  }
}

// ---------- timeline ----------

function itemRow(it, extra) {
  const n = it.record || {};
  const dec = n.decisions || [];
  const logged = dec.filter((d) => !d.source).length, inferred = dec.length - logged;
  const prompt = n.kind === "turn" ? firstLine(n.prompt) : "";
  const files = (it.files || []).length;
  return el("a", { class: "item" + (it.hash === selected ? " sel" : ""), href: withP(`/s/${it.hash}`), "data-hash": it.hash },
    el("div", { class: "top" },
      el("span", { class: "icon " + (n.kind || "") }, ICON[n.kind] || "·"),
      el("span", { class: "n" }, title(n)),
      n.agent && el("span", {}, n.agent),
      el("span", { class: "time", title: fullFmt.format(new Date(it.date)) }, timeFmt.format(new Date(it.date)))),
    n.kind === "turn" && el("div", { class: "prompt" + (prompt ? "" : " none") },
      promptTitle(n.prompt) ? el("span", { class: "sys" }, promptTitle(n.prompt)) : prompt ? mdLine(prompt) : "no prompt captured"),
    extra,
    el("div", { class: "badges" },
      logged > 0 && el("span", { class: "badge dec", title: "decisions the agent logged itself" }, `${logged} logged`),
      inferred > 0 && el("span", { class: "badge inf", title: "decisions inferred from what the agent wrote" }, `${inferred} inferred`),
      (n.effects || []).length > 0 && el("span", { class: "badge fx", title: (n.effects || []).map((f) => f.label + ": " + f.detail).join("\n") }, `⚠ ${(n.effects || []).map((f) => f.label).join(", ")}`),
      files > 0 && el("span", { class: "badge" }, plural(files, "file", "files"))));
}

function renderTimeline() {
  timeline.replaceChildren(tlCrumb());
  const list = tsn ? items.filter((it) => (it.record || {}).session === tsn) : items;
  if (!list.length) { timeline.append(el("div", { class: "empty" }, "Nothing recorded yet.")); return; }
  let day = "", session = "";
  for (const it of list) {
    const d = dayFmt.format(new Date(it.date));
    if (d !== day) { day = d; session = ""; timeline.append(el("div", { class: "day" }, d)); }
    const n = it.record || {};
    if (n.kind === "turn" && n.session !== session && !tsn) {
      session = n.session;
      timeline.append(el("div", { class: "session" }, `${n.agent} · ${short(n.session, 12)}`));
    }
    timeline.append(itemRow(it));
  }
}

function renderHits(data, q) {
  timeline.replaceChildren(tlCrumb(), el("div", { class: "day" }, `${plural(data.hits.length, "match", "matches")} for “${q}”`));
  if (!data.hits.length) { timeline.append(el("div", { class: "empty" }, "No matches. Words must all appear; quote a phrase.")); return; }
  for (const h of data.hits) {
    const snips = (h.matches || []).slice(0, 4).map((m) =>
      el("div", { class: "snip" }, el("span", { class: "f" }, m.field), ...highlight(m.snippet, data.words)));
    timeline.append(itemRow(h.item, snips));
  }
}

// highlight returns text nodes with each search word wrapped in <b>.
function highlight(text, words) {
  if (!words.length) return [text];
  const lower = text.toLowerCase();
  const marks = new Array(text.length).fill(false);
  for (const w of words) {
    for (let i = lower.indexOf(w); i >= 0 && w; i = lower.indexOf(w, i + w.length)) {
      for (let j = i; j < i + w.length; j++) marks[j] = true;
    }
  }
  const out = [];
  for (let i = 0; i < text.length;) {
    let j = i;
    while (j < text.length && marks[j] === marks[i]) j++;
    out.push(marks[i] ? el("b", {}, text.slice(i, j)) : text.slice(i, j));
    i = j;
  }
  return out;
}

function markSelected() {
  for (const a of timeline.querySelectorAll(".item")) a.classList.toggle("sel", a.dataset.hash === selected);
  const cur = timeline.querySelector(".item.sel");
  if (cur) cur.scrollIntoView({ block: "nearest" });
}

// ---------- detail ----------

function header(n, e) {
  const bits = [n.agent, n.session && short(n.session, 12),
    n.git_after && `${n.git_after.branch || "detached"}${n.git_after.head ? "@" + short(n.git_after.head) : ""}`].filter(Boolean);
  let when = fullFmt.format(new Date(e.date));
  if (n.started_at && n.ended_at) {
    const s = Math.round((new Date(n.ended_at) - new Date(n.started_at)) / 1000);
    when += ` · ${s < 90 ? s + "s" : Math.round(s / 60) + " min"}`;
  }
  return el("div", {},
    el("div", { class: "head" }, el("h1", {}, `${ICON[n.kind] || ""} ${title(n)}`), el("span", { class: "meta" }, [when, ...bits].join(" · "))),
    el("div", { class: "hash" }, e.hash));
}

function decisionCard(d) {
  const alts = (d.alternatives || []).map((a) =>
    el("div", { class: "row" }, "rejected ", el("b", {}, mdLine(a.option)), a.rejected_because ? [" — ", ...mdLine(a.rejected_because)] : ""));
  const meta = [d.confidence && `confidence: ${d.confidence}`, d.reversible != null && `reversible: ${d.reversible ? "yes" : "no"}`,
    (d.files || []).length && `files: ${d.files.join(", ")}`].filter(Boolean);
  return el("div", { class: "decision" + (d.source ? " inferred" : "") },
    el("span", { class: "card-actions" }, copyButton(() => decisionMarkdown(d))),
    el("div", { class: "what" }, mdLine(d.what), d.source && el("span", { class: "tag" }, "inferred")),
    d.why && el("div", { class: "row" }, "why ", el("b", {}, mdLine(d.why))),
    alts,
    meta.length > 0 && el("div", { class: "row" }, meta.join(" · ")),
    d.revisit && el("div", { class: "revisit" }, "⚠ revisit: ", mdLine(d.revisit)),
    d.evidence && el("blockquote", { class: "evidence" }, "“", mdLine(d.evidence), "”"),
    d.source && el("div", { class: "src" }, `inferred by ${d.source.replace(/^model:/, "")} from what the agent wrote`));
}

function filesList(files) {
  return el("div", { class: "files" }, (files || []).map((f) =>
    el("div", {}, el("span", { class: "p" }, f.path),
      f.binary ? el("span", { class: "muted" }, "binary") : [el("span", { class: "a" }, `+${f.added}`), el("span", { class: "d" }, `−${f.deleted}`)])));
}

function diffView(patch) {
  const out = [];
  let cur = null, raw = null;
  for (const line of patch.split("\n")) {
    if (line.startsWith("diff --git ")) {
      const name = line.replace(/^diff --git a\/(.*) b\/.*$/, "$1");
      const pre = el("pre", {});
      const lines = [line];
      cur = pre;
      raw = lines;
      out.push(el("details", { class: "diff", open: out.length < 12 ? "" : false },
        el("summary", {}, el("span", {}, name), el("span", { class: "actions" }, copyButton(() => lines.join("\n").trimEnd() + "\n", "Copy patch", "Copy this file's diff as a patch (git apply)"))), pre));
      continue;
    }
    if (!cur) continue;
    raw.push(line);
    let cls = "l";
    if (line.startsWith("@@")) cls += " hunk";
    else if (/^(index |--- |\+\+\+ |new file|deleted file|similarity|old mode|new mode|Binary)/.test(line)) cls += " meta";
    else if (line.startsWith("+")) cls += " add";
    else if (line.startsWith("-")) cls += " del";
    cur.append(el("span", { class: cls }, line + "\n"));
  }
  return out;
}

async function showSnapshot(ref) {
  selected = ref; markSelected();
  detail.replaceChildren(el("div", { class: "muted" }, "Loading…"));
  let data;
  try { data = await api(withP(`/api/show/${encodeURIComponent(ref)}`)); }
  catch (err) { detail.replaceChildren(el("div", { class: "error" }, err.message)); return; }
  const t = data.turn, n = t.record || {}, e = t.snapshot;
  selected = e.hash; markSelected();
  const parts = [el("div", { class: "head-row" }, header(n, e),
    el("span", { class: "actions" },
      copyButton(() => e.hash, "Copy hash", "Copy the checkpoint hash"),
      copyButton(() => turnMarkdown(t, data.patch), "Copy as Markdown", "Copy this whole snapshot as Markdown")))];
  // Each section (heading + content) is one box, so hovering anywhere in it
  // reveals its copy button.
  let cur = null;
  const section = (name, hint, copy, ...extra) => {
    cur = el("section", { class: "sec" }, el("h2", {}, name, hint && el("span", { class: "hint" }, "  " + hint),
      (copy || extra.length) && el("span", { class: "actions" }, extra, copy && copyButton(copy))));
    parts.push(cur);
  };
  const add = (...nodes) => (cur ? cur.append(...nodes.flat()) : parts.push(...nodes.flat()));

  if (n.kind === "turn") {
    const tagged = n.prompt && parseTagged(n.prompt);
    section(tagged ? "Message" : "Prompt", tagged ? "sent by the agent's tooling, not typed by a person" : "", n.prompt && !tagged ? () => n.prompt.trim() : null);
    add(n.prompt ? promptView(n.prompt) : el("div", { class: "prompt-box" }, el("span", { class: "muted" }, "no prompt captured")));
    if ((n.decisions || []).length) {
      section("Decisions", n.extracted ? `inferred ones were read from the agent's own words by ${n.extracted.replace(/^model:/, "")}` : "",
        () => n.decisions.map(decisionMarkdown).join("\n"));
      add(...n.decisions.map(decisionCard));
    }
    if ((n.effects || []).length) {
      section("Reached outside the project", "restoring files can't undo these",
        () => n.effects.map((f) => `- step ${f.step} · ${f.label}: \`${f.detail}\``).join("\n"));
      add(...n.effects.map((f) => el("div", { class: "effect" }, `⚠ step ${f.step} · ${f.label}: `, el("code", {}, f.detail))));
    }
    if (n.summary) { section("Agent summary", "", () => n.summary.trim()); add(el("div", { class: "summary" }, markdown(n.summary.trim()))); }
    if ((t.steps || []).length) {
      section(`Steps (${t.steps.length})`);
      add(el("table", { class: "steps" }, t.steps.map((s) =>
        el("tr", { class: s.error ? "err" : "" },
          el("td", { class: "n" }, s.step), el("td", { class: "tool" }, s.tool),
          el("td", { class: "d" }, s.detail || "", s.error ? ` — ${s.error}` : ""),
          el("td", { class: "snap" }, s.snapshot ? el("a", { href: withP(`/s/${s.snapshot}`), class: "mono" }, "@" + short(s.snapshot)) : "")))));
    }
  } else if (n.kind === "gap") {
    add(el("p", { class: "muted" }, "Changed between agent turns: by you, another tool, or an agent alog isn't tracking."));
  } else if (n.kind === "baseline") {
    add(el("p", { class: "muted" }, "The project as it was when alog started tracking it.", n.fork_of ? ` Forked from ${n.fork_of}.` : ""));
  } else if (n.kind === "rewind") {
    add(el("p", { class: "muted" }, "Files put back as they were at ", el("a", { href: withP(`/s/${n.target}`), class: "mono" }, short(n.target)), "."));
  } else if (n.kind === "step") {
    add(el("p", { class: "muted" }, `The files right after step ${n.step} (${n.tool}) of turn ${n.turn}. The diff is against the previous step.`));
  }

  section(`Files (${(e.files || []).length})`);
  add((e.files || []).length ? filesList(e.files) : el("div", { class: "muted" }, "no file changes"));
  if (data.patch) {
    section("Diff", "", () => data.patch.trimEnd() + "\n",
      el("a", { class: "copy dl", href: withP(`/api/patch/${e.hash}`), download: `alog-${short(e.hash)}.patch`, title: "Download as a .patch file (git apply)" }, "Download .patch"));
    add(...diffView(data.patch));
  }
  detail.replaceChildren(...parts);
  detail.scrollTop = 0;
}

async function showWhy(spec) {
  $("why").value = spec;
  detail.replaceChildren(el("div", { class: "muted" }, "Looking…"));
  let data;
  try { data = await api(withP(`/api/why?spec=${encodeURIComponent(spec)}`)); }
  catch (err) { detail.replaceChildren(el("div", { class: "error" }, err.message)); return; }
  const parts = [el("div", { class: "head" }, el("h1", {}, `Why ${spec}`))];
  if (data.history) {
    parts.push(el("p", { class: "muted" }, `Every snapshot that changed ${data.path}, newest first.`));
    for (const it of data.history) parts.push(itemRow(it));
  } else {
    for (const o of data.origins) {
      const n = o.record || {}, lines = o.lines || [];
      parts.push(el("div", { class: "origin" },
        o.uncommitted
          ? el("div", { class: "muted" }, "Changed since the last snapshot: not recorded yet.")
          : el("div", {}, el("a", { href: withP(`/s/${o.snapshot.hash}`) }, `${ICON[n.kind] || ""} ${title(n)}`),
              el("span", { class: "muted" }, ` · ${fullFmt.format(new Date(o.snapshot.date))}${n.agent ? " · " + n.agent : ""}`)),
        el("div", { class: "lines" }, lines.slice(0, 12).map((l) => el("div", {}, el("span", { class: "ln" }, l.line), l.text))),
        n.kind === "turn" && el("div", {}, el("b", {}, "❯ "), promptTitle(n.prompt) || (firstLine(n.prompt) ? mdLine(firstLine(n.prompt)) : "no prompt captured")),
        n.kind === "turn" && relevant(n.decisions || [], data.path).map(decisionCard),
        n.kind === "gap" && el("div", { class: "muted" }, "Written between agent turns: by a person or an untracked tool."),
        n.kind === "baseline" && el("div", { class: "muted" }, "Already there when alog started. Try git blame for older history.")));
    }
  }
  detail.replaceChildren(...parts);
}

// relevant keeps the decisions that name path in their files, or all of
// them when none do (the same rule as `alog why`).
function relevant(decisions, path) {
  const hits = decisions.filter((d) => (d.files || []).some((f) => f === path || f.endsWith("/" + path) || path.endsWith("/" + f)));
  return hits.length ? hits : decisions;
}

function welcome() {
  detail.replaceChildren(el("div", { class: "welcome" },
    el("h1", {}, "Your agents' history"),
    el("p", {}, "Pick a turn on the left to see its prompt, the decisions behind it, every step and the diff."),
    el("p", {}, "Search finds prompts, decisions, rejected options, files and flagged actions. Filters: ",
      el("code", {}, "file:"), " ", el("code", {}, "agent:"), " ", el("code", {}, "session:"), " ", el("code", {}, "is:effect"), " ", el("code", {}, "is:inferred"), "."),
    el("p", {}, "“Why” takes ", el("code", {}, "path:line"), " and shows which turn wrote those lines, and why.")));
}

// ---------- routing and refresh ----------

async function loadLog() {
  const data = await api(withP("/api/log"));
  tlpLoaded = tlp;
  $("project").textContent = data.name;
  $("project").title = data.project;
  document.title = `alog · ${data.name}`;
  items = data.items || [];
  headSeen = items.length ? items[0].hash + ":" + items.length : "";
}

function setTab(name) {
  if (name !== "graph" && typeof graphLeave === "function") graphLeave();
  document.body.classList.toggle("tab-graph", name === "graph");
  $("tab-timeline").classList.toggle("on", name === "timeline");
  $("tab-graph").classList.toggle("on", name === "graph");
}

// go shows the page at path (e.g. /memory/chats/g7e13f410), adding it to the
// browser's history, or replacing the current entry.
function go(path, replace) {
  if (path === location.pathname + location.search) { route(); return; }
  history[replace ? "replaceState" : "pushState"](null, "", path);
  route();
}

// Links inside the page navigate without a reload. Links that open
// elsewhere (a new tab, a download, a modifier key) are left alone.
document.addEventListener("click", (ev) => {
  if (ev.defaultPrevented || ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey) return;
  const a = ev.target.closest && ev.target.closest("a[href]");
  if (!a || a.target || a.hasAttribute("download")) return;
  const href = a.getAttribute("href");
  if (!href.startsWith("/") || href.startsWith("//") || href.startsWith("/api/")) return;
  ev.preventDefault();
  go(href);
});

let renderedSn = null;
async function route() {
  // Older links (/g…, /t) still work: they become /memory… and /timeline.
  const old = location.pathname.match(/^\/(g|t)(\/.*)?$/);
  if (old) { history.replaceState(null, "", (old[1] === "g" ? "/memory" : "/timeline") + (old[2] || "") + location.search); }
  const raw = location.pathname;
  if (raw === "/memory" || raw.startsWith("/memory/")) { setTab("graph"); return graphRoute(raw); }
  if (raw === "/timeline") { setTab("timeline"); return showProjects(); }
  tlp = new URLSearchParams(location.search).get("p") || "";
  tsn = new URLSearchParams(location.search).get("sn") || "";
  if (!session.timeline && !tlp) { go("/timeline", true); return; }
  setTab("timeline");
  if (tlpLoaded !== tlp) {
    try { await loadLog(); timeline.replaceChildren(); }
    catch (err) { timeline.replaceChildren(tlCrumb(), el("div", { class: "error" }, err.message)); return; }
  }
  const h = decodeURIComponent(raw);
  if (h.startsWith("/q/")) {
    const q = h.slice(3);
    $("search").value = q;
    try { renderHits(await api(withP(`/api/search?q=${encodeURIComponent(q)}`)), q); }
    catch (err) { timeline.replaceChildren(el("div", { class: "error" }, err.message)); }
    if (!selected) welcome();
    return;
  }
  if ($("search").value && !h.startsWith("/s/")) $("search").value = "";
  if (!timeline.querySelector(".item") || !h.startsWith("/s/") || renderedSn !== tsn) { renderTimeline(); renderedSn = tsn; }
  if (h.startsWith("/s/")) return showSnapshot(h.slice(3));
  if (h.startsWith("/why/")) return showWhy(h.slice(5));
  selected = ""; markSelected(); welcome();
}

async function refresh() {
  if (document.body.classList.contains("tab-graph")) {
    try { await graphRefresh(); $("live").classList.add("on"); } catch { $("live").classList.remove("on"); }
    return;
  }
  if (location.pathname === "/timeline") return;
  if (!session.timeline && !tlp) return;
  try {
    const before = headSeen;
    await loadLog();
    $("live").classList.add("on");
    if (headSeen !== before && location.pathname !== "/timeline" && !location.pathname.startsWith("/q/")) { renderTimeline(); markSelected(); }
  } catch { $("live").classList.remove("on"); }
}

$("search-form").addEventListener("submit", (ev) => {
  ev.preventDefault();
  const q = $("search").value.trim();
  go(withP(q ? `/q/${encodeURIComponent(q)}` : "/"));
});
$("why-form").addEventListener("submit", (ev) => {
  ev.preventDefault();
  const spec = $("why").value.trim();
  if (spec) go(withP(`/why/${encodeURIComponent(spec)}`));
});
document.addEventListener("keydown", (ev) => {
  if (["INPUT", "TEXTAREA", "SELECT"].includes(ev.target.tagName)) { if (ev.key === "Escape") ev.target.blur(); return; }
  if (ev.metaKey || ev.ctrlKey || ev.altKey) return;
  const graphTab = document.body.classList.contains("tab-graph");
  if (ev.key === "/" && !graphTab) { ev.preventDefault(); $("search").focus(); return; }
  if (ev.key !== "j" && ev.key !== "k") return;
  const rows = [...timeline.querySelectorAll(graphTab ? ".gnode, .gn" : ".item")];
  const i = rows.findIndex((r) => r.classList.contains("sel"));
  const next = rows[ev.key === "j" ? Math.min(rows.length - 1, i + 1) : Math.max(0, i - 1)];
  if (next) go(next.getAttribute("href"));
});
window.addEventListener("popstate", route);
// Links from before paths (http://…/#/g/…) still work: they become paths (and /g… becomes /memory… in route).
if (location.hash.startsWith("#/")) history.replaceState(null, "", location.hash.slice(1));

// Theme switch: auto → light → dark.
const THEMES = { auto: ["◐", "auto (follows your system)"], light: ["☀", "light"], dark: ["☾", "dark"] };
function showTheme() {
  const c = window.alogTheme ? window.alogTheme.get() : "auto";
  $("theme").textContent = THEMES[c][0];
  $("theme").title = `Theme: ${THEMES[c][1]}. Click to change.`;
}
$("theme").addEventListener("click", () => {
  const order = ["auto", "light", "dark"];
  window.alogTheme.set(order[(order.indexOf(window.alogTheme.get()) + 1) % order.length]);
  showTheme();
});
showTheme();

document.addEventListener("DOMContentLoaded", async () => {
  try { session = await api("/api/session"); }
  catch (err) { detail.replaceChildren(el("div", { class: "error" }, err.message)); return; }
  document.body.classList.toggle("no-project", !session.timeline);
  if (session.timeline) {
    try { await loadLog(); $("live").classList.add("on"); }
    catch (err) { detail.replaceChildren(el("div", { class: "error" }, err.message)); return; }
  } else {
    document.title = "alog · memory";
    $("live").classList.add("on");
  }
  await route();
  setInterval(refresh, 5000);
});

// ---------- the Timeline browser: where you worked → projects ----------

// tlCrumb is the Timeline's breadcrumb above a project's turns.
function tlCrumb() {
  const root = tlp || (session && session.project) || "";
  const name = root.split("/").pop() || "this project";
  const proj = `/timeline?in=terminal&p=${encodeURIComponent(root)}`;
  const sep = () => el("span", { class: "sep" }, "›");
  return el("div", { class: "mb-top tl-crumb" }, el("div", { class: "mb-crumb" },
    el("a", { href: "/timeline" }, "Timeline"), sep(), el("a", { href: "/timeline?in=terminal" }, "Terminal"), sep(),
    tsn ? el("a", { href: proj }, name) : el("b", {}, name),
    tsn && sep(), tsn && el("b", {}, sessionName(sessionsOf(items).find((x) => x.id === tsn)))));
}

// sessionsOf groups a project's turns by session, newest session first.
function sessionsOf(list) {
  const by = new Map();
  for (const it of list || []) {
    const n = it.record || {};
    if (n.kind !== "turn" || !n.session) continue;
    let x = by.get(n.session);
    if (!x) by.set(n.session, x = { id: n.session, agent: n.agent, turns: 0, last: it.date, first: "" });
    x.turns++;
    // items run newest first, so the last prompt seen is the session's first.
    const pr = promptTitle(n.prompt) || firstLine(n.prompt || "");
    if (pr) x.first = pr;
  }
  return [...by.values()];
}
function sessionName(x) {
  if (!x) return "session";
  return x.first || `${x.agent || "session"} · ${short(x.id, 8)}`;
}

async function showProjects() {
  let data;
  try { data = await api("/api/projects"); }
  catch (err) { timeline.replaceChildren(el("div", { class: "error" }, err.message)); return; }
  document.title = "alog · timeline";
  const q = new URLSearchParams(location.search);
  const src = SOURCES.find((x) => x.id === q.get("in"));
  const of = (x) => data.projects.filter((p) => (p.surfaces || []).includes(x.id));
  const crumb = (label, href) => href ? el("a", { href }, label) : el("b", {}, label);
  let crumbs, tiles;
  const proj = src && data.projects.find((p) => p.root === q.get("p"));
  if (proj) {
    tlp = proj.current ? "" : proj.root; tsn = "";
    if (tlpLoaded !== tlp) {
      try { await loadLog(); }
      catch (err) { timeline.replaceChildren(el("div", { class: "error" }, err.message)); return; }
    }
    crumbs = [crumb("Timeline", "/timeline"), el("span", { class: "sep" }, "›"), crumb(src.name, `/timeline?in=${src.id}`), el("span", { class: "sep" }, "›"), crumb(proj.name)];
    const all = { href: withP("/"), icon: svgIcon(SVG_TURNS, "mb-gicon"), name: "All turns", meta: plural(proj.turns, "turn", "turns") };
    tiles = [all, ...sessionsOf(items).map((x) => ({ href: withP("/") + (tlp ? "&" : "?") + "sn=" + encodeURIComponent(x.id),
      icon: svgIcon(SVG_SESSION, "mb-gicon"), name: sessionName(x),
      meta: `${plural(x.turns, "turn", "turns")} · ${ago(x.last)}` }))];
  } else if (!src) {
    crumbs = [crumb("Timeline")];
    tiles = SOURCES.map((x) => {
      const ps = of(x);
      const chat = x.id === "desktop-chat";
      return { href: `/timeline?in=${x.id}`, icon: folderIcon(x), name: x.name, dim: chat || !ps.length,
        meta: chat ? "no turn timeline" : `${plural(ps.length, "project", "projects")} · ${plural(ps.reduce((n, p) => n + p.sessions, 0), "session", "sessions")}` };
    });
  } else {
    crumbs = [crumb("Timeline", "/timeline"), el("span", { class: "sep" }, "›"), crumb(src.name)];
    tiles = of(src).map((p) => ({ href: `/timeline?in=${src.id}&p=${encodeURIComponent(p.root)}`, icon: folderIcon(null), name: p.name,
      meta: `${plural(p.sessions, "session", "sessions")} · ${plural(p.turns, "turn", "turns")}${!p.current && p.last ? " · " + ago(p.last) : ""}` }));
  }
  const views = el("nav", { class: "tabs mb-views", "aria-label": "Show as" }, ["icons", "list"].map((v) => {
    const a = el("a", { href: "#", class: v === mbView ? "on" : "", "aria-pressed": String(v === mbView) }, v === "icons" ? "▦ Icons" : "☰ List");
    a.addEventListener("click", (ev) => {
      ev.preventDefault();
      mbView = v;
      try { localStorage.setItem("alog.mview", v); } catch { /* storage off */ }
      showProjects();
    });
    return a;
  }));
  const body = tiles.length
    ? el("div", { class: mbView === "list" ? "mb-list" : "mb-grid" }, tiles.map((it) => el("div", { class: "mb-item" + (it.dim ? " dim" : "") },
        el(it.href ? "a" : "div", { class: "mb-link", href: it.href, title: it.title || null }, it.icon, el("span", { class: "mb-name" }, it.name), el("span", { class: "mb-meta" }, it.meta)))))
    : src.id === "desktop-chat"
      ? el("div", { class: "empty" }, "Desktop chats don't record turns: they save checkpoints. ", el("a", { href: "/memory?in=desktop-chat" }, "See Desktop Chat in Memory"), ".")
      : el("div", { class: "empty" }, `No timeline from ${src.name} yet.`);
  timeline.replaceChildren(el("div", { class: "mb" }, el("div", { class: "mb-top" }, el("div", { class: "mb-crumb" }, ...crumbs), el("span", { class: "spacer" }), views), body));
  selected = "";
  detail.replaceChildren(el("div", { class: "welcome" },
    el("h1", {}, "Your agents' history"),
    el("p", {}, "Every project where alog records turns: pick one to see its sessions and turns, with the prompt, decisions and diff of each."),
    el("p", {}, "Desktop chats keep checkpoints in Memory, not a turn timeline.")));
}

// A name cut short with an ellipsis shows in full on hover; one that fits
// gets no tooltip.
document.addEventListener("mouseover", (ev) => {
  const n = ev.target.closest && ev.target.closest(".mb-name, .mb-crumb b");
  if (!n) return;
  const cut = n.scrollWidth > n.clientWidth + 1 || n.scrollHeight > n.clientHeight + 1;
  if (cut) n.title = n.textContent; else n.removeAttribute("title");
});
