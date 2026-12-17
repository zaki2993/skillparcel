# Skillparcel

Choose your agents once. Find skills by task, category, GitHub link, or local folder. Approve one install across your agents.

**Start here.** Read [AGENTS.md](AGENTS.md). Start with the first incomplete phase the maintainer authorizes.
Each phase delivers one result you can try. Tick its boxes only after its tests and three council rounds pass.

## First use

1. Run `skillparcel`. Confirm the detected agents or select them by hand.
2. Choose Frontend, Backend, or both. You can also describe a task, paste a link, or import skills.
3. Read why each recommendation fits. Press Space to select several skills. Press Enter to preview.
4. Check the source, files, and affected agents. Confirm once or cancel.
5. Check each agent's result. The next install uses your saved choices.

The first release manages personal skills on the local computer. It leaves project folders alone.
The catalog comes with the CLI. No skill installs by default.

## Commands

| Command | Result |
| --- | --- |
| `skillparcel` | Open setup on first use, then the main menu. |
| `skillparcel agents` | Select agents or change the saved set. |
| `skillparcel add` | Browse categories or enter a task. |
| `skillparcel add react forms` | Search the catalog by task. |
| `skillparcel add owner/repo` | Select skills from a public GitHub repository. Also accept its HTTPS URL. |
| `skillparcel add ./my-skill` | Preview and install a local skill folder. |
| `skillparcel import` | Select personal skills that already exist. Preserve the originals. |
| `skillparcel list` | Show each skill once and its status for each agent. |
| `skillparcel remove` | Select skills and preview which copies will go. |
| `skillparcel sync` | Preview and repair absent copies at the approved version. |
| `skillparcel --help` or `--version` | Print help or the version without setup. |

Treat explicit paths as local sources. Treat GitHub URLs and exact `owner/repo` pairs as repositories. Search other text as a task.
If a source fails, explain the error. Never substitute a different skill.

## Technology

