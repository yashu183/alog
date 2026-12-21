// alog web view: decision points (manual mode). Uses el, mdLine, g,
// graphPath, kindIcon and byOf from app.js and graph.js. Remembered text
// goes in as text only.
//
// A point holds every current decision and open question at one checkpoint
// the user asked for. Points are never edited: a change is a new point. A
// change of an earlier decision is a copy of the point where it was set, with
// the change and every later point merged in (they stay as history). Only
// an alternative the user asked to keep starts a branch, at the point the
// chat stood at.
"use strict";

const isPoint = (n) => n && n.kind === "point";
const isAside = (n) => n && n.kind === "aside";

// pickedOption: an option point the user chose (the line went on from it, or
// a branch ends at it). An option nobody picked stands beside the line.
function pickedOption(n) {
  return g.data.nodes.some((x) => x.parent === n.id) || tipsAt(n.id).length > 0;
}
// isSide: drawn beside the line, dimmed: an aside or an option not picked.
// isCopy: a point made by a change, as a copy of an earlier point (its parent)
// with the points saved since merged in. isCopySource: the point it copies.
const isCopy = (n) => isPoint(n) && !!n.supersedes;
const isCopySource = (n) => isPoint(n) && g.data.nodes.some((x) => isCopy(x) && x.parent === n.id);
const isOpenOption = (n) => isPoint(n) && n.option && !pickedOption(n);
const isSide = (n) => isAside(n) || isOpenOption(n);
const hasPoints = () => !!(g.data && g.data.nodes.some(isPoint));
const nodeById = (id) => id && g.data && g.data.nodes.find((x) => x.id === id);

// replacedBy is the copy that n was merged into, if any: n is the point the
// copy supersedes, or one between it and the point copied (the copy's parent).
let mergedInto = { data: null, map: {} };
function replacedBy(n) {
  if (!isPoint(n)) return null;
  if (mergedInto.data !== g.data) {
    const map = {};
    for (const x of g.data.nodes) {
      if (!isPoint(x) || !x.supersedes) continue;
      for (let id = x.supersedes, seen = {}; id && id !== x.parent && !seen[id]; id = (nodeById(id) || {}).parent) {
        seen[id] = true;
        map[id] = map[id] || x;
      }
    }
    mergedInto = { data: g.data, map };
  }
  return mergedInto.map[n.id] || null;
}

// pointCount is a point's contents in a few words.
function pointCount(n) {
  const d = (n.decisions || []).length, q = (n.open_questions || []).length;
  return `${plural(d, "decision", "decisions")}${q ? ` · ${q} open` : ""}`;
}

// pointBadges are the badges on a point's card or row: merged (history),
// or copy. On a card (compact) "copy" is left out: the arrow shows it.
function pointBadges(n, compact) {
  const by = replacedBy(n);
  return [
    n.option && (pickedOption(n)
      ? el("span", { class: "badge pt-opt", title: "one of the options Claude laid out, picked by the user" }, "option · picked")
      : el("span", { class: "badge pt-opt", title: "one of the options Claude laid out, not picked" }, "option")),
    by && el("span", { class: "badge pt-old", title: `history: merged into “${by.title}”` }, "merged"),
    !compact && n.supersedes && el("span", { class: "badge pt-rep", title: "a copy of an earlier point with a change, merging the points saved since" }, "copy"),
  ];
}

// isHistoryLine: b only exists because a point was merged into a copy, in a
// graph whose branches were recorded before merged points stopped counting
// as branches. It's history, not a direction anyone took.
function isHistoryLine(b) {
  const tip = nodeById(b.tip);
  const via = b.history && b.history.length ? b.history[0].via : "";
  return !!replacedBy(tip) && (b.implicit || via === "derived") && (b.status === "abandoned" || b.status === "parked");
}

// pointLinks are the links drawn between points besides the tree: the
// merged point → the copy it was merged into. [{from, to}]
function pointLinks() {
  const out = [];
  for (const n of g.data.nodes) {
    if (!isPoint(n)) continue;
    if (n.supersedes) out.push({ from: n.supersedes, to: n.id });
  }
  return out;
}

