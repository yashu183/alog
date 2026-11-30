// Tests for static/md.js (run by server_test.go when node is installed).
"use strict";
const test = require("node:test");
const assert = require("node:assert");
const md = require("./static/md.js");

const text = (nodes) => nodes.map((n) => (n.v !== undefined ? n.v : text(n.c || []))).join("");

test("blocks", () => {
  const doc = md.parse([
    "# Title", "", "Some **bold** and *it* and `code`.", "",
    "- one", "- two with [a link](https://example.com)", "  - nested", "",
    "1. first", "2. second", "",
    "> quoted **text**", "",
    "```go", "func x() {}", "```", "",
    "| A | B |", "|---|:-:|", "| 1 | `x\\|y` |", "",
    "---", "tail line one", "tail line two",
  ].join("\n"));
  assert.deepStrictEqual(doc.map((b) => b.t), ["h", "p", "ul", "ol", "quote", "pre", "table", "hr", "p"]);
  assert.strictEqual(doc[0].level, 1);
  assert.deepStrictEqual(doc[1].c.map((n) => n.t), ["text", "strong", "text", "em", "text", "code", "text"]);
  const ul = doc[2];
  assert.strictEqual(ul.items.length, 2);
  const link = ul.items[1][0].c.find((n) => n.t === "a");
  assert.ok(link, "link inside the second item");
  assert.strictEqual(link.href, "https://example.com");
  assert.strictEqual(ul.items[1][1].t, "ul", "nested list");
  assert.strictEqual(doc[3].start, 1);
  assert.strictEqual(doc[4].c[0].t, "p");
  assert.deepStrictEqual(doc[5], { t: "pre", lang: "go", v: "func x() {}" });
  assert.deepStrictEqual(doc[6].align, ["", "center"]);
  assert.strictEqual(doc[6].rows[0][1][0].v, "x|y");
  assert.strictEqual(text(doc[8].c), "tail line one tail line two");
});

test("unsafe links stay text", () => {
  for (const src of ["[click](javascript:alert(1))", "[x](data:text/html,hi)", "[x](/relative)"]) {
    const nodes = md.inline(src);
    assert.ok(!JSON.stringify(nodes).includes('"t":"a"'), `${src} must not become a link`);
  }
  const ok = md.inline("see https://example.com/a_b. and <https://x.y/z>");
  const links = ok.filter((n) => n.t === "a").map((n) => n.href);
  assert.deepStrictEqual(links, ["https://example.com/a_b", "https://x.y/z"]);
});

test("inline edge cases", () => {
  assert.strictEqual(text(md.inline("snake_case_name stays")), "snake_case_name stays");
  assert.ok(!md.inline("2 * 3 * 4").some((n) => n.t === "em"), "spaced asterisks aren't emphasis");
  assert.strictEqual(text(md.inline("\\*not italic\\*")), "*not italic*");
  assert.strictEqual(md.inline("``a ` b``")[0].v, "a ` b");
  assert.strictEqual(text(md.inline("<script>alert(1)</script>")), "<script>alert(1)</script>");
  assert.deepStrictEqual(md.parse("unclosed\n```\ncode"), [{ t: "p", c: [{ t: "text", v: "unclosed" }] }, { t: "pre", lang: "", v: "code" }]);
});

test("nested markup doesn't loop (regression)", () => {
  // Parsing **bold** recursively reused the same regexes and sent the outer
  // loop backwards forever on text like this.
  const line = "Stage 8 is built. **Reload the VS Code window** (Command Palette → Developer: Reload Window) to see it.";
  const nodes = md.inline(line);
  assert.strictEqual(nodes.filter((n) => n.t === "strong").length, 1);
  assert.strictEqual(text(nodes), line.replace(/\*\*/g, ""));
  const deep = md.inline("**a [b *c* `d`](https://x.y) e** and ~~f **g**~~ _h_");
  assert.deepStrictEqual(deep.map((n) => n.t), ["strong", "text", "del", "text", "em"]);
});

test("every real-world shape finishes", () => {
  const samples = [
    "**x** (y) **z** (w)", "*a* *b* _c_ __d__", "[a](https://b) [c](https://d)", "`a` `b` ``c``",
    "a\\*b*", "**unclosed", "*unclosed", "[unclosed](", "<https://x", "~~a", "| a | b |\n|--|--|\n| **c** | [d](https://e) |",
  ];
  for (const s of samples) md.parse(s);
});
