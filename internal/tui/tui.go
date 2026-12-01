package tui

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"
	"golang.org/x/term"

	"github.com/pbrdmn/emergency-wikipedia/internal/library"
	appmodel "github.com/pbrdmn/emergency-wikipedia/internal/model"
	"github.com/pbrdmn/emergency-wikipedia/internal/render"
	"github.com/pbrdmn/emergency-wikipedia/internal/store"
)

type screen int

const (
	screenHome screen = iota
	screenResults
	screenArticle
	screenBookmarks
	screenHistory
	screenLinks
	screenHelp
	screenTOC
)

type Fetcher func(context.Context, string) (appmodel.Article, error)

type JobManager interface {
	StartFetchLinks(context.Context, int64, int) (appmodel.Job, error)
	GetJob(context.Context, int64) (appmodel.Job, error)
}

type model struct {
	lib     *library.Library
	ctx     context.Context
	fetcher Fetcher
	jobs    JobManager

	w, h        int
	screen      screen
	prev        screen
	articleRoot screen

	input     textinput.Model
	linkInput textinput.Model
	findInput textinput.Model
	viewport  viewport.Model

	stats            appmodel.Stats
	recentSearches   []string
	results          []appmodel.SearchResult
	selected         int
	lastQuery        string
	article          library.ArticleView
	markdown         string
	links            []appmodel.Link
	showMissingLinks bool
	linkFiltering    bool
	articleStack     []articleState
	bookmarks        []store.Bookmark
	bookmarkFolders  []appmodel.BookmarkFolder
	bookmarkRows     []bookmarkRow
	expanded         map[int64]bool
	folderMode       bool
	folderInput      textinput.Model
	history          []store.HistoryEntry

	status      string
	err         error
	loading     bool
	showImage   bool
	jobID       int64
	jobActive   bool
	linkMode    bool
	linkModeIdx int
	rendered    string
	findActive  bool
	findMatches []int
	findIdx     int
}

type statsMsg struct {
	stats  appmodel.Stats
	recent []string
	err    error
}
type searchMsg struct {
	results []appmodel.SearchResult
	err     error
}
type articleMsg struct {
	view     library.ArticleView
	markdown string
	links    []appmodel.Link
	err      error
}

type articleState struct {
	view     library.ArticleView
	markdown string
	links    []appmodel.Link
	offset   int
}
type bookmarkRow struct {
	Depth    int
	Folder   appmodel.BookmarkFolder
	Entry    store.Bookmark
	IsFolder bool
}

type bookmarksMsg struct {
	items   []store.Bookmark
	folders []appmodel.BookmarkFolder
	err     error
}
type historyMsg struct {
	items []store.HistoryEntry
	err   error
}
type statusMsg string
type errMsg struct{ err error }
type jobMsg struct {
	job appmodel.Job
	err error
}

func Run(ctx context.Context, lib *library.Library, fetcher Fetcher, jobs JobManager) error {
	ti := textinput.New()
	ti.Placeholder = "Search the offline library…"
	ti.CharLimit = 200
	ti.Width = 60
	ti.Focus()
	initialW, initialH := 100, 32
	if w, h, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 0 && h > 0 {
		initialW, initialH = w, h
	}
	fi := textinput.New()
	fi.Placeholder = "Find in article…"
	fi.CharLimit = 120
	fi.Width = 40
	nfi := textinput.New()
	nfi.Placeholder = "New folder name…"
	nfi.CharLimit = 80
	nfi.Width = 40
	li := textinput.New()
	li.Placeholder = "Filter links…"
	li.CharLimit = 100
	li.Width = 50
	m := model{lib: lib, ctx: ctx, fetcher: fetcher, jobs: jobs, input: ti, linkInput: li, findInput: fi, folderInput: nfi, screen: screenHome, w: initialW, h: initialH, showImage: true}
	p := tea.NewProgram(m, tea.WithAltScreen())
	_, err := p.Run()
	return err
}

func (m model) Init() tea.Cmd {
	return m.loadStats()
}

func (m model) loadStats() tea.Cmd {
	return func() tea.Msg {
		st, err := m.lib.Stats(m.ctx)
		recent, _ := m.lib.RecentSearches(m.ctx, 6)
		return statsMsg{st, recent, err}
	}
}

func (m model) search(q string) tea.Cmd {
	return func() tea.Msg {
		res, err := m.lib.Search(m.ctx, q, 30, 0)
		return searchMsg{res, err}
	}
}

func (m model) openArticle(slug string, prev screen) tea.Cmd {
	return func() tea.Msg {
		v, err := m.lib.ViewBySlug(m.ctx, slug)
		if err != nil {
			return articleMsg{err: err}
		}
		_ = m.lib.RecordView(m.ctx, v.Article.ID)
		md, err := render.TerminalMarkdown(v.Article.HTML, max(30, m.w-8))
		if err != nil {
			md = v.Article.Text
		}
		links, _ := m.lib.Store.OutgoingLinks(m.ctx, v.Article.ID)
		return articleMsg{view: v, markdown: md, links: links}
	}
}

func (m model) loadBookmarks() tea.Cmd {
	return func() tea.Msg {
		items, err := m.lib.Bookmarks(m.ctx)
		if err != nil {
			return bookmarksMsg{err: err}
		}
		folders, err := m.lib.Store.BookmarkFolders(m.ctx)
		return bookmarksMsg{items: items, folders: folders, err: err}
	}
}

func (m *model) initExpanded() {
	if m.expanded == nil {
		m.expanded = make(map[int64]bool)
		for _, f := range m.bookmarkFolders {
			m.expanded[f.ID] = true
		}
	}
}

func (m *model) rebuildBookmarkRows() {
	children := map[int64][]appmodel.BookmarkFolder{}
	for _, f := range m.bookmarkFolders {
		children[f.ParentID] = append(children[f.ParentID], f)
	}
	byFolder := map[int64][]store.Bookmark{}
	for _, b := range m.bookmarks {
		byFolder[b.FolderID] = append(byFolder[b.FolderID], b)
	}
	var rows []bookmarkRow
	var walk func(id int64, depth int)
	walk = func(id int64, depth int) {
		for _, b := range byFolder[id] {
			rows = append(rows, bookmarkRow{Depth: depth, Entry: b})
		}
		for _, f := range children[id] {
			rows = append(rows, bookmarkRow{Depth: depth, Folder: f, IsFolder: true})
			if m.expanded[f.ID] {
				walk(f.ID, depth+1)
			}
		}
	}
	walk(0, 0)
	m.bookmarkRows = rows
}

