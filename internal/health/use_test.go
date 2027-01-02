package health

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/usage"
)

func TestChoice(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config.json")
	if CountsUse(config) {
		t.Error("no file must mean no")
	}
	for _, on := range []bool{true, false} {
		if err := SetCountsUse(config, on); err != nil {
			t.Fatal(err)
		}
		if CountsUse(config) != on {
			t.Errorf("saved %v", on)
		}
	}
	write(t, filepath.Join(filepath.Dir(config), "health.json"), "{broken")
	if CountsUse(config) {
		t.Error("a corrupt file must mean no")
	}
}

func TestScanWithoutLogsGivesNoUse(t *testing.T) {
	dir := t.TempDir()
	skill(t, filepath.Join(dir, "skills"), "alpha", "A.", "")
	list := []agents.Agent{claudeAgent(filepath.Join(dir, "skills"))}
	logs := &usage.Options{ClaudeDir: filepath.Join(dir, "c"), CodexDir: filepath.Join(dir, "x")}
	if r := Scan(context.Background(), list, Options{ClaudeSettings: "none"}, logs); r.Use != nil {
		t.Errorf("use: %+v", r.Use)
	}
	write(t, filepath.Join(dir, "c", "projects", "p", "s.jsonl"), "{}\n")
	r := Scan(context.Background(), list, Options{ClaudeSettings: "none"}, logs)
	if len(r.Use) != 1 || r.Use[0].Name != "alpha" || r.Use[0].Count != 0 {
		t.Errorf("use: %+v", r.Use)
	}
}
