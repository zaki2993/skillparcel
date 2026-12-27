package tui

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/registry"
	"github.com/zaki2993/skillparcel/internal/skills"
)

const (
	viewerFetchTimeout = 15 * time.Second
	maxViewerBanner    = 3
)

type viewerSource int

const (
	viewerFromMemory viewerSource = iota
	viewerFromDisk
	viewerFromDiscover
)

type viewerFile struct {
	Path         string // Display path relative to skill folder.
	RemotePath   string // Path relative to repository root (Discover only).
	Exec         bool
	Size         int64
	Loaded       bool
	Loading      bool
	LoadSeq      int
	TooLarge     bool
	Symlink      bool
	LoadErr      string
	Data         []byte
	Binary       bool
	Findings     []skills.Finding
	RiskLines    map[int]skills.Severity
	DisplayLines []string
}

type viewerSkill struct {
	Name     string
	Subtitle string
	Source   viewerSource
	Files    []viewerFile
	FileIdx  int
	Scroll   int
	Repo     github.Repo
	Ref      string
	Dir      string
	Loading  bool
	LoadErr  string
	Note     string
}

type viewerState struct {
	seq      int
	skills   []viewerSkill
	skillIdx int
}

type viewerDiscoverLoadedMsg struct {
	seq   int
	repo  github.Repo
	ref   string
	dir   string
	files []viewerFile
	note  string
	err   error
}

type viewerFileLoadedMsg struct {
	seq      int
	fileSeq  int
	skillIdx int
	path     string
	data     []byte
	err      error
}

// Discover folder listing cache (in memory, keyed by base URL + repo + ref + dir).
const (
	folderListCacheTTL = 5 * time.Minute
	folderListMaxSize  = 64
)

type cachedFolderList struct {
	files     []github.FolderFile
	truncated bool
	expiresAt time.Time
}

var (
	folderListMu    sync.Mutex
	folderListCache = make(map[string]cachedFolderList)
)

func listFolderFilesCached(ctx context.Context, r github.Repo, ref, dir string) ([]github.FolderFile, bool, error) {
	key := strings.ToLower(strings.TrimRight(github.BaseURL, "/")) + "\x00" +
		strings.ToLower(r.String()) + "\x00" + ref + "\x00" + dir
	now := time.Now()
	folderListMu.Lock()
	if c, ok := folderListCache[key]; ok && now.Before(c.expiresAt) {
		files := slices.Clone(c.files)
		trunc := c.truncated
		folderListMu.Unlock()
		return files, trunc, nil
	}
	folderListMu.Unlock()

	files, trunc, err := github.ListFolderFiles(ctx, r, ref, dir)
	if err != nil {
		return nil, false, err
	}
	folderListMu.Lock()
	if len(folderListCache) >= folderListMaxSize {
		for k, v := range folderListCache {
			if !now.Before(v.expiresAt) {
				delete(folderListCache, k)
			}
		}
		if len(folderListCache) >= folderListMaxSize {
			clear(folderListCache)
		}
	}
	folderListCache[key] = cachedFolderList{
		files:     slices.Clone(files),
		truncated: trunc,
		expiresAt: now.Add(folderListCacheTTL),
	}
	folderListMu.Unlock()
	return files, trunc, nil
}

func sortViewerFiles(files []viewerFile) {
	rank := func(f viewerFile) int {
		if strings.EqualFold(f.Path, "SKILL.md") {
			return 0
		}
		if f.Exec || strings.HasPrefix(f.Path, "scripts/") {
			return 1
		}
		return 2
	}
	slices.SortStableFunc(files, func(a, b viewerFile) int {
		if r := cmp.Compare(rank(a), rank(b)); r != 0 {
			return r
		}
		if c := strings.Compare(strings.ToLower(a.Path), strings.ToLower(b.Path)); c != 0 {
			return c
		}
		return strings.Compare(a.Path, b.Path)
	})
}

func populateViewerFile(vf *viewerFile, data []byte) {
	vf.Loaded = true
	vf.Loading = false
	vf.LoadErr = ""
	vf.Data = data
	vf.Size = int64(len(data))
	vf.Findings = skills.AuditFile(vf.Path, vf.Exec, data)
	vf.Binary = skills.IsBinary(data)
	vf.RiskLines = make(map[int]skills.Severity)
	for _, f := range vf.Findings {
		if !f.IsRisk() || f.Line <= 0 {
			continue
		}
		prev, ok := vf.RiskLines[f.Line]
		if !ok || (f.Severity == skills.SeverityHigh && prev != skills.SeverityHigh) {
			vf.RiskLines[f.Line] = f.Severity
		}
	}
	if !vf.Binary {
		vf.DisplayLines = sanitizeViewerText(data)
	} else {
		vf.DisplayLines = nil
	}
}

