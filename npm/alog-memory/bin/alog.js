#!/usr/bin/env node
// Runs the alog binary that npm installed for this machine. Each platform's
// binary is its own package (alog-memory-<os>-<cpu>), listed as an optional
// dependency, so npm only downloads the one that fits.
"use strict";
const { spawnSync } = require("child_process");
const path = require("path");

const pkg = `alog-memory-${process.platform}-${process.arch}`;
const file = process.platform === "win32" ? "alog.exe" : "alog";

function binary() {
  if (process.env.ALOG_BINARY) return process.env.ALOG_BINARY;
  try {
    return require.resolve(`${pkg}/bin/${file}`);
  } catch {
    console.error(`alog: no binary for ${process.platform}-${process.arch}.`);
    console.error(`npm should have installed ${pkg}. Reinstall without --no-optional or --omit=optional:`);
    console.error("  npm i -g alog-memory");
    process.exit(1);
  }
}

const exe = binary();
const r = spawnSync(exe, process.argv.slice(2), { stdio: "inherit" });
if (r.error) {
  console.error(`alog: could not run ${path.basename(exe)}: ${r.error.message}`);
  process.exit(1);
}
if (r.signal) process.kill(process.pid, r.signal);
process.exit(r.status === null ? 1 : r.status);
