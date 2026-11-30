// alog web view. Everything recorded (prompts, decisions, diffs) is inserted
// with textContent, never as HTML.
"use strict";

const $ = (id) => document.getElementById(id);
const timeline = $("timeline"), detail = $("detail");
let items = [], selected = "", headSeen = "";

// el("div", {class: "x"}, "text", child, …): strings become text nodes.
function el(tag, attrs, ...kids) {
  const n = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === "class") n.className = v;
    else n.setAttribute(k, v);
  }
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false) continue;
    n.append(k instanceof Node ? k : document.createTextNode(String(k)));
  }
  return n;
}

async function api(path) {
  const r = await fetch(path, { headers: { Accept: "application/json" } });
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
  return el("a", { class: "item" + (it.hash === selected ? " sel" : ""), href: `#/s/${it.hash}`, "data-hash": it.hash },
    el("div", { class: "top" },
      el("span", { class: "icon " + (n.kind || "") }, ICON[n.kind] || "·"),
      el("span", { class: "n" }, title(n)),
      n.agent && el("span", {}, n.agent),
      el("span", { class: "time", title: fullFmt.format(new Date(it.date)) }, timeFmt.format(new Date(it.date)))),
    n.kind === "turn" && el("div", { class: "prompt" + (prompt ? "" : " none") }, prompt || "no prompt captured"),
    extra,
    el("div", { class: "badges" },
      logged > 0 && el("span", { class: "badge dec", title: "decisions the agent logged itself" }, `${logged} logged`),
      inferred > 0 && el("span", { class: "badge inf", title: "decisions inferred from what the agent wrote" }, `${inferred} inferred`),
      (n.effects || []).length > 0 && el("span", { class: "badge fx", title: (n.effects || []).map((f) => f.label + ": " + f.detail).join("\n") }, `⚠ ${(n.effects || []).map((f) => f.label).join(", ")}`),
      files > 0 && el("span", { class: "badge" }, plural(files, "file", "files"))));
}

function renderTimeline() {
  timeline.replaceChildren();
  if (!items.length) { timeline.append(el("div", { class: "empty" }, "Nothing recorded yet.")); return; }
  let day = "", session = "";
  for (const it of items) {
    const d = dayFmt.format(new Date(it.date));
    if (d !== day) { day = d; session = ""; timeline.append(el("div", { class: "day" }, d)); }
    const n = it.record || {};
    if (n.kind === "turn" && n.session !== session) {
      session = n.session;
      timeline.append(el("div", { class: "session" }, `${n.agent} · ${short(n.session, 12)}`));
    }
    timeline.append(itemRow(it));
  }
}

function renderHits(data, q) {
  timeline.replaceChildren(el("div", { class: "day" }, `${plural(data.hits.length, "match", "matches")} for “${q}”`));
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
    el("div", { class: "row" }, "rejected ", el("b", {}, a.option), a.rejected_because ? ` — ${a.rejected_because}` : ""));
  const meta = [d.confidence && `confidence: ${d.confidence}`, d.reversible != null && `reversible: ${d.reversible ? "yes" : "no"}`,
    (d.files || []).length && `files: ${d.files.join(", ")}`].filter(Boolean);
  return el("div", { class: "decision" + (d.source ? " inferred" : "") },
    el("div", { class: "what" }, d.what, d.source && el("span", { class: "tag" }, "inferred")),
    d.why && el("div", { class: "row" }, "why ", el("b", {}, d.why)),
    alts,
    meta.length > 0 && el("div", { class: "row" }, meta.join(" · ")),
    d.revisit && el("div", { class: "revisit" }, `⚠ revisit: ${d.revisit}`),
    d.evidence && el("blockquote", { class: "evidence" }, `“${d.evidence}”`),
    d.source && el("div", { class: "src" }, `inferred by ${d.source.replace(/^model:/, "")} from what the agent wrote`));
}

function filesList(files) {
  return el("div", { class: "files" }, (files || []).map((f) =>
    el("div", {}, el("span", { class: "p" }, f.path),
      f.binary ? el("span", { class: "muted" }, "binary") : [el("span", { class: "a" }, `+${f.added}`), el("span", { class: "d" }, `−${f.deleted}`)])));
}