func (m model) selectedBookmarkRow() (bookmarkRow, bool) {
	if m.selected < 0 || m.selected >= len(m.bookmarkRows) {
		return bookmarkRow{}, false
	}
	return m.bookmarkRows[m.selected], true
}

func (m model) loadHistory() tea.Cmd {
	return func() tea.Msg {
		items, err := m.lib.History(m.ctx, 100)
		return historyMsg{items, err}
	}
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.input.Width = max(30, m.w-12)
		m.viewport.Width = max(20, m.w-6)
		m.viewport.Height = max(5, m.h-7)
		m.renderArticle()
		return m, nil
	case statsMsg:
		m.stats = msg.stats
		m.recentSearches = msg.recent
		m.err = msg.err
		return m, nil
	case searchMsg:
		m.loading = false
		m.results = msg.results
		m.selected = 0
		m.err = msg.err
		m.input.Blur()
		return m, nil
	case articleMsg:
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.status = msg.err.Error()
			return m, nil
		}
		m.article = msg.view
		m.markdown = msg.markdown
		m.links = msg.links
		m.screen = screenArticle
		m.linkMode = false
		m.linkModeIdx = 0
		m.input.Blur()
		m.renderArticle()
		m.status = ""
		return m, nil
	case bookmarksMsg:
		m.loading = false
		m.bookmarks = msg.items
		m.bookmarkFolders = msg.folders
		m.initExpanded()
		m.rebuildBookmarkRows()
		m.selected = 0
		m.err = msg.err
		return m, nil
	case historyMsg:
		m.loading = false
		m.history = msg.items
		m.selected = 0
		m.err = msg.err
		return m, nil
	case statusMsg:
		m.status = string(msg)
		return m, nil
	case errMsg:
		m.err = msg.err
		m.status = msg.err.Error()
		return m, nil
	case jobMsg:
		if msg.err != nil {
			m.jobActive = false
			m.status = "Link fetch failed: " + msg.err.Error()
			return m, nil
		}
		m.jobID = msg.job.ID
		m.jobActive = msg.job.Status == "queued" || msg.job.Status == "running"
		if m.jobActive {
			m.status = fmt.Sprintf("Fetching linked articles: %d/%d · %d failed", msg.job.Done, msg.job.Total, msg.job.Failed)
			return m, m.pollJob()
		}
		if m.lib != nil && m.article.Article.ID > 0 {
			if links, err := m.lib.Store.OutgoingLinks(m.ctx, m.article.Article.ID); err == nil {
				m.links = links
			}
		}
		if msg.job.Status == "done" {
			m.status = fmt.Sprintf("Linked articles fetched: %d done, %d failed", msg.job.Done, msg.job.Failed)
		} else {
			m.status = fmt.Sprintf("Link fetch %s: %d done, %d failed", msg.job.Status, msg.job.Done, msg.job.Failed)
		}
		return m, nil
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "ctrl+q":
			return m, tea.Quit
		}
		if msg.String() == "s" && !m.input.Focused() {
			m.articleStack = nil
			m.input.Blur()
			if len(m.results) > 0 {
				m.screen = screenResults
			} else {
				m.screen = screenHome
				m.input.Focus()
			}
			return m, nil
		}
		switch m.screen {
		case screenHome, screenResults:
			return m.updateSearchScreen(msg)
		case screenArticle:
			return m.updateArticleScreen(msg)
		case screenBookmarks:
			return m.updateBookmarksScreen(msg)
		case screenHistory:
			return m.updateListScreen(msg)
		case screenLinks:
			return m.updateLinksScreen(msg)
		case screenTOC:
			return m.updateTOCScreen(msg)
		case screenHelp:
			if msg.String() == "q" || msg.String() == "esc" || msg.String() == "?" || msg.String() == "enter" {
				m.screen = m.prev
			}
			return m, nil
		}
	}
	return m, tea.Batch(cmds...)
}

