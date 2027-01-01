# Keeptrace

Coding agents forget each other's work. Keeptrace is the plugin for Trace, a shared record of every request, each file changed for it, the reason, and what is still unfinished. Another agent can read that record days later and continue, even if the last one ran out of credits halfway.

Ask Claude:

- "check my trace and start what's left"
- "who changed auth.ts, and why?"
- "why was the latest commit made?"

## What you need

The plugin is one skill. It tells Claude how to use the free, open-source `git trace` program, which you install yourself by following the [Trace install page](https://github.com/keeptrace/trace#install). Without the program, the skill points you to that page and does nothing else.

## What it runs and stores

The skill runs `git trace` commands. Claude Code may ask you to allow them the first time.

Requests, plans, reasons and the contents of changed files are stored in plain text in the `.trace` folder of your repository. Nothing is sent anywhere, and the program makes no network connections. Delete the `.trace` folder to delete the record. The [security and privacy page](https://github.com/keeptrace/trace/blob/main/SECURITY.md) has the details.

Trace is released under the MIT license.
