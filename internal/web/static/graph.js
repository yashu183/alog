// alog web view: the memory graph tab. Uses el, markdown, api, post and the
// other helpers from app.js. All remembered text is inserted as text.
"use strict";

const KIND = { idea: ["✦", "checkpoint"], decision: ["◆", "decision"], note: ["✎", "note"], code: ["⌥", "code snapshot"], point: ["◈", "decision point"], aside: ["◌", "side topic"] };
const MARK = { head: "◉", active: "●", inactive: "○" };
const enc = encodeURIComponent;

// g: where the tab is and what it last loaded.
// keepFlash carries a message across the navigation that follows an action.
const g = { space: "", graph: "", node: "", data: null, seen: "", busy: false, flash: null, keepFlash: false };
let lastSpaces = { spaces: [] }, lastSpacesSeen = ""; // what the graph list last showed

const graphPath = (space, graph, node) => "/memory/" + [space, graph, node].filter(Boolean).map(enc).join("/");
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
// tipTags are the labels of the branches ending at a node: one label each,
// or one "⎇ N branches" label when several end there (their names are in its
// tooltip and in the details pane). A merged point's own line is history,
// not a direction: it gets no label.
const RANK = { selected: 0, live: 1, parked: 2, abandoned: 3 };
function shownTips(id) {
  return tipsAt(id).filter((b) => !isHistoryLine(b));
}
function tipTags(id) {
  const bs = shownTips(id);
  if (bs.length < 2) return bs.map(tipTag);
  const best = bs.reduce((a, b) => (RANK[b.status] < RANK[a.status] ? b : a));
  return [el("span", { class: `gtip gtip-${best.status}`, title: bs.map((b) => `“${b.name}”: ${b.status}`).join("\n") },
    `⎇ ${bs.length} branches${best.status === "selected" ? " · selected" : ""}`)];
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
  const parts = raw.split("/").slice(2).map(decodeURIComponent); // "/memory/space/graph/node"
  const [space = "", graph = "", node = ""] = parts;
  const moved = space !== g.space || graph !== g.graph;
  const then = g.then; g.then = null; // an action asked for from the home
  if (moved) { g.data = null; g.seen = ""; g.after = null; }
  if (moved || node !== g.node) { g.busy = false; if (!g.keepFlash) g.flash = null; }
  g.keepFlash = false;
  g.space = space; g.graph = graph; g.node = node;
  selected = "";
  if (!space || !graph) { graphLeave(); return showSpaces(); }
  if (!lastSpaces.spaces.length) { try { lastSpaces = await api("/api/spaces"); } catch { /* the breadcrumb falls back to Memory */ } }
  try { await loadGraph(); }
  catch (err) { detail.replaceChildren(el("div", { class: "error" }, err.message)); timeline.replaceChildren(backLink()); return; }
  renderTree();
  if (node) return showNode(node);
  showGraph();
  if (then === "open") await safely(() => openChat(graphAPI("open")));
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
// legend explains the canvas with small samples drawn in its own colours.
function legend(points) {
  const key = (sample, label) => el("span", { class: "k" }, sample, label);
  const card = (cls) => el("span", { class: "sw-card " + cls });
  const pill = (cls, text) => el("span", { class: "sw-pill " + cls }, text);
  const ln = (cls) => el("span", { class: "sw-ln " + cls });
  const row = (title, ...keys) => el("div", { class: "lg" }, el("span", { class: "lg-h" }, title), ...keys);
  return el("div", { class: "legend-rows" },
    row("Points", key(el("span", { class: "sw-head" }, "◈"), "head"), key(card("sw-sel"), "selected head"),
      points ? key(el("span", { class: "sw-point" }, "◈"), "decision point") : key(card(""), "node"),
      points && key([card("sw-copysrc"), "→", card("sw-copy")], "original → copy"),
      points && key(card("sw-old"), "merged"),
      points && key(card("sw-side sw-opt"), pill("opt", "option")),
      points && key(card("sw-side"), pill("aside", "side topic"))),
    row("Lines", key(ln(""), "selected path"), key(ln("off"), "other lines"), points && key(ln("rep"), "merged into")),
    row("Branches", pill("sel", "selected"), pill("sw-live", "live"), pill("parked", "parked"), pill("aband", "abandoned")));
}

// legendToggle is the Legend button: it opens the legend over the canvas, and
// the × or Esc closes it. Open or closed is remembered.
let legendOpen = (() => { try { return localStorage.getItem("alog.legend") === "open"; } catch { return false; } })();
function legendToggle(points) {
  const caret = el("span", { class: "lg-caret", "aria-hidden": "true" });
  const btn = el("button", { type: "button", class: "lg-toggle", "aria-controls": "glegend" }, el("span", { class: "sw-point" }, "◈"), "Legend", caret);
  const x = el("button", { type: "button", class: "lg-x", title: "Close the legend", "aria-label": "Close the legend" }, "×");
  const pop = el("div", { class: "lg-pop", id: "glegend", role: "region", "aria-label": "Legend" }, legend(points), x);
  const set = (open) => {
    legendOpen = open;
    pop.hidden = !open;
    btn.setAttribute("aria-expanded", String(open));
    caret.textContent = open ? "▴" : "▾";
    try { localStorage.setItem("alog.legend", open ? "open" : "closed"); } catch { /* storage off */ }
  };
  set(legendOpen);
  btn.addEventListener("click", () => set(!legendOpen));
  x.addEventListener("click", () => { set(false); btn.focus(); });
  pop.addEventListener("keydown", (ev) => { if (ev.key === "Escape") { set(false); btn.focus(); } });
  return el("div", { class: "lg-wrap" }, btn, pop);
}

async function graphRefresh() {
  if (!g.space || !g.graph) { await showSpaces(true); return; }
  if (!(await loadGraph())) return;
  renderTree();
  if (g.busy) return;
  if (g.node) await showNode(g.node, true); else showGraph();
}

async function reload(hash) {
  g.seen = "";
  if (hash && hash !== location.pathname) { g.keepFlash = true; go(hash); return; }
  await graphRoute(location.pathname);
}

// ---------- spaces ----------

function backLink() {
  return el("a", { class: "gback", href: "/memory" }, "← All memory");
}

// graphCrumb leads back through the Memory browser: Memory › where › folder.
// "Where" is the folder last browsed when the graph was made there too.
function graphCrumb() {
  const f = folderGroups(lastSpaces.spaces).find((x) => x.spaces.some((s) => s.ref === g.space));
  const gr = f && f.graphs.find((x) => x.space.ref === g.space && x.id === g.graph);
  const surf = (gr && gr.surfaces) || (f && f.surfaces) || [];
  let from = "";
  try { from = sessionStorage.getItem("alog.memfrom") || ""; } catch { /* storage off */ }
  const src = SOURCES.find((x) => x.id === from && surf.includes(x.id)) || SOURCES.find((x) => surf.includes(x.id));
  const sep = () => el("span", { class: "sep", "aria-hidden": "true" }, "›");
  const up = src && f ? `/memory?in=${src.id}&s=${enc(f.ref)}` : src ? `/memory?in=${src.id}` : "/memory";
  return el("nav", { class: "gcrumb", "aria-label": "Back to" }, crumbBack(up),
    src ? el("a", { href: `/memory?in=${src.id}` }, src.name) : el("a", { href: "/memory" }, "Memory"),
    src && f && [sep(), el("a", { href: `/memory?in=${src.id}&s=${enc(f.ref)}` }, f.name)]);
}

// ---------- the Memory browser: where you worked → spaces → graphs ----------

// SOURCES are the browser's three folders, by where a graph was made.
const SOURCES = [
  { id: "desktop-chat", name: "Desktop Chat", icon: "chat" },
  { id: "code-tab", name: "Code tab", icon: "tab" },
  { id: "terminal", name: "Terminal", icon: "term" },
];
// The icons are built element by element (graph.js never parses HTML):
// each is [tag, attributes, ...children].
const SVG_FOLDER = ["svg", { class: "mb-fold", viewBox: "0 0 64 52" },
  ["path", { class: "back", d: "M4 10a5 5 0 0 1 5-5h14l6 6h26a5 5 0 0 1 5 5v4H4z" }],
  ["path", { class: "front", d: "M2 19a4 4 0 0 1 4-4h52a4 4 0 0 1 4 4l-2 26a5 5 0 0 1-5 5H9a5 5 0 0 1-5-5z" }]];
const SVG_SRC = {
  chat: ["svg", { viewBox: "0 0 24 24" }, ["path", { d: "M8 8V4h13v10h-5" }], ["path", { d: "M3 8h12v9H8l-4 3v-3H3z" }]],
  tab: ["svg", { viewBox: "0 0 24 24" }, ["rect", { x: 3, y: 4, width: 18, height: 16, rx: 2 }], ["path", { d: "M3 9h18M10 12l-2.5 2.5 2.5 2.5M14 12l2.5 2.5-2.5 2.5" }]],
  term: ["svg", { viewBox: "0 0 24 24" }, ["rect", { x: 3, y: 4, width: 18, height: 16, rx: 2 }], ["path", { d: "M7 10l3 3-3 3M12 16h5" }]],
};
const SVG_GRAPH = ["svg", { class: "mb-graph", viewBox: "0 0 64 52" },
  ["rect", { class: "card", x: 2, y: 2, width: 60, height: 48, rx: 8 }],
  ["path", { class: "ln", d: "M32 16v6" }], ["path", { class: "ln", d: "M32 30c0 4 12 3 12 6" }], ["path", { class: "ln off", d: "M32 30c0 4-12 3-12 6" }],
  ["circle", { cx: 32, cy: 12, r: 4 }], ["circle", { cx: 32, cy: 26, r: 4 }], ["circle", { cx: 44, cy: 40, r: 4 }], ["circle", { class: "off", cx: 20, cy: 40, r: 4 }]];
// A chat (a Claude Code session): two speech bubbles.
const SVG_SESSION = ["svg", { class: "mb-chat", viewBox: "0 0 52 44" },
  ["path", { class: "b1", d: "M14 4h30a5 5 0 0 1 5 5v14a5 5 0 0 1-5 5h-2v6l-7-6H14a5 5 0 0 1-5-5V9a5 5 0 0 1 5-5z" }],
  ["path", { class: "b2", d: "M7 14h28a5 5 0 0 1 5 5v13a5 5 0 0 1-5 5H17l-8 6v-6H7a5 5 0 0 1-5-5V19a5 5 0 0 1 5-5z" }],
  ["path", { class: "tx", d: "M10 23h19M10 29h12" }]];
// Every turn of the project: a stack of list cards, drawn in the chat icon's box and fills so the tiles line up.
const SVG_TURNS = ["svg", { class: "mb-chat", viewBox: "0 0 52 44" },
  ["rect", { class: "b1", x: 10, y: 2, width: 40, height: 32, rx: 5 }],
  ["rect", { class: "b2", x: 2, y: 9, width: 40, height: 33, rx: 5 }],
  ["path", { class: "tx", d: "M10 19h3M18 19h16M10 26h3M18 26h12M10 33h3M18 33h14" }]];
function svgBuild([tag, attrs, ...kids]) {
  const x = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const [k, v] of Object.entries(attrs)) x.setAttribute(k, v);
  if (tag === "svg") x.setAttribute("aria-hidden", "true");
  for (const k of kids) x.append(svgBuild(k));
  return x;
}
function svgIcon(spec, cls) {
  return el("span", { class: cls }, svgBuild(spec));
}
function folderIcon(src) {
  return el("span", { class: "mb-ficon" }, svgIcon(SVG_FOLDER, "mb-fwrap"), src && svgIcon(SVG_SRC[src.icon], "mb-badge"));
}