func (m model) updateSearchScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	focused := m.input.Focused()
	switch msg.String() {
	case "ctrl+b":
		m.screen = screenBookmarks
		m.loading = true
		m.input.Blur()
		return m, m.loadBookmarks()
	case "ctrl+r":
		m.articleStack = nil
		m.articleRoot = m.screen
		m.prev = m.screen
		m.loading = true
		return m, func() tea.Msg {
			v, err := m.lib.Random(m.ctx)
			if err != nil {
				return articleMsg{err: err}
			}
			_ = m.lib.RecordView(m.ctx, v.Article.ID)
			md, _ := render.TerminalMarkdown(v.Article.HTML, max(30, m.w-8))
			links, _ := m.lib.Store.OutgoingLinks(m.ctx, v.Article.ID)
			return articleMsg{view: v, markdown: md, links: links}
		}
	case "/":
		m.screen = screenHome
		m.input.Focus()
		return m, nil
	case "?":
		if !focused || strings.TrimSpace(m.input.Value()) == "" {
			m.prev = m.screen
			m.screen = screenHelp
			return m, nil
		}
	case "enter":
		if m.screen == screenResults && !focused && len(m.results) > 0 {
			return m.openSelectedArticle(screenResults)
		}
		q := strings.TrimSpace(m.input.Value())
		if q == "" {
			return m, nil
		}
		m.lastQuery = q
		m.loading = true
		m.screen = screenResults
		m.input.Blur()
		return m, m.search(q)
	case "esc":
		if m.screen == screenResults {
			m.screen = screenHome
			m.input.Blur()
		} else if focused {
			m.input.Blur()
		} else if m.screen == screenHome {
			return m, tea.Quit
		}
		return m, nil
	case "h":
		if !focused && m.screen == screenResults {
			m.screen = screenHome
			m.input.Focus()
			return m, nil
		}
	case "l":
		if !focused && m.screen == screenResults {
			return m.openSelectedArticle(screenResults)
		}
	case "q":
		if !focused {
			if m.screen == screenResults {
				m.screen = screenHome
				m.input.Blur()
				return m, nil
			}
			if m.screen == screenHome {
				return m, tea.Quit
			}
		}
	case "up", "k":
		if !focused && m.screen == screenResults && len(m.results) > 0 {
			m.selected--
			if m.selected < 0 {
				m.selected = len(m.results) - 1
			}
			return m, nil
		}
	case "down", "j":
		if !focused && m.screen == screenResults && len(m.results) > 0 {
			m.selected++
			if m.selected >= len(m.results) {
				m.selected = 0
			}
			return m, nil
		}
	}
	if focused {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m model) updateArticleScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.findActive {
		return m.updateFind(msg)
	}
	if m.linkMode {
		return m.updateLinkMode(msg)
	}
	switch msg.String() {
	case "q", "esc", "h", "H":
		if m.restoreArticle() {
			return m, nil
		}
		root := m.articleRoot
		if root == screenArticle {
			root = screenResults
		}
		m.screen = root
		if m.screen == screenHome {
			m.input.Focus()
		} else {
			m.input.Blur()
		}
		return m, nil
	case "t":
		if len(m.article.TOC) == 0 {
			m.status = "No sections found"
			return m, nil
		}
		m.prev = screenArticle
		m.screen = screenTOC
		m.selected = 0
		return m, nil
	case "b":
		on, err := m.lib.ToggleBookmark(m.ctx, m.article.Article.ID)
		if err != nil {
			return m, func() tea.Msg { return errMsg{err} }
		}
		m.article.Bookmarked = on
		if on {
			m.status = "Bookmarked"
		} else {
			m.status = "Bookmark removed"
		}
		return m, nil
	case "c":
		md, err := m.lib.Markdown(m.ctx, m.article.Article.ID)
		if err != nil {
			return m, func() tea.Msg { return errMsg{err} }
		}
		if err := copyText(md); err != nil {
			return m, func() tea.Msg { return errMsg{err} }
		}
		m.status = "Article copied to clipboard"
		return m, nil
	case "e":
		md, err := m.lib.Markdown(m.ctx, m.article.Article.ID)
		if err != nil {
			return m, func() tea.Msg { return errMsg{err} }
		}
		name := m.article.Article.Slug + ".md"
		if err := os.WriteFile(name, []byte(md), 0o644); err != nil {
			return m, func() tea.Msg { return errMsg{err} }
		}
		m.status = "Exported " + name
		return m, nil
	case "p":
		data, _, err := m.lib.Export(m.ctx, m.article.Article.Slug, "print")
		if err != nil {
			return m, func() tea.Msg { return errMsg{err} }
		}
		f, err := os.CreateTemp("", "wiki-print-*.html")
		if err != nil {
			return m, func() tea.Msg { return errMsg{err} }
		}
		_, _ = f.Write(data)
		_ = f.Close()
		if err := openBrowser(f.Name()); err != nil {
			return m, func() tea.Msg { return errMsg{err} }
		}
		m.status = "Opened print view"
		return m, nil
	case "o":
		url := m.article.Article.SourceURL
		if url != "" {
			_ = openBrowser(url)
			m.status = "Opened source in browser"
		}
		return m, nil
	case "ctrl+f":
		m.findActive = true
		m.findInput.Focus()
		m.findMatches = nil
		m.findIdx = 0
		m.status = "Find in article: type and press Enter"
		return m, nil
	case "l":
		if len(m.links) == 0 {
			m.status = "No links found in this article"
			return m, nil
		}
		m.linkMode = true
		m.linkModeIdx = 0
		m.renderArticle()
		m.status = m.linkStatus()
		return m, nil
	case "L":
		m.linkMode = false
		m.prev = screenArticle
		m.screen = screenLinks
		m.selected = 0
		m.showMissingLinks = false
		m.linkFiltering = false
		m.linkInput.SetValue("")
		m.linkInput.Blur()
		return m, nil
	case "i":
		if len(m.article.Article.Image) == 0 {
			m.status = "No lead image for this article"
			return m, nil
		}
		offset := m.viewport.YOffset
		m.showImage = !m.showImage
		m.renderArticle()
		m.viewport.SetYOffset(offset)
		if m.showImage {
			m.status = "Lead image shown"
		} else {
			m.status = "Lead image hidden"
		}
		return m, nil
	case " ":
		m.viewport.PageDown()
		return m, nil
	case "shift+space", "B":
		m.viewport.PageUp()
		return m, nil
	case "j":
		m.viewport.LineDown(1)
		return m, nil
	case "k":
		m.viewport.LineUp(1)
		return m, nil
	case "ctrl+d":
		m.viewport.LineDown(max(1, m.viewport.Height/2))
		return m, nil
	case "ctrl+u":
		m.viewport.LineUp(max(1, m.viewport.Height/2))
		return m, nil
	case "r":
		m.articleStack = nil
		m.loading = true
		return m, func() tea.Msg {
			v, err := m.lib.Random(m.ctx)
			if err != nil {
				return articleMsg{err: err}
			}
			_ = m.lib.RecordView(m.ctx, v.Article.ID)
			md, _ := render.TerminalMarkdown(v.Article.HTML, max(30, m.w-8))
			links, _ := m.lib.Store.OutgoingLinks(m.ctx, v.Article.ID)
			return articleMsg{view: v, markdown: md, links: links}
		}
	case "g":
		m.viewport.GotoTop()
		return m, nil
	case "G":
		m.viewport.GotoBottom()
		return m, nil
	case "?":
		m.prev = screenArticle
		m.screen = screenHelp
		return m, nil
	}
	var cmd tea.Cmd
	m.viewport, cmd = m.viewport.Update(msg)
	return m, cmd
}

func (m model) updateFind(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.findActive = false
		m.findInput.Blur()
		m.findMatches = nil
		m.status = ""
		return m, nil
	case "enter":
		if len(m.findMatches) == 0 {
			q := strings.ToLower(strings.TrimSpace(m.findInput.Value()))
			if q == "" {
				return m, nil
			}
			for i, line := range strings.Split(m.rendered, "\n") {
				if strings.Contains(strings.ToLower(stripANSI(line)), q) {
					m.findMatches = append(m.findMatches, i)
				}
			}
			m.findIdx = 0
		} else {
			m.findIdx = (m.findIdx + 1) % len(m.findMatches)
		}
		if len(m.findMatches) == 0 {
			m.status = "No matches"
			return m, nil
		}
		m.viewport.SetYOffset(max(0, m.findMatches[m.findIdx]-2))
		m.status = fmt.Sprintf("Match %d/%d", m.findIdx+1, len(m.findMatches))
		return m, nil
	default:
		var cmd tea.Cmd
		m.findInput, cmd = m.findInput.Update(msg)
		m.findMatches = nil
		return m, cmd
	}
}