func viewerFilesFromSkill(s *skills.Skill) []viewerFile {
	if s == nil {
		return nil
	}
	out := make([]viewerFile, 0, len(s.Files))
	for _, f := range s.Files {
		if f.Dir {
			continue
		}
		vf := viewerFile{
			Path: f.Path,
			Exec: f.Exec,
		}
		if len(f.Data) > skills.MaxViewFileBytes {
			vf.Loaded = true
			vf.Size = int64(len(f.Data))
			vf.TooLarge = true
			vf.Findings = skills.AuditFile(f.Path, f.Exec, f.Data)
		} else {
			populateViewerFile(&vf, f.Data)
		}
		out = append(out, vf)
	}
	sortViewerFiles(out)
	return out
}

func viewerFilesFromViewEntries(entries []skills.ViewEntry) []viewerFile {
	out := make([]viewerFile, 0, len(entries))
	for _, e := range entries {
		vf := viewerFile{
			Path:     e.Path,
			Exec:     e.Exec,
			Size:     e.Size,
			Loaded:   true,
			TooLarge: e.TooLarge,
			Symlink:  e.Symlink,
		}
		if e.TooLarge || e.Symlink {
			vf.Findings = skills.AuditFile(e.Path, e.Exec, nil)
		} else {
			populateViewerFile(&vf, e.Data)
		}
		out = append(out, vf)
	}
	sortViewerFiles(out)
	return out
}

func (m *Model) cancelViewerFetch() {
	if m.viewerCancel != nil {
		m.viewerCancel()
		m.viewerCancel = nil
	}
	if m.viewer != nil {
		for si := range m.viewer.skills {
			for fi := range m.viewer.skills[si].Files {
				if m.viewer.skills[si].Files[fi].Loading {
					m.viewer.skills[si].Files[fi].Loading = false
					m.viewer.skills[si].Files[fi].LoadSeq++
				}
			}
		}
	}
}

func (m *Model) closeViewer() {
	m.cancelViewerFetch()
	m.viewerSeq++
	m.viewer = nil
}

func (m *Model) openInstallPreviewViewer() {
	entries := m.modal.installEntries
	if len(entries) == 0 {
		return
	}
	depIndices := m.installDepIndices()
	startEntryIdx := 0
	if len(depIndices) > 0 && m.modal.depCursor >= 0 && m.modal.depCursor < len(depIndices) {
		startEntryIdx = depIndices[m.modal.depCursor]
	}

	var list []viewerSkill
	startSkillIdx := 0
	for i, e := range entries {
		if e.Prepared.Skill == nil {
			continue
		}
		if i == startEntryIdx {
			startSkillIdx = len(list)
		}
		subtitle := "in-memory preview"
		if e.Prepared.IsDep {
			subtitle = "dependency · in-memory preview"
		}
		list = append(list, viewerSkill{
			Name:     e.Prepared.Skill.Name,
			Subtitle: subtitle,
			Source:   viewerFromMemory,
			Files:    viewerFilesFromSkill(e.Prepared.Skill),
		})
	}
	if len(list) == 0 {
		return
	}
	m.cancelViewerFetch()
	m.viewerSeq++
	m.viewer = &viewerState{
		seq:      m.viewerSeq,
		skills:   list,
		skillIdx: startSkillIdx,
	}
}

func (m *Model) openInstalledViewer() {
	if m.installedCursor < 0 || m.installedCursor >= len(m.installedItems) {
		m.setStatus("No skill selected.", statusToneWarn)
		return
	}
	item := m.installedItems[m.installedCursor]
	dir := item.ReadableDir
	subtitle := shortPath(m.home, dir)
	if dir == "" && item.Managed && m.cacheDir != "" && item.Hash != "" {
		candidate := filepath.Join(m.cacheDir, item.Hash, item.Name)
		if entries, trunc, err := skills.ReadForView(candidate); err == nil {
			var note string
			if trunc {
				note = fmt.Sprintf("Showing first %d files.", skills.MaxViewFiles)
			}
			m.cancelViewerFetch()
			m.viewerSeq++
			m.viewer = &viewerState{
				seq: m.viewerSeq,
				skills: []viewerSkill{{
					Name:     item.Name,
					Subtitle: "cached copy",
					Source:   viewerFromDisk,
					Files:    viewerFilesFromViewEntries(entries),
					Note:     note,
				}},
			}
			return
		}
	}
	if dir == "" {
		m.setStatus(fmt.Sprintf("No readable copy of %s found on disk.", sanitizeOneLine(item.Name)), statusToneWarn)
		return
	}
	entries, trunc, err := skills.ReadForView(dir)
	if err != nil && item.Managed && m.cacheDir != "" && item.Hash != "" {
		candidate := filepath.Join(m.cacheDir, item.Hash, item.Name)
		if centries, ctrunc, cerr := skills.ReadForView(candidate); cerr == nil {
			entries, trunc, err = centries, ctrunc, nil
			subtitle = "cached copy"
		}
	}
	if err != nil {
		m.setStatus(fmt.Sprintf("Cannot view %s: %s", sanitizeOneLine(item.Name), sanitizeOneLine(err.Error())), statusToneErr)
		return
	}
	var note string
	if trunc {
		note = fmt.Sprintf("Showing first %d files.", skills.MaxViewFiles)
	}
	m.cancelViewerFetch()
	m.viewerSeq++
	m.viewer = &viewerState{
		seq: m.viewerSeq,
		skills: []viewerSkill{{
			Name:     item.Name,
			Subtitle: subtitle,
			Source:   viewerFromDisk,
			Files:    viewerFilesFromViewEntries(entries),
			Note:     note,
		}},
	}
}

