package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSuggest(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"suggest"}, &stdout, &stderr); code != 0 || stdout.String() != "No skills to suggest for this folder.\n" {
		t.Fatalf("empty folder: code=%d out=%q err=%q", code, stdout.String(), stderr.String())
	}

	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if code := Run([]string{"suggest"}, &stdout, &stderr); code != 0 {
		t.Fatalf("code=%d err=%q", code, stderr.String())
	}
	for _, want := range []string{"Suggested because go.mod is here.", "golang", "skillparcel add ", " --skill "} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, stdout.String())
		}
	}

	stdout.Reset()
	if code := Run([]string{"suggest", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("code=%d err=%q", code, stderr.String())
	}
	var got struct {
		Skills []suggestedSkill `json:"skills"`
		Add    string           `json:"add"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Skills) == 0 || got.Skills[0].Reason == "" || !strings.Contains(got.Add, got.Skills[0].Repo) {
		t.Errorf("json = %+v", got)
	}
	if code := Run([]string{"suggest", "x"}, &stdout, &stderr); code != 2 {
		t.Errorf("argument: code=%d, want 2", code)
	}
}
