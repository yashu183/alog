// alog web view: the memory graph drawn as cards and arrows. Uses el, g,
// graphPath, statusOf, byOf, revisedIn and the formatters from app.js and
// graph.js. Remembered text goes in as text only.
//
// Cards can be dragged, the background pans, scroll pans and pinch (or
// ⌘/Ctrl-scroll) zooms. Hovering a line shows its handles: drag the middle
// one to bend the line, drag an end one to another side of its card, and
// double-click a handle to put it back. Where you drag cards and lines is
// kept in this browser, per graph and per layout. Nothing is written to the
// graph.
"use strict";

const SVGNS = "http://www.w3.org/2000/svg";
const CARD_W = 232, CARD_H = 64;

// gc: the canvas's state across redraws (a live refresh redraws it).
// edges holds the lines you adjusted: { bx, by } bends the middle, and
// from or to ("t", "r", "b", "l") picks the side of the card an end sits on.
const gc = { key: "", dir: "", view: null, pos: {}, moved: {}, edges: {}, hover: "", drag: null, fitted: false };

const movedKey = (dir) => `alog.gpos.${g.space}/${g.graph}.${dir}`;
const edgesKey = (dir) => `alog.gedge.${g.space}/${g.graph}.${dir}`;

function loadStored(k) {
  try { return JSON.parse(localStorage.getItem(k) || "{}"); } catch { return {}; }
}
function store(k, v) {
  try { localStorage.setItem(k, JSON.stringify(v)); } catch { /* storage full or off */ }
}
const loadMoved = (dir) => loadStored(movedKey(dir));
const saveMoved = () => store(movedKey(gc.dir), gc.moved);
const saveEdges = () => store(edgesKey(gc.dir), gc.edges);

// layoutTree places every node: depth along the main axis, leaves in order
// across it, each parent centred on its children. dir is "LR" or "TB".
// A copy sits one level past the last point it merges, not beside the
// point it copies, so it reads as coming after them; its subtree follows.
function layoutTree(nodes, dir) {
  const kids = {};
  for (const n of nodes) (kids[n.parent || ""] = kids[n.parent || ""] || []).push(n);
  const byId = new Map(nodes.map((n) => [n.id, n]));
  const level = {};
  const depthOf = (n, seen = new Set()) => {
    if (level[n.id] !== undefined) return level[n.id];
    if (seen.has(n.id)) return 0; // a loop: never expected, never fatal
    seen.add(n.id);
    let d = 0;
    const p = byId.get(n.parent);
    if (p) d = depthOf(p, seen) + 1;
    const m = n.supersedes && byId.get(n.supersedes);
    if (m) d = Math.max(d, depthOf(m, seen) + 1);
    return (level[n.id] = d);
  };
  const pos = {};
  let slot = 0;
  const place = (n) => {
    const ks = kids[n.id] || [];
    let s;
    if (!ks.length) s = slot++;
    else { const ss = ks.map((k) => place(k)); s = (ss[0] + ss[ss.length - 1]) / 2; }
    const depth = depthOf(n);
    pos[n.id] = dir === "LR" ? { x: depth * (CARD_W + 80), y: s * (CARD_H + 40) } : { x: s * (CARD_W + 40), y: depth * (CARD_H + 70) };
    return s;
  };
  // Roots, and nodes whose parent is missing, each start a tree.
  for (const n of nodes) if (!n.parent || !byId.has(n.parent)) place(n);
  return pos;
}

