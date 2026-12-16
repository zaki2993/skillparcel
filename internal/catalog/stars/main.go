// Command stars refreshes the repository star counts in catalog.json.
// A scheduled GitHub Actions job runs it:
//
//	go run ./internal/catalog/stars internal/catalog/catalog.json
//
// If GitHub fails for a repository, its entries keep their prior values.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/zaki2993/skillparcel/internal/catalog"
)

var client = &http.Client{Timeout: 30 * time.Second}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: stars <catalog.json>")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintf(os.Stderr, "stars: %v\n", err)
		os.Exit(1)
	}
}

func run(path string) error {
	old, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	c, err := catalog.Parse(old)
	if err != nil {
		return fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	for _, err := range c.RefreshStars(stars, time.Now().UTC().Format(time.DateOnly)) {
		fmt.Fprintf(os.Stderr, "stars: kept the prior values: %v\n", err)
	}
	b, err := c.Marshal()
	if err != nil {
		return err
	}
	if bytes.Equal(b, old) {
		fmt.Println("No star count changed.")
		return nil
	}
	return os.WriteFile(path, b, 0o644)
}

// stars returns the star count of repo from the GitHub API.
func stars(repo string) (int, error) {
	req, err := http.NewRequest(http.MethodGet, "https://api.github.com/repos/"+repo, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "skillparcel")
	if token := os.Getenv("GITHUB_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", repo, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("%s: GitHub answered %s", repo, resp.Status)
	}
	var v struct {
		Stars *int `json:"stargazers_count"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&v); err != nil || v.Stars == nil {
		return 0, fmt.Errorf("%s: GitHub sent no star count", repo)
	}
	return *v.Stars, nil
}
