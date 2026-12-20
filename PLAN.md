# Skillparcel v2 Plan

Choose your coding agents once. Browse 1,000+ top skills by category and GitHub stars, search unlisted skills live, and install across all your agents with clear path proof.

Read [AGENTS.md](AGENTS.md) before starting a phase. Keep the tested core engine (`internal/agents`, `internal/skills`, `internal/github`, `internal/store`) and rebuild the catalog, search, and TUI cleanly from scratch.

## Product goals

1. **Setup agents first, edit anytime.** Pick your coding agents on first launch (Codex, Claude Code, Pi, OpenCode, Antigravity CLI, or custom agent folders). Add, remove, or edit agents later from the Agents tab.
2. **Built-in index of 500 to 1,000+ top skills.** Ship a rich, fast offline index with each skill's name, GitHub stars, GitHub link, simple `SKILL.md` description, install count, and category tags. Refresh it automatically via GitHub Actions.
3. **Browse by category and search beyond the list.** Toggle categories like Frontend or Backend, sort by GitHub stars or installs, filter by keyword without knowing exact skill names, and search `skills.sh` live for unlisted skills or paste any `owner/repo` link.
4. **Modern, uncluttered TUI.** Drop `huh` inline prompts completely. Use one cohesive Bubble Tea v2 + Lip Gloss v2 full-screen interface with framed panes, muted colors, clear `[x]`/`[ ]` toggles, and Enter to confirm installs.
5. **Visible install proof.** Show your active agents in the header. Show each agent's install status and exact destination path right in the skill details after every install, share, repair, or removal.

## Technology

| Area | Decision |
| --- | --- |
| Language | Go 1.26, single binary `skillparcel`. |
| TUI | Bubble Tea v2, Bubbles v2, and Lip Gloss v2. Remove `charm.land/huh/v2`. |
| Skill metadata | `go.yaml.in/yaml/v4` for `SKILL.md` frontmatter. |
| Core engine | Keep existing tested `internal/agents`, `internal/skills`, `internal/github`, `internal/store`. |
| Built-in catalog | Automated builder pulls top 500–1,000+ skills from `skills.sh` leaderboard + GitHub API (stars, links, `SKILL.md` descriptions), compressed via `go:embed` (`catalog.json.gz`). |
| Live search | Public `skills.sh/api/search` for unlisted skills + direct GitHub `owner/repo` and local folder installs. |
| Tests | Offline unit and TUI model tests with `testing`, `t.TempDir()`, `httptest`, plus real-PTY verification. |

No new Go dependencies are required. Remove `charm.land/huh/v2` in phase 1.

## Code layout

| Location | Role | Status |
| --- | --- | --- |
| `cmd/skillparcel` | Entry point and exit codes. | Keep |
| `cmd/build-catalog` | Fetch `skills.sh` leaderboard + GitHub metadata and build `catalog.json.gz`. | New |
| `internal/agents` | Detect built-in agents, resolve shared/symlinked folders, support custom agents. | Keep + extend |
| `internal/skills` | Validate `SKILL.md`, stage atomic copies, enforce path/symlink safety. | Keep |
| `internal/github` | Resolve commits, fetch repo metadata/stars, download ZIP archives safely. | Keep + extend |
| `internal/store` | Atomic JSON persistence for `config.json` and `state.json`. | Keep + extend |
| `internal/catalog` | Load embedded `catalog.json.gz`, category filter, keyword match, star/install sort. | Rewrite |
| `internal/registry` | Live `skills.sh` search client and on-demand metadata lookup. | Rewrite |
| `internal/tui` | Modular Bubble Tea v2 TUI (`app.go`, `theme.go`, `discover.go`, `installed.go`, `agents.go`, `modal.go`, `keys.go`). | New |
| `internal/cli` | Thin command router and non-interactive subcommands (`add`, `list`, `remove`, `sync`, `agents`). | Rewrite |

## Commands

