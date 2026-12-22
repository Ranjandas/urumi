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

Then rehearse it: under **Actions**, start the **Release** workflow by hand. It builds and tests everything, and publishes nothing. Select the option to fail on purpose to see that a failed test stops it.

Push a tag such as `v1.2.3` on a commit in `main`. The workflow:

1. Runs CI, and builds the release files.
2. Tests those files on Linux, macOS and Windows: the program, a scenario from start to report in a browser, the install scripts and the Homebrew formula.
3. Uploads them to a draft release, makes it public, and updates Homebrew.

Nobody can download anything before step 3. If a test fails, delete the tag with `git push origin :v1.2.3`, fix the problem, and push the tag again. If something fails in step 3, run only the failed jobs again.

### Withdraw a release

A release that turns out to be broken needs a fixed version soon, because people who have it only get out with an upgrade. Until then, stop others from getting it:

1. Make it a draft again, which takes its files offline: `gh release edit v1.2.3 --draft`. The files stay available for about two minutes. After that, the install scripts pick the version before it.
2. In `Ranjandas/homebrew-tap`, revert the commit `Update Urumi to 1.2.3` with `git revert`, and push. In a fresh clone, first set `user.name` and `user.email` to what you use in this repository, because the tap is public too.
3. Say what is wrong at the top of the known issues page, and what to do: how to go back, or to wait for the fix. If the version added database migrations, link to [Go back after an upgrade](https://urumi.dev/get-started/install/#go-back-after-an-upgrade).
4. Fix it, and release it as the next version. Never use the number again: the files people have would no longer match its checksums.

Keep the tag, so that the code of what people installed can still be found. It stays in GitHub's list of releases without files, and the install scripts skip it. The next release's changelog starts after the last public release, so it repeats the withdrawn changes. For a security problem, also publish an advisory.
