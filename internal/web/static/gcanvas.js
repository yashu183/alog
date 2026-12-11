// alog web view: the memory graph drawn as cards and arrows. Uses el, g,
// graphPath, statusOf, byOf, revisedIn and the formatters from app.js and
// graph.js. Remembered text goes in as text only.
//
// Cards can be dragged, the background pans, scroll pans and pinch (or
// ⌘/Ctrl-scroll) zooms. Where you drag a card is kept in this browser, per
// graph and per layout. Nothing is written to the graph.
"use strict";

const SVGNS = "http://www.w3.org/2000/svg";
const CARD_W = 232, CARD_H = 64;

// gc: the canvas's state across redraws (a live refresh redraws it).
const gc = { key: "", dir: "", view: null, pos: {}, moved: {}, drag: null, fitted: false };

const movedKey = (dir) => `alog.gpos.${g.space}/${g.graph}.${dir}`;

function loadMoved(dir) {
  try { return JSON.parse(localStorage.getItem(movedKey(dir)) || "{}"); } catch { return {}; }
}
function saveMoved() {
  try { localStorage.setItem(movedKey(gc.dir), JSON.stringify(gc.moved)); } catch { /* storage full or off */ }
}

// layoutTree places every node: depth along the main axis, leaves in order
// across it, each parent centred on its children. dir is "LR" or "TB".
function layoutTree(nodes, dir) {
  const kids = {};
  for (const n of nodes) (kids[n.parent || ""] = kids[n.parent || ""] || []).push(n);
  const pos = {};
  let slot = 0;
  const place = (n, depth) => {
    const ks = kids[n.id] || [];
    let s;
    if (!ks.length) s = slot++;
    else { const ss = ks.map((k) => place(k, depth + 1)); s = (ss[0] + ss[ss.length - 1]) / 2; }
    pos[n.id] = dir === "LR" ? { x: depth * (CARD_W + 80), y: s * (CARD_H + 40) } : { x: s * (CARD_W + 40), y: depth * (CARD_H + 70) };
    return s;
  };
  // Roots, and nodes whose parent is missing, each start a tree.
  const ids = new Set(nodes.map((n) => n.id));
  for (const n of nodes) if (!n.parent || !ids.has(n.parent)) place(n, 0);
  return pos;
}