func (m *Model) openDiscoverViewer() tea.Cmd {
	if len(m.discoverItems) == 0 || m.discoverCursor < 0 || m.discoverCursor >= len(m.discoverItems) {
		m.setStatus("No skill selected.", statusToneWarn)
		return nil
	}
	item := m.discoverItems[m.discoverCursor]
	m.cancelViewerFetch()
	m.viewerSeq++
	seq := m.viewerSeq
	ctx, cancel := context.WithTimeout(context.Background(), viewerFetchTimeout)
	m.viewerCancel = cancel
	subtitle := item.Repo
	if item.Path != "" && item.Path != "." {
		subtitle += "/" + item.Path
	}
	m.viewer = &viewerState{
		seq: seq,
		skills: []viewerSkill{{
			Name:     item.Name,
			Subtitle: subtitle,
			Source:   viewerFromDiscover,
			Loading:  true,
		}},
	}
	lookupFn := m.lookupFn
	return func() tea.Msg {
		return fetchDiscoverViewer(ctx, seq, item, lookupFn)
	}
}

func fetchDiscoverViewer(ctx context.Context, seq int, item DiscoverItem, lookupFn func(context.Context, string, string) (registry.Detail, error)) viewerDiscoverLoadedMsg {
	repoStr := strings.TrimSpace(item.Repo)
	skillDir := strings.TrimSpace(item.Path)
	skillID := strings.TrimSpace(item.SkillID)

	var lookupErr error
	if skillDir == "" && lookupFn != nil && repoStr != "" {
		d, err := lookupFn(ctx, repoStr, skillID)
		lookupErr = err
		if err == nil {
			if d.Repo != "" {
				repoStr = d.Repo
			}
			if d.Path != "" {
				skillDir = d.Path
			}
		}
	}

	repo, ok := github.Parse(repoStr)
	if !ok {
		return viewerDiscoverLoadedMsg{seq: seq, err: fmt.Errorf("invalid GitHub repository %q", item.Repo)}
	}
	if skillDir == "" && lookupErr != nil {
		return viewerDiscoverLoadedMsg{seq: seq, err: lookupErr}
	}
	ref := "HEAD"
	if snap, err := registry.FetchRepoSnapshot(ctx, repo); err == nil {
		if snap.Meta.Owner != "" && snap.Meta.Name != "" {
			repo = github.Repo{Owner: snap.Meta.Owner, Name: snap.Meta.Name}
		}
		if snap.Meta.DefaultBranch != "" {
			ref = snap.Meta.DefaultBranch
		}
	}
	if skillDir == "" {
		return viewerDiscoverLoadedMsg{seq: seq, err: fmt.Errorf("could not locate SKILL.md path for %s in %s", item.Name, repo)}
	}
	cleanDir := path.Clean(strings.TrimSuffix(skillDir, "/"))
	if cleanDir == ".." || strings.HasPrefix(cleanDir, "../") || path.IsAbs(cleanDir) {
		return viewerDiscoverLoadedMsg{seq: seq, err: fmt.Errorf("unsafe skill path %q", skillDir)}
	}

	skillMDPath := "SKILL.md"
	if cleanDir != "." {
		skillMDPath = cleanDir + "/SKILL.md"
	}

	var (
		rawMD     []byte
		rawErr    error
		folder    []github.FolderFile
		truncated bool
		listErr   error
		wg        sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		rawMD, rawErr = github.FetchRawFile(ctx, repo, ref, skillMDPath)
	}()
	go func() {
		defer wg.Done()
		folder, truncated, listErr = listFolderFilesCached(ctx, repo, ref, cleanDir)
	}()
	wg.Wait()

	if rawErr != nil && listErr != nil {
		return viewerDiscoverLoadedMsg{seq: seq, err: rawErr}
	}

	var note string
	if rawErr != nil {
		note = "Could not load SKILL.md (" + sanitizeOneLine(rawErr.Error()) + ")."
	} else if listErr != nil {
		note = "Could not list extra files (" + sanitizeOneLine(listErr.Error()) + ")."
	} else if truncated {
		note = "Repository file list was truncated by GitHub."
	}

	prefix := ""
	if cleanDir != "." {
		prefix = cleanDir + "/"
	}
	var files []viewerFile
	hasSkillMD := false
	for _, entry := range folder {
		if len(files) >= skills.MaxViewFiles {
			if note == "" {
				note = fmt.Sprintf("Showing first %d files.", skills.MaxViewFiles)
			}
			break
		}
		rel := strings.TrimPrefix(entry.Path, prefix)
		vf := viewerFile{
			Path:       rel,
			RemotePath: entry.Path,
			Exec:       entry.Exec,
			Findings:   skills.AuditFile(rel, entry.Exec, nil),
		}
		if strings.EqualFold(rel, "SKILL.md") && rawErr == nil {
			populateViewerFile(&vf, rawMD)
			hasSkillMD = true
		}
		files = append(files, vf)
	}
	if !hasSkillMD && rawErr == nil {
		vf := viewerFile{
			Path:       "SKILL.md",
			RemotePath: skillMDPath,
		}
		populateViewerFile(&vf, rawMD)
		if len(files) >= skills.MaxViewFiles {
			files[len(files)-1] = vf
			if note == "" {
				note = fmt.Sprintf("Showing first %d files.", skills.MaxViewFiles)
			}
		} else {
			files = append(files, vf)
		}
	}
	sortViewerFiles(files)

	return viewerDiscoverLoadedMsg{
		seq:   seq,
		repo:  repo,
		ref:   ref,
		dir:   cleanDir,
		files: files,
		note:  note,
	}
}