| Command | Behavior |
| --- | --- |
| `skillparcel` | Launch the full-screen TUI (opens Agents setup on first run, Discover after). |
| `skillparcel agents` | Print configured agents and folders, or open the Agents tab in a terminal. |
| `skillparcel add <source>` | Install from `owner/repo`, GitHub URL, or local path. |
| `skillparcel list` | Print installed and pre-existing skills with per-agent status (works without a TTY). |
| `skillparcel remove <name>` | Remove managed copies of a skill after confirmation. |
| `skillparcel sync` | Repair missing copies for configured agents. |
| `skillparcel --help` / `--version` | Print help or version without creating user files. |

## Safety and ownership rules

- Keep user preferences in `config.json`, install records in `state.json`, and cached copies in the OS cache directory.
- Use real copies with atomic staging. Never execute skill scripts. Reject symlinks or paths escaping the skill folder.
- Never overwrite or delete unmanaged skills or locally edited files. Skip conflicts and state the exact path and reason.
- Install, Share, and Repair confirmations default to confirm. Remove confirmations default to Cancel.
- Always test with an isolated `HOME` so real personal skills stay untouched.

## Phases

### Phase 1: Cleanup and v2 foundation

- [x] Close legacy `phase-14-my-skills` work and start clean from `main`.
- [x] Delete the legacy `huh` prompt layer in `internal/cli` and the old 15-entry `internal/catalog`, and remove `charm.land/huh/v2` from `go.mod`.
- [x] Keep and verify all tests in `internal/agents`, `internal/skills`, `internal/github`, and `internal/store`.
- [x] Create the clean `internal/tui` shell (`app.go`, `theme.go`, `keys.go`) with header bar, 3 tabs (`Discover`, `Installed`, `Agents`), muted Lip Gloss theme, and bottom keybar, plus a thin `internal/cli` command router.

**Try it.** Run `skillparcel` in an isolated home. Switch tabs with `1`/`2`/`3` and `Tab`, resize between 80 and 140 columns, and quit cleanly with `q`.

### Phase 2: 1,000-skill catalog pipeline and live search

- [x] Build `cmd/build-catalog` to pull the top 500–1,000+ skills from `skills.sh/api/skills/all-time/{page}` plus official repositories (`anthropics/skills`, `vercel-labs/agent-skills`, `supabase/agent-skills`).
- [x] Enrich each entry with GitHub repo stars, exact GitHub URL, plain description from `SKILL.md`, install count, and deterministic categories (`Frontend`, `Backend`, `Testing`, `DevOps`, `Design`, `Security`, `AI`, `Docs`, `General`).
- [x] Generate and embed compressed `internal/catalog/catalog.json.gz` (fast offline load) and add a scheduled GitHub Actions workflow to refresh it cleanly.
- [x] Implement `internal/catalog` filtering (category + keyword + sort by Stars / Installs / Name) and `internal/registry` live `skills.sh/api/search` client with on-demand GitHub star and `SKILL.md` description lookup.

**Try it.** Load the catalog offline in unit tests (verify >= 500 valid entries with stars, links, descriptions, and categories) and run a live query for an unlisted skill.

### Phase 3: First-run setup and editable Agents tab

- [x] Extend `internal/store` and `internal/agents` to support built-in agents plus user-defined custom agents (name + skills folder path).
- [x] Build the first-run setup flow inside `internal/tui/agents.go`: detect installed agents, toggle with Space, save with Enter, and jump straight into Discover.
- [x] Build the Agents tab for later edits: add/remove built-in agents, add/delete custom agents, view exact destination folders, and prompt to sync existing skills when a new agent is added.

**Try it.** Launch in an empty home, pick 2 agents, restart, open Agents (`3`), add a 3rd agent and a custom folder, and verify `config.json` persists cleanly.

### Phase 4: Discover tab with categories, star sort, and live search

- [x] Build `internal/tui/discover.go` with category chips (`All`, `Frontend`, `Backend`, `Testing`, `DevOps`, `Design`, `Security`, `AI`, `Docs`), always-visible search input, and one-key sort toggle (`Stars`, `Installs`, `Name`).
- [x] Show clean aligned rows: `[x]`/`[ ]` toggle, skill name, category badge, `★` star count, and `✓` installed badge.
- [x] Build the right-hand detail card: full description, clickable OSC-8 GitHub link, repo + install count, and live per-agent status for the focused skill.
- [x] Wire debounced live `skills.sh` search results below catalog matches (plus direct `owner/repo` and GitHub URL lookup) so users can find and inspect any unlisted skill seamlessly.