func (m model) updateTOCScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	n := len(m.article.TOC)
	switch msg.String() {
	case "q", "esc", "h":
		m.screen = screenArticle
		return m, nil
	case "up", "k":
		m.selected--
		if m.selected < 0 {
			m.selected = max(0, n-1)
		}
	case "down", "j":
		m.selected++
		if m.selected >= n {
			m.selected = 0
		}
	case "enter":
		if n == 0 {
			return m, nil
		}
		h := m.article.TOC[m.selected]
		off := 0
		found := false
		for i, line := range strings.Split(m.rendered, "\n") {
			if strings.TrimSpace(stripANSI(line)) == strings.TrimSpace(h.Text) {
				off = i
				found = true
				break
			}
		}
		m.screen = screenArticle
		if found {
			m.viewport.SetYOffset(max(0, off-2))
			m.status = "Jumped to " + h.Text
		} else {
			m.status = "Could not locate section " + h.Text
		}
		return m, nil
	case "?":
		m.prev = m.screen
		m.screen = screenHelp
	}
	return m, nil
}

func stripANSI(s string) string {
	var b strings.Builder
	inEscape := false
	for _, r := range s {
		if r == '\x1b' {
			inEscape = true
			continue
		}
		if inEscape {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				inEscape = false
			}
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (m model) updateLinkMode(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "l", "esc", "q", "h":
		m.linkMode = false
		m.renderArticle()
		m.status = ""
		return m, nil
	case "L":
		m.linkMode = false
		m.prev = screenArticle
		m.screen = screenLinks
		m.selected = 0
		m.showMissingLinks = false
		m.linkFiltering = false
		m.linkInput.SetValue("")
		m.linkInput.Blur()
		return m, nil
	case "j", "down":
		if len(m.links) == 0 {
			return m, nil
		}
		m.linkModeIdx = (m.linkModeIdx + 1) % len(m.links)
		m.renderArticle()
		m.status = m.linkStatus()
		return m, nil
	case "k", "up":
		if len(m.links) == 0 {
			return m, nil
		}
		m.linkModeIdx = (m.linkModeIdx - 1 + len(m.links)) % len(m.links)
		m.renderArticle()
		m.status = m.linkStatus()
		return m, nil
	case "enter":
		if len(m.links) == 0 {
			return m, nil
		}
		link := m.links[m.linkModeIdx]
		if link.TargetID == 0 || link.TargetSlug == "" {
			m.status = "Not in this edition: " + link.TargetTitle + "  (press L for the link list)"
			return m, nil
		}
		m.linkMode = false
		m.pushArticle()
		m.loading = true
		return m, m.openArticle(link.TargetSlug, screenArticle)
	case "?":
		m.prev = screenArticle
		m.screen = screenHelp
		return m, nil
	}
	return m, nil
}

func (m model) linkStatus() string {
	if len(m.links) == 0 {
		return ""
	}
	if m.linkModeIdx >= len(m.links) {
		m.linkModeIdx = 0
	}
	return fmt.Sprintf("Link %d/%d: %s", m.linkModeIdx+1, len(m.links), m.links[m.linkModeIdx].TargetTitle)
}

func (m model) updateBookmarksScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.folderMode {
		switch msg.String() {
		case "esc":
			m.folderMode = false
			m.folderInput.Blur()
			m.status = ""
			return m, nil
		case "enter":
			name := strings.TrimSpace(m.folderInput.Value())
			if name != "" {
				if _, err := m.lib.Store.CreateFolder(m.ctx, 0, name); err != nil {
					m.status = err.Error()
					return m, nil
				}
			}
			m.folderMode = false
			m.folderInput.Blur()
			m.status = "Folder created"
			m.loading = true
			return m, m.loadBookmarks()
		default:
			var cmd tea.Cmd
			m.folderInput, cmd = m.folderInput.Update(msg)
			return m, cmd
		}
	}
	n := len(m.bookmarkRows)
	switch msg.String() {
	case "q", "esc", "h":
		m.screen = screenHome
		m.input.Focus()
		return m, nil
	case "up", "k":
		m.selected--
		if m.selected < 0 {
			m.selected = max(0, n-1)
		}
	case "down", "j":
		m.selected++
		if m.selected >= n {
			m.selected = 0
		}
	case "enter", "l":
		row, ok := m.selectedBookmarkRow()
		if !ok {
			return m, nil
		}
		if row.IsFolder {
			m.expanded[row.Folder.ID] = !m.expanded[row.Folder.ID]
			m.rebuildBookmarkRows()
			if m.selected >= len(m.bookmarkRows) {
				m.selected = max(0, len(m.bookmarkRows)-1)
			}
			return m, nil
		}
		m.articleStack = nil
		m.articleRoot = screenBookmarks
		m.prev = screenBookmarks
		m.loading = true
		return m, m.openArticle(row.Entry.Slug, screenBookmarks)
	case " ":
		if row, ok := m.selectedBookmarkRow(); ok && row.IsFolder {
			m.expanded[row.Folder.ID] = !m.expanded[row.Folder.ID]
			m.rebuildBookmarkRows()
		}
	case "K":
		return m.moveSelectedBookmark(-1)
	case "J":
		return m.moveSelectedBookmark(1)
	case ">":
		return m.indentSelectedBookmark()
	case "<":
		return m.outdentSelectedBookmark()
	case "n":
		m.folderMode = true
		m.folderInput.SetValue("")
		m.folderInput.Focus()
		m.status = "New folder name, then Enter"
	case "d":
		row, ok := m.selectedBookmarkRow()
		if !ok {
			return m, nil
		}
		var err error
		if row.IsFolder {
			err = m.lib.Store.DeleteFolder(m.ctx, row.Folder.ID, true)
		} else {
			err = m.lib.Store.RemoveBookmarkEntry(m.ctx, row.Entry.EntryID)
		}
		if err != nil {
			m.status = err.Error()
			return m, nil
		}
		m.loading = true
		return m, m.loadBookmarks()
	case "?":
		m.prev = m.screen
		m.screen = screenHelp
	}
	return m, nil
}

