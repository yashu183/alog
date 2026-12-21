#!/usr/bin/env node
// Runs the alog binary for this machine. The package holds one per platform,
// in bin/<os>-<cpu>/.
"use strict";
const { spawnSync } = require("child_process");
const fs = require("fs");
const path = require("path");

const platform = `${process.platform}-${process.arch}`;
const exe = process.env.ALOG_BINARY ||
  path.join(__dirname, platform, process.platform === "win32" ? "alog.exe" : "alog");
if (!fs.existsSync(exe)) {
  console.error(`alog: no binary for ${platform}. alog-memory ships macOS, Linux and Windows on arm64 and x64.`);
  process.exit(1);
}

const r = spawnSync(exe, process.argv.slice(2), { stdio: "inherit" });
if (r.error) {
  console.error(`alog: could not run ${exe}: ${r.error.message}`);
  process.exit(1);
}
if (r.signal) process.kill(process.pid, r.signal);
process.exit(r.status === null ? 1 : r.status);
