// Builds the npm packages for a release into dist/npm:
//
//   node npm/build.mjs 0.2.0             # build every platform
//   node npm/build.mjs 0.2.0 --publish   # build, then publish them all
//   node npm/build.mjs 0.2.0 --publish --dry-run
//
// Each platform's binary goes in its own package (alog-memory-<os>-<cpu>,
// with os and cpu set so npm installs only the matching one). The main
// package, alog-memory, lists them as optional dependencies and runs the
// right one from bin/alog.js. Platform packages are published first, so the
// main package never points at a version that isn't there yet.
import { execFileSync } from "node:child_process";
import { cpSync, mkdirSync, readFileSync, rmSync, writeFileSync, chmodSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const repo = join(dirname(fileURLToPath(import.meta.url)), "..");
const out = join(repo, "dist", "npm");
const args = process.argv.slice(2);
const version = (args.find((a) => !a.startsWith("--")) || "").replace(/^v/, "");
const publish = args.includes("--publish");
const dryRun = args.includes("--dry-run");
if (!/^\d+\.\d+\.\d+(-[\w.]+)?$/.test(version)) {
  console.error("usage: node npm/build.mjs <version> [--publish] [--dry-run]");
  process.exit(2);
}

// npm's names for the platform → Go's.
const targets = [
  ["darwin", "arm64", "darwin", "arm64"],
  ["darwin", "x64", "darwin", "amd64"],
  ["linux", "arm64", "linux", "arm64"],
  ["linux", "x64", "linux", "amd64"],
  ["win32", "arm64", "windows", "arm64"],
  ["win32", "x64", "windows", "amd64"],
];

const main = JSON.parse(readFileSync(join(repo, "npm", "alog-memory", "package.json"), "utf8"));
const shared = { version, license: main.license, homepage: main.homepage, repository: main.repository };
rmSync(out, { recursive: true, force: true });

const platforms = [];
for (const [os, cpu, goos, goarch] of targets) {
  const name = `alog-memory-${os}-${cpu}`;
  const dir = join(out, name);
  const file = os === "win32" ? "alog.exe" : "alog";
  mkdirSync(join(dir, "bin"), { recursive: true });
  console.log(`build ${name}`);
  execFileSync("go", ["build", "-trimpath", "-ldflags", `-s -w -X main.version=${version}`, "-o", join(dir, "bin", file), "./cmd/alog"],
    { cwd: repo, stdio: "inherit", env: { ...process.env, GOOS: goos, GOARCH: goarch, CGO_ENABLED: "0" } });
  chmodSync(join(dir, "bin", file), 0o755);
  writeFileSync(join(dir, "package.json"), JSON.stringify({
    name, ...shared, description: `The alog binary for ${os} ${cpu}. Install alog-memory instead.`,
    os: [os], cpu: [cpu], files: ["bin", "LICENSE"], preferUnplugged: true,
  }, null, 2) + "\n");
  writeFileSync(join(dir, "README.md"), `# ${name}\n\nThe \`alog\` binary for ${os} ${cpu}. Install [alog-memory](https://www.npmjs.com/package/alog-memory) instead.\n`);
  cpSync(join(repo, "LICENSE"), join(dir, "LICENSE"));
  platforms.push(name);
}

const mainDir = join(out, "alog-memory");
cpSync(join(repo, "npm", "alog-memory"), mainDir, { recursive: true });
chmodSync(join(mainDir, "bin", "alog.js"), 0o755);
writeFileSync(join(mainDir, "package.json"), JSON.stringify({
  ...main, version, optionalDependencies: Object.fromEntries(platforms.map((p) => [p, version])),
}, null, 2) + "\n");
cpSync(join(repo, "README.md"), join(mainDir, "README.md"));
cpSync(join(repo, "LICENSE"), join(mainDir, "LICENSE"));
console.log(`built ${platforms.length + 1} packages in ${out}`);

if (publish) {
  for (const p of [...platforms, "alog-memory"]) {
    console.log(`publish ${p}${dryRun ? " (dry run)" : ""}`);
    execFileSync("npm", ["publish", "--access", "public", ...(dryRun ? ["--dry-run"] : [])], { cwd: join(out, p), stdio: "inherit" });
  }
}