// A small graph glyph for the home's rows.
const SVG_GRAPH_SM = ["svg", { viewBox: "0 0 24 24" }, ["circle", { cx: 12, cy: 5, r: 2 }], ["circle", { cx: 12, cy: 12, r: 2 }],
  ["circle", { cx: 17, cy: 19, r: 2 }], ["circle", { cx: 7, cy: 19, r: 2 }], ["path", { d: "M12 7v3M12 14c0 2 5 1.5 5 3M12 14c0 2-5 1.5-5 3" }]];

// homePage lays out Memory's and Timeline's first page across the width:
// the places as cards, the three newest things to pick up as big cards with
// one action, then the rest as rows. The details pane stays hidden unless a
// form or message fills it.
// items: [{href, icon, name, where, sub, size, when, green, action: [label, run]}],
// or null while they load.
function homePage({ title, add, places, items, help, empty, flash }) {
  document.body.classList.add("home");
  const card = (x) => el("div", { class: "h-card" },
    el("a", { class: "h-cover", href: x.href, "aria-label": x.name }),
    el("span", { class: "where" }, x.where),
    el("span", { class: "nm" }, x.name),
    x.sub && el("span", { class: "hd" }, x.sub),
    el("span", { class: "ft" }, `${x.size} · ${x.when}`,
      x.action && (x.action[1] ? button(x.action[0], x.action[1], "small")
        : el("a", { class: "btn small", href: x.href }, x.action[0]))));
  const row = (x) => el("a", { class: "h-row", href: x.href },
    el("span", { class: "h-ic" + (x.green ? " g" : "") }, x.icon),
    el("span", { class: "h-nm" }, el("span", { class: "nm" }, x.name), el("span", { class: "where" }, x.where)),
    el("span", { class: "hd" }, x.sub || ""), el("span", { class: "num" }, x.size), el("span", { class: "ago" }, x.when));
  const rest = (items || []).slice(3); // items null: still loading
  timeline.replaceChildren(el("div", { class: "h-page" },
    flash,
    el("div", { class: "mb-top" }, el("div", { class: "mb-crumb" }, el("b", {}, title)), el("span", { class: "spacer" }), add),
    el("section", { class: "h-sec" }, el("div", { class: "h-places" }, places.map((x) =>
      el("a", { class: "h-place" + (x.dim ? " dim" : ""), href: x.href }, x.icon, el("span", {}, el("b", {}, x.name), el("span", {}, x.meta)))))),
    !items ? el("section", { class: "h-sec", "aria-busy": "true" }, el("h2", {}, "Pick up where you left off"),
        el("div", { class: "h-cards" }, [0, 1, 2].map(() => el("div", { class: "h-card sk" }))))
    : items.length
      ? el("section", { class: "h-sec" }, el("h2", {}, "Pick up where you left off"), el("div", { class: "h-cards" }, items.slice(0, 3).map(card)))
      : el("div", { class: "empty" }, empty),
    rest.length > 0 && el("section", { class: "h-sec h-grow" }, el("h2", {}, "Earlier ", el("span", { class: "n" }, `${rest.length} more`)),
      el("div", { class: "h-rows h-scroll" }, rest.map(row))),
    el("details", { class: "h-help" }, el("summary", {}, `How ${title} works`), ...help)));
  detail.replaceChildren();
}

