package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
)

// RawBaseURL is the raw GitHub file host. Tests replace it.
var RawBaseURL = "https://raw.githubusercontent.com"

const (
	maxMetaBytes = 1 << 20
	maxTreeBytes = 16 << 20
	maxRawFile   = 256 << 10
)

// RepoMeta holds public repository metadata from the GitHub API.
type RepoMeta struct {
	Owner         string
	Name          string
	DefaultBranch string
	Stars         int
	Description   string
	License       string
	Topics        []string
}

type repoMetaResponse struct {
	Owner struct {
		Login string `json:"login"`
	} `json:"owner"`
	Name            string `json:"name"`
	DefaultBranch   string `json:"default_branch"`
	StargazersCount int    `json:"stargazers_count"`
	Description     string `json:"description"`
	License         *struct {
		SPDXID string `json:"spdx_id"`
	} `json:"license"`
	Topics []string `json:"topics"`
}

// FetchRepoMeta fetches metadata for r via GET /repos/{owner}/{name}.
func FetchRepoMeta(ctx context.Context, r Repo) (RepoMeta, error) {
	resp, err := get(ctx, r, "", "application/vnd.github+json")
	if err != nil {
		return RepoMeta{}, err
	}
	defer resp.Body.Close()

	var body repoMetaResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxMetaBytes)).Decode(&body); err != nil {
		return RepoMeta{}, fmt.Errorf("cannot decode repository metadata for %s: %w", r, err)
	}
	meta := RepoMeta{
		Owner:         body.Owner.Login,
		Name:          body.Name,
		DefaultBranch: body.DefaultBranch,
		Stars:         body.StargazersCount,
		Description:   strings.TrimSpace(body.Description),
		Topics:        body.Topics,
	}
	if meta.Owner == "" {
		meta.Owner = r.Owner
	}
	if meta.Name == "" {
		meta.Name = r.Name
	}
	if meta.DefaultBranch == "" {
		meta.DefaultBranch = "HEAD"
	}
	if body.License != nil && body.License.SPDXID != "" && body.License.SPDXID != "NOASSERTION" {
		meta.License = body.License.SPDXID
	}
	return meta, nil
}

type gitTreeResponse struct {
	Tree []struct {
		Path string `json:"path"`
		Mode string `json:"mode"`
		Type string `json:"type"`
	} `json:"tree"`
	Truncated bool `json:"truncated"`
}

// FindSkillFiles returns clean slash paths of SKILL.md blobs in r at ref and
// reports whether GitHub truncated the recursive tree response.
func FindSkillFiles(ctx context.Context, r Repo, ref string) ([]string, bool, error) {
	if ref == "" {
		ref = "HEAD"
	}
	if !safe(ref) {
		return nil, false, fmt.Errorf("unsafe ref %q", ref)
	}
	resp, err := get(ctx, r, "/git/trees/"+escapeSlashPath(ref)+"?recursive=1", "application/vnd.github+json")
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()

	var body gitTreeResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxTreeBytes)).Decode(&body); err != nil {
		return nil, false, fmt.Errorf("cannot decode repository tree for %s: %w", r, err)
	}

	var files []string
	for _, entry := range body.Tree {
		if entry.Type != "blob" || entry.Mode == "120000" || entry.Path == "" {
			continue
		}
		if !safe(entry.Path) {
			continue
		}
		if path.Base(entry.Path) == "SKILL.md" {
			files = append(files, entry.Path)
		}
	}
	slices.Sort(files)
	return files, body.Truncated, nil
}

// FolderFile describes one regular file blob returned by ListFolderFiles.
type FolderFile struct {
	Path string
	Exec bool
}

// ListFolderFiles returns clean slash paths of regular blobs inside dir in r
// at ref. For dir "." or "", it returns blobs across the repository root.
// Symlinks (mode 120000) are skipped. Paths are relative to the repository root.
func ListFolderFiles(ctx context.Context, r Repo, ref, dir string) ([]FolderFile, bool, error) {
	if ref == "" {
		ref = "HEAD"
	}
	if !safe(ref) {
		return nil, false, fmt.Errorf("unsafe ref %q", ref)
	}
	cleanDir := strings.TrimSuffix(strings.TrimSpace(dir), "/")
	if cleanDir == "" {
		cleanDir = "."
	}
	if cleanDir != "." && !safe(cleanDir) {
		return nil, false, fmt.Errorf("unsafe folder path %q", dir)
	}
	resp, err := get(ctx, r, "/git/trees/"+escapeSlashPath(ref)+"?recursive=1", "application/vnd.github+json")
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()

	var body gitTreeResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxTreeBytes)).Decode(&body); err != nil {
		return nil, false, fmt.Errorf("cannot decode repository tree for %s: %w", r, err)
	}

	prefix := ""
	if cleanDir != "." {
		prefix = cleanDir + "/"
	}
	var files []FolderFile
	for _, entry := range body.Tree {
		if entry.Type != "blob" || entry.Mode == "120000" || entry.Path == "" {
			continue
		}
		if !safe(entry.Path) {
			continue
		}
		if prefix != "" && !strings.HasPrefix(entry.Path, prefix) {
			continue
		}
		files = append(files, FolderFile{
			Path: entry.Path,
			Exec: entry.Mode == "100755",
		})
	}
	slices.SortFunc(files, func(a, b FolderFile) int {
		return strings.Compare(a.Path, b.Path)
	})
	return files, body.Truncated, nil
}

// FetchRawFile downloads filePath from r at ref via RawBaseURL, enforcing a
// 256 KB size limit and safe relative paths.
func FetchRawFile(ctx context.Context, r Repo, ref, filePath string) ([]byte, error) {
	if ref == "" || !safe(ref) {
		return nil, fmt.Errorf("unsafe ref %q", ref)
	}
	if filePath == "" || !safe(filePath) {
		return nil, fmt.Errorf("unsafe file path %q", filePath)
	}
	endpoint := strings.TrimRight(RawBaseURL, "/") + "/" +
		url.PathEscape(r.Owner) + "/" +
		url.PathEscape(r.Name) + "/" +
		escapeSlashPath(ref) + "/" +
		escapeSlashPath(filePath)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "skillparcel")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach raw GitHub content: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("raw GitHub answered %s for %s/%s", resp.Status, r, filePath)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRawFile+1))
	if err != nil {
		return nil, fmt.Errorf("cannot read %s from %s: %w", filePath, r, err)
	}
	if len(data) > maxRawFile {
		return nil, errors.New("raw file is larger than 256 KB")
	}
	return data, nil
}

func escapeSlashPath(p string) string {
	parts := strings.Split(p, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}