func (m model) moveSelectedBookmark(delta int) (tea.Model, tea.Cmd) {
	row, ok := m.selectedBookmarkRow()
	if !ok {
		return m, nil
	}
	var err error
	if row.IsFolder {
		if delta < 0 {
			err = m.lib.Store.MoveFolderUp(m.ctx, row.Folder.ID)
		} else {
			err = m.lib.Store.MoveFolderDown(m.ctx, row.Folder.ID)
		}
	} else {
		if delta < 0 {
			err = m.lib.Store.MoveBookmarkEntryUp(m.ctx, row.Entry.EntryID)
		} else {
			err = m.lib.Store.MoveBookmarkEntryDown(m.ctx, row.Entry.EntryID)
		}
	}
	if err != nil {
		m.status = err.Error()
		return m, nil
	}
	m.loading = true
	return m, m.loadBookmarks()
}

func (m model) indentSelectedBookmark() (tea.Model, tea.Cmd) {
	row, ok := m.selectedBookmarkRow()
	if !ok {
		return m, nil
	}
	var err error
	if row.IsFolder {
		var prev appmodel.BookmarkFolder
		for _, f := range m.bookmarkFolders {
			if f.ParentID == row.Folder.ParentID && f.Position < row.Folder.Position && f.ID != row.Folder.ID {
				if prev.ID == 0 || f.Position > prev.Position {
					prev = f
				}
			}
		}
		if prev.ID == 0 {
			return m, nil
		}
		err = m.lib.Store.MoveFolder(m.ctx, row.Folder.ID, prev.ID)
	} else {
		var target appmodel.BookmarkFolder
		for _, f := range m.bookmarkFolders {
			if f.ParentID == row.Entry.FolderID {
				if target.ID == 0 || f.Position > target.Position {
					target = f
				}
			}
		}
		if target.ID == 0 {
			return m, nil
		}
		err = m.lib.Store.MoveBookmarkEntry(m.ctx, row.Entry.EntryID, target.ID)
	}
	if err != nil {
		m.status = err.Error()
		return m, nil
	}
	m.loading = true
	return m, m.loadBookmarks()
}

func (m model) outdentSelectedBookmark() (tea.Model, tea.Cmd) {
	row, ok := m.selectedBookmarkRow()
	if !ok {
		return m, nil
	}
	byID := make(map[int64]appmodel.BookmarkFolder, len(m.bookmarkFolders))
	for _, f := range m.bookmarkFolders {
		byID[f.ID] = f
	}
	var err error
	if row.IsFolder {
		parent, ok := byID[row.Folder.ParentID]
		if !ok || parent.ParentID == 0 {
			return m, nil
		}
		err = m.lib.Store.MoveFolder(m.ctx, row.Folder.ID, parent.ParentID)
	} else {
		if row.Entry.FolderID == 0 {
			return m, nil
		}
		parent := byID[row.Entry.FolderID]
		err = m.lib.Store.MoveBookmarkEntry(m.ctx, row.Entry.EntryID, parent.ParentID)
	}
	if err != nil {
		m.status = err.Error()
		return m, nil
	}
	m.loading = true
	return m, m.loadBookmarks()
}

func (m model) updateListScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	n := len(m.history)
	switch msg.String() {
	case "q", "esc", "h":
		m.screen = screenHome
		m.input.Focus()
		return m, nil
	case "up", "k":
		m.selected--
		if m.selected < 0 {
			m.selected = max(0, n-1)
		}
	case "down", "j":
		m.selected++
		if m.selected >= n {
			m.selected = 0
		}
	case "l", "enter":
		if n == 0 {
			return m, nil
		}
		slug := m.history[m.selected].Slug
		m.articleStack = nil
		m.articleRoot = m.screen
		m.prev = m.screen
		m.loading = true
		return m, m.openArticle(slug, m.screen)
	case "?":
		m.prev = m.screen
		m.screen = screenHelp
	}
	return m, nil
}

func (m model) updateLinksScreen(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.linkFiltering {
		switch msg.String() {
		case "esc":
			m.linkFiltering = false
			m.linkInput.SetValue("")
			m.linkInput.Blur()
			m.selected = 0
		case "enter":
			m.linkFiltering = false
			m.linkInput.Blur()
		default:
			var cmd tea.Cmd
			m.linkInput, cmd = m.linkInput.Update(msg)
			m.selected = 0
			return m, cmd
		}
		return m, nil
	}
	items := m.filteredLinks()
	switch msg.String() {
	case "q", "esc", "h":
		m.screen = screenArticle
		return m, nil
	case "a":
		if m.jobs == nil {
			m.status = "Background link fetching is not available"
			return m, nil
		}
		if m.jobActive {
			m.status = "Link fetch already running"
			return m, nil
		}
		missing := 0
		for _, l := range m.links {
			if l.TargetID == 0 {
				missing++
			}
		}
		if missing == 0 {
			m.status = "No missing links to fetch"
			return m, nil
		}
		job, err := m.jobs.StartFetchLinks(m.ctx, m.article.Article.ID, 0)
		if err != nil {
			m.status = "Could not start link fetch: " + err.Error()
			return m, nil
		}
		m.jobID = job.ID
		m.jobActive = true
		m.status = fmt.Sprintf("Fetching %d missing linked articles…", missing)
		return m, m.pollJob()
	case "m":
		m.showMissingLinks = !m.showMissingLinks
		m.selected = 0
		if m.showMissingLinks {
			m.status = "Showing missing links"
		} else {
			m.status = "Showing links available offline"
		}
		return m, nil
	case "/":
		m.linkFiltering = true
		m.linkInput.Focus()
		return m, nil
	case "up", "k":
		m.selected--
		if m.selected < 0 {
			m.selected = max(0, len(items)-1)
		}
	case "down", "j":
		m.selected++
		if len(items) > 0 && m.selected >= len(items) {
			m.selected = 0
		}
	case "g":
		m.selected = 0
	case "G":
		m.selected = max(0, len(items)-1)
	case "f":
		if len(items) == 0 {
			return m, nil
		}
		link := items[m.selected]
		if link.TargetID > 0 && link.TargetSlug != "" {
			return m, nil
		}
		if m.fetcher == nil {
			m.status = "Online fetching is not available"
			return m, nil
		}
		m.pushArticle()
		m.loading = true
		m.status = "Fetching " + link.TargetTitle + "…"
		return m, m.fetchArticle(link.TargetTitle)
	case "l", "enter":
		if len(items) == 0 {
			return m, nil
		}
		link := items[m.selected]
		if link.TargetID == 0 || link.TargetSlug == "" {
			m.status = "Not in this edition: " + link.TargetTitle + "  (press f to fetch)"
			return m, nil
		}
		m.pushArticle()
		m.prev = screenArticle
		m.loading = true
		return m, m.openArticle(link.TargetSlug, screenArticle)
	case "?":
		m.prev = m.screen
		m.screen = screenHelp
	}
	return m, nil
}

