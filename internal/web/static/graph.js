// alog web view: the memory graph tab. Uses el, markdown, api, post and the
// other helpers from app.js. All remembered text is inserted as text.
"use strict";

const KIND = { idea: ["✦", "checkpoint"], decision: ["◆", "decision"], note: ["✎", "note"], code: ["⌥", "code snapshot"] };
const MARK = { head: "◉", active: "●", inactive: "○" };
const enc = encodeURIComponent;

// g: where the tab is and what it last loaded.
// keepFlash carries a message across the navigation that follows an action.
const g = { space: "", graph: "", node: "", data: null, seen: "", busy: false, flash: null, keepFlash: false };
let lastSpaces = { spaces: [] }, lastSpacesSeen = ""; // what the graph list last showed

const graphPath = (space, graph, node) => "#/g/" + [space, graph, node].filter(Boolean).map(enc).join("/");
const nodeAPI = (id, action) => `/api/node/${enc(g.space)}/${enc(g.graph)}/${enc(id)}${action ? "/" + action : ""}`;
const graphAPI = (action) => `/api/graph/${enc(g.space)}/${enc(g.graph)}${action ? "/" + action : ""}`;
const kindIcon = (k) => (KIND[k] || ["·"])[0];
const kindName = (k) => (KIND[k] || [k])[1];

function statusOf(id) {
  if (!g.data) return "inactive";
  if (id === g.data.graph.head) return "head";
  return g.data.active.includes(id) ? "active" : "inactive";
}

// lineOf is the status of the best branch through a node: selected, live,
// parked or abandoned.
function lineOf(id) {
  return (g.data && g.data.lines && g.data.lines[id]) || "abandoned";
}
const offLine = (id) => ["parked", "abandoned"].includes(lineOf(id));
// tipsAt lists the branches ending at a node.
function tipsAt(id) {
  const b = g.data && g.data.branches;
  return ((b && b.branches) || []).filter((x) => x.tip === id);
}
function tipTag(b) {
  return el("span", { class: `gtip gtip-${b.status}`, title: `branch “${b.name}”: ${b.status}${b.reason ? " — " + b.reason : ""}${b.implicit ? " (worked out from the tree)" : ""}` },
    `⎇ ${b.name} · ${b.status}`);
}
function reviewBanner(d) {
  const r = d.branches && d.branches.review;
  if (!r) return null;
  return el("div", { class: "banner" },
    el("strong", {}, "This graph needs review. "), "Saving to it is refused until it's resolved, and no node is deleted either way.",
    el("ul", {}, ...r.problems.map((p) => el("li", {}, p))),
    "Run ", el("code", {}, "alog branch review"), " to see the choices.");
}

function button(label, onClick, cls = "") {
  const b = el("button", { type: "button", class: "btn " + cls }, label);
  b.addEventListener("click", async (ev) => {
    ev.preventDefault();
    if (b.disabled) return;
    b.disabled = true;
    try { await onClick(b); } catch (err) { showFlash({ error: err.message }); } finally { b.disabled = false; }
  });
  return b;
}

// ---------- routing ----------

async function graphRoute(raw) {
  const parts = raw.split("/").slice(2).map(decodeURIComponent); // "/g/space/graph/node"
  const [space = "", graph = "", node = ""] = parts;
  const moved = space !== g.space || graph !== g.graph;
  if (moved) { g.data = null; g.seen = ""; }
  if (moved || node !== g.node) { g.busy = false; if (!g.keepFlash) g.flash = null; }
  g.keepFlash = false;
  g.space = space; g.graph = graph; g.node = node;
  selected = "";
  if (!space || !graph) { graphLeave(); return showSpaces(); }
  try { await loadGraph(); }
  catch (err) { detail.replaceChildren(el("div", { class: "error" }, err.message)); timeline.replaceChildren(backLink()); return; }
  renderTree();
  return node ? showNode(node) : showGraph();
}

async function loadGraph() {
  const data = await api(graphAPI());
  const seen = JSON.stringify(data);
  const changed = seen !== g.seen;
  g.data = data; g.seen = seen;
  document.title = `alog · ${data.graph.name}`;
  return changed;
}

// graphRefresh redraws when a chat checkpoints or another tab changes the
// graph, unless a form or confirmation is open.
async function graphRefresh() {
  if (!g.space || !g.graph) { await showSpaces(true); return; }
  if (!(await loadGraph())) return;
  renderTree();
  if (g.busy) return;
  if (g.node) await showNode(g.node, true); else showGraph();
}

async function reload(hash) {
  g.seen = "";
  if (hash && hash !== location.hash) { g.keepFlash = true; location.hash = hash; return; }
  await graphRoute(location.hash.slice(1));
}

// ---------- spaces ----------

function backLink() {
  return el("a", { class: "gback", href: "#/g" }, "← All memory");
}

