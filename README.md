# Skillparcel

Choose your AI coding agents once, then install a skill for all of them.

![The Discover tab, with a list of skills and the details of one skill](docs/images/discover.png)

- **Find skills.** Search over 1,000 skills offline, search [skills.sh](https://skills.sh) live, or paste any public `owner/repo`.
- **Install for every agent.** Skillparcel works with Codex, Claude Code, Pi, OpenCode, Antigravity CLI, Cursor, GitHub Copilot CLI, Gemini CLI, and any custom folder.
- **Get the skills a skill needs.** Skillparcel finds the dependencies and offers to install them too.
- **Check before you write.** You see the files, the scripts, and the folders before anything changes on disk.

It runs on Linux and macOS. It needs no account and sends no telemetry.

## Install

You need Go 1.26 or later.

```sh
go install github.com/zaki2993/skillparcel/cmd/skillparcel@latest
```

If your shell cannot find `skillparcel`, add `~/go/bin` to your `PATH`.

## Quick start

Run `skillparcel`. The bottom line of each screen shows the keys you can use.

### 1. Choose your agents

This tab opens first. Skillparcel checks the agents it finds. Press `Space` to change a choice and `Enter` to save.

![The Agents tab, with a checkbox, a folder, and a status for each agent](docs/images/agents.png)

### 2. Install a skill

Press `1` for Discover. Press `/` to search, `v` to read the files of a skill, and `Enter` to install it. Press `Space` first if you want to select more than one.

The preview lists the dependencies and the exact folders. A dependency with scripts, a conflict, or a high-risk warning starts unchecked.

![The install preview, with one skill, two dependencies, and two folders](docs/images/install.png)

### 3. Manage your skills

Press `2` for Installed. It shows the skills that Skillparcel manages and your personal skills, with the state of each copy. From here you can update, share, repair, or remove a skill.

![The Installed tab, with seven skills and the details of one skill](docs/images/installed.png)

<details>
<summary>All keys</summary>

| Screen | Keys |
| --- | --- |
| Global | `1`, `2`, `3`, `4`, `5`, `Tab`, `Shift+Tab` switch tabs. `q` quits, except in the file viewer, a dialog, or the search box. `Ctrl+C` quits right away. |
| Discover | `↑`/`↓` or `j`/`k` move. `←`/`→` switch category. `/` searches. `s` changes the order: popular, stars, installs, name. `v` views files. `Space` selects. `Enter` installs. |
| Install preview | `↑`/`↓` move between dependencies. `Space` toggles one and the helpers only it needs. `a` selects all or none, including dependencies with scripts or high-risk warnings, but not ones that conflict for every agent. `v` views the skill files. `Enter` confirms. `Esc` cancels. |
| Installed | `↑`/`↓` or `j`/`k` move. `v` views files. `o` turns a skill off or on. `u` updates focused skill. `U` checks all managed skills. `i` installs missing dependencies. `s` shares. `r` repairs. `d` removes a managed skill. `z` undoes the last change. |
| Update preview | `↑`/`↓` or `PgUp`/`PgDn` scroll diff. `v` views full updated files. `←`/`→` choose Update or Cancel. `Enter` confirms. `Esc` cancels. |
| File viewer | `←`/`→`, `Tab`, or `Shift+Tab` switch files. `[`/`]` switch previewed skills. `↑`/`↓` or `j`/`k` scroll. `g`/`G` jump to top or end. `v` or `Esc` close. |
| Agents | `↑`/`↓` or `j`/`k` move. `Space` toggles. `Enter` saves. `Esc` discards unsaved edits. `a` adds, `e` edits, and `d` deletes a custom agent. |
| Health | `↑`/`↓` or `j`/`k` move. `Enter` opens the skill in Installed. `v` views files. `r` scans again. `PgUp`/`PgDn` scroll the details. On the last row, `Enter` starts or stops the use count. On broken links, `Enter` removes them. On unused skills, `Enter` turns them off. |
| Parcels | `↑`/`↓` or `j`/`k` move. `Enter` uses a parcel. `n` makes one, `e` edits it, and `d` deletes the group. `p` packs it into a file, and `O` opens a parcel. In the list of skills, `Space` toggles, `/` filters, and `Enter` saves. |

</details>

## Commands

You can also use Skillparcel without the full-screen interface:

```sh
skillparcel add mattpocock/skills --skill tdd
skillparcel list
skillparcel update --all
```

| Command | What it does |
| --- | --- |
| `skillparcel` | Opens the full-screen interface. |
| `skillparcel agents` | Opens the Agents tab. Without a terminal, it prints the agents and your saved choices. |
| `skillparcel list` | Prints every skill and its state for your agents. |
| `skillparcel suggest` | Prints skills for the folder that you are in. Options: `--json`. |
| `skillparcel add <source>` | Installs from `owner/repo`, a GitHub URL, or a local folder. Options: `--skill <name>`, `--with-deps`. |
| `skillparcel remove <name>` | Removes the unchanged managed copies of a skill. |
| `skillparcel sync` | Restores missing copies of managed skills. |
| `skillparcel update [name]` | Shows what changed in a skill, then updates the unchanged copies. Options: `--all`, `--check`, `--diff`. |
| `skillparcel off <name>...` | Turns skills off. |
| `skillparcel on <name>...` | Turns skills on. Options: `--all`. |
| `skillparcel use <parcel>` | Turns on one parcel and turns off the other parcels. |
| `skillparcel parcel` | Lists your parcels. `parcel save <name> <skill>...` makes one. `parcel delete <name>` deletes the group. |
| `skillparcel pack <parcel>` | Writes a file that names the skills of a parcel. Options: `--all`, `-o <file>`. |
| `skillparcel open <file>` | Installs the skills of a parcel file or of `owner/repo`. |
| `skillparcel undo` | Undoes the last change to your skills. Options: `--list`, `--forget`. |
| `skillparcel doctor` | Shows what your agents see and what to fix. It exits with `1` for a High issue. Options: `--usage`, `--json`. |
| `skillparcel --help`, `--version` | Prints the help or the version. |

`add`, `remove`, `sync`, `update`, `off`, `on`, `use`, `parcel`, `pack`, `open`, and `undo` ask before they write. Pass `-y` or `--yes` to skip the question. Without a terminal, they only print a preview unless you pass `--yes`.

Exit codes: `0` for success or cancel, `1` for a failure, and `2` for a bad argument or flag.

## Find skills for a project

Discover puts the popular skills first. The order uses installs and stars together, and one repository takes at most 2 of any 8 rows while other repositories have skills to show. A skill that several repositories copy shows once.

Start Skillparcel in a project folder to get one more category, **For this folder**. Press `←` from **All** to open it. Skillparcel reads known files, such as `go.mod` and `package.json`, in that folder and in the root of its git repository. It works offline and sends nothing. `skillparcel suggest` prints the same list.

## Turn skills off

An off skill is out of your agent folders, so no agent sees it. It is not deleted. Press `o` in Installed, and press `o` again to put it back exactly as it was. This also works for your personal skills.

Skillparcel keeps off skills in its config folder, so the skill folders must be on the same disk. `sync`, `update`, `remove`, and `add` leave an off skill alone.

## Parcels

A parcel is a named group of skills that you turn on together, for example `web` or `writing`. Press `5`, then `n` to make one. Press `Enter` to use it: its skills go on, and the skills of your other parcels go off. Skills in no parcel do not change.

```sh
skillparcel parcel save web frontend-design impeccable
skillparcel use web
```

## Share a parcel

Pack a parcel into one small file. Open it on another computer to get the exact same skills.

```sh
skillparcel pack web
skillparcel open web.parcel.json
skillparcel open owner/repo
```

The file names each skill, its GitHub commit, and a hash of its content. It holds no local path and no user name. A skill with no GitHub source, or with your own edits, stays out, and `pack` tells you why. To share through a public repository, put the file in its root as `skillparcel.json`.

`open` shows a preview first. It does not install a skill when the content does not match the hash, and it keeps your own skill when one has the same name.

## Health

Press `4` to see what your agents really see. The top shows how full the skill list of each agent is. Below it are the problems, with a fix for each one: skills that an agent cannot load, dead links, two versions of one skill, risky scripts, and more. `skillparcel doctor` prints the same facts.

Skillparcel can also show how often you use each skill. It asks first. It reads the session logs of Claude Code and Codex on your computer, and nothing leaves your computer. `skillparcel doctor --usage` does this for one run.

## Undo

Skillparcel saves the last 20 changes it makes to your skills. Press `z` in Installed or run `skillparcel undo` to undo the newest one. It keeps copies that changed after that.

## Go back to the version before v3

The old version does not know about off skills. Turn them on first:

```sh
skillparcel on --all
```

Then install the old version:

```sh
go install github.com/zaki2993/skillparcel/cmd/skillparcel@classic
```

## Agent folders

Some agents read a shared folder, so one copy can serve more than one agent.

| Agent | Install folder | Also reads |
| --- | --- | --- |
| Codex | `~/.agents/skills` | none |
| Claude Code | `~/.claude/skills` | none |
| Pi | `~/.pi/agent/skills` | `~/.agents/skills` |
| OpenCode | `~/.config/opencode/skills` | `~/.claude/skills`, `~/.agents/skills` |
| Antigravity CLI | `~/.gemini/config/skills` | `~/.agents/skills`, `~/.gemini/antigravity-cli/skills`, `~/.gemini/skills` |
| Cursor | `~/.cursor/skills` | `~/.agents/skills`, `~/.claude/skills` |
| GitHub Copilot CLI | `~/.copilot/skills` | `~/.agents/skills` |
| Gemini CLI | `~/.agents/skills` | `~/.gemini/skills` |
| Custom agent | Your `~/` or absolute path | none |

To use another agent, press `a` on the Agents tab and give its skills folder. If you change or delete a custom agent, its skill files stay on disk. If you already have a custom agent for Cursor, Copilot, or Gemini, it stays and takes the place of the built-in one. When you delete it, the built-in agent comes back at the next start.

None of the eight built-in agents has a full-session test record yet. If a skill does not load in your agent, [open an issue](https://github.com/zaki2993/skillparcel/issues).

## Safety

- Skillparcel never runs a script from a skill folder.
- It never overwrites or deletes your personal skills or the files you edited.
- It warns you about hidden Unicode, downloads that go straight to a shell, `eval` calls, and secret paths used with network tools. These checks cannot find every bad skill, so read the files with `v` first.
- It rejects symlinks and paths that leave the skill folder.
- Remove dialogs start on Cancel.

It keeps your choices in the `skillparcel/` folder of your OS config folder. It keeps approved copies in the `skillparcel/` folder of your OS cache folder.

## Contributing

To build from source, clone this repository and run `go build ./cmd/skillparcel`. Read [CONTRIBUTING.md](CONTRIBUTING.md) before you open a pull request.

## License

[MIT](LICENSE). Each skill in the catalog keeps its own license.