// renderCanvas draws the graph into box. dir is "TB" (top to bottom) in
// both views; "LR" (left to right) is still supported.
function renderCanvas(box, dir) {
  const d = g.data;
  const key = `${g.space}/${g.graph}`;
  if (gc.key !== key || gc.dir !== dir) {
    Object.assign(gc, { key, dir, view: null, moved: loadMoved(dir), edges: loadStored(edgesKey(dir)), hover: "", fitted: false });
  }
  const auto = layoutTree(d.nodes, dir);
  gc.pos = {};
  for (const n of d.nodes) gc.pos[n.id] = gc.moved[n.id] || auto[n.id];

  const lines = document.createElementNS(SVGNS, "g");
  const svg = document.createElementNS(SVGNS, "svg");
  svg.setAttribute("class", "gedges");
  svg.append(arrowMarker("gc-arrow", ""), arrowMarker("gc-arrow-off", "off"),
    arrowMarker("gc-arrow-rep", "rep"), arrowMarker("gc-arrow-opt", "opt"), lines);
  const world = el("div", { class: "gworld" }, svg);
  const cards = {};
  for (const n of d.nodes) world.append(cards[n.id] = card(n));
  const selNode = g.node && d.nodes.find((n) => n.id === g.node);
  const bar = selNode && cardBar(selNode);
  if (bar) world.append(bar);
  // The line handles sit above the cards, so an end handle on a card's side
  // can be grabbed.
  const handles = document.createElementNS(SVGNS, "svg");
  handles.setAttribute("class", "gedges ghandles");
  world.append(handles);
  const hgt = (id) => cards[id].offsetHeight || CARD_H;
  const box_ = (id) => ({ ...gc.pos[id], h: hgt(id) });

  const pct = el("span", { class: "pct" }, "100%");
  const zoomBtn = (label, title, run) => {
    const b = el("button", { type: "button", class: "icon-btn", title, "aria-label": title }, label);
    b.addEventListener("click", run);
    return b;
  };
  const canvas = el("div", { class: "gcanvas", tabindex: "-1" },
    world,
    el("div", { class: "gfoot" }, "Drag cards · drag a line's dots to bend it or move its ends · drag the background to pan · scroll to pan · pinch or ⌘-scroll to zoom"),
    el("div", { class: "gzoom" },
      zoomBtn("−", "Zoom out", () => zoomAt(1 / 1.2)), pct, zoomBtn("+", "Zoom in", () => zoomAt(1.2)),
      zoomBtn("⤢", "Fit the graph to the screen", () => fit()),
      zoomBtn("↺", "Tidy: put dragged cards and adjusted lines back in the automatic layout", () => {
        gc.moved = {}; saveMoved(); gc.edges = {}; saveEdges(); gc.pos = layoutTree(d.nodes, dir); place(); fit();
      })));
  box.replaceChildren(canvas);

  function place() {
    for (const n of d.nodes) {
      cards[n.id].style.left = gc.pos[n.id].x + "px";
      cards[n.id].style.top = gc.pos[n.id].y + "px";
    }
    if (bar && gc.pos[selNode.id]) { // the bar rides just above its card
      bar.style.left = gc.pos[selNode.id].x + "px";
      bar.style.top = gc.pos[selNode.id].y - 44 + "px";
    }
    const specs = [
      ...d.nodes.filter((n) => n.parent && gc.pos[n.parent]).map((n) => {
        const cls = isOpenOption(n) ? "opt" : offLine(n.id) ? "off" : "";
        return { key: `e:${n.parent}>${n.id}`, from: n.parent, to: n.id, cls: "line " + cls, marker: cls ? "gc-arrow-" + cls : "gc-arrow",
          path: (a, b, e) => edge(a, b, dir, e) };
      }),
      ...pointLinks().filter((l) => gc.pos[l.from] && gc.pos[l.to]).map((l) => ({
        key: `m:${l.from}>${l.to}`, from: l.from, to: l.to, cls: "link rep", marker: "gc-arrow-rep", path: link })),
    ];
    const drawn = [], hs = [];
    for (const sp of specs) {
      const e = gc.edges[sp.key] || {};
      const { d: path, mid, p1, p2 } = sp.path(box_(sp.from), box_(sp.to), e);
      const vis = svgEl("path", { d: path, class: sp.cls, "marker-end": `url(#${sp.marker})` });
      const hit = svgEl("path", { d: path, class: "hit" });
      const on = gc.hover === sp.key || (gc.drag && gc.drag.edge === sp.key) ? " on" : "";
      drawn.push(svgEl("g", { class: "ge" + on, "data-key": sp.key }, hit, vis));
      hs.push(svgEl("g", { class: "gh-set" + on, "data-key": sp.key },
        svgEl("circle", { class: "gh gh-end", "data-role": "from", cx: p1.x, cy: p1.y, r: 4.5 }),
        svgEl("circle", { class: "gh gh-end", "data-role": "to", cx: p2.x, cy: p2.y, r: 4.5 }),
        svgEl("circle", { class: "gh gh-mid" + (e.bx || e.by ? " bent" : ""), "data-role": "mid", cx: mid.x, cy: mid.y, r: 5.5 })));
    }
    gc.specs = Object.fromEntries(specs.map((sp) => [sp.key, sp]));
    lines.replaceChildren(...drawn);
    handles.replaceChildren(...hs);
  }
  // hover shows one line's handles: the line under the pointer, or the one
  // being adjusted.
  function hover(k) {
    if (gc.hover === k) return;
    gc.hover = k;
    for (const x of world.querySelectorAll(".ge, .gh-set")) x.classList.toggle("on", x.dataset.key === k || (gc.drag && gc.drag.edge === x.dataset.key));
  }
  canvas.addEventListener("pointerover", (ev) => {
    if (gc.drag && gc.drag.moved) return;
    const k = ev.target.closest && ev.target.closest(".ge, .gh-set");
    hover(k ? k.dataset.key : "");
  });
  // worldAt is the pointer's place on the canvas, before zoom and pan.
  function worldAt(ev) {
    const r = canvas.getBoundingClientRect();
    return { x: (ev.clientX - r.left - gc.view.x) / gc.view.k, y: (ev.clientY - r.top - gc.view.y) / gc.view.k };
  }
  // Double-click a handle to put that part of the line back.
  canvas.addEventListener("dblclick", (ev) => {
    const h = ev.target.closest(".gh");
    if (!h) return;
    const k = h.closest(".gh-set").dataset.key, e = { ...(gc.edges[k] || {}) };
    if (h.dataset.role === "mid") { delete e.bx; delete e.by; } else delete e[h.dataset.role];
    if (Object.keys(e).length) gc.edges[k] = e; else delete gc.edges[k];
    saveEdges();
    place();
  });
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
    if (ev.button !== 0 || ev.target.closest(".gzoom, .detail, .gdclose, .cardbar, .gmenu-wrap")) return;
    const h = ev.target.closest(".gh");
    if (h) {
      const k = h.closest(".gh-set").dataset.key, e = gc.edges[k] || {};
      gc.drag = { edge: k, role: h.dataset.role, sx: ev.clientX, sy: ev.clientY, ox: e.bx || 0, oy: e.by || 0, moved: false };
      canvas.setPointerCapture(ev.pointerId);
      return;
    }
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
    if (dr.edge) {
      const e = { ...(gc.edges[dr.edge] || {}) }, sp = gc.specs[dr.edge];
      if (dr.role === "mid") { e.bx = dr.ox + dx / gc.view.k; e.by = dr.oy + dy / gc.view.k; }
      else if (sp) e[dr.role] = sideAt(box_(dr.role === "from" ? sp.from : sp.to), worldAt(ev));
      gc.edges[dr.edge] = e;
      canvas.classList.add("bending");
      place();
    } else if (dr.id) {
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
    canvas.classList.remove("panning", "bending");
    if (dr && dr.edge) { if (dr.moved) saveEdges(); return; }
    // A click on the empty canvas (not a pan) unselects the card.
    if (dr && !dr.id && !dr.moved && g.node && !g.busy) { go(graphPath(g.space, g.graph)); return; }
    if (!dr || !dr.id) return;
    cards[dr.id].classList.remove("dragging");
    if (dr.moved) { gc.moved[dr.id] = gc.pos[dr.id]; saveMoved(); }
    else { document.body.classList.remove("gv-closed"); go(graphPath(g.space, g.graph, dr.id)); }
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
    place(); // again, now the cards have their real heights
    if (!gc.fitted) gc.fitted = fit();
    const sel = cards[g.node];
    if (sel && !gc.drag) keepInView(canvas, sel, bar);
  });
  return canvas;
}