async function showSpaces(quiet) {
  let data;
  try { data = await api("/api/spaces"); }
  catch (err) { detail.replaceChildren(el("div", { class: "error" }, err.message)); return; }
  document.title = "alog · memory";
  const seen = JSON.stringify(data);
  if (quiet && seen === lastSpacesSeen) return; // nothing changed: keep an open menu open
  lastSpaces = data; lastSpacesSeen = seen;
  const rows = [];
  for (const sp of data.spaces) {
    rows.push(el("div", { class: "day gspace" }, sp.name, el("span", { class: "muted" }, sp.kind === "repo" ? " · this repo" : ""),
      el("a", { class: "gadd", href: "#", title: `New graph in ${sp.name}`, "data-space": sp.ref }, "+ graph"), spaceMenu(sp)));
    if (!sp.graphs.length) rows.push(el("div", { class: "empty small" }, "No graphs yet."));
    for (const gr of sp.graphs) {
      rows.push(el("div", { class: "grow" },
        el("a", { class: "item", href: graphPath(sp.ref, gr.id) },
          el("div", { class: "top" }, el("span", { class: "icon" }, "◇"), el("span", { class: "n" }, gr.name),
            el("span", { class: "time" }, plural(gr.nodes, "node", "nodes"))),
          gr.branch && el("div", { class: "prompt" }, `follows git branch ${gr.branch}`)),
        graphMenu(sp, gr)));
    }
  }
  if (!data.spaces.length) rows.push(el("div", { class: "empty" }, "No memory yet."));
  timeline.replaceChildren(...rows);
  for (const a of timeline.querySelectorAll(".gadd")) {
    a.addEventListener("click", (ev) => { ev.preventDefault(); newGraphForm(a.dataset.space); });
  }
  if (!quiet) spacesWelcome(data);
}

// rowMenu is a ⋯ button with a small menu. items: [{label, danger, run}].
function rowMenu(name, items, cls = "") {
  const buttons = items.map((it) => el("button", { type: "button", class: it.danger ? "danger" : "", role: "menuitem" }, it.label));
  const pop = el("div", { class: "gpop", role: "menu", hidden: "" }, ...buttons);
  const open = el("button", { type: "button", class: "gmenu", title: `More for ${name}`, "aria-label": `More for ${name}`, "aria-haspopup": "menu", "aria-expanded": "false" }, "⋯");
  const close = () => { pop.hidden = true; open.setAttribute("aria-expanded", "false"); document.removeEventListener("click", outside, true); document.removeEventListener("keydown", esc); };
  const outside = (ev) => { if (!pop.contains(ev.target) && ev.target !== open) close(); };
  const esc = (ev) => { if (ev.key === "Escape") { close(); open.focus(); } };
  open.addEventListener("click", (ev) => {
    ev.preventDefault();
    if (!pop.hidden) return close();
    for (const p of timeline.querySelectorAll(".gpop:not([hidden])")) p.hidden = true;
    pop.hidden = false;
    open.setAttribute("aria-expanded", "true");
    document.addEventListener("click", outside, true);
    document.addEventListener("keydown", esc);
    buttons[0].focus();
  });
  buttons.forEach((b, i) => b.addEventListener("click", () => { close(); items[i].run(); }));
  return el("div", { class: "gmenu-wrap " + cls }, open, pop);
}

// graphMenu is the ⋯ menu at the end of a graph's row in the list.
function graphMenu(sp, gr) {
  return rowMenu(gr.name, [{ label: "Delete graph", danger: true,
    run: () => forgetGraph({ space: sp.ref, graph: gr.id, name: gr.name, nodes: gr.nodes, back: () => spacesWelcome(lastSpaces) }) }]);
}

// spaceMenu is the ⋯ menu on a space's header.
function spaceMenu(sp) {
  return rowMenu(sp.name, [{ label: "Delete space", danger: true, run: () => forgetSpace(sp) }], "inline");
}

// forgetSpace asks for the space's name, then deletes it with all its graphs.
function forgetSpace(sp) {
  g.busy = true;
  const name = sp.name;
  const nodes = sp.graphs.reduce((n, gr) => n + gr.nodes, 0);
  const input = el("input", { type: "text", autocomplete: "off", placeholder: name, "aria-label": "Type the space's name to confirm" });
  const go = el("button", { type: "submit", class: "btn danger", disabled: "" }, "Delete the whole space");
  input.addEventListener("input", () => { go.disabled = input.value !== name; });
  const err = el("div", { class: "error", hidden: "" });
  const what = sp.graphs.length === 0 ? "This deletes the empty space."
    : `This deletes its ${plural(sp.graphs.length, "graph", "graphs")} (${plural(nodes, "node", "nodes")}), their suggestions and every chat key.`;
  const f = el("form", { class: "gform danger-box" },
    el("h1", {}, `Delete the space “${name}”?`),
    el("p", {}, `${what} Nothing can come back. Type the space's name to confirm.`),
    sp.kind === "repo" && sp.graphs.length > 0 && el("p", { class: "muted small" }, "This repo's space holds code history: delete its graphs one by one first, so their code snapshots are forgotten too."),
    input, err,
    el("div", { class: "gactions" }, go, button("Cancel", () => { g.busy = false; spacesWelcome(lastSpaces); })));
  f.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    if (go.disabled) return;
    go.disabled = true;
    try {
      await post(`/api/space/${enc(sp.ref)}/forget`, { name: input.value });
      g.busy = false;
      g.flash = null;
      await showSpaces();
      showFlash({ ok: `Deleted the space “${name}”.` });
    } catch (e) { err.hidden = false; err.textContent = e.message; go.disabled = false; }
  });
  detail.replaceChildren(f);
  input.focus();
}

function spacesWelcome(data) {
  g.busy = false;
  detail.replaceChildren(g.flash ? flashView() : "", el("div", { class: "welcome" },
    el("h1", {}, "What your agents remember"),
    el("p", {}, "A space is a topic (or this repo). Each graph in it is one idea or feature: a tree of checkpoints and decisions. ",
      "The active path, from the root to the head, is all a chat is given. Other branches stay out of it."),
    el("p", {}, "In Claude Desktop (after ", el("code", {}, "alog install claude-desktop"), "), say ",
      el("em", {}, "“start a new alog graph called pricing in my Startup ideas space”"), ". Claude saves checkpoints as the idea moves forward."),
    el("div", { class: "gactions" },
      button("New space", () => newSpaceForm()),
      data.spaces.length > 0 && button("New graph", () => newGraphForm(data.spaces[0].ref)))));
}

