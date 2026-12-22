# Contributing

Bug reports and ideas are welcome as [issues](https://github.com/Ranjandas/urumi/issues). Report security problems as described in [SECURITY.md](SECURITY.md).

Contributions are accepted under the [Apache License 2.0](LICENSE), the same licence as the project. You keep the copyright on your work.

Sign off every commit with `git commit -s`. This adds a `Signed-off-by:` line, which says that you wrote the change or have the right to submit it under this licence, as described in the [Developer Certificate of Origin](https://developercertificate.org/).

## Set up

You need the Go version in `go.mod`, Node.js 24, pnpm and Docker.

```sh
pnpm install
make build-full
./bin/urumi ui --pack-dir ./packs
```

`--pack-dir ./packs` adds the sample scenarios.

## Test

```sh
go vet ./...
go test -race ./...
pnpm -r typecheck
pnpm --filter web test
```

Some driver tests use Docker. If you change a pack, also run:

```sh
./bin/urumi pack validate ./packs/smoke-local
./bin/urumi pack test ./packs/smoke-local --trust
```

## Log

`urumi ui` and `urumi cleanup` write a log that people attach to bug reports. Use `log/slog`, with the session ID under `session`. Report an error once: `engine.TransitionSession` already logs the reason for a state change, and `applog.Failed` is for errors that would otherwise be dropped. Start background work with `defer applog.Recover(...)`. Never log an answer, a note, a command's arguments or a web address's query. `applog.Hide` keeps a secret value out.

## Pull requests

- Add a test that fails without your change.
- Update the guide in `docs/` when something people see changes.
- When you add, remove or update a dependency, including in a Dependabot pull request, run `go run ./scripts/notices` and commit the file. CI also fails on a licence nobody has checked yet.
- If you change `proto/`, run `make proto` and commit the generated code.
- Don't commit secrets.

## Release

Before you push a tag:

- See if GoReleaser and Node.js have updates. Dependabot doesn't follow them, so their versions in `.github/workflows/` change only by hand. CI tests both.
- Write the version's section in `docs/src/content/docs/help/release-notes.mdx`, with a note for each breaking change.
- Go through `docs/src/content/docs/help/known-issues.mdx`: remove what this version fixes, and add open issues that people will notice.
- If the version adds database migrations, add a line to `released` in `internal/store/upgrade_test.go`.

Push a tag such as `v1.2.3` on a commit in `main`. The release workflow runs CI first, and publishes only if it passes.
