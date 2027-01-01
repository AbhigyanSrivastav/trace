# Security and privacy

## What is installed

`install.sh` downloads one program and its checksum file from this repository's GitHub releases, and refuses to install if they do not match. It writes three files:

- `~/.local/bin/git-trace`
- `~/.claude/skills/trace/SKILL.md`
- `~/.agents/skills/trace/SKILL.md`
- `~/.gemini/config/skills/trace/SKILL.md`, only if `~/.gemini/config` exists

The npm package `keeptrace` contains the same programs and a small script that starts the right one. It has no dependencies and no install scripts. `npx keeptrace` runs `npm install --global keeptrace@latest` and then `git trace install`, which writes the two skill files.

Neither way uses `sudo`, changes your shell or agent settings, or adds hooks or background processes. `git trace uninstall` removes the skill files and the program. For npm, remove the program with `npm uninstall -g keeptrace`.

The skill is a text file with instructions for your agent. Installed without the program, it tells the agent to point you to the install page, and to install it only if you ask. Its `allowed-tools` line lets agents that support it run `git trace` commands without asking each time.

## What is stored

Trace writes only to the `.trace` folder of a repository where it is used. That folder holds, in plain text:

- requests, plans and reasons, as your agent wrote them
- the contents of files that changed, as a Git history
- agent names, session IDs and times

Anyone who can read the repository folder can read it. It ignores itself, so Git does not commit it. Files that Git ignores are left out, and so are untracked `.env`, `.env.*`, `*.pem` and `*.key` files. Other secrets are not detected, so a password in a source file or a request is stored like any other text. To delete everything, delete the `.trace` folder.

The program makes no network connections, collects no usage data, and calls no AI service.

## Check a download

Release builds are made by GitHub Actions from the tagged source. With the GitHub CLI you can check that a file came from there:

```sh
gh attestation verify git-trace_darwin_arm64.tar.gz --repo keeptrace/trace
```

## Report a problem

Please report vulnerabilities in private, through **Report a vulnerability** on the [Security tab](https://github.com/keeptrace/trace/security), and not in a public issue. Fixes go into the latest release.