func (m model) filteredLinks() []appmodel.Link {
	q := strings.ToLower(strings.TrimSpace(m.linkInput.Value()))
	var internal, missing []appmodel.Link
	for _, l := range m.links {
		if q != "" && !strings.Contains(strings.ToLower(l.TargetTitle), q) && !strings.Contains(strings.ToLower(l.Anchor), q) {
			continue
		}
		if l.TargetID > 0 && l.TargetSlug != "" {
			internal = append(internal, l)
		} else {
			missing = append(missing, l)
		}
	}
	if m.showMissingLinks {
		return append(internal, missing...)
	}
	return internal
}

func (m model) pollJob() tea.Cmd {
	id := m.jobID
	return tea.Tick(800*time.Millisecond, func(time.Time) tea.Msg {
		j, err := m.jobs.GetJob(m.ctx, id)
		return jobMsg{job: j, err: err}
	})
}

func (m model) fetchArticle(title string) tea.Cmd {
	return func() tea.Msg {
		if m.fetcher == nil {
			return errMsg{fmt.Errorf("online fetching is not available")}
		}
		a, err := m.fetcher(m.ctx, title)
		if err != nil {
			return errMsg{err}
		}
		v, err := m.lib.ViewBySlug(m.ctx, a.Slug)
		if err != nil {
			return errMsg{err}
		}
		_ = m.lib.RecordView(m.ctx, v.Article.ID)
		md, _ := render.TerminalMarkdown(v.Article.HTML, max(30, m.termWidth()-8))
		links, _ := m.lib.Store.OutgoingLinks(m.ctx, v.Article.ID)
		return articleMsg{view: v, markdown: md, links: links}
	}
}

func (m model) openSelectedArticle(prev screen) (tea.Model, tea.Cmd) {
	if len(m.results) == 0 {
		return m, nil
	}
	m.articleStack = nil
	m.articleRoot = prev
	m.prev = prev
	m.loading = true
	return m, m.openArticle(m.results[m.selected].Slug, prev)
}

func (m *model) pushArticle() {
	if m.article.Article.HTML == "" {
		return
	}
	m.articleStack = append(m.articleStack, articleState{
		view: m.article, markdown: m.markdown, links: m.links, offset: m.viewport.YOffset,
	})
	if len(m.articleStack) > 30 {
		m.articleStack = m.articleStack[len(m.articleStack)-30:]
	}
}

func (m *model) restoreArticle() bool {
	if len(m.articleStack) == 0 {
		return false
	}
	last := m.articleStack[len(m.articleStack)-1]
	m.articleStack = m.articleStack[:len(m.articleStack)-1]
	m.article = last.view
	m.markdown = last.markdown
	m.links = last.links
	m.linkMode = false
	m.linkModeIdx = 0
	m.screen = screenArticle
	m.input.Blur()
	m.renderArticle()
	m.viewport.SetYOffset(last.offset)
	m.status = ""
	return true
}

func (m *model) renderArticle() {
	if m.article.Article.HTML == "" {
		return
	}
	width := max(30, m.termWidth()-8)
	var md string
	var err error
	if m.linkMode {
		md, err = render.TerminalMarkdownWithLinks(m.article.Article.HTML, width, m.links, m.linkModeIdx)
	} else {
		md, err = render.TerminalMarkdown(m.article.Article.HTML, width)
	}
	if err != nil {
		md = m.article.Article.Text
	}
	m.markdown = md
	r, err := markdownRenderer(width)
	if err != nil {
		return
	}
	out, err := r.Render(md)
	if err != nil {
		return
	}
	header := "\n  " + m.article.Article.Title + "\n"
	var img strings.Builder
	if m.showImage && len(m.article.Article.Image) > 0 {
		if rendered, err := renderTerminalImage(m.article.Article.Image, width); err == nil {
			img.WriteString("\n")
			img.WriteString(rendered)
			if m.article.Article.ImageAlt != "" {
				img.WriteString("  " + m.article.Article.ImageAlt + "\n")
			}
			img.WriteString("\n")
		}
	}
	content := header + img.String() + out
	m.rendered = content
	m.viewport.SetContent(content)
	if m.linkMode {
		for i, line := range strings.Split(content, "\n") {
			if strings.Contains(line, "▶") {
				m.viewport.SetYOffset(max(0, i-2))
				break
			}
		}
	}
}

func markdownRenderer(width int) (*glamour.TermRenderer, error) {
	cfg := styles.DarkStyleConfig
	cfg.H1.Prefix = " "
	cfg.H2.Prefix = ""
	cfg.H3.Prefix = ""
	cfg.H4.Prefix = ""
	return glamour.NewTermRenderer(glamour.WithStyles(cfg), glamour.WithWordWrap(width))
}

func (m model) View() string {
	var b strings.Builder
	header := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("230")).
		Background(lipgloss.Color("52")).
		Padding(0, 1).
		Render(" Emergency Wikipedia ")
	if m.article.Article.Title != "" && m.screen != screenHome && m.screen != screenResults {
		header += "  " + lipgloss.NewStyle().Foreground(lipgloss.Color("245")).Render(m.article.Article.Title)
	}
	b.WriteString(header)
	b.WriteString("\n\n")

	switch m.screen {
	case screenHome:
		b.WriteString(m.viewHome())
	case screenResults:
		b.WriteString(m.viewResults())
	case screenArticle:
		if m.loading {
			b.WriteString("\n  Loading article…\n")
		} else {
			b.WriteString(m.viewport.View())
			if m.findActive {
				b.WriteString("\n  " + m.findInput.View())
			}
			if m.article.Bookmarked {
				b.WriteString("\n  " + lipgloss.NewStyle().Foreground(lipgloss.Color("220")).Render("★ bookmarked"))
			}
		}
	case screenBookmarks:
		b.WriteString(m.viewBookmarks())
	case screenHistory:
		b.WriteString(m.viewHistory())
	case screenLinks:
		b.WriteString(m.viewLinks())
	case screenTOC:
		b.WriteString(m.viewTOC())
	case screenHelp:
		b.WriteString(m.viewHelp())
	}

	if m.status != "" {
		b.WriteString("\n " + lipgloss.NewStyle().Foreground(lipgloss.Color("114")).Render(m.status))
	}
	if m.err != nil && m.status == "" {
		b.WriteString("\n " + lipgloss.NewStyle().Foreground(lipgloss.Color("203")).Render(m.err.Error()))
	}
	b.WriteString("\n\n " + lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(m.hints()))
	return fitHeight(b.String(), m.termHeight())
}