func (m *Model) maybeLoadViewerCurrentFile() tea.Cmd {
	if m.viewer == nil || m.viewer.skillIdx < 0 || m.viewer.skillIdx >= len(m.viewer.skills) {
		return nil
	}
	vs := &m.viewer.skills[m.viewer.skillIdx]
	if vs.Source != viewerFromDiscover || vs.FileIdx < 0 || vs.FileIdx >= len(vs.Files) {
		return nil
	}
	vf := &vs.Files[vs.FileIdx]
	if vf.Loaded || vf.Loading || vf.RemotePath == "" {
		return nil
	}
	m.cancelViewerFetch()
	vf.Loading = true
	vf.LoadErr = ""
	vf.LoadSeq++
	fileSeq := vf.LoadSeq
	seq := m.viewer.seq
	skillIdx := m.viewer.skillIdx
	repo := vs.Repo
	ref := vs.Ref
	displayPath := vf.Path
	remotePath := vf.RemotePath
	ctx, cancel := context.WithTimeout(context.Background(), viewerFetchTimeout)
	m.viewerCancel = cancel
	return func() tea.Msg {
		data, err := github.FetchRawFile(ctx, repo, ref, remotePath)
		return viewerFileLoadedMsg{
			seq:      seq,
			fileSeq:  fileSeq,
			skillIdx: skillIdx,
			path:     displayPath,
			data:     data,
			err:      err,
		}
	}
}

func (m Model) updateViewerAsync(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.viewer == nil {
		return m, nil
	}
	switch msg := msg.(type) {
	case viewerDiscoverLoadedMsg:
		if msg.seq != m.viewer.seq || len(m.viewer.skills) == 0 {
			return m, nil
		}
		m.cancelViewerFetch()
		vs := &m.viewer.skills[0]
		vs.Loading = false
		if msg.err != nil {
			vs.LoadErr = sanitizeOneLine(msg.err.Error())
			return m, nil
		}
		vs.LoadErr = ""
		vs.Repo = msg.repo
		vs.Ref = msg.ref
		vs.Dir = msg.dir
		vs.Files = msg.files
		vs.Note = msg.note
		vs.FileIdx = 0
		vs.Scroll = 0
		subtitle := msg.repo.String()
		if msg.dir != "" && msg.dir != "." {
			subtitle += "/" + msg.dir
		}
		if msg.ref != "" && msg.ref != "HEAD" {
			subtitle += " @ " + formatViewerRef(msg.ref)
		}
		vs.Subtitle = subtitle
		return m, m.maybeLoadViewerCurrentFile()

	case viewerFileLoadedMsg:
		if msg.seq != m.viewer.seq || msg.skillIdx < 0 || msg.skillIdx >= len(m.viewer.skills) {
			return m, nil
		}
		vs := &m.viewer.skills[msg.skillIdx]
		for i := range vs.Files {
			if vs.Files[i].Path != msg.path {
				continue
			}
			if msg.fileSeq != vs.Files[i].LoadSeq || errors.Is(msg.err, context.Canceled) {
				return m, nil
			}
			vs.Files[i].Loading = false
			if msg.err != nil {
				vs.Files[i].LoadErr = sanitizeOneLine(msg.err.Error())
				return m, nil
			}
			populateViewerFile(&vs.Files[i], msg.data)
			return m, nil
		}
	}
	return m, nil
}

