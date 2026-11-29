# Contributing

Thank you for helping. Ruki Station rewrites other programs' state on the
machines of the people who run it, so the bar for a change is that it can be
shown to be right, not only that it works once.

## Before you start

Open an issue for anything larger than a small fix, so that the approach can
be agreed before the work is done. A report of a migration that went wrong is
the most valuable contribution there is: say what the plan printed, what
happened, and what you expected. Take your own paths and names out of what
you paste.

## Building and checking

You need Go 1.26 or later, `git`, and
[golangci-lint](https://golangci-lint.run/) 2.

```
go test ./...
golangci-lint run ./...
GOOS=linux   golangci-lint run ./...
GOOS=darwin  golangci-lint run ./...
GOOS=windows golangci-lint run ./...
```

Some files build for one system only, so a change is linted for every target.
On Linux, also run the race detector: `go test -race ./...`. CI runs all of
this on Windows, Linux and macOS for every pull request.

## What a change needs

- **A test that fails without the change.** For a bug, the test reproduces it
  first, and the pull request says how you checked that the test fails
  without the fix. Tests build their own trees in temporary folders and never
  touch the real Claude Code state of the machine running them.
- **Rollback stays exact.** A change to `apply` keeps every mutating step in
  the journal, and the tests that stop a migration at each step and compare
  the machine byte for byte keep passing.
- **Nothing hardcoded that belongs to a machine.** Paths, user names and
  folder layouts come from the system or from the plan's options.
- **Doc comments that say why.** The code explains what it does; the comments
  explain what made it necessary, often a case seen in a real migration.

## Commits and pull requests

Write commit messages in the imperative, with a subject under about 70
characters and a body that explains the problem and the reasoning. Keep each
commit to one change that builds and passes on its own.

## License

By contributing, you agree that your contribution is licensed under the
[Apache License 2.0](LICENSE), as section 5 of the license describes.