function newSpaceForm() {
  g.busy = true;
  detail.replaceChildren(form("New space", "A topic for ideas, kept in ~/.alog/spaces.", [
    { name: "name", label: "Name", placeholder: "Startup ideas", required: true },
  ], "Create space", async (v) => {
    const sp = await post("/api/space", { name: v.name });
    g.busy = false;
    newGraphForm(sp.ref);
  }, () => { g.busy = false; showSpaces(); }));
}

function newGraphForm(space) {
  g.busy = true;
  detail.replaceChildren(form("New graph", "One idea or feature. It starts with nothing remembered.", [
    { name: "name", label: "Name", placeholder: "pricing", required: true },
  ], "Create graph", async (v) => {
    const r = await post(`/api/graph/${enc(space)}`, { name: v.name });
    g.busy = false;
    location.hash = graphPath(space, r.graph.id);
  }, () => { g.busy = false; showSpaces(); }));
}

// ---------- the tree ----------

function renderTree() {
  if (gc.drag) return; // a card or the canvas is being dragged: the next refresh redraws
  const d = g.data;
  const kids = {};
  for (const n of d.nodes) (kids[n.parent || ""] = kids[n.parent || ""] || []).push(n);
  const sugg = {};
  for (const s of d.suggestions) sugg[s.from] = (sugg[s.from] || 0) + 1;

  const row = (n) => {
    const st = statusOf(n.id);
    const by = n.decision && byOf(n.decision);
    return el("a", { class: `gnode ${st}${n.kind === "decision" ? " gdec" : ""}${n.id === g.node ? " sel" : ""}`, href: graphPath(g.space, g.graph, n.id), "data-id": n.id },
      el("span", { class: "mark", title: st === "head" ? "head" : st === "active" ? "on the active path" : "inactive" }, MARK[st]),
      el("span", { class: "kind k-" + n.kind, title: kindName(n.kind) }, kindIcon(n.kind)),
      el("span", { class: "t" }, n.title),
      by && el("span", { class: "badge by-" + by[2], title: by[1] }, by[0]),
      ...tipsAt(n.id).map(tipTag),
      revisedIn(n) && el("span", { class: "badge inf", title: "a later decision replaced this one" }, "replaced"),
      sugg[n.id] && el("span", { class: "badge dec", title: "decisions the local model suggests" }, `${sugg[n.id]} suggested`),
      el("span", { class: "time", title: fullFmt.format(new Date(n.created)) }, timeFmt.format(new Date(n.created))));
  };
  // A chain continues in place; a fork indents each branch.
  const chain = (n, box) => {
    box.append(row(n));
    const next = kids[n.id] || [];
    if (next.length === 1) return chain(next[0], box);
    for (const k of next) {
      const b = el("div", { class: "gbranch" + (offLine(k.id) ? " off" : "") });
      box.append(b);
      chain(k, b);
    }
  };
  const view = d.nodes.length ? gview : "list";
  const head = el("div", { class: "ghead" },
    el("div", { class: "ghead-text" }, backLink(),
      el("div", { class: "gname" }, el("a", { href: graphPath(g.space, g.graph) }, d.graph.name)),
      el("div", { class: "muted small" }, `${d.space.name} · ${plural(d.nodes.length, "node", "nodes")}`),
      d.nodes.length > 0 && el("div", { class: "legend" }, "◉ head  ● selected path  ○ other lines  ⎇ branch: solid live, dashed parked or abandoned"),
      reviewBanner(d)),
    d.nodes.length > 0 && viewSwitch());
  setGraphView(view);
  if (view === "list") {
    const tree = el("div", { class: "gtree" });
    for (const r of kids[""] || []) chain(r, tree);
    timeline.replaceChildren(head, d.nodes.length ? tree : el("div", { class: "empty" }, "Empty: the first checkpoint starts it."));
    placeDetail(null);
    const cur = timeline.querySelector(".gnode.sel");
    if (cur) cur.scrollIntoView({ block: "nearest" });
    return;
  }
  const box = el("div", { class: "gcanvas-box" });
  timeline.replaceChildren(head, box);
  const canvas = renderCanvas(box, view === "split" ? "LR" : "TB");
  placeDetail(view === "full" ? canvas : null);
}

// ---------- the view switch: graph beside the details, full-page graph, or list ----------

const GVIEWS = [
  ["split", "Split", "The graph, with the details beside it"],
  ["full", "Full", "The graph across the page, details floating on top"],
  ["list", "List", "An indented list"],
];
let gview = (() => { try { return localStorage.getItem("alog.gview") || "split"; } catch { return "split"; } })();
if (!GVIEWS.some(([v]) => v === gview)) gview = "split";

function viewSwitch() {
  return el("nav", { class: "tabs gviews", "aria-label": "Graph layout" }, GVIEWS.map(([v, label, title]) => {
    const a = el("a", { href: "#", class: v === gview ? "on" : "", title, "aria-pressed": String(v === gview) }, label);
    a.addEventListener("click", (ev) => {
      ev.preventDefault();
      if (v === gview) return;
      gview = v;
      try { localStorage.setItem("alog.gview", v); } catch { /* storage off */ }
      document.body.classList.remove("gv-closed");
      renderTree();
    });
    return a;
  }));
}