// memoryHome is Memory's first page: the places, then every graph, newest first.
function memoryHome(data, folders) {
  const items = [];
  for (const f of folders) for (const gr of f.graphs) {
    const repo = gr.space.kind === "repo", src = SOURCES.find((x) => (gr.surfaces || []).includes(x.id));
    const href = graphPath(gr.space.ref, gr.id);
    items.push({ href, updated: gr.updated, name: repo ? "Code history" : gr.name, where: `${src ? src.name + " › " : ""}${f.name}`,
      icon: svgBuild(repo ? SVG_SRC.tab : SVG_GRAPH_SM), green: repo,
      sub: gr.head_title ? `Head: ${gr.head_title}` : "",
      size: plural(gr.nodes, repo ? "turn" : "node", repo ? "turns" : "nodes"), when: ago(gr.updated),
      action: repo ? ["Open", null] : [gr.nodes ? "New chat from head" : "Start a chat", () => { g.then = "open"; go(href); }] });
  }
  items.sort((a, b) => String(b.updated).localeCompare(String(a.updated)));
  homePage({
    title: "Memory", flash: g.flash ? flashView() : null,
    add: button("+ new space", () => newSpaceForm()),
    places: SOURCES.map((x) => {
      const spaces = folders.filter((s) => (s.surfaces || []).includes(x.id));
      const graphs = spaces.reduce((n, s) => n + s.graphs.filter((gr) => (gr.surfaces || []).includes(x.id)).length, 0);
      return { href: `/memory?in=${x.id}`, icon: folderIcon(x), name: x.name, dim: !spaces.length,
        meta: `${plural(spaces.length, "space", "spaces")} · ${plural(graphs, "graph", "graphs")}` };
    }),
    items, empty: "No memory yet. Start a graph from a chat, or with + new space.",
    help: [el("p", {}, "A space is a topic (or a repo). Each graph in it is one idea or feature: a tree of checkpoints and decisions. ",
        "The active path, from the root to the head, is all a chat is given. Other branches stay out of it."),
      el("p", {}, "In Claude Desktop (after ", el("code", {}, "alog install claude-desktop"), "), say ",
        el("em", {}, "“start a new alog graph called pricing in my Startup ideas space”"), ". Claude saves checkpoints as the idea moves forward.")],
  });
  g.flash = null;
}

