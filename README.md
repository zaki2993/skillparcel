# Skillparcel

Skillparcel installs agent skills across your AI coding agents. Choose your agents once. Find a skill by task, category, GitHub repository, or local folder. Approve one install for all your agents.

It supports Codex, Claude Code, Pi, OpenCode, and Antigravity CLI on Linux and macOS.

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

1. Run `skillparcel`. Setup has 3 steps: choose your agents, choose what you build (Frontend or Backend), and pick skills.
2. Move through the list with the arrow keys. The panel shows why each skill is there. Select skills with Space.
3. Read the preview of the source, files, and agents. Confirm the install.
4. Run `skillparcel` again for the main menu. Choose Add skills to find more, or My skills to see, share, repair, or remove your skills.

Each menu item also has a command, such as `skillparcel add slow postgres queries` to search by task.

## Commands

| Command | Result |
| --- | --- |
| `skillparcel` | Open setup on first use, then the main menu. |
| `skillparcel agents` | Select your agents or change the saved set. |
| `skillparcel add` | Browse the reviewed skills by category. |
| `skillparcel add <task words>` | Search the reviewed skills by task. |
| `skillparcel add owner/repo` | Install skills from a public GitHub repository. An HTTPS URL also works. |
| `skillparcel add ./my-skill` | Install a skill from a local folder. |
| `skillparcel import` | Share skills from one agent's folder with your other agents. The originals stay. |
| `skillparcel list` | Show your skills and what each agent can use. |
| `skillparcel remove [name]` | Remove skills and the unchanged copies Skillparcel made. |
| `skillparcel sync` | Repair absent copies of your saved skills. |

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

"Untested" means that no one has checked a full session with this agent yet. Please report your results in an issue.

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md). Each catalog skill keeps its own license.

## License

[MIT](LICENSE)