// setGraphView marks the page with the layout in use, so the CSS can lay it out.
function setGraphView(view) {
  for (const [v] of GVIEWS) document.body.classList.toggle("gv-" + v, v === view);
}

// placeDetail puts the details pane where the layout wants it: floating in
// the canvas (full), or back in the page beside the timeline.
const mainEl = document.querySelector("main");
const detailClose = el("button", { type: "button", class: "icon-btn gdclose", title: "Hide the details", "aria-label": "Hide the details" }, "✕");
detailClose.addEventListener("click", () => {
  const closed = document.body.classList.toggle("gv-closed");
  detailClose.textContent = closed ? "Details" : "✕";
  detailClose.title = closed ? "Show the details" : "Hide the details";
});
function placeDetail(canvas) {
  if (canvas) {
    canvas.append(detail, detailClose);
    const closed = document.body.classList.contains("gv-closed");
    detailClose.textContent = closed ? "Details" : "✕";
  } else if (detail.parentNode !== mainEl) {
    detailClose.remove();
    mainEl.append(detail);
  }
}

// graphLeave puts the page back as the other views expect it.
function graphLeave() {
  setGraphView("");
  document.body.classList.remove("gv-closed");
  placeDetail(null);
}

// followsLine names the node this one follows, with a link to it.
function followsLine(n) {
  const p = n.parent && g.data && g.data.nodes.find((x) => x.id === n.parent);
  if (!n.parent) return el("div", { class: "follows muted" }, "Start of the graph");
  return el("div", { class: "follows muted" }, "Follows ",
    p ? el("a", { href: graphPath(g.space, g.graph, p.id) }, `${kindIcon(p.kind)} ${p.title}`) : n.parent);
}

// ---------- graph overview ----------

function showGraph() {
  const d = g.data, head = d.nodes.find((n) => n.id === d.graph.head);
  const parts = [
    el("div", { class: "head" }, el("h1", {}, d.graph.name),
      el("span", { class: "meta" }, `${d.space.name} · ${plural(d.nodes.length, "node", "nodes")}${d.graph.branch ? " · follows " + d.graph.branch : ""}`)),
    el("div", { class: "hash" }, d.graph.id),
    flashView(),
    el("div", { class: "gactions" },
      (!head || head.kind !== "code") && button(head ? "New chat from the head" : "Start a chat", () => openChat(graphAPI("open")), "primary"),
      button("Record a decision", () => addForm("decision")),
      button("Pin a note", () => addForm("note")),
      button("Forget graph…", () => forgetGraph(), "danger")),
  ];
  parts.push(el("h2", {}, "Head"));
  parts.push(head
    ? el("a", { class: "gcard", href: graphPath(g.space, g.graph, head.id) }, `${kindIcon(head.kind)} ${head.title}`)
    : el("p", { class: "muted" }, "Nothing remembered yet. A chat started here begins with no context."));
  if (d.suggestions.length) {
    parts.push(el("h2", {}, "Suggested decisions", el("span", { class: "hint" }, "  read by the local model from checkpoints; confirm the ones you really decided")));
    parts.push(...d.suggestions.map(suggestionCard));
  }
  parts.push(el("p", { class: "muted small gnote" },
    "Claude's own memory across chats is outside alog. Turn it off in Claude's settings where keeping branches apart matters."));
  detail.replaceChildren(...parts.filter(Boolean));
}

// ---------- a node ----------

