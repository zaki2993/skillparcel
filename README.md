# Skillparcel

Skillparcel installs agent skills across your AI coding agents from one terminal interface.

It includes an offline catalog of 1,016 skills sorted by GitHub stars and install counts. You can also search `skills.sh` live, browse any public GitHub repository, or install from a local folder.

Supported agents on Linux and macOS are Codex, Claude Code, Pi, OpenCode, Antigravity CLI, and custom agent folders.

## Install

Requires Go 1.26 or later.

```sh
go install github.com/zaki2993/skillparcel/cmd/skillparcel@latest
```

Make sure your Go bin directory is on your `PATH`. On Linux and macOS, this is usually `~/go/bin`.

To build from source in this repository:

```sh
go build -o ~/.local/bin/skillparcel ./cmd/skillparcel
```

## Quick start

Run `skillparcel` to open the three-tab terminal interface.

1. Open `3 Agents`. On a fresh install, this tab opens first. Toggle your agents with `Space`, then press `Enter` to save.
2. Open `1 Discover`. Filter by category or search term, select skills with `Space`, and press `Enter` to preview the exact folder paths before you install.
3. Open `2 Installed`. Inspect both Skillparcel-managed skills and personal skills on disk, with per-agent status and paths.

### Keys

| Screen | Keys |
| --- | --- |
| Global | `1`, `2`, `3`, `Tab`, `Shift+Tab` switch tabs. `q` quits, except in the file viewer, a dialog, or the search box. `Ctrl+C` quits right away. |
| Discover | `↑`/`↓` or `j`/`k` move. `←`/`→` switch category. `/` searches. `s` sorts. `v` views files. `Space` selects. `Enter` installs. |
| Install preview | `↑`/`↓` move between dependencies. `Space` toggles one and the helpers only it needs. `a` selects all or none, including dependencies with scripts or high-risk warnings, but not ones that conflict for every agent. `v` views the skill files. `Enter` confirms. `Esc` cancels. |
| Installed | `↑`/`↓` or `j`/`k` move. `v` views files. `u` updates focused skill. `U` checks all managed skills. `i` installs missing dependencies. `s` shares. `r` repairs. `d` removes a managed skill. |
| Update preview | `↑`/`↓` or `PgUp`/`PgDn` scroll diff. `v` views full updated files. `←`/`→` choose Update or Cancel. `Enter` confirms. `Esc` cancels. |
| File viewer | `←`/`→`, `Tab`, or `Shift+Tab` switch files. `[`/`]` switch previewed skills. `↑`/`↓` or `j`/`k` scroll. `g`/`G` jump to top or end. `v` or `Esc` close. |
| Agents | `↑`/`↓` or `j`/`k` move. `Space` toggles. `Enter` saves. `Esc` discards unsaved edits. `a` adds, `e` edits, and `d` deletes a custom agent. |

## Commands

| Command | Behavior |
| --- | --- |
| `skillparcel` | Open the terminal interface. Opens Agents on first run and Discover after. |
| `skillparcel agents` | Open the Agents tab in a terminal, or print detected agents and saved choices without one. |
| `skillparcel list` | Print managed and personal skills with live disk status for your configured agents. |
| `skillparcel add <source>` | Install from `owner/repo`, a GitHub URL, or a local folder. Asks whether to include missing dependencies. Accepts `--skill <name>`, `--with-deps`, and `-y` or `--yes`. |
| `skillparcel remove <name>` | Remove unchanged managed copies of a skill. Defaults to Cancel. Accepts `-y` or `--yes`. |
| `skillparcel sync` | Restore missing copies of managed skills from an approved local copy. Accepts `-y` or `--yes`. |
| `skillparcel update [name]` | Check managed skills against GitHub or local sources, preview diffs and new safety alerts, and replace unchanged copies. Accepts `--all`, `--check`, `--diff`, and `-y` or `--yes`. |
| `skillparcel --help` | Print help text without writing any files. |
| `skillparcel --version` | Print the build version without writing any files. |

Without a terminal, `add`, `remove`, and `sync` print a preview and exit `0` with no disk changes unless you pass `--yes`.

Exit codes are `0` for success, cancel, help, or version. Exit code `1` reports a failure. Exit code `2` reports bad arguments or flags.

## Agents

Skillparcel writes each skill to one folder per agent. Some agents read shared folders, so one copy can serve more than one agent.

| Agent | Install folder | Also reads |
| --- | --- | --- |
| Codex | `~/.agents/skills` | none |
| Claude Code | `~/.claude/skills` | none |
| Pi | `~/.pi/agent/skills` | `~/.agents/skills` |
| OpenCode | `~/.config/opencode/skills` | `~/.claude/skills`, `~/.agents/skills` |
| Antigravity CLI | `~/.gemini/config/skills` | `~/.agents/skills`, `~/.gemini/antigravity-cli/skills`, `~/.gemini/skills` |
| Custom agent | Your `~/` or absolute path | none |

You can add, edit, or delete custom agent folders on the Agents tab. Editing a folder path never moves existing skill files. Deleting a custom agent never deletes skill files on disk.

None of the five built-in agents have a verified full-session test record yet. Report results in an issue.

## Safety

- Skillparcel previews every install, share, repair, and removal before it writes to disk.
- Remove confirmations default to Cancel.
- Skillparcel never runs scripts inside a skill folder. Previews list exact script paths, binary files, and static safety warnings (hidden Unicode, pipe-to-shell, eval sinks, and secret paths paired with network tools).
- Press `v` in Discover, Install preview, or Installed to inspect skill files safely inside the terminal with escape-sequence and hidden-Unicode sanitization.
- It copies real folders with atomic staging and rejects symlinks or paths that escape the skill folder.
- It never overwrites or deletes personal skills or locally edited files.
- It detects valid symlinks that point to the same real skill folder and marks them as present.
- It needs no account, uses no token for public GitHub repositories, and sends no telemetry.
- It stores your choices under `skillparcel/` in your OS config folder and approved copies under `skillparcel/` in your OS cache folder.

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md). Each skill in the catalog keeps its own license.

## License

[MIT](LICENSE)