// keepInView pans just enough to show the selected card.
function keepInView(canvas, c, bar) {
  const r = canvas.getBoundingClientRect(), cb = c.getBoundingClientRect();
  const bb = bar ? bar.getBoundingClientRect() : cb; // the card's bar counts as part of it
  const b = { left: Math.min(cb.left, bb.left), right: Math.max(cb.right, bb.right), top: Math.min(cb.top, bb.top), bottom: cb.bottom };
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
    class: `gn ${st} line-${lineOf(n.id)}${n.kind === "decision" ? " gn-dec" : ""}${isPoint(n) ? " gn-point" : ""}${replacedBy(n) ? " gn-old" : ""}${isSide(n) ? " gn-side" : ""}${isOpenOption(n) ? " gn-opt" : ""}${isCopy(n) ? " gn-copy" : ""}${isCopySource(n) ? " gn-copysrc" : ""}${n.id === g.node ? " sel" : ""}`,
    href: graphPath(g.space, g.graph, n.id), "data-id": n.id, draggable: "false",
    title: `${n.title}\n${st === "head" ? "head" : st === "active" ? "on the selected path" : "on a " + lineOf(n.id) + " branch"}`,
  },
  // Every chip (branch tips, then point badges) sits on the top-right corner.
  el("span", { class: "gn-chips" }, ...tipTags(n.id), isPoint(n) && pointBadges(n, true)),
  el("span", { class: "t" }, cardIcon(n, st), n.title),
  el("span", { class: "sub" },
    by ? el("span", { class: "badge by-" + by[2] }, by[0]) : el("span", {}, isPoint(n) ? pointCount(n) : kindName(n.kind)),
    revisedIn(n) && el("span", { class: "badge inf" }, "replaced"),
    el("span", { class: "time" }, timeFmt.format(new Date(n.created)))),
  cardMenu(n));
}