function pointRef(r) {
  if (!r) return null;
  return el("a", { href: graphPath(g.space, g.graph, r.id) }, `◈ ${r.title}`);
}

// pointRelation says where the point came from and what came after it. A
// child needs no line: "Follows" already names its parent.
function pointRelation(pv) {
  const out = [];
  const prev = pv.previous;
  if (pv.relation === "replace") {
    out.push(el("div", { class: "pt-rel pt-rel-rep" }, "A copy of ", pointRef(pv.copy_of) || "the start", " with the change, merging ",
      pointRef(prev), pv.merged.length > 1 ? ` and ${plural(pv.merged.length - 1, "point", "points")} before it` : "", ". They stay as history."));
  }
  if (pv.option) {
    out.push(el("div", { class: "pt-rel" }, pv.option === "picked"
      ? "One of the options Claude laid out here, picked by the user: the line went on from it."
      : "One of the options Claude laid out at its parent point, not picked. It stands beside the line: nothing was decided."));
  }
  if (pv.relation === "first") out.push(el("div", { class: "pt-rel" }, "The first point of its line."));
  if (pv.replaced_by.length) {
    out.push(el("div", { class: "banner pt-history" }, el("strong", {}, "History. "),
      "Merged into ", pv.replaced_by.map((r, i) => [i > 0 && ", ", pointRef(r)]),
      ": a copy of an earlier point that carries these decisions on, with a change. Kept to show what changed."));
  }
  return out;
}

const CHANGE = { new: ["new", "pt-new"], changed: ["changed", "pt-chg"] };

function changeBadge(c, since) {
  const x = CHANGE[c];
  return x && el("span", { class: "badge " + x[1], title: since ? `${x[0]} since ${since}` : x[0] }, x[0]);
}

// wasRows says what changed in a decision since the point before. The old
// choice is struck out only when the choice itself changed. When it didn't,
// the rows name what did: who decided, the reason, the topic. New rejected
// options are marked "(new)" where they're listed.
function wasRows(d, by) {
  const w = d.was;
  if (!w) return null;
  const rows = [];
  if (w.choice !== d.choice) rows.push(el("div", { class: "row pt-was" }, "was ", el("s", {}, mdLine(w.choice))));
  if (w.topic !== d.topic) rows.push(el("div", { class: "row pt-was" }, "topic was ", el("s", {}, w.topic)));
  const wb = byOf(w);
  if (d.change !== "accepted" && wb && by && wb[0] !== by[0]) rows.push(el("div", { class: "row pt-was" }, "was ", el("span", { class: "badge by-" + wb[2], title: wb[1] }, wb[0])));
  if ((w.why || "") !== (d.why || "")) rows.push(el("div", { class: "row pt-was" }, w.why ? ["why was ", el("s", {}, mdLine(w.why))] : "reason added"));
  return rows;
}

