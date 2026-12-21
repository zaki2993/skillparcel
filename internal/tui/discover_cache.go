package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/registry"
)

const (
	discoverDiskCacheFile    = "discover-cache.json"
	discoverDiskCacheVersion = 2
	discoverDiskCacheMaxSize = 4 << 20

	searchCacheTTL     = 10 * time.Minute
	repoBrowseCacheTTL = 10 * time.Minute
	lookupCacheTTL     = 30 * time.Minute
	maxLookupCacheSize = 256
	maxLivePoolSize    = 500
)

type cachedSearchEntry struct {
	Results []registry.Result `json:"results"`
	SavedAt time.Time         `json:"saved_at"`
}

type cachedRepoEntry struct {
	Items   []DiscoverItem `json:"items"`
	SavedAt time.Time      `json:"saved_at"`
}

type cachedLookupEntry struct {
	Detail  registry.Detail `json:"detail"`
	SavedAt time.Time       `json:"saved_at"`
}

type discoverDiskCache struct {
	Version         int                          `json:"version"`
	RegistryBaseURL string                       `json:"registry_base_url"`
	GitHubBaseURL   string                       `json:"github_base_url"`
	Searches        map[string]cachedSearchEntry `json:"searches,omitempty"`
	Repos           map[string]cachedRepoEntry   `json:"repos,omitempty"`
	Lookups         map[string]cachedLookupEntry `json:"lookups,omitempty"`
}

func isFreshTimestamp(now, savedAt time.Time, ttl time.Duration) bool {
	if savedAt.IsZero() {
		return false
	}
	age := now.Sub(savedAt)
	return age >= 0 && age < ttl
}

func (m *Model) loadDiscoverDiskCache() {
	if strings.TrimSpace(m.cacheDir) == "" {
		return
	}
	p := filepath.Join(m.cacheDir, discoverDiskCacheFile)
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() || info.Size() > discoverDiskCacheMaxSize {
		return
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var disk discoverDiskCache
	if err := json.Unmarshal(data, &disk); err != nil || disk.Version != discoverDiskCacheVersion {
		return
	}
	if disk.RegistryBaseURL != strings.TrimRight(registry.BaseURL, "/") ||
		disk.GitHubBaseURL != strings.TrimRight(github.BaseURL, "/") {
		return
	}
	now := time.Now()
	for k, v := range disk.Searches {
		if isFreshTimestamp(now, v.SavedAt, searchCacheTTL) {
			m.searchCache[k] = slices.Clone(v.Results)
			m.searchCacheAt[k] = v.SavedAt
			m.addToLivePool(v.Results)
		}
	}
	for k, v := range disk.Repos {
		if isFreshTimestamp(now, v.SavedAt, repoBrowseCacheTTL) {
			m.repoBrowseCache[k] = slices.Clone(v.Items)
			m.repoBrowseCacheAt[k] = v.SavedAt
		}
	}
	for k, v := range disk.Lookups {
		if !v.Detail.Partial && isFreshTimestamp(now, v.SavedAt, lookupCacheTTL) {
			m.lookupCache[k] = v.Detail
			m.lookupCacheAt[k] = v.SavedAt
		}
	}
}

func (m *Model) saveDiscoverDiskCache() {
	if strings.TrimSpace(m.cacheDir) == "" {
		return
	}
	now := time.Now()
	disk := discoverDiskCache{
		Version:         discoverDiskCacheVersion,
		RegistryBaseURL: strings.TrimRight(registry.BaseURL, "/"),
		GitHubBaseURL:   strings.TrimRight(github.BaseURL, "/"),
		Searches:        make(map[string]cachedSearchEntry, len(m.searchCache)),
		Repos:           make(map[string]cachedRepoEntry, len(m.repoBrowseCache)),
		Lookups:         make(map[string]cachedLookupEntry, len(m.lookupCache)),
	}
	for k, v := range m.searchCache {
		at := m.searchCacheAt[k]
		if at.IsZero() {
			at = now
		}
		if isFreshTimestamp(now, at, searchCacheTTL) {
			disk.Searches[k] = cachedSearchEntry{Results: v, SavedAt: at}
		}
	}
	for k, v := range m.repoBrowseCache {
		at := m.repoBrowseCacheAt[k]
		if at.IsZero() {
			at = now
		}
		if isFreshTimestamp(now, at, repoBrowseCacheTTL) {
			disk.Repos[k] = cachedRepoEntry{Items: v, SavedAt: at}
		}
	}
	for k, v := range m.lookupCache {
		if v.Partial {
			continue
		}
		at := m.lookupCacheAt[k]
		if at.IsZero() {
			at = now
		}
		if isFreshTimestamp(now, at, lookupCacheTTL) {
			disk.Lookups[k] = cachedLookupEntry{Detail: v, SavedAt: at}
		}
	}
	data, err := json.Marshal(disk)
	if err != nil || len(data) > discoverDiskCacheMaxSize {
		return
	}
	if err := os.MkdirAll(m.cacheDir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(m.cacheDir, ".discover-cache-*.tmp")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return
	}
	if err := os.Rename(tmpPath, filepath.Join(m.cacheDir, discoverDiskCacheFile)); err != nil {
		os.Remove(tmpPath)
	}
}