| Area | Decision |
| --- | --- |
| Language | [Go 1.26](https://go.dev/doc/go1.26) minimum. Use one Go module and one executable named `skillparcel`. |
| Commands | Use the Go standard library and `flag.FlagSet`. Keep command dispatch in one place. |
| Terminal | Use [Huh v2](https://pkg.go.dev/charm.land/huh/v2) for lists, prompts, and confirmation. Use plain text for reports. |
| Skill metadata | Use [go.yaml.in/yaml/v4](https://pkg.go.dev/go.yaml.in/yaml/v4) for the YAML header in `SKILL.md`. Preserve the original files. |
| Local data | Use `encoding/json`, `os`, `path/filepath`, and SHA-256. No database or background service. |
| GitHub | Use `net/http`, the [commit API](https://docs.github.com/en/rest/commits/commits#get-a-commit), and [ZIP archives](https://docs.github.com/en/rest/repos/contents#download-a-repository-archive-zip) via `archive/zip`. |
| Catalog | Bundle reviewed JSON with `go:embed`. Search locally. No account, AI API, or telemetry. |
| Tests | Use Go's `testing`, `t.TempDir()`, `httptest`, and small fixtures. Keep automated tests offline. |
| Delivery | Use GitHub Actions for checks and GitHub Releases for binaries and SHA-256 checksums. |

Ask before adding Huh in phase 3 or YAML in phase 4. Pin approved versions in `go.mod` and commit `go.sum`.
Use the standard library for the rest. Support Linux and macOS on amd64 and arm64 first.
Use the MIT license for Skillparcel. The maintainer approved it on 2026-12-17. Each upstream skill retains its own license.

## Code layout

Create each package only when its phase needs it.

| Location | Responsibility |
| --- | --- |
| `cmd/skillparcel` | Start the CLI and return its exit code. |
| `internal/cli` | Parse commands, display menus, and collect approval. |
| `internal/agents` | Detect agents and resolve which folders each can read. |
| `internal/skills` | Discover and validate skills. Plan changes, apply them, and report results. |
| `internal/store` | Save preferences, approved versions, and records of files the CLI owns. |
| `internal/github` | Resolve public sources to commits and fetch archives. |
| `internal/catalog` | Embed catalog entries, match tasks, and sort results. |

All sources use the same install path. Inspect the skill, calculate changes, show the preview, then apply only approved changes.
Menus and direct commands call the same functions. Keep terminal prompts out of file operations.

## Files and ownership

- Use the OS user config folder for `skillparcel/config.json` and `skillparcel/state.json`. Save preferences separately from install records.
- Keep approved copies under the OS user cache folder in `skillparcel/<sha256>/`. Cache loss must never erase install records.
- Track source, skill path, revision, content hash, intended agents, and owned destinations. Record successful and failed destinations separately.
- Use real copies. Reuse a shared destination once. Warn about other agents that may read it. Offer skip or cancel.
- Verify the full folder before a write or removal. Reject unsafe paths and links. Never run skill scripts.
- Stage each copy beside its destination. Recheck conflicts before the final move. Preserve prior files if a copy fails.
- Keep originals, unrelated files, and local edits intact. Skip and explain same-name conflicts. Never claim ownership of an existing copy.
- If the cache is empty, verify the original source against the approved hash. Report any mismatch or unavailable source.
- Show the source and affected agents before any install, repair, or removal. Cancel without changes to the skills or saved set.

## Phases

### 1. CLI foundation

- [x] Use the public repository path as the Go module name when known. Otherwise start with `skillparcel`.
- [x] Create the entry point, help, version, and first command tests. Show only commands that work.
- [x] Add a GitHub Actions workflow for the checks under [Verification](#verification). Run it on Linux and macOS.

**Try it.** Run `go run ./cmd/skillparcel --help`. Verify that help works offline and creates no user files.

### 2. Agent detection

- [x] Add a read-only `agents` view. Record each agent's executable, personal folder, shared folders, and reload rules.
- [x] Check the docs for [Codex](https://learn.chatgpt.com/docs/build-skills), [Claude Code](https://code.claude.com/docs/en/skills), [Pi](https://github.com/earendil-works/pi/blob/main/packages/coding-agent/docs/skills.md), [OpenCode](https://opencode.ai/docs/skills/), and [Antigravity CLI](https://antigravity.google/docs/skills/).
- [x] Prefer private folders when possible. Distinguish an unknown agent state from an absent agent.

**Try it.** Simulate Codex and Pi with a shared folder. Show one destination. Identify any other agents that may read it.

### 3. Agent preferences

- [x] Add first use, manual selection, saved defaults, and the main menu. Let users change their choices through `agents`.
- [x] Show the selected agents on the next visit. Deselect an agent without deletion.

**Try it.** Choose two agents. Restart the CLI. Cancel a change and verify that both choices remain.

### 4. Local install

- [x] Accept a local folder. Check the [Agent Skills specification](https://agentskills.io/specification). Preview the files, scripts, assets, and destinations.
- [x] Install the approved version. Save the results per agent. Skip conflicts and explain the reason.

**Try it.** Install one skill twice for two agents. Verify one copy per destination. Test cancellation, conflicting names, and a link outside the folder.

### 5. List and remove

- [x] Show each agent's access, local edits, conflicts, and any reload step. Label uncertain results.
- [x] Preview who loses access. Remove the skill from the saved set and delete only unchanged copies that Skillparcel owns.

**Try it.** Edit one copy. Remove the skill. Confirm that the edited file survives and the untouched managed copy disappears.

### 6. Import existing skills

- [x] Scan known personal folders. Let users select skills to share. Show both sources if versions differ.
- [x] Record the approved version. Fill gaps without ownership of the original.

**Try it.** Import a Claude Code skill into a second agent. Remove it through Skillparcel. Confirm that the original stays intact.

### 7. GitHub install

- [x] Resolve the repository to one commit. Find each `SKILL.md`. Show its folder and let users select several skills.
- [x] Fetch the exact revision the user saw. Limit archive size and validate paths before extraction. Apply local install checks.

**Try it.** Choose two of five skills. Simulate a new upstream commit after preview. Verify that only the two approved versions install.

### 8. Curated catalog

- [x] Start with five reviewed skills per category. Show purpose, source, license, repository stars, review date, and why each fits.
- [x] Install the reviewed commit. Label other revisions as unreviewed. Mark skills the user already has.
- [x] Refresh dated star counts through a scheduled GitHub Actions job. Propose changes by pull request. Keep prior values if GitHub fails.

Review [Frontend Design](https://github.com/anthropics/skills/blob/main/skills/frontend-design/SKILL.md) and [Supabase Postgres Best Practices](https://github.com/supabase/agent-skills/blob/main/skills/supabase-postgres-best-practices/SKILL.md) as first candidates.

**Try it.** Browse both categories offline. Install a cached skill. Verify that a new upstream commit cannot replace the reviewed version.

### 9. Search by task

- [x] Match words against names, tags, sample tasks, and descriptions. Rank by task fit, then editorial order.
- [x] Offer a separate sort by repository stars. If no skill fits, offer categories or a repository link.

**Try it.** Search for "speed up Postgres queries" without a skill name. Verify useful results and a clear response to an unrelated query.

### 10. Sync and recovery

- [x] Offer all saved skills, a selection, or none when a user adds an agent. Remember the choice for repairs.
- [x] Apply future installs to all selected agents. Repair only intended copies. Preserve local edits and skip copies an agent can already read.

**Try it.** Add a third agent with a read-only folder. Restore access and retry. Verify that removed and skipped skills stay absent.

### 11. Terminal experience

- [x] Check all menus, shortcuts, narrow terminals, and plain text output. Support arrows, Space, Enter, and Escape.
- [x] Keep help, version, and list usable without a terminal. Refuse changes if the CLI cannot ask for approval.
- [x] Return 0 for success or user cancellation, 1 for a failed or partial operation, and 2 for invalid arguments.

**Try it.** Complete a first install by keyboard. Cancel at each prompt. Confirm that errors name the affected agent and next action.

### 12. Public release

- [x] Confirm the public name, module path, and license. Add a quick start, contribution guide, and license file.
- [x] Accept one catalog entry per pull request. Require a source, path, commit, license, tags, sample task, and recommendation.
- [x] Check metadata, duplicates, and source links. Keep live link checks separate from unit tests. Require maintainer review of skill files and scripts.
- [ ] Test a full session on all five agents. Publish the verified agent versions and operating systems. Label untested combinations.
- [x] Build archives for each supported target. Verify checksums and test a clean install. Prepare a draft release for maintainer approval.

**Try it.** Have a new user find a skill by task and install it for two agents. Add a third without another search.
Confirm that each agent lists the skill once. Remove it and verify that unrelated files stay intact.

### 13. Guided setup

- [x] Guide the first run in 3 numbered steps: choose agents, choose what you build, and pick skills.
- [x] Show each skill's purpose, reason, source, license, and stars beside the list, for the skill under the cursor.
- [x] Add search, list, remove, and repair to the main menu, so that a user never needs a command name.
- [x] Rename Databases to Backend. Add reviewed skills for APIs, auth, Node.js, Fastify, and Go.

**Try it.** Run `skillparcel` in an empty home. Finish the 3 steps with only arrows, Space, and Enter.
Open the main menu and list, remove, and repair the skills.

### 14. One place for my skills

- [x] Cut the main menu to 4 items: Add skills, My skills, Agents, and Quit. Keep every command.
- [x] Show all skills in My skills, also the skills that the agents had before Skillparcel. Show the state of each.
- [x] Share, repair, and remove the selected skills from My skills. Offer only the actions that apply.
- [x] After setup, tell the user about skills that the agents had before.

**Try it.** Put a skill in one agent's folder. Run `skillparcel`, open My skills, and share it with the other agents.
Remove a copy, then repair it from My skills.

## Verification

Run these checks from the repository root after phase 1 introduces Go files. Use the same checks in GitHub Actions on each pull request.

1. Run `gofmt -l .`. Expect no file names.
2. Run `go vet ./...` and `go test ./...`. Require both to pass.
3. Run `go build ./...`. Try the phase example with an isolated home and temporary config and cache folders.
4. Report actual results, skipped checks, and known limits. The orchestrator runs the [council procedure](AGENTS.md#council-procedure) separately.

## After the first release

Defer project lockfiles, update previews, and Windows support. Keep automatic updates off.
A shared lockfile can record exact skill revisions later. Keep each person's agent choices and local paths private.