// renderCanvas draws the graph into box. dir is "LR" (split) or "TB" (full).
function renderCanvas(box, dir) {
  const d = g.data;
  const key = `${g.space}/${g.graph}`;
  if (gc.key !== key || gc.dir !== dir) {
    Object.assign(gc, { key, dir, view: null, moved: loadMoved(dir), fitted: false });
  }
  const auto = layoutTree(d.nodes, dir);
  gc.pos = {};
  for (const n of d.nodes) gc.pos[n.id] = gc.moved[n.id] || auto[n.id];

  const lines = document.createElementNS(SVGNS, "g");
  const svg = document.createElementNS(SVGNS, "svg");
  svg.setAttribute("class", "gedges");
  svg.append(arrowMarker("gc-arrow", ""), arrowMarker("gc-arrow-off", "off"),
    arrowMarker("gc-arrow-rep", "rep"), lines);
  const world = el("div", { class: "gworld" }, svg);
  const cards = {};
  for (const n of d.nodes) world.append(cards[n.id] = card(n));

  const pct = el("span", { class: "pct" }, "100%");
  const zoomBtn = (label, title, run) => {
    const b = el("button", { type: "button", class: "icon-btn", title, "aria-label": title }, label);
    b.addEventListener("click", run);
    return b;
  };
  const canvas = el("div", { class: "gcanvas", tabindex: "-1" },
    world,
    el("div", { class: "gfoot" }, "Drag cards · drag the background to pan · scroll to pan · pinch or ⌘-scroll to zoom"),
    el("div", { class: "gzoom" },
      zoomBtn("−", "Zoom out", () => zoomAt(1 / 1.2)), pct, zoomBtn("+", "Zoom in", () => zoomAt(1.2)),
      zoomBtn("⤢", "Fit the graph to the screen", () => fit()),
      zoomBtn("↺", "Tidy: put dragged cards back in the automatic layout", () => {
        gc.moved = {}; saveMoved(); gc.pos = layoutTree(d.nodes, dir); place(); fit();
      })));
  box.replaceChildren(canvas);

  function place() {
    for (const n of d.nodes) {
      cards[n.id].style.left = gc.pos[n.id].x + "px";
      cards[n.id].style.top = gc.pos[n.id].y + "px";
    }
    lines.replaceChildren(...d.nodes.filter((n) => n.parent && gc.pos[n.parent]).map((n) => edge(gc.pos[n.parent], gc.pos[n.id], dir, offLine(n.id))),
      ...pointLinks().filter((l) => gc.pos[l.from] && gc.pos[l.to]).map((l) => link(gc.pos[l.from], gc.pos[l.to])));
  }
  function apply() {
    const v = gc.view;
    world.style.transform = `translate(${v.x}px, ${v.y}px) scale(${v.k})`;
    pct.textContent = Math.round(v.k * 100) + "%";
  }
  // fit shows the whole graph, leaving room for the floating details panel.
  function fit() {
    const r = canvas.getBoundingClientRect();
    if (!r.width || !d.nodes.length) return false;
    const ps = d.nodes.map((n) => gc.pos[n.id]);
    const x0 = Math.min(...ps.map((p) => p.x)), y0 = Math.min(...ps.map((p) => p.y));
    const x1 = Math.max(...ps.map((p) => p.x)) + CARD_W, y1 = Math.max(...ps.map((p) => p.y)) + CARD_H;
    const panel = canvas.querySelector(".detail");
    const room = panel && !document.body.classList.contains("gv-closed") ? panel.offsetWidth + 24 : 0;
    const w = Math.max(200, r.width - room);
    const k = Math.max(0.3, Math.min(1.25, (w - 80) / (x1 - x0), (r.height - 100) / (y1 - y0)));
    gc.view = { k, x: (w - (x1 - x0) * k) / 2 - x0 * k, y: (r.height - (y1 - y0) * k) / 2 - y0 * k };
    apply();
    return true;
  }
  function zoomAt(f, cx, cy) {
    const r = canvas.getBoundingClientRect();
    if (cx === undefined) { cx = r.width / 2; cy = r.height / 2; }
    const v = gc.view, k = Math.min(2.5, Math.max(0.3, v.k * f));
    gc.view = { k, x: cx - (cx - v.x) * (k / v.k), y: cy - (cy - v.y) * (k / v.k) };
    apply();
  }

  // Pointer: drag a card to move it, drag the background to pan. A press that
  // doesn't move opens the card's node.
  canvas.addEventListener("pointerdown", (ev) => {
    if (ev.button !== 0 || ev.target.closest(".gzoom, .detail, .gdclose")) return;
    const c = ev.target.closest(".gn");
    const at = c ? gc.pos[c.dataset.id] : gc.view;
    gc.drag = { id: c && c.dataset.id, sx: ev.clientX, sy: ev.clientY, ox: at.x, oy: at.y, moved: false };
    canvas.setPointerCapture(ev.pointerId);
    if (!c) canvas.classList.add("panning");
  });
  canvas.addEventListener("pointermove", (ev) => {
    const dr = gc.drag;
    if (!dr) return;
    const dx = ev.clientX - dr.sx, dy = ev.clientY - dr.sy;
    if (!dr.moved && Math.hypot(dx, dy) < 4) return;
    dr.moved = true;
    if (dr.id) {
      gc.pos[dr.id] = { x: dr.ox + dx / gc.view.k, y: dr.oy + dy / gc.view.k };
      cards[dr.id].classList.add("dragging");
      place();
    } else {
      gc.view = { ...gc.view, x: dr.ox + dx, y: dr.oy + dy };
      apply();
    }
  });
  const end = () => {
    const dr = gc.drag;
    gc.drag = null;
    canvas.classList.remove("panning");
    if (!dr || !dr.id) return;
    cards[dr.id].classList.remove("dragging");
    if (dr.moved) { gc.moved[dr.id] = gc.pos[dr.id]; saveMoved(); }
    else { document.body.classList.remove("gv-closed"); location.hash = graphPath(g.space, g.graph, dr.id); }
  };
  canvas.addEventListener("pointerup", end);
  canvas.addEventListener("pointercancel", () => { gc.drag = null; canvas.classList.remove("panning"); });
  // The card is a link for the keyboard (Enter); pointer clicks go through
  // pointerup above, so a drag never opens a node.
  canvas.addEventListener("click", (ev) => { if (ev.target.closest(".gn") && ev.detail > 0) ev.preventDefault(); });
  canvas.addEventListener("wheel", (ev) => {
    if (ev.target.closest(".detail")) return;
    ev.preventDefault();
    const r = canvas.getBoundingClientRect();
    if (ev.ctrlKey || ev.metaKey) zoomAt(Math.exp(-ev.deltaY * 0.01), ev.clientX - r.left, ev.clientY - r.top);
    else { gc.view = { ...gc.view, x: gc.view.x - ev.deltaX, y: gc.view.y - ev.deltaY }; apply(); }
  }, { passive: false });

  place();
  if (gc.view) apply();
  else gc.view = { x: 0, y: 0, k: 1 };
  // Fit once per graph and layout, after the canvas has its size.
  requestAnimationFrame(() => {
    if (!gc.fitted) gc.fitted = fit();
    const sel = cards[g.node];
    if (sel && !gc.drag) keepInView(canvas, sel);
  });
  return canvas;
}

// keepInView pans just enough to show the selected card.
function keepInView(canvas, c) {
  const r = canvas.getBoundingClientRect(), b = c.getBoundingClientRect();
  if (!r.width) return;
  const panel = canvas.querySelector(".detail");
  const right = panel && !document.body.classList.contains("gv-closed") ? panel.getBoundingClientRect().left : r.right;
  let dx = 0, dy = 0;
  if (b.left < r.left + 12) dx = r.left + 12 - b.left; else if (b.right > right - 12) dx = right - 12 - b.right;
  if (b.top < r.top + 12) dy = r.top + 12 - b.top; else if (b.bottom > r.bottom - 48) dy = r.bottom - 48 - b.bottom;
  if (!dx && !dy) return;
  gc.view = { ...gc.view, x: gc.view.x + dx, y: gc.view.y + dy };
  canvas.querySelector(".gworld").style.transform = `translate(${gc.view.x}px, ${gc.view.y}px) scale(${gc.view.k})`;
}

