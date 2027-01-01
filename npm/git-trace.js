#!/usr/bin/env node
// Starts the git-trace program built for this computer.
const { spawnSync } = require("node:child_process");
const { join } = require("node:path");

const os = process.platform === "win32" ? "windows" : process.platform;
const arch = process.arch === "x64" ? "amd64" : process.arch;
const program = join(__dirname, "bin", `${os}-${arch}`, os === "windows" ? "git-trace.exe" : "git-trace");

// Ctrl-C belongs to the program and its pager.
process.on("SIGINT", () => {});
const result = spawnSync(program, process.argv.slice(2), { stdio: "inherit" });
if (result.error) {
  console.error(`trace: cannot start ${program}: ${result.error.message}`);
}
process.exitCode = result.status ?? 1;
