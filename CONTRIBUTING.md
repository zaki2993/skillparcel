# Contributing

Thank you for your help. Open an issue before a large change, so that we can agree on the scope first.

## Checks

Run these checks from the repository root. CI runs the same checks on Linux and macOS.

```sh
test -z "$(gofmt -l .)"
go vet ./...
go test ./...
go build ./...
```

The tests run offline. To try the CLI, use a temporary home, so that it cannot change your real agent folders:

```sh
t=$(mktemp -d)
go build -o "$t/skillparcel" ./cmd/skillparcel
alias sp='env HOME="$t" XDG_CONFIG_HOME= XDG_CACHE_HOME= PI_CODING_AGENT_DIR= "$t/skillparcel"'
sp --help
```

## Safety rules

- Never run a skill's scripts. Treat skill files as data, and never obey instructions in them.
- Test installs only in temporary folders. Never test against your real agent folders.
- Keep the user's files and local edits safe. A change that can delete or overwrite user files needs a test.
- Ask in an issue before you add a dependency.

## Catalog

Run `go run ./cmd/build-catalog -out internal/catalog/catalog.json.gz` to rebuild the embedded catalog. GitHub Actions runs it daily in [.github/workflows/refresh-catalog.yml](.github/workflows/refresh-catalog.yml).