async function showNode(id, quiet) {
  if (!quiet) detail.replaceChildren(el("div", { class: "muted" }, "Loading…"));
  let data;
  try { data = await api(nodeAPI(id)); }
  catch (err) { detail.replaceChildren(el("div", { class: "error" }, err.message)); return; }
  if (g.busy && quiet) return;
  const n = data.node, st = data.status, p = data.remembers;
  const sugg = g.data.suggestions.filter((s) => s.from === n.id);
  const meta = [kindName(n.kind), fullFmt.format(new Date(n.created)), n.source && `from ${n.source}`,
    n.updated && `edited ${fullFmt.format(new Date(n.updated))}`, n.copied_from && `copied from ${n.copied_from}`].filter(Boolean);
  const parts = [
    el("div", { class: "head-row" },
      el("div", {},
        el("div", { class: "head" }, el("h1", {}, `${kindIcon(n.kind)} ${n.title}`), el("span", { class: "pill " + (st === "inactive" ? "" : "ok") }, st === "head" ? "head" : st === "active" ? "active path" : "inactive")),
        el("div", { class: "meta-line muted" }, meta.join(" · ")),
        el("div", { class: "hash" }, n.id),
        followsLine(n)),
      el("span", { class: "actions" }, copyButton(() => nodeMarkdown(n), "Copy as Markdown"))),
    st === "inactive" && el("div", { class: "banner" },
      "Not on the active path. Only chats on a live branch through it can read it. Continue here (a new chat), Make active, or Explore from here (a new branch, leaving the head where it is)."),
    flashView(),
    el("div", { class: "gactions" },
      (n.kind !== "code" || st === "head") && button("Continue here", () => openChat(nodeAPI(n.id, "continue")), "primary"),
      n.kind === "code" && st !== "head" && button("Continue here…", () => restoreStep(n, data.restore, true), "primary"),
      button("Explore from here", () => openChat(nodeAPI(n.id, "explore"))),
      n.kind !== "code" && st !== "head" && button("Make active", async () => {
        const r = await post(nodeAPI(n.id, "activate"));
        g.flash = { ok: `“${n.title}” is the head now.${r.prev_head ? " Nodes after it are inactive, and chats there can't save any more." : ""}` };
        await reload();
      }),
      n.kind === "code" && st !== "head" && button("Make active…", () => restoreStep(n, data.restore, false)),
      button("Edit", () => editForm(n)),
      button("Forget", () => forgetStep1(n, data.subtree), "danger")),
  ];
  if (n.summary) { parts.push(el("h2", {}, "Summary")); parts.push(el("div", { class: "summary" }, markdown(n.summary))); }
  if (n.decision) {
    parts.push(el("h2", {}, "Decision"), choiceCard(n.decision));
    const prev = n.revises && g.data.nodes.find((x) => x.id === n.revises);
    const next = revisedIn(n);
    if (prev) parts.push(el("p", { class: "small" }, "Replaces ", el("a", { href: graphPath(g.space, g.graph, prev.id) }, prev.title), "."));
    if (next) parts.push(el("p", { class: "small" }, "Replaced later by ", el("a", { href: graphPath(g.space, g.graph, next.id) }, next.title), "."));
  }
  if ((n.questions || []).length) {
    parts.push(el("h2", {}, "Open questions"));
    parts.push(el("ul", { class: "questions" }, n.questions.map((q) => el("li", {}, mdLine(q)))));
  }
  if (n.kind === "code" && n.snapshot) {
    parts.push(el("h2", {}, "Code"));
    parts.push(el("p", {}, `An agent turn${n.source ? " by " + n.source : ""}. `,
      g.space === "repo" && session.timeline
        ? el("a", { href: `#/s/${n.snapshot}`, class: "mono" }, `See the prompt, decisions and diff of snapshot ${short(n.snapshot)}`)
        : el("span", { class: "mono" }, `snapshot ${short(n.snapshot)}`)));
  }
  if (n.kind === "idea" || sugg.length) {
    parts.push(el("h2", {}, "Suggested decisions",
      el("span", { class: "hint" }, "  read from this checkpoint by the local model"),
      n.kind === "idea" && session.suggest && el("span", { class: "actions" }, button(sugg.length ? "Look again" : "Look for decisions", async (b) => {
        b.textContent = "Reading… (up to a minute)";
        const r = await post(nodeAPI(n.id, "suggest"));
        g.flash = { ok: r.suggestions.length ? `Found ${plural(r.suggestions.length, "possible decision", "possible decisions")}.` : "No decisions found in this checkpoint." };
        await reload();
      }, "small"))));
    parts.push(...(sugg.length ? sugg.map(suggestionCard) : [el("p", { class: "muted small" }, "None. Decisions you confirm become decision nodes at the head.")]));
  }
  parts.push(el("section", { class: "sec" },
    el("h2", {}, "What it remembers",
      el("span", { class: "hint" }, `  ${st === "inactive" ? "what a chat continuing from here would get" : "exactly what a chat continuing from here gets"}: ${plural(p.path.length, "node", "nodes")} · fingerprint ${p.fingerprint}`),
      el("span", { class: "actions" }, copyButton(() => p.markdown))),
    el("div", { class: "pathline" }, p.path.map((x, i) => [i > 0 && el("span", { class: "sep" }, "→"),
      el("a", { href: graphPath(g.space, g.graph, x.id), class: x.id === n.id ? "cur" : "" }, x.title)])),
    el("div", { class: "prompt-box remembers" }, markdown(p.markdown))));
  detail.replaceChildren(...parts.filter(Boolean));
  if (!quiet) detail.scrollTop = 0;
}

function nodeMarkdown(n) {
  const out = [`## ${n.title}`, "", `_${kindName(n.kind)} · ${n.id}_`, ""];
  if (n.summary) out.push(n.summary, "");
  if (n.decision) {
    out.push(`**Decided:** ${n.decision.choice}`);
    if ((n.decision.rejected || []).length) out.push(`**Rejected:** ${n.decision.rejected.join(" · ")}`);
    if (n.decision.why) out.push(`**Why:** ${n.decision.why}`);
    if (byOf(n.decision)) out.push(`**Who:** ${byOf(n.decision)[0]}`);
    if (n.decision.accepted) out.push(`**Accepted with:** “${n.decision.accepted}”`);
    if (n.decision.evidence) out.push(`**From the conversation:** “${n.decision.evidence}”`);
    out.push("");
  }
  if ((n.questions || []).length) out.push("Open questions:", ...n.questions.map((q) => `- ${q}`), "");
  return out.join("\n").trimEnd() + "\n";
}

// byOf says who made a decision: [badge, explanation, style], or null.
function byOf(c) {
  if (c.by === "user" && c.proposed_by === "agent") return ["you accepted", "the agent proposed this, and you accepted it", "user"];
  if (c.by === "user") return ["you decided", "you said this", "user"];
  if (c.by === "agent") return ["agent proposed", "the agent proposed this and you haven't answered it yet", "agent"];
  return null;
}

// revisedIn is the later decision that replaced n, if any.
function revisedIn(n) {
  return n.kind === "decision" ? g.data.nodes.find((x) => x.revises === n.id) : null;
}

function choiceCard(c, extra) {
  const by = byOf(c);
  return el("div", { class: "decision" },
    el("div", { class: "what" }, mdLine(c.choice)),
    by && el("div", { class: "row" }, "who ", el("b", {}, by[0]), el("span", { class: "muted" }, ` · ${by[1]}`)),
    c.accepted && el("div", { class: "row evidence" }, "you accepted it with ", el("q", {}, c.accepted)),
    c.why && el("div", { class: "row" }, "why ", el("b", {}, mdLine(c.why))),
    (c.rejected || []).map((r) => el("div", { class: "row" }, "rejected ", el("b", {}, mdLine(r)))),
    c.evidence && el("div", { class: "row evidence" }, "from the conversation ", el("q", {}, c.evidence)),
    extra);
}