func (m Model) updateViewer(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyPressMsg)
	if !ok || m.viewer == nil {
		return m, nil
	}
	switch {
	case key.Matches(km, m.keys.ForceQ):
		m.cancelViewerFetch()
		return m, tea.Quit
	case key.Matches(km, m.keys.Cancel), key.Matches(km, m.keys.View):
		m.closeViewer()
		return m, nil
	case key.Matches(km, m.keys.PrevCat):
		if len(m.viewer.skills) > 1 {
			m.viewer.skillIdx = (m.viewer.skillIdx + len(m.viewer.skills) - 1) % len(m.viewer.skills)
			return m, m.maybeLoadViewerCurrentFile()
		}
	case key.Matches(km, m.keys.NextCat):
		if len(m.viewer.skills) > 1 {
			m.viewer.skillIdx = (m.viewer.skillIdx + 1) % len(m.viewer.skills)
			return m, m.maybeLoadViewerCurrentFile()
		}
	case key.Matches(km, m.keys.Left), key.Matches(km, m.keys.PrevTab):
		vs := &m.viewer.skills[m.viewer.skillIdx]
		if len(vs.Files) > 1 {
			vs.FileIdx = (vs.FileIdx + len(vs.Files) - 1) % len(vs.Files)
			vs.Scroll = 0
			return m, m.maybeLoadViewerCurrentFile()
		}
	case key.Matches(km, m.keys.Right), key.Matches(km, m.keys.NextTab):
		vs := &m.viewer.skills[m.viewer.skillIdx]
		if len(vs.Files) > 1 {
			vs.FileIdx = (vs.FileIdx + 1) % len(vs.Files)
			vs.Scroll = 0
			return m, m.maybeLoadViewerCurrentFile()
		}
	case key.Matches(km, m.keys.Up):
		m.scrollViewer(-1)
	case key.Matches(km, m.keys.Down):
		m.scrollViewer(1)
	case key.Matches(km, m.keys.PgUp):
		m.scrollViewer(-m.viewerPageStep())
	case key.Matches(km, m.keys.PgDown):
		m.scrollViewer(m.viewerPageStep())
	case key.Matches(km, m.keys.Top):
		if vs := m.activeViewerSkill(); vs != nil {
			vs.Scroll = 0
		}
	case key.Matches(km, m.keys.Bottom):
		if vs := m.activeViewerSkill(); vs != nil {
			vs.Scroll = m.viewerMaxScroll()
		}
	}
	return m, nil
}

func (m *Model) activeViewerSkill() *viewerSkill {
	if m.viewer == nil || m.viewer.skillIdx < 0 || m.viewer.skillIdx >= len(m.viewer.skills) {
		return nil
	}
	return &m.viewer.skills[m.viewer.skillIdx]
}

func (m Model) viewerPageStep() int {
	_, contentH := m.panelContentSize()
	return max(3, contentH-6)
}

func (m Model) viewerMaxScroll() int {
	contentW, contentH := m.panelContentSize()
	_, _, maxScroll := m.layoutViewerBody(contentW, contentH)
	return maxScroll
}

func (m *Model) scrollViewer(delta int) {
	vs := m.activeViewerSkill()
	if vs == nil {
		return
	}
	maxS := m.viewerMaxScroll()
	vs.Scroll = min(maxS, max(0, vs.Scroll+delta))
}

func (m Model) renderViewer(width, height int) string {
	vs := m.activeViewerSkill()
	if vs == nil {
		return ""
	}
	header, lines, _ := m.layoutViewerBody(width, height)
	out := append(header, lines...)
	return fitLines(out, height)
}

func formatViewerRef(ref string) string {
	if len(ref) == 40 {
		allHex := true
		for i := range len(ref) {
			c := ref[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				allHex = false
				break
			}
		}
		if allHex {
			return ref[:7]
		}
	}
	return ref
}