**Try it.** Toggle `Frontend`, sort by stars, filter by `react`, then type an unlisted keyword and watch live `skills.sh` results appear with descriptions and links.

### Phase 5: Install flow, Installed tab, and per-agent proof

- [x] Wire Space multi-select and Enter install from Discover (bundled catalog, live `skills.sh`, or GitHub repo) with a clean loading modal and an Install preview modal that defaults to Install.
- [x] List exact destination folders per agent in the preview modal. After install, update row badges and show per-agent checkmarks and paths (`Codex ✓ ~/.agents/skills/...`) plus reload hints.
- [x] Build `internal/tui/installed.go` showing both Skillparcel-managed skills and pre-existing personal skills found in agent folders.
- [x] Support Share (copy an existing skill to remaining agents without claiming the original), Repair (restore missing managed copies), and Remove (delete only unchanged managed copies, defaulting to Cancel).

**Try it.** Install 2 skills from Discover, verify files exist in every selected agent's folder, inspect per-agent paths in Installed (`2`), share a pre-existing skill, and remove 1 managed skill.

### Phase 6: Direct CLI commands, polish, and release readiness

- [x] Implement clean non-interactive CLI subcommands (`add`, `list`, `remove`, `sync`, `agents`, `--help`, `--version`) sharing the same core logic and exit codes (`0` ok/cancel, `1` failure, `2` bad args).
- [x] Verify narrow terminals (80x24), light/dark themes, keyboard-only navigation, `TERM=dumb`, and Ctrl+C/SIGINT handling in a real PTY.
- [x] Update `README.md` with the new v2 quick start, screenshots/layout notes, and verify cross-platform builds (Linux and macOS, amd64 and arm64).

**Try it.** Run `skillparcel list` without a TTY, run `skillparcel add owner/repo`, and complete a full fresh-user session inside an isolated PTY.

### Phase 7: Agents tab clarity and UX polish

- [ ] Show each agent's skills folder path inline on the row (when width allows) alongside clear, non-confusing badges (`● found`, `◐ folder only`, `○ not found`, `◆ custom`) and a summary header explaining what checked agents do (`Selected agents receive skills you install`).
- [ ] Show live per-agent skill counts and make shared-folder relationships obvious at a glance (e.g. which agents read `~/.agents/skills` together).
- [ ] Track unsaved changes in the Agents tab with a clear unsaved banner (`Unsaved changes — press Enter to save, Esc to discard`), `Esc` revert support, and clear tab-switch feedback so toggles never feel silently lost.
- [ ] Support editing custom agents (`e`) in addition to adding (`a`) and deleting (`d`), matching `README.md`, with safe validation and confirmation before deleting a custom agent.

**Try it.** Open Agents (`3`), immediately see each agent's folder path, shared readers, and skill count on the list, toggle an agent and see the unsaved banner (test `Esc` to discard and `Enter` to save), and add, edit, and delete a custom agent folder.

## Future ideas

- **Minimum star filter in Discover:** Let users set a star threshold (for example, hide skills with fewer than 1k stars) as a Discover filter or saved preference.
- **Portable skill backup and multi-machine install:** Make it easy to export or save a user's installed skills list and reinstall the same setup on another machine.
- **Dependent skill suggestions:** Scan a skill's `SKILL.md` (and optional frontmatter `depends` list) for sibling skills in the same repo (for example, `full-stop` referencing `full-send` and `sol-loop`) and offer them as opt-in checkboxes in the install preview.

## Verification

Run these checks from the repository root before every review and pull request:

1. `gofmt -l .` (must print nothing)
2. `go vet ./...`
3. `go test -race -count=1 ./...`
4. `go build ./...`
5. Real-terminal check in an isolated `HOME` covering the phase's "Try it" scenario.