function suggestionCard(s) {
  const from = g.data.nodes.find((n) => n.id === s.from);
  const onPath = statusOf(s.from) !== "inactive";
  return el("div", { class: "decision inferred" },
    el("div", { class: "what" }, mdLine(s.choice.choice), el("span", { class: "tag" }, "suggested")),
    (s.choice.rejected || []).map((r) => el("div", { class: "row" }, "rejected ", el("b", {}, mdLine(r)))),
    s.choice.why && el("div", { class: "row" }, "why ", el("b", {}, mdLine(s.choice.why))),
    s.evidence && el("blockquote", { class: "evidence" }, "“", mdLine(s.evidence), "”"),
    el("div", { class: "src" }, `${s.source ? s.source.replace(/^model:/, "") + " read this in " : "from "}`,
      from ? el("a", { href: graphPath(g.space, g.graph, from.id) }, from.title) : s.from,
      !onPath && " · that checkpoint is inactive, so make it active before confirming"),
    el("div", { class: "gactions small" },
      onPath && button("Confirm", async () => {
        const r = await post(`/api/suggestion/${enc(g.space)}/${enc(g.graph)}/${enc(s.id)}/confirm`);
        g.flash = { ok: `Recorded “${r.node.title}” as a decision at the head.` };
        await reload();
      }, "primary small"),
      onPath && button("Edit and confirm", () => confirmForm(s), "small"),
      button("Dismiss", async () => {
        await post(`/api/suggestion/${enc(g.space)}/${enc(g.graph)}/${enc(s.id)}/dismiss`);
        await reload();
      }, "small")));
}

// ---------- new chats ----------

async function openChat(path, body) {
  const r = await post(path, body);
  const head = g.data.nodes.find((n) => n.id === r.head);
  const moved = r.prev_head && r.prev_head !== r.head;
  g.flash = {
    chat: r,
    text: [
      r.branch ? `New live branch “${r.branch.name}” starts here. The head and the selected branch stay as they are, and every other chat keeps saving to its own branch.` : "",
      moved ? `The head moved to “${head ? head.title : r.head}”. Nodes after it are inactive, and chats or sessions there can't save any more.` : "",
      body && body.restore ? "The project's files are back as they were then (what was there is saved: alog rewind can undo it)." : "",
      `The new ${r.app === "code" ? "session" : "chat"} remembers ${plural(r.remembered, "node", "nodes")} and nothing else.`,
      r.short_seed ? "That's too long for a link, so the message asks Claude to load it with the chat's key." : "",
    ].filter(Boolean).join(" "),
  };
  await reload();
}

function flashView() {
  const f = g.flash;
  if (!f) return null;
  const close = el("button", { type: "button", class: "icon-btn small", title: "Dismiss", "aria-label": "Dismiss" }, "×");
  close.addEventListener("click", () => { g.flash = null; close.closest(".flash").remove(); });
  if (f.error) return el("div", { class: "flash error" }, close, f.error);
  if (f.ok) return el("div", { class: "flash ok" }, close, f.ok);
  const code = f.chat.app === "code";
  return el("div", { class: "flash chat" }, close,
    el("div", { class: "what" }, code ? "A new Claude Code session is ready" : "A new chat is ready"),
    el("p", {}, f.text),
    el("div", { class: "gactions" },
      el("a", { class: "btn primary", href: f.chat.link }, code ? "Open in Claude Code" : "Open in Claude Desktop"),
      copyButton(() => f.chat.seed, "Copy the first message", "Paste it into any Claude chat")),
    el("p", { class: "muted small" }, code && f.chat.branch
      ? "Claude Code opens with the message filled in. Review it, then send it. alog records each turn of the session on the new branch, in this graph."
      : code
      ? "It opens in this project with the message filled in. Review it, then send it. Or run claude in the project: a new session starts at the head."
      : "Claude Desktop opens with the message filled in. Review it, then send it."));
}

function showFlash(f) {
  g.flash = f;
  const old = detail.querySelector(".flash");
  const v = flashView();
  if (old) old.replaceWith(v);
  else detail.prepend(v);
}

// ---------- forms ----------

// form builds a small form. fields: {name, label, value, placeholder, area, lines, required}.
// lines: the value is a list, one item per line.
function form(title, hint, fields, submitLabel, onSubmit, onCancel) {
  const f = el("form", { class: "gform" }, el("h1", {}, title), hint && el("p", { class: "muted" }, hint));
  const inputs = {};
  for (const x of fields) {
    const v = Array.isArray(x.value) ? x.value.join("\n") : x.value || "";
    const input = x.area || x.lines
      ? el("textarea", { name: x.name, rows: String(x.rows || (x.lines ? 3 : 6)), placeholder: x.placeholder || null })
      : el("input", { name: x.name, type: "text", placeholder: x.placeholder || null, autocomplete: "off" });
    input.value = v;
    inputs[x.name] = input;
    f.append(el("label", {}, el("span", {}, x.label, x.lines && el("span", { class: "hint" }, " one per line")), input));
  }
  const err = el("div", { class: "error", hidden: "" });
  const save = el("button", { type: "submit", class: "btn primary" }, submitLabel);
  const cancel = el("button", { type: "button", class: "btn" }, "Cancel");
  cancel.addEventListener("click", onCancel);
  f.append(err, el("div", { class: "gactions" }, save, cancel));
  f.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const out = {};
    for (const x of fields) {
      const v = inputs[x.name].value;
      out[x.name] = x.lines ? v.split("\n").map((s) => s.trim()).filter(Boolean) : v.trim();
      if (x.required && !out[x.name].length) { inputs[x.name].focus(); return; }
    }
    save.disabled = true;
    try { await onSubmit(out); }
    catch (e) { err.hidden = false; err.textContent = e.message; }
    finally { save.disabled = false; }
  });
  setTimeout(() => { const first = f.querySelector("input, textarea"); if (first) first.focus(); }, 0);
  return f;
}

