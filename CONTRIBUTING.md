# Contributing

Bug reports and ideas are welcome as [issues](https://github.com/Ranjandas/urumi/issues). Report security problems as described in [SECURITY.md](SECURITY.md).

The terms for outside code contributions are not published yet. Until they are, please open an issue instead of a pull request.

## Set up

You need the Go version in `go.mod`, Node.js 24, pnpm and Docker.

```sh
pnpm install
make build-full
./bin/urumi ui --pack-dir ./packs
```

`--pack-dir ./packs` adds the sample exams.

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

## Pull requests

- Add a test that fails without your change.
- Update the guide in `docs/` when something people see changes.
- When you add, remove or update a dependency, including in a Dependabot pull request, run `go run ./scripts/notices` and commit the file. CI also fails on a licence nobody has checked yet.
- Don't commit secrets.

## Release

Push a tag such as `v1.2.3` on a commit in `main`. The release workflow runs CI first, and publishes only if it passes.
