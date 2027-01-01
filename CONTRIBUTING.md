# Contributing

Bug reports, ideas and pull requests are welcome. For anything larger than a small fix, please open an issue first, so that nobody builds something that does not fit.

## What fits

Trace stays small: one program and one skill. These are fixed choices:

- no dependencies outside Go's standard library
- no hooks, background processes, network access or AI calls
- no changes to the user's branches, staging area, stash or files
- short, plain output when an agent reads it, because agents pay for every word
- records written by older versions stay readable

## Make a change

You need Go (see `go.mod`) and Git.

```sh
go vet ./... && gofmt -l . && go test ./...
go build -o ~/.local/bin/git-trace ./cmd/git-trace && git trace install
```

| Where | What |
|---|---|
| `cmd/git-trace/main.go` | Commands and options |
| `cmd/git-trace/repo.go` | The history in `.trace`, and tasks built from it |
| `cmd/git-trace/commands.go` | What each command does |
| `cmd/git-trace/commits.go` | Matching records to Git commits |
| `cmd/git-trace/view.go` | Layout in a terminal, and plain output |
| `skills/trace/SKILL.md` | What agents are told |

Add a test for new behaviour. If you change the skill, also try it with a real agent, and say in the pull request what you ran. You may use coding agents. You answer for what you submit, so read and understand it first.

## What happens to a pull request

Tests run on Linux, macOS and Windows, and CodeQL looks for security problems. For contributors from outside, the maintainer first has to allow the checks to run. The maintainer reviews every change, and nothing is merged automatically. Your contribution is licensed under the [MIT license](LICENSE).

Everyone here follows the [code of conduct](CODE_OF_CONDUCT.md). Report security problems as [SECURITY.md](SECURITY.md) describes.
