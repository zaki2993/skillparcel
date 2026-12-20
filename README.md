# Skillparcel

Skillparcel installs agent skills across your AI coding agents. Choose your agents once, browse 1,000+ top skills by category and GitHub stars, search live on `skills.sh` or GitHub, and install across all your agents with clear path proof.

It supports Codex, Claude Code, Pi, OpenCode, Antigravity CLI, and custom agent folders on Linux and macOS.

## Install

Download the archive for your system and `checksums.txt` from the [releases page](https://github.com/zaki2993/skillparcel/releases). Then verify the archive and unpack it:

```sh
# Linux. On macOS, use: shasum -a 256 -c
grep " skillparcel_v0.1.0_linux_amd64.tar.gz$" checksums.txt | sha256sum -c
tar -xzf skillparcel_v0.1.0_linux_amd64.tar.gz
mkdir -p ~/.local/bin
mv skillparcel_v0.1.0_linux_amd64/skillparcel ~/.local/bin/
```

Replace `v0.1.0`, `linux`, and `amd64` with your version, OS (`linux`, or `darwin` for macOS), and CPU (`amd64` or `arm64`).
Make sure that `~/.local/bin` is in your `PATH`. On macOS, it is not there by default.

With Go 1.26 or later, you can build it instead:

```sh
go install github.com/zaki2993/skillparcel/cmd/skillparcel@latest
```

A build from `go install` reports its version as `dev`. Only the release archives carry a version number.

## Quick start

Run `skillparcel` to open the full-screen 3-tab interface. Switch tabs with `1`, `2`, `3`, or `Tab`. Quit with `q`.

1. **Agents (`3`)** — Opens first on a fresh setup. Toggle your detected agents with Space, add custom agent folders if needed, and save with Enter.
2. **Discover (`1`)** — Browse the built-in 1,000+ skill catalog with GitHub stars, categories, and OSC-8 GitHub links. Filter by category or keyword, sort by Stars, Installs, or Name, or type to search `skills.sh` live and paste any `owner/repo` link. Select skills with Space and press Enter to review exact destination paths per agent before confirming.
3. **Installed (`2`)** — View both Skillparcel-managed skills and pre-existing personal skills with per-agent status and exact destination paths. Use Share to copy a skill to remaining agents (without claiming personal originals), Repair to restore missing managed copies, and Remove to delete only unchanged managed copies (defaults to Cancel).

## Commands

| Command | Result |
| --- | --- |
| `skillparcel` | Open the full-screen interface (Agents setup on first run, Discover after). |
| `skillparcel agents` | Open the Agents tab in a terminal, or print detected agents and saved choices without a TTY. |
| `skillparcel list` | Show managed and personal skills with live per-agent disk status (read-only, works without a TTY). |
| `skillparcel add <source>` | Install from `owner/repo`, GitHub URL, or local folder. Supports `--skill <name>` and `-y`/`--yes`. |
| `skillparcel remove <name>` | Remove unchanged managed copies of a skill (defaults to Cancel). Supports `-y`/`--yes`. |
| `skillparcel sync` | Repair missing copies of managed skills from a local approved copy. Supports `-y`/`--yes`. |
| `skillparcel --help` | Print help without creating user files. |
| `skillparcel --version` | Print the version without creating user files. |

Without a terminal (non-TTY), `add`, `remove`, and `sync` print a preview and exit `0` without changing files unless you pass `--yes`. Exit codes are `0` (ok, cancel, help, version), `1` (failure), and `2` (bad arguments or flags).

## Safety

- Skillparcel shows a preview before each change. Nothing changes until you confirm.
- It never runs skill scripts. It marks scripts in the preview so that you can read them first.
- It refuses links and unsafe paths in a skill folder. It keeps your local edits.
- It needs no account and sends no telemetry. It reads public GitHub repositories without a token.
- It saves your choices in your OS config folder, under `skillparcel/`. It keeps approved copies in your OS cache folder.

## Agents

Skillparcel writes each skill to one folder per agent. Some agents read more than one folder, so a copy can serve several agents.

| Agent | Folder | Verified version | Verified OS |
| --- | --- | --- | --- |
| Codex | `~/.agents/skills` | Untested | Untested |
| Claude Code | `~/.claude/skills` | Untested | Untested |
| Pi | `~/.pi/agent/skills` | Untested | Untested |
| OpenCode | `~/.config/opencode/skills` | Untested | Untested |
| Antigravity CLI | `~/.gemini/config/skills` | Untested | Untested |
| Custom agent | Your configured folder (`~/` or absolute path) | User-defined | Linux, macOS |

Add, edit, or delete custom agent folders anytime from the **Agents (`3`)** tab.

"Untested" means that no one has checked a full session with this agent yet. Please report your results in an issue.

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md). Each catalog skill keeps its own license.

## License

[MIT](LICENSE)