// cardIcon is the one icon at the start of a card's title. Its colour
// carries the state (green head, blue on the path, grey off it), a point
// off the path is hollow (◇), and a merged point shows git's merge icon.
function cardIcon(n, st) {
  if (replacedBy(n)) return el("span", { class: "kind k-merged", title: "merged" }, mergeIcon());
  const icon = isPoint(n) && st === "inactive" ? "◇" : kindIcon(n.kind);
  return el("span", { class: "kind k-" + n.kind }, icon);
}

// mergeIcon is git's merge glyph: a branch curving back into its trunk.
function mergeIcon() {
  const svg = document.createElementNS(SVGNS, "svg");
  for (const [k, v] of Object.entries({ viewBox: "0 0 16 16", width: "12", height: "12", "aria-hidden": "true" })) svg.setAttribute(k, v);
  for (const d of ["M4 4.75v6.5", "M4 4.75c0 2.5 2 3.25 6.25 3.25"]) {
    const p = document.createElementNS(SVGNS, "path");
    p.setAttribute("d", d);
    svg.append(p);
  }
  for (const [cx, cy] of [[4, 3], [4, 13], [12, 8]]) {
    const c = document.createElementNS(SVGNS, "circle");
    for (const [k, v] of Object.entries({ cx, cy, r: "1.75" })) c.setAttribute(k, v);
    svg.append(c);
  }
  return svg;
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

function svgEl(tag, attrs, ...kids) {
  const x = document.createElementNS(SVGNS, tag);
  for (const [k, v] of Object.entries(attrs)) x.setAttribute(k, v);
  x.append(...kids);
  return x;
}

// A card's sides: the outward direction of each.
const SIDE = { t: [0, -1], r: [1, 0], b: [0, 1], l: [-1, 0] };

// port is the point on side s of card c (x, y, h), f of the way along it.
function port(c, s, f = 0.5) {
  if (s === "t") return { x: c.x + CARD_W * f, y: c.y };
  if (s === "b") return { x: c.x + CARD_W * f, y: c.y + c.h };
  if (s === "l") return { x: c.x, y: c.y + c.h * f };
  return { x: c.x + CARD_W, y: c.y + c.h * f };
}

// sideAt is the side of card c nearest to point p, for an end handle.
function sideAt(c, p) {
  const dx = (p.x - (c.x + CARD_W / 2)) / CARD_W, dy = (p.y - (c.y + c.h / 2)) / c.h;
  return Math.abs(dx) >= Math.abs(dy) ? (dx > 0 ? "r" : "l") : (dy > 0 ? "b" : "t");
}

// curve runs from p1 on side s1 to p2 on side s2. It leaves p1 straight
// out of its side and arrives along the way the line is really heading,
// so the arrowhead points along the line, not square to the card. bend
// (bx, by) moves the line's middle by that much.
function curve(p1, s1, p2, s2, min, bend) {
  const [ax, ay] = SIDE[s1], [ix, iy] = SIDE[s2];
  const c = Math.max(min, Math.abs((p2.x - p1.x) * ax + (p2.y - p1.y) * ay) / 2);
  const c1 = { x: p1.x + ax * c, y: p1.y + ay * c };
  let vx = p2.x - c1.x, vy = p2.y - c1.y;
  const vl = Math.hypot(vx, vy) || 1;
  vx = vx / vl - ix; vy = vy / vl - iy;
  const ul = Math.hypot(vx, vy) || 1;
  const c2 = { x: p2.x - (vx / ul) * c, y: p2.y - (vy / ul) * c };
  return bezier(p1, c1, c2, p2, bend);
}

// bezier is the path through p1, c1, c2, p2, with both control points moved
// by 4/3 of the bend so the curve's middle moves by exactly the bend.
function bezier(p1, c1, c2, p2, bend) {
  const bx = (bend && bend.bx) || 0, by = (bend && bend.by) || 0;
  const k1 = { x: c1.x + bx * 4 / 3, y: c1.y + by * 4 / 3 }, k2 = { x: c2.x + bx * 4 / 3, y: c2.y + by * 4 / 3 };
  const mid = { x: (p1.x + 3 * k1.x + 3 * k2.x + p2.x) / 8, y: (p1.y + 3 * k1.y + 3 * k2.y + p2.y) / 8 };
  return { d: `M${p1.x},${p1.y} C${k1.x},${k1.y} ${k2.x},${k2.y} ${p2.x},${p2.y}`, mid, p1, p2 };
}

// link is a dashed arrow between two points beside the tree: a merge (the
// merged point → the copy it was merged into). It joins the sides that face
// each other, unless you picked other sides.
function link(a, b, e) {
  const ca = { x: a.x + CARD_W / 2, y: a.y + a.h / 2 }, cb = { x: b.x + CARD_W / 2, y: b.y + b.h / 2 };
  let s1, s2, f1 = 0.72, f2 = 0.72;
  if (Math.abs(cb.y - ca.y) * CARD_W >= Math.abs(cb.x - ca.x) * a.h) {
    // One above the other: around the left side, clear of the branch
    // labels on top and the badges below.
    const down = cb.y > ca.y;
    s1 = s2 = "l"; f1 = down ? 0.8 : 0.2; f2 = down ? 0.2 : 0.8;
  } else {
    const right = cb.x > ca.x;
    s1 = right ? "r" : "l"; s2 = right ? "l" : "r";
  }
  if (e.from) { s1 = e.from; f1 = 0.5; }
  if (e.to) { s2 = e.to; f2 = 0.5; }
  const p1 = port(a, s1, f1), p2 = port(b, s2, f2);
  if (!e.from && !e.to && s1 === "l" && s2 === "l") {
    const c = 28 + Math.min(40, Math.abs(p2.y - p1.y) / 6);
    return bezier(p1, { x: p1.x - c, y: p1.y }, { x: p2.x - c, y: p2.y }, p2, e);
  }
  return curve(p1, s1, p2, s2, 16, e);
}

// edge is the arrow from a parent card to its child: out of the parent's
// right (or bottom) side into the child's left (or top), unless you picked
// other sides.
function edge(a, b, dir, e) {
  const s1 = e.from || (dir === "LR" ? "r" : "b"), s2 = e.to || (dir === "LR" ? "l" : "t");
  return curve(port(a, s1), s1, port(b, s2), s2, dir === "LR" ? 40 : 30, e);
}