function diffView(patch) {
  const out = [];
  let cur = null;
  for (const line of patch.split("\n")) {
    if (line.startsWith("diff --git ")) {
      const name = line.replace(/^diff --git a\/(.*) b\/.*$/, "$1");
      const pre = el("pre", {});
      cur = pre;
      out.push(el("details", { class: "diff", open: out.length < 12 ? "" : false }, el("summary", {}, name), pre));
      continue;
    }
    if (!cur) continue;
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
  try { data = await api(`/api/show/${encodeURIComponent(ref)}`); }
  catch (err) { detail.replaceChildren(el("div", { class: "error" }, err.message)); return; }
  const t = data.turn, n = t.record || {}, e = t.snapshot;
  selected = e.hash; markSelected();
  const parts = [header(n, e)];
  const section = (name, hint) => parts.push(el("h2", {}, name, hint && el("span", { class: "hint" }, "  " + hint)));

  if (n.kind === "turn") {
    section("Prompt");
    parts.push(el("div", { class: "prompt-box" }, n.prompt ? n.prompt.trim() : el("span", { class: "muted" }, "no prompt captured")));
    if ((n.decisions || []).length) {
      section("Decisions", n.extracted ? `inferred ones were read from the agent's own words by ${n.extracted.replace(/^model:/, "")}` : "");
      parts.push(...n.decisions.map(decisionCard));
    }
    if ((n.effects || []).length) {
      section("Reached outside the project", "restoring files can't undo these");
      parts.push(...n.effects.map((f) => el("div", { class: "effect" }, `⚠ step ${f.step} · ${f.label}: `, el("code", {}, f.detail))));
    }
    if (n.summary) { section("Agent summary"); parts.push(el("div", { class: "summary" }, n.summary.trim())); }
    if ((t.steps || []).length) {
      section(`Steps (${t.steps.length})`);
      parts.push(el("table", { class: "steps" }, t.steps.map((s) =>
        el("tr", { class: s.error ? "err" : "" },
          el("td", { class: "n" }, s.step), el("td", { class: "tool" }, s.tool),
          el("td", { class: "d" }, s.detail || "", s.error ? ` — ${s.error}` : ""),
          el("td", { class: "snap" }, s.snapshot ? el("a", { href: `#/s/${s.snapshot}`, class: "mono" }, "@" + short(s.snapshot)) : "")))));
    }
  } else if (n.kind === "gap") {
    parts.push(el("p", { class: "muted" }, "Changed between agent turns: by you, another tool, or an agent alog isn't tracking."));
  } else if (n.kind === "baseline") {
    parts.push(el("p", { class: "muted" }, "The project as it was when alog started tracking it.", n.fork_of ? ` Forked from ${n.fork_of}.` : ""));
  } else if (n.kind === "rewind") {
    parts.push(el("p", { class: "muted" }, "Files put back as they were at ", el("a", { href: `#/s/${n.target}`, class: "mono" }, short(n.target)), "."));
  } else if (n.kind === "step") {
    parts.push(el("p", { class: "muted" }, `The files right after step ${n.step} (${n.tool}) of turn ${n.turn}. The diff is against the previous step.`));
  }

  section(`Files (${(e.files || []).length})`);
  parts.push((e.files || []).length ? filesList(e.files) : el("div", { class: "muted" }, "no file changes"));
  if (data.patch) { section("Diff"); parts.push(...diffView(data.patch)); }
  detail.replaceChildren(...parts);
  detail.scrollTop = 0;
}

async function showWhy(spec) {
  $("why").value = spec;
  detail.replaceChildren(el("div", { class: "muted" }, "Looking…"));
  let data;
  try { data = await api(`/api/why?spec=${encodeURIComponent(spec)}`); }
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
          : el("div", {}, el("a", { href: `#/s/${o.snapshot.hash}` }, `${ICON[n.kind] || ""} ${title(n)}`),
              el("span", { class: "muted" }, ` · ${fullFmt.format(new Date(o.snapshot.date))}${n.agent ? " · " + n.agent : ""}`)),
        el("div", { class: "lines" }, lines.slice(0, 12).map((l) => el("div", {}, el("span", { class: "ln" }, l.line), l.text))),
        n.kind === "turn" && el("div", {}, el("b", {}, "❯ "), firstLine(n.prompt) || "no prompt captured"),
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
  const data = await api("/api/log");
  $("project").textContent = data.name;
  $("project").title = data.project;
  document.title = `alog · ${data.name}`;
  items = data.items || [];
  headSeen = items.length ? items[0].hash + ":" + items.length : "";
}

async function route() {
  const h = decodeURIComponent(location.hash.slice(1));
  if (h.startsWith("/q/")) {
    const q = h.slice(3);
    $("search").value = q;
    try { renderHits(await api(`/api/search?q=${encodeURIComponent(q)}`), q); }
    catch (err) { timeline.replaceChildren(el("div", { class: "error" }, err.message)); }
    if (!selected) welcome();
    return;
  }
  if ($("search").value && !h.startsWith("/s/")) $("search").value = "";
  if (!timeline.querySelector(".item") || !h.startsWith("/s/")) renderTimeline();
  if (h.startsWith("/s/")) return showSnapshot(h.slice(3));
  if (h.startsWith("/why/")) return showWhy(h.slice(5));
  selected = ""; markSelected(); welcome();
}

async function refresh() {
  try {
    const before = headSeen;
    await loadLog();
    $("live").classList.add("on");
    if (headSeen !== before && !location.hash.startsWith("#/q/")) { renderTimeline(); markSelected(); }
  } catch { $("live").classList.remove("on"); }
}

$("search-form").addEventListener("submit", (ev) => {
  ev.preventDefault();
  const q = $("search").value.trim();
  location.hash = q ? `#/q/${encodeURIComponent(q)}` : "#/";
});
$("why-form").addEventListener("submit", (ev) => {
  ev.preventDefault();
  const spec = $("why").value.trim();
  if (spec) location.hash = `#/why/${encodeURIComponent(spec)}`;
});
document.addEventListener("keydown", (ev) => {
  if (ev.target.tagName === "INPUT") { if (ev.key === "Escape") ev.target.blur(); return; }
  if (ev.key === "/") { ev.preventDefault(); $("search").focus(); return; }
  if (ev.key !== "j" && ev.key !== "k") return;
  const rows = [...timeline.querySelectorAll(".item")];
  const i = rows.findIndex((r) => r.dataset.hash === selected);
  const next = rows[ev.key === "j" ? Math.min(rows.length - 1, i + 1) : Math.max(0, i - 1)];
  if (next) location.hash = next.getAttribute("href");
});
window.addEventListener("hashchange", route);

(async () => {
  try { await loadLog(); $("live").classList.add("on"); }
  catch (err) { detail.replaceChildren(el("div", { class: "error" }, err.message)); return; }
  await route();
  setInterval(refresh, 5000);
})();
