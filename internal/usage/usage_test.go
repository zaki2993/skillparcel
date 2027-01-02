package usage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func tool(id, skill, day string) string {
	return `{"type":"assistant","uuid":"u-` + id + `","timestamp":"` + day + `T10:00:00.000Z","message":{"content":[{"type":"tool_use","id":"` + id + `","name":"Skill","input":{"skill":"` + skill + `"}}]}}`
}

func command(uuid, skill string) string {
	return `{"type":"user","uuid":"` + uuid + `","timestamp":"2027-01-01T10:00:00Z","message":{"content":"<command-message>x</command-message>\n<command-name>/` + skill + `</command-name>"}}`
}

func codexCall(skill, day string) string {
	return `{"timestamp":"` + day + `T10:00:00Z","type":"response_item","payload":{"type":"custom_tool_call","name":"exec","input":"cat /h/.agents/skills/` + skill + `/SKILL.md"}}`
}

func TestCount(t *testing.T) {
	dir := t.TempDir()
	claude, codex := filepath.Join(dir, "claude"), filepath.Join(dir, "codex")
	huge := `{"type":"user","uuid":"big","message":{"content":"` + strings.Repeat("x", 3<<20) + `"}}`
	write(t, filepath.Join(claude, "projects", "p", "a.jsonl"),
		huge,
		tool("t1", "alpha", "2026-12-01"),
		command("c1", "beta"),
		tool("t2", "plug:alpha", "2026-12-02"),
		tool("t3", "other", "2026-12-02"),
		// A quoted tag inside a message is not a command.
		`{"type":"user","uuid":"q","message":{"content":"see <command-name>/beta</command-name>"}}`,
		`not json "name":"Skill"`,
		// A use in a line that is longer than the read buffer.
		strings.Replace(tool("t4", "alpha", "2026-12-03"), `{`, `{"pad":"`+strings.Repeat("y", 1<<20)+`",`, 1),
	)
	// A resumed session copies old lines.
	write(t, filepath.Join(claude, "projects", "p", "sub", "agents", "b.jsonl"),
		tool("t1", "alpha", "2026-12-01"), command("c1", "beta"))
	write(t, filepath.Join(codex, "sessions", "2027", "01", "s.jsonl"),
		// The list of all skills is not a use.
		`{"type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"/h/skills/gamma/SKILL.md"}]}}`,
		`{"type":"response_item","payload":{"type":"custom_tool_call_output","output":"/h/skills/gamma/SKILL.md"}}`,
		`{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","command":["ls"],"aggregated_output":"/h/skills/gamma/SKILL.md"}}}`,
		codexCall("alpha", "2026-12-20"),
		codexCall("alpha", "2026-12-21"),
		`{"timestamp":"2026-12-22T10:00:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<skill>\n<name>beta</name>\n<path>/x</path>\n</skill>"}]}}`,
	)
	write(t, filepath.Join(codex, "archived_sessions", "old.jsonl"),
		`{"type":"response_item","payload":{"type":"function_call","arguments":"{\"cmd\":\"cat ~/.agents/skills/alpha/SKILL.md\"}"}}`,
		`{"type":"event_msg","payload":{"type":"exec_command_begin","command":["cat","/h/skills/group/delta/SKILL.md"]}}`,
	)

	opts := Options{ClaudeDir: claude, CodexDir: codex, CachePath: filepath.Join(dir, "cache", "usage.json"),
		Names: []string{"alpha", "beta", "gamma", "delta"}}
	check := func(t *testing.T, cached int, want map[string]int) Result {
		t.Helper()
		res, err := Count(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		if res.Files != 4 || res.Cached != cached || res.Skipped != 0 {
			t.Errorf("files %d cached %d skipped %d, want 4, %d, 0", res.Files, res.Cached, res.Skipped, cached)
		}
		if len(res.Uses) != len(want) {
			t.Errorf("uses = %v, want %v", res.Uses, want)
		}
		for name, n := range want {
			if res.Uses[name].Count != n {
				t.Errorf("%s = %d, want %d", name, res.Uses[name].Count, n)
			}
		}
		return res
	}
	// alpha: t1, t4, and one for each of two Codex sessions.
	want := map[string]int{"alpha": 4, "beta": 2, "delta": 1}
	res := check(t, 0, want)
	if got := res.Uses["alpha"].Last.UTC().Format(time.DateOnly); got < "2026-12-21" {
		t.Errorf("alpha last use = %s", got)
	}
	day := func(s string) time.Time {
		d, err := time.Parse(time.DateOnly, s)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	for path, when := range map[string]string{
		filepath.Join(claude, "projects", "p", "a.jsonl"):         "2026-12-10",
		filepath.Join(codex, "sessions", "2027", "01", "s.jsonl"): "2026-11-10",
		filepath.Join(codex, "archived_sessions", "old.jsonl"):    "2026-10-10",
	} {
		if err := os.Chtimes(path, day(when), day(when)); err != nil {
			t.Fatal(err)
		}
	}
	if got := check(t, 1, want).Since; !got["codex"].Equal(day("2026-10-10")) || got["claude"].After(day("2026-12-10")) {
		t.Errorf("since = %v", got)
	}
	cache, err := os.ReadFile(opts.CachePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"xxxx", "command-message", "cat ", "t1\""} {
		if strings.Contains(string(cache), private) {
			t.Errorf("the cache holds %q", private)
		}
	}
	check(t, 4, want)

	write(t, filepath.Join(codex, "archived_sessions", "old.jsonl"), codexCall("gamma", "2026-12-01"))
	check(t, 3, map[string]int{"alpha": 3, "beta": 2, "gamma": 1})

	// A new name needs no new scan.
	opts.Names = []string{"other"}
	check(t, 4, map[string]int{"other": 1})

	if err := os.WriteFile(opts.CachePath, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(t, 0, map[string]int{"other": 1})
	check(t, 4, map[string]int{"other": 1})
}

func TestCountMissingAndUnreadable(t *testing.T) {
	dir := t.TempDir()
	opts := Options{ClaudeDir: filepath.Join(dir, "no"), CodexDir: filepath.Join(dir, "none"), Names: []string{"a"}}
	res, err := Count(context.Background(), opts)
	if err != nil || res.Uses == nil || len(res.Uses) != 0 || res.Files != 0 || res.Skipped != 0 {
		t.Fatalf("missing folders: %+v, %v", res, err)
	}

	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	path := filepath.Join(dir, "no", "projects", "a.jsonl")
	write(t, path, tool("t", "a", "2027-01-01"))
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	res, err = Count(context.Background(), opts)
	if err != nil || res.Skipped != 1 || len(res.Uses) != 0 {
		t.Fatalf("unreadable file: %+v, %v", res, err)
	}
}

func TestCountCancel(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "projects", "a.jsonl"), tool("t", "a", "2027-01-01"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	opts := Options{ClaudeDir: dir, CodexDir: dir, CachePath: filepath.Join(dir, "c.json")}
	if _, err := Count(ctx, opts); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(opts.CachePath); !os.IsNotExist(err) {
		t.Error("a canceled run wrote the cache")
	}
}