func (m Model) layoutViewerBody(width, height int) (header []string, bodyLines []string, maxScroll int) {
	vs := m.activeViewerSkill()
	if vs == nil || height <= 0 {
		return nil, nil, 0
	}

	safeName := sanitizeOneLine(vs.Name)
	safeSub := sanitizeOneLine(vs.Subtitle)
	safeNote := sanitizeOneLine(vs.Note)

	titleParts := []string{safeName}
	if len(m.viewer.skills) > 1 {
		titleParts = append(titleParts, fmt.Sprintf("skill %d of %d", m.viewer.skillIdx+1, len(m.viewer.skills)))
	}
	titleText := strings.Join(titleParts, " · ")
	leftTitle := m.theme.title.Render(titleText)
	var rightInfo string
	if len(vs.Files) > 0 {
		rightInfo = fmt.Sprintf("file %d of %d", vs.FileIdx+1, len(vs.Files))
	}
	if rightInfo != "" && lipgloss.Width(leftTitle)+2+lipgloss.Width(rightInfo) <= width {
		gap := width - lipgloss.Width(leftTitle) - lipgloss.Width(rightInfo)
		header = append(header, leftTitle+strings.Repeat(" ", gap)+m.theme.muted.Render(rightInfo))
	} else {
		header = append(header, m.theme.title.Render(truncateWidth(titleText, width)))
	}

	noteInline := false
	if height >= 6 && safeSub != "" {
		sub := safeSub
		if safeNote != "" && lipgloss.Width(sub)+3+lipgloss.Width(safeNote) <= width {
			sub += " · " + safeNote
			noteInline = true
		}
		header = append(header, m.theme.muted.Render(truncateWidth(sub, width)))
	}

	if len(vs.Files) > 0 && height >= 4 {
		header = append(header, m.renderViewerFileBar(*vs, width))
	}
	if height >= 5 {
		header = append(header, m.hairline(width))
	}

	var vf *viewerFile
	if len(vs.Files) > 0 && vs.FileIdx >= 0 && vs.FileIdx < len(vs.Files) {
		vf = &vs.Files[vs.FileIdx]
	}

	// Compact warning banner for flagged files, keeping at least 1 body line.
	if vf != nil && height >= 8 {
		maxBanner := max(0, height-len(header)-1)
		risks := skills.RiskFindings(vf.Findings)
		if len(risks) > 0 && maxBanner > 0 {
			header = append(header, m.renderViewerBanner(risks, width, maxBanner)...)
		}
		if safeNote != "" && !noteInline && len(header) < height-1 {
			header = append(header, m.theme.statusWarn.Render(truncateWidth("! "+safeNote, width)))
		}
	}

	avail := max(1, height-len(header))

	var allLines []string
	switch {
	case vs.Loading:
		allLines = []string{m.theme.muted.Render(truncateWidth("Loading SKILL.md and file list from GitHub…", width))}
	case vs.LoadErr != "":
		for _, w := range wrapWords("Cannot load skill files: "+sanitizeOneLine(vs.LoadErr), width) {
			allLines = append(allLines, m.theme.statusErr.Render(w))
		}
	case vf == nil:
		allLines = []string{m.theme.muted.Render(truncateWidth("No viewable files found.", width))}
	case vf.Symlink:
		allLines = []string{m.theme.statusWarn.Render(truncateWidth("Symbolic link skipped for safety. Skillparcel never follows links.", width))}
	case vf.TooLarge:
		allLines = []string{m.theme.statusWarn.Render(truncateWidth(fmt.Sprintf("File is too large to preview (%d KB > %d KB limit).", (vf.Size+1023)/1024, skills.MaxViewFileBytes/1024), width))}
	case vf.Loading:
		allLines = []string{m.theme.muted.Render(truncateWidth("Loading "+sanitizeOneLine(vf.Path)+" from GitHub…", width))}
	case vf.LoadErr != "":
		for _, w := range wrapWords("Cannot load "+sanitizeOneLine(vf.Path)+": "+sanitizeOneLine(vf.LoadErr), width) {
			allLines = append(allLines, m.theme.statusErr.Render(w))
		}
	case vf.Binary:
		allLines = []string{m.theme.muted.Render(truncateWidth(fmt.Sprintf("Binary or non-UTF-8 file (%d bytes). Preview hidden for safety.", len(vf.Data)), width))}
	case len(vf.Data) == 0:
		allLines = []string{m.theme.muted.Render("(empty file)")}
	default:
		allLines = m.renderViewerCodeLines(*vf, width)
	}

	scrollReserve := 0
	if len(allLines) > avail && avail >= 3 {
		scrollReserve = 1
	}
	winH := max(1, avail-scrollReserve)
	maxScroll = max(0, len(allLines)-winH)
	scroll := min(maxScroll, max(0, vs.Scroll))

	end := min(len(allLines), scroll+winH)
	bodyLines = append(bodyLines, allLines[scroll:end]...)
	if scrollReserve == 1 {
		for len(bodyLines) < winH {
			bodyLines = append(bodyLines, "")
		}
		ind := fmt.Sprintf("lines %d–%d of %d", scroll+1, end, len(allLines))
		bodyLines = append(bodyLines, m.theme.muted.Render(truncateWidth(ind, width)))
	}
	return header, bodyLines, maxScroll
}