function card(n) {
  const st = statusOf(n.id);
  const by = n.decision && byOf(n.decision);
  return el("a", {
    class: `gn ${st} line-${lineOf(n.id)}${n.kind === "decision" ? " gn-dec" : ""}${isPoint(n) ? " gn-point" : ""}${replacedBy(n) ? " gn-old" : ""}${isSide(n) ? " gn-side" : ""}${n.id === g.node ? " sel" : ""}`,
    href: graphPath(g.space, g.graph, n.id), "data-id": n.id, draggable: "false",
    title: `${n.title}\n${st === "head" ? "head" : st === "active" ? "on the selected path" : "on a " + lineOf(n.id) + " branch"}`,
  },
  ...tipTags(n.id),
  isPoint(n) && el("span", { class: "pt-corner" }, pointBadges(n, true)),
  el("span", { class: "mark" }, MARK[st]),
  el("span", { class: "kind k-" + n.kind }, kindIcon(n.kind)),
  el("span", { class: "t" }, n.title),
  el("span", { class: "sub" },
    by ? el("span", { class: "badge by-" + by[2] }, by[0]) : el("span", {}, isPoint(n) ? pointCount(n) : kindName(n.kind)),
    revisedIn(n) && el("span", { class: "badge inf" }, "replaced"),
    el("span", { class: "time" }, timeFmt.format(new Date(n.created)))));
}

function arrowMarker(id, cls) {
  const m = document.createElementNS(SVGNS, "marker");
  for (const [k, v] of Object.entries({ id, viewBox: "0 0 10 10", refX: "9", refY: "5", markerWidth: "7", markerHeight: "7", orient: "auto-start-reverse" })) m.setAttribute(k, v);
  if (cls) m.setAttribute("class", cls);
  const p = document.createElementNS(SVGNS, "path");
  p.setAttribute("d", "M0,0 L10,5 L0,10 z");
  m.append(p);
  return m;
}

// link is a dashed arrow between two points beside the tree: a merge (the
// merged point → the copy it was merged into). It joins the sides that face
// each other.
function link(a, b) {
  const ca = { x: a.x + CARD_W / 2, y: a.y + CARD_H / 2 }, cb = { x: b.x + CARD_W / 2, y: b.y + CARD_H / 2 };
  let x1, y1, x2, y2, d;
  if (Math.abs(cb.y - ca.y) * CARD_W >= Math.abs(cb.x - ca.x) * CARD_H) {
    // One above the other: around the left side, clear of the branch
    // labels on top and the badges below.
    const down = cb.y > ca.y;
    x1 = a.x; y1 = a.y + CARD_H * (down ? 0.8 : 0.2);
    x2 = b.x; y2 = b.y + CARD_H * (down ? 0.2 : 0.8);
    const c = 28 + Math.min(40, Math.abs(y2 - y1) / 6);
    d = `M${x1},${y1} C${x1 - c},${y1} ${x2 - c},${y2} ${x2},${y2}`;
  } else {
    const right = cb.x > ca.x;
    x1 = right ? a.x + CARD_W : a.x; y1 = a.y + CARD_H * 0.72;
    x2 = right ? b.x : b.x + CARD_W; y2 = b.y + CARD_H * 0.72;
    const c = Math.max(16, Math.abs(x2 - x1) / 2) * (right ? 1 : -1);
    d = `M${x1},${y1} C${x1 + c},${y1} ${x2 - c},${y2} ${x2},${y2}`;
  }
  const p = document.createElementNS(SVGNS, "path");
  p.setAttribute("d", d);
  p.setAttribute("class", "link rep");
  p.setAttribute("marker-end", "url(#gc-arrow-rep)");
  return p;
}

// edge is the arrow from a parent card to its child.
function edge(a, b, dir, off) {
  let d;
  if (dir === "LR") {
    const x1 = a.x + CARD_W, y1 = a.y + CARD_H / 2, x2 = b.x, y2 = b.y + CARD_H / 2, c = Math.max(40, Math.abs(x2 - x1) / 2);
    d = `M${x1},${y1} C${x1 + c},${y1} ${x2 - c},${y2} ${x2},${y2}`;
  } else {
    const x1 = a.x + CARD_W / 2, y1 = a.y + CARD_H, x2 = b.x + CARD_W / 2, y2 = b.y, c = Math.max(30, Math.abs(y2 - y1) / 2);
    d = `M${x1},${y1} C${x1},${y1 + c} ${x2},${y2 - c} ${x2},${y2}`;
  }
  const p = document.createElementNS(SVGNS, "path");
  p.setAttribute("d", d);
  p.setAttribute("class", off ? "line off" : "line");
  p.setAttribute("marker-end", `url(#${off ? "gc-arrow-off" : "gc-arrow"})`);
  return p;
}
