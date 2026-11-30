// A small Markdown parser for alog's web view. It returns plain objects (an
// AST), never HTML: the page builds DOM nodes from them with textContent, so
// recorded text can't inject markup or script. Covers what agents and people
// write in prompts and summaries: headings, paragraphs, **bold**, *italic*,
// `code`, fenced code, lists (nested), quotes, tables, rules, links.
(function (root) {
  "use strict";

  const FENCE = /^(\s*)(`{3,}|~{3,})\s*([\w+#.-]*)\s*$/;
  const HEADING = /^\s{0,3}(#{1,6})\s+(.*?)\s*#*\s*$/;
  const RULE = /^\s{0,3}([-*_])(\s*\1){2,}\s*$/;
  const LIST = /^(\s*)([-*+]|\d{1,9}[.)])\s+(.*)$/;
  const QUOTE = /^\s{0,3}>\s?(.*)$/;
  const TABLE_SEP = /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)+\|?\s*$|^\s*\|\s*:?-+:?\s*\|\s*$/;

  function parse(text) {
    return blocks((text || "").replace(/\r\n?/g, "\n").split("\n"));
  }

  function isStart(line, next) {
    return FENCE.test(line) || HEADING.test(line) || RULE.test(line) || LIST.test(line) || QUOTE.test(line) ||
      (line.includes("|") && next !== undefined && TABLE_SEP.test(next));
  }

  function blocks(lines) {
    const out = [];
    let i = 0;
    while (i < lines.length) {
      const line = lines[i];
      let m;
      if (!line.trim()) { i++; continue; }

      if ((m = line.match(FENCE))) {
        const fence = m[2], body = [];
        i++;
        while (i < lines.length && !(lines[i].trim().startsWith(fence[0].repeat(fence.length)) && lines[i].trim().replace(/[`~]/g, "") === "")) {
          body.push(lines[i]);
          i++;
        }
        i++; // closing fence (or end of text)
        out.push({ t: "pre", lang: m[3] || "", v: body.join("\n") });
        continue;
      }
      if ((m = line.match(HEADING))) {
        out.push({ t: "h", level: m[1].length, c: inline(m[2]) });
        i++;
        continue;
      }
      if (RULE.test(line)) { out.push({ t: "hr" }); i++; continue; }

      if (line.includes("|") && i + 1 < lines.length && TABLE_SEP.test(lines[i + 1])) {
        const head = cells(line);
        const align = cells(lines[i + 1]).map((c) => (c.startsWith(":") && c.endsWith(":") ? "center" : c.endsWith(":") ? "right" : ""));
        const rows = [];
        i += 2;
        while (i < lines.length && lines[i].includes("|") && lines[i].trim()) {
          rows.push(cells(lines[i]).map(inline));
          i++;
        }
        out.push({ t: "table", head: head.map(inline), align, rows });
        continue;
      }

      if (QUOTE.test(line)) {
        const body = [];
        while (i < lines.length && (m = lines[i].match(QUOTE))) { body.push(m[1]); i++; }
        out.push({ t: "quote", c: blocks(body) });
        continue;
      }

      if ((m = line.match(LIST))) {
        const indent = m[1].length;
        const ordered = /\d/.test(m[2]);
        const start = ordered ? parseInt(m[2], 10) : 1;
        const items = [];
        while (i < lines.length) {
          const lm = lines[i].match(LIST);
          if (!lm || lm[1].length !== indent || /\d/.test(lm[2]) !== ordered) break;
          const body = [lm[3]];
          i++;
          // Continuation: more-indented lines (nested lists, wrapped text), and
          // blank lines followed by more indentation.
          while (i < lines.length) {
            const l = lines[i];
            const ind = l.match(/^\s*/)[0].length;
            if (l.trim() && ind > indent) { body.push(l.slice(Math.min(ind, indent + 2 + (ordered ? 1 : 0)))); i++; continue; }
            if (!l.trim() && i + 1 < lines.length && lines[i + 1].trim() && lines[i + 1].match(/^\s*/)[0].length > indent) { body.push(""); i++; continue; }
            // A lazy continuation line (no indent, not a new block) joins the item.
            if (l.trim() && !isStart(l, lines[i + 1]) && ind <= indent && body.length === 1 && !LIST.test(l)) { body[0] += " " + l.trim(); i++; continue; }
            break;
          }
          const content = blocks(body);
          // A single paragraph item is shown inline (tight list).
          items.push(content.length === 1 && content[0].t === "p" ? content[0].c : content);
        }
        out.push({ t: ordered ? "ol" : "ul", start, items });
        continue;
      }

      // Paragraph: until a blank line or another block starts.
      const para = [line.trim()];
      i++;
      while (i < lines.length && lines[i].trim() && !isStart(lines[i], lines[i + 1])) { para.push(lines[i].trim()); i++; }
      out.push({ t: "p", c: inline(para.join("\n")) });
    }
    return out;
  }

  function cells(row) {
    let s = row.trim();
    if (s.startsWith("|")) s = s.slice(1);
    if (s.endsWith("|") && !s.endsWith("\\|")) s = s.slice(0, -1);
    const out = [];
    let cur = "";
    for (let i = 0; i < s.length; i++) {
      if (s[i] === "\\" && s[i + 1] === "|") { cur += "|"; i++; continue; }
      if (s[i] === "|") { out.push(cur.trim()); cur = ""; continue; }
      cur += s[i];
    }
    out.push(cur.trim());
    return out;
  }

  // Inline patterns, tried at each position; the earliest match wins.
  const INLINE = [
    { t: "esc", re: /\\([\\`*_{}\[\]()#+\-.!|~>])/y },
    { t: "code", re: /(`+)([\s\S]*?[^`])\1(?!`)/y },
    { t: "link", re: /\[([^\]\n]*(?:\[[^\]\n]*\][^\]\n]*)*)\]\(\s*<?([^\s)>]*)>?(?:\s+"[^"]*")?\s*\)/y },
    { t: "auto", re: /<(https?:\/\/[^\s>]+)>/y },
    { t: "url", re: /https?:\/\/[^\s<>()\[\]"'`]*[^\s<>()\[\]"'`.,;:!?*_~]/y },
    { t: "strong", re: /\*\*(?=\S)([\s\S]*?\S)\*\*|__(?=\S)([\s\S]*?\S)__(?![A-Za-z0-9])/y },
    { t: "del", re: /~~(?=\S)([\s\S]*?\S)~~/y },
    { t: "em", re: /\*(?=[^\s*])([\s\S]*?[^\s*])\*(?!\*)|(?<![A-Za-z0-9])_(?=[^\s_])([\s\S]*?[^\s_])_(?![A-Za-z0-9])/y },
    { t: "br", re: /\n/y },
  ];

  function safeHref(href) {
    return /^(https?:|mailto:)/i.test(href) ? href : "";
  }

  function inline(text) {
    const out = [];
    let buf = "";
    const flush = () => { if (buf) { out.push({ t: "text", v: buf }); buf = ""; } };
    let i = 0;
    outer: while (i < text.length) {
      const ch = text[i];
      if ("\\`[<h*_~\n".includes(ch)) {
        for (const p of INLINE) {
          p.re.lastIndex = i;
          const m = p.re.exec(text);
          if (!m) continue;
          // Save the end now: parsing the inside (bold, links…) reuses these
          // same regexes and moves their lastIndex.
          const end = p.re.lastIndex;
          flush();
          switch (p.t) {
            case "esc": buf += m[1]; break;
            case "code": flush(); out.push({ t: "code", v: m[2].replace(/^ (.*) $/, "$1") }); break;
            case "link": {
              const href = safeHref(m[2]);
              if (href) out.push({ t: "a", href, c: inline(m[1]) });
              else out.push(...inline(m[1])); // unsafe or relative: just the text
              break;
            }
            case "auto": out.push({ t: "a", href: m[1], c: [{ t: "text", v: m[1] }] }); break;
            case "url": out.push({ t: "a", href: m[0], c: [{ t: "text", v: m[0] }] }); break;
            case "strong": out.push({ t: "strong", c: inline(m[1] !== undefined ? m[1] : m[2]) }); break;
            case "del": out.push({ t: "del", c: inline(m[1]) }); break;
            case "em": out.push({ t: "em", c: inline(m[1] !== undefined ? m[1] : m[2]) }); break;
            case "br": out.push({ t: "text", v: " " }); break;
          }
          i = end > i ? end : i + 1; // always move forward
          continue outer;
        }
      }
      buf += ch;
      i++;
    }
    flush();
    // Merge adjacent text nodes.
    const merged = [];
    for (const n of out) {
      const last = merged[merged.length - 1];
      if (n.t === "text" && last && last.t === "text") last.v += n.v;
      else merged.push(n);
    }
    return merged;
  }

  const api = { parse, inline };
  if (typeof module !== "undefined" && module.exports) module.exports = api;
  else root.md = api;
})(typeof self !== "undefined" ? self : this);