func (m Model) renderViewerFileBar(vs viewerSkill, width int) string {
	chips := make([]string, len(vs.Files))
	chipW := make([]int, len(vs.Files))
	for i, f := range vs.Files {
		safePath := sanitizeOneLine(f.Path)
		prefix := ""
		maxLabelW := 28
		if skills.HasRisk(f.Findings) {
			prefix = "! "
			maxLabelW = 26
		}
		label := safePath
		if lipgloss.Width(label) > maxLabelW {
			label = truncateTailWidth(label, maxLabelW)
		}
		label = prefix + label
		var rendered string
		if i == vs.FileIdx {
			rendered = m.theme.chipActive.Render(label)
		} else {
			rendered = m.theme.chipInactive.Render(label)
		}
		chips[i] = rendered
		chipW[i] = lipgloss.Width(rendered)
	}

	// Keep active chip visible while reserving space for ‹ and › indicators.
	lo, hi := vs.FileIdx, vs.FileIdx
	used := chipW[lo]
	for {
		expanded := false
		if lo > 0 {
			nextTotal := used + 1 + chipW[lo-1]
			nextW := nextTotal
			if lo-1 > 0 {
				nextW += 2
			}
			if hi < len(chips)-1 {
				nextW += 2
			}
			if nextW <= width {
				lo--
				used = nextTotal
				expanded = true
			}
		}
		if hi < len(chips)-1 {
			nextTotal := used + 1 + chipW[hi+1]
			nextW := nextTotal
			if lo > 0 {
				nextW += 2
			}
			if hi+1 < len(chips)-1 {
				nextW += 2
			}
			if nextW <= width {
				hi++
				used = nextTotal
				expanded = true
			}
		}
		if !expanded {
			break
		}
	}
	parts := make([]string, 0, hi-lo+3)
	if lo > 0 {
		parts = append(parts, m.theme.muted.Render("‹"))
	}
	parts = append(parts, chips[lo:hi+1]...)
	if hi < len(chips)-1 {
		parts = append(parts, m.theme.muted.Render("›"))
	}
	return truncateStyledLine(strings.Join(parts, " "), width)
}

func truncateTailWidth(s string, maxW int) string {
	if maxW <= 1 {
		return "…"
	}
	if lipgloss.Width(s) <= maxW {
		return s
	}
	runes := []rune(s)
	w := 0
	cut := len(runes)
	for cut > 0 {
		rw := lipgloss.Width(string(runes[cut-1]))
		if w+rw > maxW-1 {
			break
		}
		w += rw
		cut--
	}
	return "…" + string(runes[cut:])
}

func (m Model) renderViewerBanner(risks []skills.Finding, width, maxLines int) []string {
	var lines []string
	capLines := min(maxViewerBanner, maxLines)
	needOverflow := len(risks) > capLines && maxLines >= 2
	shown := min(len(risks), capLines)
	if needOverflow {
		shown = min(len(risks), capLines-1)
	}
	for _, f := range risks[:shown] {
		prefix := fmt.Sprintf("! [%s] ", f.Severity)
		if f.Line > 0 {
			prefix += fmt.Sprintf("line %d: ", f.Line)
		}
		msg := prefix + sanitizeOneLine(f.Message)
		style := m.theme.statusWarn
		if f.Severity == skills.SeverityHigh {
			style = m.theme.statusErr
		}
		lines = append(lines, style.Render(truncateWidth(msg, width)))
	}
	if extra := len(risks) - shown; extra > 0 && len(lines) < maxLines {
		lines = append(lines, m.theme.statusWarn.Render(truncateWidth(fmt.Sprintf("  +%d more static safety %s in this file", extra, pluralize(extra, "warning", "warnings")), width)))
	}
	return lines
}