// pointSections are a point's decisions and questions, each marked with
// what changed since the point it was built from.
function pointSections(pv) {
  const since = pv.previous && `“${pv.previous.title}”`;
  const out = [];
  out.push(el("h2", {}, "Decisions", el("span", { class: "hint" }, `  ${pv.decisions.length} current${since ? ` · changes since ${since}` : ""}`)));
  if (!pv.decisions.length) out.push(el("p", { class: "muted" }, "No decisions."));
  for (const d of pv.decisions) {
    // Accepted: the user confirmed the agent's proposal as it was. Not a
    // change, so it reads "you confirmed". A different choice reads "you decided".
    const by = d.change === "accepted" ? byOf({ by: "user", proposed_by: "agent" }) : byOf(d);
    out.push(el("div", { class: `decision pt-dec${d.change === "same" ? "" : " pt-" + d.change}` },
      el("div", { class: "pt-top" },
        el("span", { class: "pt-topic" }, d.topic),
        d.change !== "accepted" && changeBadge(d.change, since),
        by && el("span", { class: "badge by-" + by[2], title: by[1] }, by[0]),
        el("span", { class: "pt-id mono" }, d.id)),
      el("div", { class: "what" }, mdLine(d.choice)),
      wasRows(d, by),
      d.why && el("div", { class: "row" }, "why ", el("b", {}, mdLine(d.why))),
      (d.rejected || []).map((r) => el("div", { class: "row" }, "rejected ", el("b", {}, mdLine(r)),
        d.was && !(d.was.rejected || []).includes(r) ? el("span", { class: "muted" }, " (new)") : null)),
      d.history && el("div", { class: "pt-hist" }, el("div", { class: "muted" }, "History"),
        el("ol", {}, d.history.map((h, i) => el("li", { class: i === d.history.length - 1 ? "cur" : "" },
          el("span", {}, mdLine(h.choice)), " ", el("span", { class: "muted" }, "in "), pointRef(h.point)))))));
  }
  if (pv.removed.length) {
    out.push(el("h3", { class: "pt-sub" }, `Removed since ${since}`));
    for (const d of pv.removed) {
      out.push(el("div", { class: "decision pt-gone" },
        el("div", { class: "pt-top" }, el("span", { class: "pt-topic" }, d.topic), el("span", { class: "badge pt-del" }, "removed"),
          el("span", { class: "pt-id mono" }, d.id)),
        el("div", { class: "what" }, el("s", {}, mdLine(d.choice)))));
    }
  }
  out.push(el("h2", {}, "Open questions", el("span", { class: "hint" }, `  ${pv.questions.length} open`)));
  if (pv.questions.length) {
    out.push(el("ul", { class: "pt-qs" }, pv.questions.map((q) => el("li", {},
      el("span", { class: "pt-q" }, mdLine(q.text)), changeBadge(q.change, since),
      q.was && el("div", { class: "muted small" }, "was ", el("s", {}, q.was))))));
  } else out.push(el("p", { class: "muted" }, "None open."));
  if (pv.resolved.length) {
    out.push(el("h3", { class: "pt-sub" }, `Resolved or dropped since ${since}`));
    out.push(el("ul", { class: "pt-qs pt-resolved" }, pv.resolved.map((q) => el("li", {}, "✓ ", el("s", {}, q.text)))));
  }
  return out;
}

// pointMarkdown is a point for "Copy as Markdown".
function pointMarkdown(n) {
  const out = [];
  for (const d of n.decisions || []) {
    out.push(`- **${d.topic}:** ${d.choice}`);
    if (d.why) out.push(`  - Why: ${d.why}`);
    if ((d.rejected || []).length) out.push(`  - Rejected: ${d.rejected.join(" · ")}`);
  }
  if (out.length) out.unshift("Decisions:");
  if ((n.open_questions || []).length) out.push("", "Open questions:", ...n.open_questions.map((q) => `- ${q.text}`));
  return out;
}

// pointBranches lists the graph's branches, with how each started.
const VIA = { alternative: "an alternative the user asked for", new: "explore", explore: "explore from here", activate: "make active", derived: "worked out from the tree", review: "review" };
function pointBranches(d) {
  const bs = (d.branches && d.branches.branches) || [];
  if (!bs.length) return null;
  // The heading counts them and names each, with its state unless it's the selected one.
  const names = bs.map((b) => b.status === "selected" ? b.name : `${b.name} (${b.status})`).join(", ");
  return [el("h2", {}, "Branches", el("span", { class: "hint" }, `  ${bs.length}: ${names}`)),
    el("ul", { class: "pt-branches" }, bs.map((b) => {
      const tip = nodeById(b.tip);
      const via = b.history && b.history.length ? b.history[0].via : "";
      const by = isHistoryLine(b) && replacedBy(tip);
      return el("li", {}, tipTag(b),
        el("span", { class: "muted small" }, by ? ` history: merged into “${by.title}”` : via && VIA[via] ? ` started as ${VIA[via]}` : ""),
        tip ? el("div", { class: "small" }, "latest: ", el("a", { href: graphPath(g.space, g.graph, tip.id) }, `${kindIcon(tip.kind)} ${tip.title}`)) : null);
    }))];
}
