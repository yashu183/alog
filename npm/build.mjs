// Builds the npm package for a release into dist/npm/alog-memory:
//
//   node npm/build.mjs 0.2.0                      # build
//   node npm/build.mjs 0.2.0 --publish            # build, then publish
//   node npm/build.mjs 0.2.0 --publish --dry-run
//   node npm/build.mjs 0.2.0 --publish --otp=123456   # with an authenticator code
//
// One package holds the alog binary for every platform, in bin/<os>-<cpu>/,
// and bin/alog.js runs the one that fits. Everyone downloads all of them,
// but a release is one publish with no install scripts.
import { execFileSync } from "node:child_process";
import { chmodSync, cpSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const repo = join(dirname(fileURLToPath(import.meta.url)), "..");
const out = join(repo, "dist", "npm", "alog-memory");
const args = process.argv.slice(2);
const version = (args.find((a) => !a.startsWith("--")) || "").replace(/^v/, "");
const publish = args.includes("--publish");
const dryRun = args.includes("--dry-run");
const otp = (args.find((a) => a.startsWith("--otp=")) || "").slice(6);
if (!/^\d+\.\d+\.\d+(-[\w.]+)?$/.test(version)) {
  console.error("usage: node npm/build.mjs <version> [--publish] [--dry-run] [--otp=<code>]");
  process.exit(2);
}

// npm's names for the platform (what bin/alog.js sees) → Go's.
const targets = [
  ["darwin", "arm64", "darwin", "arm64"],
  ["darwin", "x64", "darwin", "amd64"],
  ["linux", "arm64", "linux", "arm64"],
  ["linux", "x64", "linux", "amd64"],
  ["win32", "arm64", "windows", "arm64"],
  ["win32", "x64", "windows", "amd64"],
];

rmSync(join(repo, "dist", "npm"), { recursive: true, force: true });
cpSync(join(repo, "npm", "alog-memory"), out, { recursive: true });
for (const [os, cpu, goos, goarch] of targets) {
  const file = join(out, "bin", `${os}-${cpu}`, os === "win32" ? "alog.exe" : "alog");
  mkdirSync(dirname(file), { recursive: true });
  console.log(`build ${os}-${cpu}`);
  execFileSync("go", ["build", "-trimpath", "-ldflags", `-s -w -X main.version=${version}`, "-o", file, "./cmd/alog"],
    { cwd: repo, stdio: "inherit", env: { ...process.env, GOOS: goos, GOARCH: goarch, CGO_ENABLED: "0" } });
  chmodSync(file, 0o755);
}
chmodSync(join(out, "bin", "alog.js"), 0o755);
const pkg = JSON.parse(readFileSync(join(out, "package.json"), "utf8"));
writeFileSync(join(out, "package.json"), JSON.stringify({ ...pkg, version }, null, 2) + "\n");
cpSync(join(repo, "README.md"), join(out, "README.md"));
cpSync(join(repo, "LICENSE"), join(out, "LICENSE"));
console.log(`built ${out}`);

if (publish) {
  execFileSync("npm", ["publish", "--access", "public", ...(dryRun ? ["--dry-run"] : []), ...(otp ? [`--otp=${otp}`] : [])],
    { cwd: out, stdio: "inherit" });
}