func (m Model) renderViewerCodeLines(vf viewerFile, width int) []string {
	showGutter := width >= 12
	numW := max(3, len(fmt.Sprintf("%d", len(vf.DisplayLines))))
	sep := " │ "
	gutterW := 0
	if showGutter {
		gutterW = numW + lipgloss.Width(sep)
	}
	textW := max(1, width-gutterW)
	blankGutter := ""
	if showGutter {
		blankGutter = m.theme.muted.Render(strings.Repeat(" ", numW) + sep)
	}

	out := make([]string, 0, len(vf.DisplayLines))
	for i, rawLine := range vf.DisplayLines {
		lineNum := i + 1
		sev, flagged := vf.RiskLines[lineNum]
		numStr := fmt.Sprintf("%*d", numW, lineNum)
		numStyle := m.theme.muted
		textStyle := m.theme.body
		if flagged {
			if sev == skills.SeverityHigh {
				numStyle = m.theme.statusErr
			} else {
				numStyle = m.theme.statusWarn
			}
			textStyle = m.theme.bodyBold
		}
		chunks := softWrapWidth(rawLine, textW)
		for ci, chunk := range chunks {
			g := blankGutter
			if showGutter && ci == 0 {
				g = numStyle.Render(numStr) + m.theme.muted.Render(sep)
			}
			out = append(out, g+textStyle.Render(chunk))
		}
	}
	return out
}

// softWrapWidth splits a line after a space when it can. It keeps every character.
func softWrapWidth(s string, maxW int) []string {
	if maxW <= 0 || s == "" || lipgloss.Width(s) <= maxW {
		return []string{s}
	}
	var out []string
	runes := []rune(s)
	for len(runes) > 0 {
		w, end, space := 0, 0, 0
		for end < len(runes) {
			rw := lipgloss.Width(string(runes[end]))
			if end > 0 && w+rw > maxW {
				break
			}
			w += rw
			end++
			if runes[end-1] == ' ' && w > maxW/3 {
				space = end
			}
		}
		if end < len(runes) && space > 0 {
			end = space
		}
		out = append(out, string(runes[:end]))
		runes = runes[end:]
	}
	return out
}

// sanitizeViewerText neutralizes ANSI/terminal escape sequences, carriage
// returns, hidden Unicode, and control characters so file contents cannot
// spoof or control the user's terminal.
func sanitizeViewerText(data []byte) []string {
	if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		data = data[3:]
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	rawLines := strings.Split(text, "\n")
	out := make([]string, len(rawLines))
	for i, line := range rawLines {
		out[i] = sanitizeViewerLine(line)
	}
	return out
}

func sanitizeViewerLine(line string) string {
	var b strings.Builder
	b.Grow(len(line))
	for i := 0; i < len(line); {
		c := line[i]
		// Neutralize ESC sequences (CSI, OSC, DCS/APC/PM, or 2-byte escapes).
		if c == 0x1b {
			b.WriteString("‹ESC›")
			i = skipEscapeSeq(line, i)
			continue
		}
		if c == '\r' {
			b.WriteString("‹CR›")
			i++
			continue
		}
		if c == '\t' {
			b.WriteString("    ")
			i++
			continue
		}
		if c < 0x20 || c == 0x7f {
			fmt.Fprintf(&b, "‹0x%02X›", c)
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		if r == utf8.RuneError && size == 1 {
			fmt.Fprintf(&b, "‹0x%02X›", c)
			i++
			continue
		}
		switch {
		case r >= 0x80 && r <= 0x9f:
			fmt.Fprintf(&b, "‹0x%02X›", r)
		case skills.IsHiddenUnicode(r):
			fmt.Fprintf(&b, "<U+%04X>", r)
		default:
			b.WriteRune(r)
		}
		i += size
	}
	return b.String()
}

func skipEscapeSeq(s string, start int) int {
	n := len(s)
	if start+1 >= n {
		return n
	}
	next := s[start+1]
	switch next {
	case '[': // CSI: ESC [ params(0x30..0x3F) intermediates(0x20..0x2F) final(0x40..0x7E)
		for j := start + 2; j < n; j++ {
			b := s[j]
			if b >= 0x40 && b <= 0x7e {
				return j + 1
			}
			if b < 0x20 || b > 0x3f {
				return start + 2
			}
		}
		// Unterminated CSI: consume only ESC [ so trailing text stays visible.
		return start + 2
	case ']', 'P', '^', '_', 'X': // OSC / DCS / PM / APC / SOS terminated by BEL or ST (ESC \)
		for j := start + 2; j < n; j++ {
			if s[j] == 0x07 {
				return j + 1
			}
			if s[j] == 0x1b && j+1 < n && s[j+1] == '\\' {
				return j + 2
			}
		}
		// Unterminated sequence: consume only the 2-byte introducer so trailing text stays visible.
		return start + 2
	default:
		if next >= 0x20 && next <= 0x7e {
			return start + 2
		}
		return start + 1
	}
}