// mbView is how the browser lists things: "icons" or "list". Remembered.
let mbView = (() => { try { return localStorage.getItem("alog.mview") || "icons"; } catch { return "icons"; } })();

function ago(t) {
  const s = (Date.now() - new Date(t)) / 1000;
  if (!(s >= 0) || s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  if (s < 86400 * 30) return `${Math.floor(s / 86400)}d ago`;
  return new Date(t).toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

// folderGroups joins the spaces of one folder: a repo's code history (kept
// in the repo) and its decision space (kept in alog's home) show as one
// folder holding both spaces' graphs. Each graph keeps its own space.
function folderGroups(spaces) {
  const out = [], byFolder = new Map();
  for (const s of spaces) {
    const graphs = s.graphs.map((gr) => ({ ...gr, space: s }));
    const f = s.folder && byFolder.get(s.folder);
    if (f) {
      f.spaces.push(s);
      f.graphs.push(...graphs);
      f.surfaces = [...new Set([...f.surfaces, ...(s.surfaces || [])])];
      if (s.kind !== "repo") { f.ref = s.ref; f.main = s; }
      f.repo = f.repo || s.kind === "repo";
      continue;
    }
    const g = { ref: s.ref, name: s.name, folder: s.folder, spaces: [s], graphs, surfaces: [...(s.surfaces || [])],
      main: s.kind === "repo" ? null : s, repo: s.kind === "repo" };
    out.push(g);
    if (s.folder) byFolder.set(s.folder, g);
  }
  return out;
}

async function showSpaces(quiet) {
  let data;
  try { data = await api("/api/spaces"); }
  catch (err) { detail.replaceChildren(el("div", { class: "error" }, err.message)); return; }
  document.title = "alog · memory";
  const seen = JSON.stringify(data) + location.search;
  if (quiet && seen === lastSpacesSeen) return; // nothing changed: keep an open menu open
  lastSpaces = data; lastSpacesSeen = seen;
  const q = new URLSearchParams(location.search);
  const src = SOURCES.find((x) => x.id === q.get("in"));
  const folders = folderGroups(data.spaces);
  const sp = src && folders.find((f) => f.spaces.some((x) => x.ref === q.get("s")));
  const inSrc = (x) => (x.surfaces || []).includes(src.id);
  if (src) { try { sessionStorage.setItem("alog.memfrom", src.id); } catch { /* storage off */ } }
  const crumb = (label, href) => href ? el("a", { href }, label) : el("b", {}, label);
  const sep = () => el("span", { class: "sep" }, "›");

  let crumbs, items, add;
  if (!src) return memoryHome(data, folders);
  if (!sp) {
    crumbs = [crumbBack("/memory"), crumb(src.name)];
    add = button("+ new space", () => newSpaceForm());
    items = folders.filter(inSrc).map((s) => {
      const n = s.graphs.filter(inSrc).length;
      return { href: `/memory?in=${src.id}&s=${enc(s.ref)}`, icon: folderIcon(null), name: s.name,
        meta: plural(n, "graph", "graphs") + (s.repo ? " · this repo" : ""), menu: s.main && spaceMenu(s.main) };
    });
  } else {
    crumbs = [crumbBack(`/memory?in=${src.id}`), crumb(src.name, `/memory?in=${src.id}`), sep(), crumb(sp.name)];
    add = button("+ new graph", () => newGraphForm(sp.ref));
    items = sp.graphs.filter(inSrc).map((gr) => ({ href: graphPath(gr.space.ref, gr.id), icon: svgIcon(SVG_GRAPH, "mb-gicon"),
      name: gr.space.kind === "repo" ? `Code history${gr.space.graphs.length > 1 ? ": " + gr.name : ""}` : gr.name,
      meta: `${plural(gr.nodes, gr.space.kind === "repo" ? "turn" : "node", gr.space.kind === "repo" ? "turns" : "nodes")} · ${ago(gr.updated)}`,
      title: gr.branch ? `follows git branch ${gr.branch}` : "", menu: graphMenu(gr.space, gr) }));
  }

  const views = el("nav", { class: "tabs mb-views", "aria-label": "Show as" }, ["icons", "list"].map((v) => {
    const a = el("a", { href: "#", class: v === mbView ? "on" : "", "aria-pressed": String(v === mbView) }, v === "icons" ? "▦ Icons" : "☰ List");
    a.addEventListener("click", (ev) => {
      ev.preventDefault();
      if (v === mbView) return;
      mbView = v;
      try { localStorage.setItem("alog.mview", v); } catch { /* storage off */ }
      lastSpacesSeen = "";
      showSpaces(true);
    });
    return a;
  }));
  const body = items.length
    ? el("div", { class: mbView === "list" ? "mb-list" : "mb-grid" }, items.map((it) => el("div", { class: "mb-item" + (it.dim ? " dim" : "") },
        el("a", { class: "mb-link", href: it.href, title: it.title || null }, it.icon, el("span", { class: "mb-name" }, it.name), el("span", { class: "mb-meta" }, it.meta)),
        it.menu)))
    : el("div", { class: "empty" }, src ? (sp ? "No graphs here yet." : `Nothing from ${src.name} yet.`) : "No memory yet.");
  // The places' pages are full width like the home: the details pane shows
  // only for a form.
  document.body.classList.add("home");
  timeline.replaceChildren(el("div", { class: "mb" }, g.flash ? flashView() : null,
    el("div", { class: "mb-top" }, el("div", { class: "mb-crumb" }, ...crumbs), el("span", { class: "spacer" }), add, views), body));
  g.flash = null;
  if (!quiet) { g.busy = false; detail.replaceChildren(); }
}

// rowMenu is a ⋯ button with a small menu. items: [{label, danger, run}].
function rowMenu(name, items, cls = "", label = "⋯") {
  items = items.filter(Boolean);
  const buttons = items.map((it) => el("button", { type: "button", class: it.danger ? "danger" : "", role: "menuitem" },
    it.label, it.hint && el("span", { class: "hint" }, it.hint)));
  const pop = el("div", { class: "gpop", role: "menu", hidden: "" }, ...buttons);
  const open = el("button", { type: "button", class: "gmenu", title: `More for ${name}`, "aria-label": `More for ${name}`, "aria-haspopup": "menu", "aria-expanded": "false" }, label);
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
// renameGraph asks for a graph's new name. t: {space, graph, name, back, done}.
function renameGraph(t) {
  g.busy = true;
  detail.replaceChildren(form(`Rename “${t.name}”`, "Chats and links keep working: only the name changes.", [
    { name: "name", label: "Name", value: t.name, required: true },
  ], "Rename", async (v) => {
    await post(`/api/graph/${enc(t.space)}/${enc(t.graph)}/rename`, { name: v.name });
    g.busy = false;
    await t.done(v.name);
  }, () => { g.busy = false; t.back(); }));
}

function graphMenu(sp, gr) {
  return rowMenu(gr.name, [
    sp.kind !== "repo" && { label: "Rename graph", run: () => renameGraph({ space: sp.ref, graph: gr.id, name: gr.name,
      back: () => spacesWelcome(lastSpaces),
      done: async (name) => { lastSpacesSeen = ""; await showSpaces(); showFlash({ ok: `Renamed the graph to “${name}”.` }); } }) },
    { label: "Delete graph", danger: true,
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
    : `This deletes its ${plural(sp.graphs.length, "graph", "graphs")} (${plural(nodes, "node", "nodes")}), and every chat key.`;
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

// spacesWelcome closes a form beside the Memory pages: the page goes back to
// full width, and shows any flash message.
function spacesWelcome() {
  g.busy = false;
  detail.replaceChildren();
  lastSpacesSeen = "";
  showSpaces(true);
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
    go(graphPath(space, r.graph.id));
  }, () => { g.busy = false; showSpaces(); }));
}

// ---------- the tree ----------

function renderTree() {
  if (gc.drag) return; // a card or the canvas is being dragged: the next refresh redraws
  const d = g.data;
  const kids = {};
  for (const n of d.nodes) (kids[n.parent || ""] = kids[n.parent || ""] || []).push(n);

  const row = (n) => {
    const st = statusOf(n.id);
    const by = n.decision && byOf(n.decision);
    return el("a", { class: `gnode ${st}${n.kind === "decision" ? " gdec" : ""}${replacedBy(n) || isSide(n) ? " gold" : ""}${n.id === g.node ? " sel" : ""}`, href: graphPath(g.space, g.graph, n.id), "data-id": n.id },
      el("span", { class: "mark", title: st === "head" ? "head" : st === "active" ? "on the active path" : "inactive" }, MARK[st]),
      el("span", { class: "kind k-" + n.kind, title: kindName(n.kind) }, kindIcon(n.kind)),
      el("span", { class: "t" }, n.title),
      by && el("span", { class: "badge by-" + by[2], title: by[1] }, by[0]),
      ...tipTags(n.id),
      revisedIn(n) && el("span", { class: "badge inf", title: "a later decision replaced this one" }, "replaced"),
      isPoint(n) && el("span", { class: "muted small" }, pointCount(n)),
      isPoint(n) && pointBadges(n),
      isAside(n) && el("span", { class: "badge pt-aside" }, "side topic"),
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
  const gHead = d.nodes.find((n) => n.id === d.graph.head);
  const repo = d.space.kind === "repo"; // named as in the Memory browser
  const head = el("div", { class: "ghead" },
    el("div", { class: "ghead-text" }, graphCrumb(),
      el("div", { class: "gtitle" },
        el("div", { class: "gname" }, el("a", { href: graphPath(g.space, g.graph) }, repo ? "Code history" : d.graph.name)),
        el("span", { class: "muted small gsub" }, repo ? plural(d.nodes.length, "turn", "turns") : plural(d.nodes.length, "node", "nodes"), gHead && ` · head: ${gHead.title}`)),
      reviewBanner(d)),
    el("div", { class: "gtools" },
      d.nodes.length > 0 && legendToggle(hasPoints()),
      ...graphActions(d, gHead),
      d.nodes.length > 0 && viewSwitch()));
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
  // Both views draw the graph top to bottom.
  const canvas = renderCanvas(box, "TB");
  placeDetail(view === "full" ? canvas : null);
}

// ---------- the view switch: graph beside the details, or full-page graph ----------

const GVIEWS = [
  ["split", "Split", "The graph, with the details beside it"],
  ["full", "Full", "The graph across the page, details floating on top"],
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
  ];
  parts.push(el("h2", {}, "Head"));
  parts.push(head
    ? el("a", { class: "gcard", href: graphPath(g.space, g.graph, head.id) }, `${kindIcon(head.kind)} ${head.title}`)
    : el("p", { class: "muted" }, "Nothing remembered yet. A chat started here begins with no context."));
  if (isPoint(head)) {
    parts.push(el("p", { class: "muted small" }, pointCount(head) + ". Points are saved only when you ask for a checkpoint in a chat."));
    parts.push(...(pointBranches(d) || []));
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
  const pv = data.point;
  const meta = [kindName(n.kind), (isPoint(n) || isAside(n)) && "never edited", fullFmt.format(new Date(n.created)), n.source && `from ${n.source}`,
    n.updated && `edited ${fullFmt.format(new Date(n.updated))}`, n.copied_from && `copied from ${n.copied_from}`].filter(Boolean);
  const parts = [
    el("div", { class: "head-row" },
      el("div", {},
        el("div", { class: "head" }, el("h1", {}, `${kindIcon(n.kind)} ${n.title}`), el("span", { class: "pill " + (st === "inactive" ? "" : "ok") }, st === "head" ? "head" : st === "active" ? "active path" : "inactive")),
        el("div", { class: "meta-line muted" }, meta.join(" · ")),
        el("div", { class: "hash" }, n.id),
        followsLine(n)),
      el("span", { class: "actions" }, copyButton(() => nodeMarkdown(n), "Copy as Markdown"))),
    ...(pv ? pointRelation(pv) : []),
    isAside(n) && el("div", { class: "pt-rel" }, "A side topic the user asked to save: not a decision, and not part of the line. Nothing moved when it was saved."),
    shownTips(n.id).length > 1 && el("div", { class: "pt-tips" }, el("span", { class: "muted small" }, "Branches ending here: "), shownTips(n.id).map(tipTag)),
    st === "inactive" && el("div", { class: "banner" },
      "Not on the active path. Only chats on a live branch through it can read it. Continue here (a new chat), Make active, or Explore from here (a new branch, leaving the head where it is)."),
    flashView(),
  ];
  if (n.summary) { parts.push(el("h2", {}, "Summary")); parts.push(el("div", { class: "summary" }, markdown(n.summary))); }
  if (n.decision) {
    parts.push(el("h2", {}, "Decision"), choiceCard(n.decision));
    const prev = n.revises && g.data.nodes.find((x) => x.id === n.revises);
    const next = revisedIn(n);
    if (prev) parts.push(el("p", { class: "small" }, "Replaces ", el("a", { href: graphPath(g.space, g.graph, prev.id) }, prev.title), "."));
    if (next) parts.push(el("p", { class: "small" }, "Replaced later by ", el("a", { href: graphPath(g.space, g.graph, next.id) }, next.title), "."));
  }
  if (pv) parts.push(...pointSections(pv));
  if ((n.questions || []).length) {
    parts.push(el("h2", {}, "Open questions"));
    parts.push(el("ul", { class: "questions" }, n.questions.map((q) => el("li", {}, mdLine(q)))));
  }
  if (n.kind === "code" && n.snapshot) {
    parts.push(el("h2", {}, "Code"));
    parts.push(el("p", {}, `An agent turn${n.source ? " by " + n.source : ""}. `,
      g.space === "repo" && session.timeline
        ? el("a", { href: `/s/${n.snapshot}`, class: "mono" }, `See the prompt, decisions and diff of snapshot ${short(n.snapshot)}`)
        : el("span", { class: "mono" }, `snapshot ${short(n.snapshot)}`)));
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
  if (g.after) { const run = g.after; g.after = null; await safely(run); }
}

// ---------- actions: the graph's in the header, a node's on its card ----------

// graphActions are the header's: a new chat from the head, and a ⋯ menu.
function graphActions(d, head) {
  return [
    (!head || head.kind !== "code") && button(head ? "New chat from the head" : "Start a chat", () => withPanel(() => openChat(graphAPI("open"))), "primary"),
    rowMenu(d.graph.name, [
      !isPoint(head) && { label: "Record a decision", run: () => withPanel(() => addForm("decision")) },
      !isPoint(head) && { label: "Pin a note", run: () => withPanel(() => addForm("note")) },
      d.space.kind !== "repo" && { label: "Rename graph", run: () => withPanel(() => renameGraph({ space: g.space, graph: g.graph, name: d.graph.name,
        back: () => (g.node ? showNode(g.node) : showGraph()),
        done: async (name) => { g.flash = { ok: `Renamed the graph to “${name}”.` }; await reload(); } })) },
      { label: "Forget graph", danger: true, run: () => withPanel(() => forgetGraph()) },
    ], "inline gtools-more"),
  ];
}

// nodeActions are what can be done from a node. The card's bar shows the
// main ones (short labels) and its ⋯ the rest (more); a card's own ⋯ menu
// shows them all with a line each.
function nodeActions(n) {
  const st = statusOf(n.id), code = n.kind === "code";
  const full = () => api(nodeAPI(n.id));
  return [
    { label: code && st !== "head" ? "Continue here…" : "Continue here", hint: "A new chat from this point", primary: true,
      run: async () => code && st !== "head" ? restoreStep(n, (await full()).restore, true) : openChat(nodeAPI(n.id, "continue")) },
    { label: "Explore from here", short: "Explore", hint: "A new branch, the head stays where it is",
      run: () => openChat(nodeAPI(n.id, "explore")) },
    st !== "head" && { label: code ? "Make active…" : "Make active", hint: "Move the head here",
      run: async () => {
        if (code) return restoreStep(n, (await full()).restore, false);
        const r = await post(nodeAPI(n.id, "activate"));
        g.flash = { ok: `“${n.title}” is the head now.${r.prev_head ? " Nodes after it are inactive, and chats there can't save any more." : ""}` };
        await reload();
      } },
    !isPoint(n) && !isAside(n) && { label: "Edit", more: true, run: () => editForm(n) },
    { label: "Copy as Markdown", copy: true, run: () => copyText(nodeMarkdown(n)) },
    { label: "Forget", danger: true, more: true, run: async () => forgetStep1(n, (await full()).subtree) },
  ].filter(Boolean);
}

// actOn runs a node's action with its details open: forms and results show
// there. Another card is selected first, and the action runs once it shows.
function actOn(n, run) {
  if (g.node === n.id) return withPanel(run);
  g.after = run;
  openPanel();
  go(graphPath(g.space, g.graph, n.id));
}

// Esc unselects the card, unless a menu, the legend or a form has it.
document.addEventListener("keydown", (ev) => {
  if (ev.key !== "Escape" || !g.node || g.busy || !document.body.matches(".gv-split, .gv-full")) return;
  if (document.querySelector(".gpop:not([hidden]), .lg-pop:not([hidden])")) return;
  if (ev.target.closest && ev.target.closest("input, textarea, select, .detail")) return;
  go(graphPath(g.space, g.graph));
});

function openPanel() {
  document.body.classList.remove("gv-closed");
  detailClose.textContent = "✕";
  detailClose.title = "Hide the details";
}

function withPanel(run) { openPanel(); return safely(run); }

async function safely(run) {
  try { await run(); } catch (err) { showFlash({ error: err.message }); }
}

// cardBar sits above the selected card: its main actions, copy, and ⋯.
function cardBar(n) {
  const acts = nodeActions(n);
  const copy = el("button", { type: "button", class: "btn small icon", title: "Copy as Markdown", "aria-label": "Copy as Markdown" }, "⧉");
  copy.addEventListener("click", async () => {
    await copyText(nodeMarkdown(n));
    copy.textContent = "✓";
    setTimeout(() => { copy.textContent = "⧉"; }, 1200);
  });
  return el("div", { class: "cardbar", role: "toolbar", "aria-label": `Actions for ${n.title}`, "data-for": n.id },
    acts.filter((a) => !a.more && !a.copy).map((a) => button(a.short || a.label, () => actOn(n, a.run), "small" + (a.primary ? " primary" : ""))),
    copy,
    rowMenu(n.title, acts.filter((a) => a.more).map((a) => ({ ...a, run: () => actOn(n, a.run) })), "inline"));
}

// cardMenu is the ⋯ on every card: all of the node's actions.
function cardMenu(n) {
  return rowMenu(n.title, nodeActions(n).map((a) => ({ ...a, run: a.copy ? () => safely(a.run) : () => actOn(n, a.run) })), "gn-more");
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
  if (isPoint(n)) out.push(...pointMarkdown(n), "");
  return out.join("\n").trimEnd() + "\n";
}

// byOf says who made a decision: [badge, explanation, style], or null.
function byOf(c) {
  if (c.by === "user" && c.proposed_by === "agent") return ["you confirmed", "the agent proposed this, and you confirmed it", "user"];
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
    c.accepted && el("div", { class: "row evidence" }, "you confirmed it with ", el("q", {}, c.accepted)),
    c.why && el("div", { class: "row" }, "why ", el("b", {}, mdLine(c.why))),
    (c.rejected || []).map((r) => el("div", { class: "row" }, "rejected ", el("b", {}, mdLine(r)))),
    c.evidence && el("div", { class: "row evidence" }, "from the conversation ", el("q", {}, c.evidence)),
    extra);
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
  // A full-width page with no form beside it shows the flash on the page.
  const page = document.body.classList.contains("home") && !detail.children.length && timeline.querySelector(".mb, .h-page");
  const host = page || detail;
  const old = host.querySelector(".flash");
  const v = flashView();
  if (old) old.replaceWith(v);
  else host.prepend(v);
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
  const confirm = el("button", { type: "submit", class: "btn danger", disabled: "" }, "Forget the whole graph");
  input.addEventListener("input", () => { confirm.disabled = input.value !== name; });
  const err = el("div", { class: "error", hidden: "" });
  const f = el("form", { class: "gform danger-box" },
    el("h1", {}, `Forget the graph “${name}”?`),
    el("p", {}, `This deletes ${t.nodes === 0 ? "the empty graph" : t.nodes === 1 ? "its only node" : `all ${t.nodes} nodes`}, and every chat key. Nothing can come back. Type the graph's name to confirm.`),
    input, err,
    el("div", { class: "gactions" }, confirm, button("Cancel", () => { g.busy = false; t.back(); })));
  f.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    if (confirm.disabled) return;
    confirm.disabled = true;
    try {
      await post(`/api/graph/${enc(t.space)}/${enc(t.graph)}/forget`, { name: input.value });
      g.busy = false;
      if (location.pathname === "/memory") { g.flash = null; await showSpaces(); showFlash({ ok: `Forgot the graph “${name}”.` }); }
      else { g.flash = { ok: `Forgot the graph “${name}”.` }; g.keepFlash = true; go("/memory"); }
    } catch (e) { err.hidden = false; err.textContent = e.message; confirm.disabled = false; }
  });
  detail.replaceChildren(f);
  input.focus();
}