func (m model) viewHome() string {
	var b strings.Builder
	title := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")).Render("Offline Wikipedia")
	b.WriteString("  " + title + "\n")
	if m.stats.Articles > 0 {
		b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("245")).Render(
			fmt.Sprintf("  %d articles · %d words · %d links\n", m.stats.Articles, m.stats.Words, m.stats.Links)))
	} else {
		b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("203")).Render("  Library is empty. Run: wiki download --top 10000\n"))
	}
	b.WriteString("\n  " + m.input.View() + "\n")
	if len(m.recentSearches) > 0 {
		b.WriteString("\n  " + lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render("Recent: "+strings.Join(m.recentSearches, " · ")) + "\n")
	}
	b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(
		"\n  Type to search, then press enter. Filters: title:, bookmarked:true, folder:A/B, recent:7d\n"))
	return b.String()
}

func (m model) viewResults() string {
	if m.loading {
		return "  Searching…\n"
	}
	if len(m.results) == 0 {
		return "  No local matches. Try `wiki fetch \"query\"` from a shell.\n"
	}
	var b strings.Builder
	height, width := m.termHeight(), m.termWidth()
	perPage := resultsPageSize(height, m.status != "")
	start, end := visibleWindow(len(m.results), m.selected, perPage)
	if start > 0 {
		b.WriteString(dimLine(fmt.Sprintf("  ↑ %d more above", start)))
	}
	for i := start; i < end; i++ {
		r := m.results[i]
		title := truncate(r.Title, max(20, width-10))
		if i == m.selected {
			b.WriteString(lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")).Background(lipgloss.Color("24")).Render(" > "+title) + "\n")
		} else {
			b.WriteString("   " + title + "\n")
		}
		snip := oneLine(strings.ReplaceAll(strings.ReplaceAll(r.Snippet, "\x01", ""), "\x02", ""))
		if snip != "" {
			b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("245")).Render("     "+truncate(snip, max(20, width-10))) + "\n")
		}
	}
	if end < len(m.results) {
		b.WriteString(dimLine(fmt.Sprintf("  ↓ %d more below", len(m.results)-end)))
	}
	return b.String()
}

func (m model) viewBookmarks() string {
	if m.loading {
		return "  Loading bookmarks…\n"
	}
	if len(m.bookmarkRows) == 0 && !m.folderMode {
		return "  No bookmarks yet.\n"
	}
	var b strings.Builder
	b.WriteString("  Bookmarks\n\n")
	height, width := m.termHeight(), m.termWidth()
	perPage := listPageSize(height, m.status != "" || m.folderMode, true)
	start, end := visibleWindow(len(m.bookmarkRows), m.selected, perPage)
	if start > 0 {
		b.WriteString(dimLine(fmt.Sprintf("  ↑ %d more above", start)))
	}
	for i := start; i < end; i++ {
		row := m.bookmarkRows[i]
		indent := strings.Repeat("  ", row.Depth)
		var label string
		if row.IsFolder {
			marker := "▸"
			if m.expanded[row.Folder.ID] {
				marker = "▾"
			}
			label = indent + marker + " " + row.Folder.Name + "/"
		} else {
			label = indent + "  " + truncate(row.Entry.Title, max(12, width-12-row.Depth*2))
			if row.Entry.Note != "" {
				label += " — " + truncate(row.Entry.Note, 30)
			}
		}
		line := "   " + label
		if i == m.selected {
			line = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")).Background(lipgloss.Color("24")).Render(" > " + label)
		}
		b.WriteString(line + "\n")
	}
	if end < len(m.bookmarkRows) {
		b.WriteString(dimLine(fmt.Sprintf("  ↓ %d more below", len(m.bookmarkRows)-end)))
	}
	if m.folderMode {
		b.WriteString("\n  New folder: " + m.folderInput.View() + "\n")
	}
	return b.String()
}

func (m model) viewHistory() string {
	if m.loading {
		return "  Loading history…\n"
	}
	if len(m.history) == 0 {
		return "  Nothing in your reading history yet.\n"
	}
	var b strings.Builder
	b.WriteString("  Recently read\n\n")
	height, width := m.termHeight(), m.termWidth()
	perPage := listPageSize(height, m.status != "", true)
	start, end := visibleWindow(len(m.history), m.selected, perPage)
	if start > 0 {
		b.WriteString(dimLine(fmt.Sprintf("  ↑ %d more above", start)))
	}
	for i := start; i < end; i++ {
		title := truncate(m.history[i].Title, max(20, width-10))
		line := "   " + title
		if i == m.selected {
			line = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")).Background(lipgloss.Color("24")).Render(" > " + title)
		}
		b.WriteString(line + "\n")
	}
	if end < len(m.history) {
		b.WriteString(dimLine(fmt.Sprintf("  ↓ %d more below", len(m.history)-end)))
	}
	return b.String()
}

func (m model) viewTOC() string {
	var b strings.Builder
	b.WriteString("  Contents\n\n")
	if len(m.article.TOC) == 0 {
		b.WriteString("  No sections found.\n")
		return b.String()
	}
	perPage := listPageSize(m.termHeight(), m.status != "", true)
	start, end := visibleWindow(len(m.article.TOC), m.selected, perPage)
	for i := start; i < end; i++ {
		h := m.article.TOC[i]
		label := strings.Repeat("  ", max(0, h.Level-2)) + h.Text
		label = truncate(label, max(20, m.termWidth()-10))
		if i == m.selected {
			label = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")).Background(lipgloss.Color("24")).Render(" > " + label)
		} else {
			label = "   " + label
		}
		b.WriteString(label + "\n")
	}
	return b.String()
}