function editForm(n) {
  g.busy = true;
  const fields = [{ name: "title", label: "Title", value: n.title, required: n.kind !== "decision" }];
  if (n.kind === "decision") {
    fields.push({ name: "choice", label: "Decided", value: n.decision ? n.decision.choice : "", required: true },
      { name: "rejected", label: "Rejected", value: n.decision ? n.decision.rejected || [] : [], lines: true },
      { name: "why", label: "Why", value: n.decision ? n.decision.why : "" });
  }
  fields.push({ name: "summary", label: n.kind === "decision" ? "Notes" : "Summary", value: n.summary, area: true, rows: n.kind === "decision" ? 3 : 8 });
  if (n.kind === "idea") fields.push({ name: "questions", label: "Open questions", value: n.questions || [], lines: true });
  detail.replaceChildren(form(`Edit “${n.title}”`,
    "Corrects what this node remembers. The old text isn't kept. Chats from here on get the new text, and the fingerprint changes.",
    fields, "Save", async (v) => {
      const body = { title: v.title, summary: v.summary, questions: v.questions || n.questions || [] };
      if (n.kind === "decision") body.decision = { choice: v.choice, rejected: v.rejected, why: v.why };
      await post(nodeAPI(n.id, "edit"), body);
      g.busy = false;
      g.flash = { ok: "Saved." };
      await reload();
    }, () => { g.busy = false; showNode(n.id); }));
}

function addForm(kind) {
  g.busy = true;
  const head = g.data.graph.head || "";
  const back = () => { g.busy = false; g.node ? showNode(g.node) : showGraph(); };
  const done = async (r) => {
    g.busy = false;
    g.flash = { ok: `Added “${r.node.title}” at the head.` };
    await reload(graphPath(g.space, g.graph, r.node.id));
  };
  if (kind === "decision") {
    detail.replaceChildren(form("Record a decision", "Something you decided. It's added after the head, so chats continuing from there will know it.", [
      { name: "choice", label: "Decided", placeholder: "Charge per seat, with team bundles", required: true },
      { name: "rejected", label: "Rejected", lines: true },
      { name: "why", label: "Why" },
      { name: "title", label: "Title (optional)" },
    ], "Record", async (v) => done(await post(graphAPI("add"), { kind, parent: head, title: v.title, decision: { choice: v.choice, rejected: v.rejected, why: v.why } })), back));
    return;
  }
  detail.replaceChildren(form("Pin a note", "Something to remember, added after the head.", [
    { name: "title", label: "Title", required: true },
    { name: "summary", label: "Text", area: true },
  ], "Pin", async (v) => done(await post(graphAPI("add"), { kind, parent: head, title: v.title, summary: v.summary })), back));
}

function confirmForm(s) {
  g.busy = true;
  detail.replaceChildren(form("Confirm a suggested decision", "Fix the wording if needed. It's recorded as your decision at the head.", [
    { name: "choice", label: "Decided", value: s.choice.choice, required: true },
    { name: "rejected", label: "Rejected", value: s.choice.rejected || [], lines: true },
    { name: "why", label: "Why", value: s.choice.why },
  ], "Confirm", async (v) => {
    const r = await post(`/api/suggestion/${enc(g.space)}/${enc(g.graph)}/${enc(s.id)}/confirm`, { decision: { choice: v.choice, rejected: v.rejected, why: v.why } });
    g.busy = false;
    g.flash = { ok: `Recorded “${r.node.title}” as a decision at the head.` };
    await reload();
  }, () => { g.busy = false; g.node ? showNode(g.node) : showGraph(); }));
}

// ---------- code nodes: putting files back ----------

function restoreStep(n, plan, andContinue) {
  g.busy = true;
  const back = () => { g.busy = false; showNode(n.id); };
  if (!plan) {
    detail.replaceChildren(el("div", { class: "gform" }, el("h1", {}, "Can't restore here"),
      el("p", {}, "Code snapshots can only be restored by alog web started in their project."),
      el("div", { class: "gactions" }, button("Back", back))));
    return;
  }
  const files = plan.files || [];
  const label = { A: "restore", M: "revert", D: "delete" };
  detail.replaceChildren(el("div", { class: "gform warn-box" },
    el("h1", {}, `${andContinue ? "Continue from" : "Make active"} “${n.title}”?`),
    el("p", {}, files.length ? `The project's files go back to this snapshot. ${plural(files.length, "file changes", "files change")}:` : "The files already match this snapshot."),
    files.length > 0 && el("ul", { class: "gone mono small" }, files.slice(0, 40).map((f) => el("li", {}, `${label[f[0]] || f[0]} ${f.slice(2)}`)),
      files.length > 40 && el("li", { class: "muted" }, `… and ${files.length - 40} more`)),
    el("ul", { class: "muted" },
      plan.unsaved && el("li", {}, "Changes since the last snapshot are saved first, so alog rewind can undo this."),
      el("li", {}, "Turns after it become an inactive branch. A Claude Code session still on them is asked to start a new one."),
      el("li", {}, "Your git (.git) isn't touched.")),
    plan.agents > 0 && el("div", { class: "error" }, "An agent turn is in progress. Let it finish first."),
    el("div", { class: "gactions" },
      plan.agents === 0 && button(andContinue ? "Put files back and continue" : "Put files back and make active", async () => {
        g.busy = false;
        if (andContinue) { await openChat(nodeAPI(n.id, "continue"), { restore: true }); return; }
        await post(nodeAPI(n.id, "activate"), { restore: true });
        g.flash = { ok: `“${n.title}” is the head, and the files are back as they were then.` };
        await reload();
      }, "primary"),
      button("Cancel", back))));
}

