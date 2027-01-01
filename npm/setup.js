#!/usr/bin/env node
// "npx keeptrace" installs Trace for good and teaches the agents to use it.
// npm blocks install scripts by default, so "npm install" alone cannot do the second part.
const { execSync, spawnSync } = require("node:child_process");
const { join } = require("node:path");

if (process.argv.length > 2) {
  require("./git-trace.js"); // npx keeptrace status
} else {
  // npx adds its own folders to PATH, where git-trace is found only while npx runs.
  const sep = process.platform === "win32" ? ";" : ":";
  process.env.PATH = process.env.PATH.split(sep).filter((dir) => !/[\\/]node_modules[\\/]/.test(dir + "/")).join(sep);
  const source = process.env.KEEPTRACE_PACKAGE || "keeptrace@latest"; // The tests install a local build.
  try {
    execSync(`npm install --global "${source}"`, { stdio: "inherit" });
    const program = join(execSync("npm root --global", { encoding: "utf8" }).trim(), "keeptrace", "git-trace.js");
    process.exitCode = spawnSync(process.execPath, [program, "install"], { stdio: "inherit" }).status ?? 1;
  } catch {
    console.error("trace: npm could not install keeptrace. Other ways to install it: https://github.com/keeptrace/trace#install");
    process.exitCode = 1;
  }
}