func (m model) viewLinks() string {
	var b strings.Builder
	internal := 0
	for _, l := range m.links {
		if l.TargetID > 0 && l.TargetSlug != "" {
			internal++
		}
	}
	mode := "available offline"
	if m.showMissingLinks {
		mode = "all"
	}
	fmt.Fprintf(&b, "  Links in this article — %d available, %d missing (%s)\n", internal, len(m.links)-internal, mode)
	if m.linkFiltering || m.linkInput.Value() != "" {
		b.WriteString("  Filter: " + m.linkInput.View() + "\n")
	}
	b.WriteString("\n")
	items := m.filteredLinks()
	if len(items) == 0 {
		if m.showMissingLinks {
			b.WriteString("  No links matched.\n")
		} else if len(m.links) > 0 {
			b.WriteString("  No links available offline. Press m to show missing links.\n")
		} else {
			b.WriteString("  No links found in this article.\n")
		}
		return b.String()
	}
	height, width := m.termHeight(), m.termWidth()
	perPage := listPageSize(height, m.status != "", true)
	if m.linkFiltering || m.linkInput.Value() != "" {
		perPage = max(1, perPage-1)
	}
	if m.selected >= len(items) {
		m.selected = 0
	}
	start, end := visibleWindow(len(items), m.selected, perPage)
	if start > 0 {
		b.WriteString(dimLine(fmt.Sprintf("  ↑ %d more above", start)))
	}
	for i := start; i < end; i++ {
		link := items[i]
		label := link.TargetTitle
		if link.Anchor != "" && !strings.EqualFold(strings.TrimSpace(link.Anchor), link.TargetTitle) {
			label += "  · “" + truncate(link.Anchor, 32) + "”"
		}
		if link.TargetID == 0 || link.TargetSlug == "" {
			label += "  · missing"
		}
		label = truncate(label, max(20, width-16))
		if i == m.selected {
			label = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")).Background(lipgloss.Color("24")).Render(" > " + label)
		} else {
			label = "   " + label
		}
		b.WriteString(label + "\n")
	}
	if end < len(items) {
		b.WriteString(dimLine(fmt.Sprintf("  ↓ %d more below", len(items)-end)))
	}
	return b.String()
}

func dimLine(s string) string {
	return lipgloss.NewStyle().Foreground(lipgloss.Color("241")).Render(s) + "\n"
}

func (m model) viewHelp() string {
	return `  Keyboard shortcuts

  s            go to the search screen
  /            focus search
  enter        search, or open selected item
  h / esc      back (esc twice quits from home)
  q            quit when the search field is not focused
  ctrl+q       quit from anywhere
  j/k, ↑/↓     move selection or scroll
  l / enter    open selected item
  l            highlight and step through links in context
  L            open the link list
  t            table of contents
  space        page down
  shift+space  page up (B also works in terminals without shift+space)
  ctrl+d/u     half-page scroll
  b            toggle bookmark
  n            new bookmark folder (bookmarks screen)
  J/K          reorder selected bookmark/folder
  >/<          indent/outdent selected bookmark/folder
  d            delete selected bookmark/folder
  c            copy article as Markdown
  e            export article as Markdown
  p            open print view
  o            open source on Wikipedia
  i            show/hide lead image
  r            random article
  g / G        top / bottom
  ?            this help
  ctrl+c       quit from anywhere

  Search is local. To add an article while online:
    wiki fetch "article title"

`
}

func (m model) hints() string {
	switch m.screen {
	case screenHome, screenResults:
		return "s search · j/k select · l/enter open · h back · ? help · ctrl+q quit"
	case screenArticle:
		return "s search · j/k scroll · t toc · ctrl+f find · l links · L list · h back · ctrl+q quit"
	case screenBookmarks:
		return "j/k select · enter open/toggle · J/K reorder · >/< indent · n folder · d delete · h back"
	case screenHistory:
		return "j/k select · l/enter open · h back · ? help · ctrl+q quit"
	case screenLinks:
		return "j/k select · l open · f fetch · a all missing · m missing · / filter · h back"
	default:
		return "esc back · ctrl+c quit"
	}
}

func (m model) termWidth() int {
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 0 {
		return w
	}
	if m.w > 0 {
		return m.w
	}
	return 100
}

func (m model) termHeight() int {
	if _, h, err := term.GetSize(int(os.Stdout.Fd())); err == nil && h > 0 {
		return h
	}
	if m.h > 0 {
		return m.h
	}
	return 30
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func fitHeight(s string, height int) string {
	if height <= 0 {
		return s
	}
	lines := strings.Split(s, "\n")
	if len(lines) <= height {
		return s
	}
	return strings.Join(lines[:height], "\n")
}

// resultsPageSize returns how many two-line search result entries fit while
// leaving room for the header, scroll indicators, status line and key hints.
func resultsPageSize(height int, hasStatus bool) int {
	extras := 2 // scroll indicators
	if hasStatus {
		extras++
	}
	return pageSize(height, 2, extras)
}

// listPageSize returns how many one-line list entries fit.
func listPageSize(height int, hasStatus, hasTitle bool) int {
	extras := 2 // scroll indicators
	if hasStatus {
		extras++
	}
	if hasTitle {
		extras += 2
	}
	return pageSize(height, 1, extras)
}

func pageSize(height, itemLines, extras int) int {
	if height <= 0 {
		height = 30
	}
	const chrome = 5 // app header, footer and hints
	available := height - chrome - extras
	if available < itemLines {
		return 1
	}
	return max(1, available/itemLines)
}

func visibleWindow(n, selected, size int) (int, int) {
	if size <= 0 || size >= n {
		return 0, n
	}
	start := selected - size/2
	if start < 0 {
		start = 0
	}
	if start+size > n {
		start = n - size
	}
	return start, start + size
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:max(0, n-1)]) + "…"
}

func copyText(s string) error {
	candidates := [][]string{
		{"wl-copy"},
		{"xclip", "-selection", "clipboard"},
		{"xsel", "--clipboard", "--input"},
		{"pbcopy"},
	}
	for _, c := range candidates {
		if path, err := exec.LookPath(c[0]); err == nil {
			cmd := exec.Command(path, c[1:]...)
			cmd.Stdin = strings.NewReader(s)
			if err := cmd.Run(); err == nil {
				return nil
			}
		}
	}
	// OSC 52 fallback. Writing to /dev/tty avoids corrupting the Bubble Tea screen.
	if f, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0); err == nil {
		defer f.Close()
		enc := base64.StdEncoding.EncodeToString([]byte(s))
		_, err = fmt.Fprintf(f, "\x1b]52;c;%s\x07", enc)
		return err
	}
	return fmt.Errorf("no clipboard tool found (install wl-copy or xclip)")
}

func openBrowser(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	return cmd.Start()
}