// ---------- forget (two steps) ----------

function forgetStep1(n, subtree) {
  g.busy = true;
  const others = subtree.length - 1;
  detail.replaceChildren(el("div", { class: "gform danger-box" },
    el("h1", {}, `Forget “${n.title}”?`),
    el("p", {}, others ? `This deletes it and the ${plural(others, "node", "nodes")} under it, built on what it held:` : "This deletes this node:"),
    el("ul", { class: "gone" }, subtree.map((x) => el("li", {}, el("span", { class: "kind" }, kindIcon(x.kind)), " ", x.title, " ", el("span", { class: "muted mono" }, x.id)))),
    el("ul", { class: "muted" },
      el("li", {}, "The files are deleted from disk. Nothing forgotten can come back."),
      el("li", {}, "Chats started at these nodes lose their keys and can't save or read again."),
      el("li", {}, "alog can't delete the chats themselves in Claude. Delete them there if you want them gone too.")),
    el("div", { class: "gactions" },
      button("Continue…", () => forgetStep2(n, subtree), "danger"),
      button("Cancel", () => { g.busy = false; showNode(n.id); }))));
}

function forgetStep2(n, subtree) {
  const input = el("input", { type: "text", autocomplete: "off", placeholder: "forget", "aria-label": "Type forget to confirm" });
  const go = el("button", { type: "submit", class: "btn danger", disabled: "" }, `Forget ${plural(subtree.length, "node", "nodes")}`);
  input.addEventListener("input", () => { go.disabled = input.value.trim().toLowerCase() !== "forget"; });
  const err = el("div", { class: "error", hidden: "" });
  const f = el("form", { class: "gform danger-box" },
    el("h1", {}, "Are you sure?"),
    el("p", {}, `Type `, el("b", {}, "forget"), ` to delete “${n.title}”${subtree.length > 1 ? ` and ${plural(subtree.length - 1, "node", "nodes")} under it` : ""}.`),
    input, err,
    el("div", { class: "gactions" }, go, button("Cancel", () => { g.busy = false; showNode(n.id); })));
  f.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    if (go.disabled) return;
    go.disabled = true;
    try {
      const r = await post(nodeAPI(n.id, "forget"), { ids: subtree.map((x) => x.id) });
      g.busy = false;
      g.flash = { ok: `Forgot ${plural(r.forgotten, "node", "nodes")}.` + (r.snapshots ? ` ${plural(r.snapshots, "code snapshot was", "code snapshots were")} deleted from alog's history too. The agent's own transcripts aren't alog's to delete.` : "") };
      await reload(graphPath(g.space, g.graph, r.head || ""));
    } catch (e) { err.hidden = false; err.textContent = e.message; go.disabled = false; }
  });
  detail.replaceChildren(f);
  input.focus();
}

// forgetGraph asks for the graph's name, then deletes it. t defaults to the
// open graph. The graph list's menu passes its row's graph and where to go back to.
function forgetGraph(t) {
  t = t || { space: g.space, graph: g.graph, name: g.data.graph.name, nodes: g.data.nodes.length, back: showGraph };
  g.busy = true;
  const name = t.name;
  const input = el("input", { type: "text", autocomplete: "off", placeholder: name, "aria-label": "Type the graph's name to confirm" });
  const go = el("button", { type: "submit", class: "btn danger", disabled: "" }, "Forget the whole graph");
  input.addEventListener("input", () => { go.disabled = input.value !== name; });
  const err = el("div", { class: "error", hidden: "" });
  const f = el("form", { class: "gform danger-box" },
    el("h1", {}, `Forget the graph “${name}”?`),
    el("p", {}, `This deletes ${t.nodes === 0 ? "the empty graph" : t.nodes === 1 ? "its only node" : `all ${t.nodes} nodes`}, its suggestions and every chat key. Nothing can come back. Type the graph's name to confirm.`),
    input, err,
    el("div", { class: "gactions" }, go, button("Cancel", () => { g.busy = false; t.back(); })));
  f.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    if (go.disabled) return;
    go.disabled = true;
    try {
      await post(`/api/graph/${enc(t.space)}/${enc(t.graph)}/forget`, { name: input.value });
      g.busy = false;
      if (location.hash === "#/g") { g.flash = null; await showSpaces(); showFlash({ ok: `Forgot the graph “${name}”.` }); }
      else { g.flash = { ok: `Forgot the graph “${name}”.` }; g.keepFlash = true; location.hash = "#/g"; }
    } catch (e) { err.hidden = false; err.textContent = e.message; go.disabled = false; }
  });
  detail.replaceChildren(f);
  input.focus();
}
