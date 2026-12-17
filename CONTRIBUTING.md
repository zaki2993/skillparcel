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

## Add a skill to the catalog

The catalog is `internal/catalog/catalog.json`. Each pull request can add, remove, or edit one entry. A new star count does not count as an edit. A new name counts as a removal and an addition, so rename an entry in two pull requests.

Each entry needs these fields:

| Field | Value |
| --- | --- |
| `name` | The skill's name from its `SKILL.md`. |
| `category` | `Frontend` or `Backend`. |
| `purpose` | One sentence about what the skill does. |
| `tags` | Words that a search can match. |
| `task` | A sample task that the skill helps with. A search for it must find the entry. |
| `repo` | The public GitHub repository, as `owner/repo`. |
| `path` | The skill folder in the repository. |
| `commit` | The full 40-character commit that you reviewed. |
| `hash` | The hash of the skill files. The check below prints it. |
| `license` | The skill's license, from its repository. |
| `stars`, `stars_date` | The repository's star count and the date you read it. |
| `reviewed` | The date of your review, as `YYYY-MM-DD`. |
| `why` | Why you recommend the skill for its category. |

Then follow these steps:

1. Add the entry. Put `0000000000000000000000000000000000000000000000000000000000000000` in `hash` for now.
2. Run `go run ./internal/catalog/check -live internal/catalog/catalog.json`. It reads each entry from GitHub.
3. Copy the hash from the FAIL line for your entry into `hash`. Run the check again. Expect `OK` for each entry.
4. Run `go test ./internal/catalog/`.
5. Open the pull request and complete its checklist.

A maintainer reads every file of the skill at the commit before the merge, and each script with special care.
The catalog workflow checks the one-entry rule and reads the changed entry from GitHub.
The repository owner can change several entries in one pull request. Then the workflow reads every entry from GitHub.
