package tui

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/pbrdmn/emergency-wikipedia/internal/library"
	appmodel "github.com/pbrdmn/emergency-wikipedia/internal/model"
	"github.com/pbrdmn/emergency-wikipedia/internal/render"
)

func isQuit(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	return reflect.ValueOf(cmd).Pointer() == reflect.ValueOf(tea.Quit).Pointer()
}

func keyRunes(s string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func TestHomeQQuitsOnlyWhenBlurred(t *testing.T) {
	ti := textinput.New()
	m := model{screen: screenHome, input: ti}
	m.input.Focus()
	_, cmd := m.Update(keyRunes("q"))
	if isQuit(cmd) {
		t.Fatal("q should be typed while the search field is focused")
	}
	m.input.Blur()
	_, cmd = m.Update(keyRunes("q"))
	if !isQuit(cmd) {
		t.Fatal("q should quit when the search field is blurred")
	}
}

func TestCtrlQQuitsAnywhere(t *testing.T) {
	for _, screen := range []screen{screenHome, screenResults, screenArticle, screenLinks, screenBookmarks} {
		m := model{screen: screen, input: textinput.New()}
		m.input.Focus()
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlQ})
		if !isQuit(cmd) {
			t.Errorf("ctrl+q did not quit on screen %d", screen)
		}
	}
}

func TestEscapeTwiceQuitsHome(t *testing.T) {
	ti := textinput.New()
	ti.Focus()
	m := model{screen: screenHome, input: ti}
	mm, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if isQuit(cmd) {
		t.Fatal("first esc should blur, not quit")
	}
	m = mm.(model)
	if m.input.Focused() {
		t.Fatal("first esc did not blur the search field")
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if !isQuit(cmd) {
		t.Fatal("second esc should quit")
	}
}

func TestArticleQGoesBack(t *testing.T) {
	m := model{screen: screenArticle, prev: screenResults, articleRoot: screenResults, input: textinput.New()}
	mm, _ := m.Update(keyRunes("q"))
	if got := mm.(model).screen; got != screenResults {
		t.Fatalf("article q went to screen %d, want results", got)
	}
}

func TestOpeningResultSetsPreviousScreen(t *testing.T) {
	m := model{
		screen:  screenResults,
		results: []appmodel.SearchResult{{Title: "Test", Slug: "test"}},
	}
	mm, _ := m.openSelectedArticle(screenResults)
	if got := mm.(model).prev; got != screenResults {
		t.Fatalf("prev = %d, want screenResults", got)
	}
}

func TestArticleRootSurvivesLinkAndHelpOverlays(t *testing.T) {
	m := model{screen: screenArticle, articleRoot: screenResults, prev: screenArticle, input: textinput.New()}
	mm, _ := m.Update(keyRunes("q"))
	if got := mm.(model).screen; got != screenResults {
		t.Fatalf("article q after link/help went to screen %d, want results", got)
	}
}

func TestSReturnsToSearchResults(t *testing.T) {
	m := model{
		screen:  screenArticle,
		results: []appmodel.SearchResult{{Title: "Test", Slug: "test"}},
		input:   textinput.New(),
	}
	mm, _ := m.Update(keyRunes("s"))
	if got := mm.(model).screen; got != screenResults {
		t.Fatalf("s went to screen %d, want results", got)
	}
}

func TestSWithoutResultsFocusesHomeSearch(t *testing.T) {
	m := model{screen: screenArticle, input: textinput.New()}
	mm, _ := m.Update(keyRunes("s"))
	got := mm.(model)
	if got.screen != screenHome || !got.input.Focused() {
		t.Fatalf("s without results: screen=%d focused=%v", got.screen, got.input.Focused())
	}
}

func TestSDoesNotHijackSearchInput(t *testing.T) {
	ti := textinput.New()
	ti.Focus()
	m := model{screen: screenHome, input: ti}
	mm, _ := m.Update(keyRunes("s"))
	got := mm.(model)
	if got.screen != screenHome || got.input.Value() != "s" {
		t.Fatalf("s in search input: screen=%d value=%q", got.screen, got.input.Value())
	}
}

func TestLinkPickerDefaultsToAvailableLinks(t *testing.T) {
	m := model{}
	for i := 0; i < 4; i++ {
		m.links = append(m.links, appmodel.Link{TargetTitle: "Available", TargetID: 1, TargetSlug: "available"})
	}
	for i := 0; i < 10; i++ {
		m.links = append(m.links, appmodel.Link{TargetTitle: "Missing"})
	}
	if got := len(m.filteredLinks()); got != 4 {
		t.Fatalf("default links = %d, want 4", got)
	}
	m.showMissingLinks = true
	if got := len(m.filteredLinks()); got != 14 {
		t.Fatalf("all links = %d, want 14", got)
	}
}

func TestLinkPickerFilter(t *testing.T) {
	m := model{links: []appmodel.Link{
		{TargetTitle: "Netflix", TargetID: 1, TargetSlug: "netflix"},
		{TargetTitle: "Instagram", TargetID: 1, TargetSlug: "instagram"},
	}}
	m.linkInput.SetValue("net")
	if got := len(m.filteredLinks()); got != 1 || m.filteredLinks()[0].TargetTitle != "Netflix" {
		t.Fatalf("unexpected filtered links: %#v", m.filteredLinks())
	}
}

func TestSpacePagesArticleDown(t *testing.T) {
	m := model{screen: screenArticle}
	m.viewport.Width = 80
	m.viewport.Height = 5
	var lines []string
	for i := 0; i < 40; i++ {
		lines = append(lines, "line")
	}
	m.viewport.SetContent(strings.Join(lines, "\n"))
	mm, _ := m.updateArticleScreen(keyRunes(" "))
	m = mm.(model)
	if m.viewport.YOffset == 0 {
		t.Fatal("space did not page the article down")
	}
	m.viewport.SetYOffset(20)
	mm, _ = m.updateArticleScreen(keyRunes("B"))
	if got := mm.(model).viewport.YOffset; got >= 20 {
		t.Fatalf("B did not page the article up: offset=%d", got)
	}
}

type fakeJobManager struct {
	started bool
	job     appmodel.Job
}

func (f *fakeJobManager) StartFetchLinks(context.Context, int64, int) (appmodel.Job, error) {
	f.started = true
	return f.job, nil
}
func (f *fakeJobManager) GetJob(context.Context, int64) (appmodel.Job, error) { return f.job, nil }

func TestLinkPickerStartsBackgroundFetch(t *testing.T) {
	fm := &fakeJobManager{job: appmodel.Job{ID: 9, Status: "running", Total: 12}}
	m := model{
		screen:  screenLinks,
		jobs:    fm,
		article: library.ArticleView{Article: appmodel.Article{ID: 7}},
		links:   []appmodel.Link{{TargetTitle: "Missing"}},
	}
	mm, cmd := m.updateLinksScreen(keyRunes("a"))
	got := mm.(model)
	if !fm.started || !got.jobActive || got.jobID != 9 {
		t.Fatalf("job did not start: started=%v active=%v id=%d", fm.started, got.jobActive, got.jobID)
	}
	if cmd == nil {
		t.Fatal("expected a polling command")
	}
}

func TestInlineLinkMode(t *testing.T) {
	m := model{
		screen:  screenArticle,
		article: library.ArticleView{Article: appmodel.Article{ID: 1, Title: "Test"}},
		links: []appmodel.Link{
			{TargetTitle: "One", TargetID: 1, TargetSlug: "one"},
			{TargetTitle: "Two", TargetID: 2, TargetSlug: "two"},
		},
	}
	mm, _ := m.updateArticleScreen(keyRunes("l"))
	m = mm.(model)
	if !m.linkMode || m.linkModeIdx != 0 {
		t.Fatalf("l did not enter link mode: %#v", m.linkMode)
	}
	mm, _ = m.updateArticleScreen(keyRunes("j"))
	m = mm.(model)
	if m.linkModeIdx != 1 {
		t.Fatalf("j did not advance link selection: %d", m.linkModeIdx)
	}
	mm, _ = m.updateArticleScreen(keyRunes("L"))
	if mm.(model).screen != screenLinks {
		t.Fatal("L did not open the link list")
	}
}

func TestTOCJump(t *testing.T) {
	m := model{
		screen: screenArticle,
		article: library.ArticleView{Article: appmodel.Article{ID: 1, Title: "Test"}, TOC: []render.Heading{
			{Level: 2, ID: "one", Text: "One"},
			{Level: 2, ID: "two", Text: "Two"},
		}},
		rendered: "\nTitle\n\nOne\n\nbody\n\nTwo\n\nbody",
	}
	m.viewport.Width = 80
	m.viewport.Height = 10
	m.viewport.SetContent("line0\nline1\nline2\nline3\nline4\nline5\nline6\nline7\nline8\nline9\nline10\nline11")
	mm, _ := m.updateArticleScreen(keyRunes("t"))
	m = mm.(model)
	if m.screen != screenTOC {
		t.Fatal("t did not open TOC")
	}
	mm, _ = m.updateTOCScreen(keyRunes("enter"))
	m = mm.(model)
	if m.screen != screenArticle || m.viewport.YOffset == 0 {
		t.Fatalf("TOC jump failed: screen=%d offset=%d", m.screen, m.viewport.YOffset)
	}
}

func TestFindInArticle(t *testing.T) {
	ti := textinput.New()
	m := model{
		screen:    screenArticle,
		article:   library.ArticleView{Article: appmodel.Article{ID: 1, Title: "Test"}},
		findInput: ti,
		rendered:  "\nTitle\n\nfirst body line\n\nsecond body line",
	}
	m.viewport.Width = 80
	m.viewport.Height = 5
	m.viewport.SetContent("line0\nline1\nline2\nline3\nline4\nline5\nline6")
	mm, _ := m.updateArticleScreen(tea.KeyMsg{Type: tea.KeyCtrlF})
	m = mm.(model)
	if !m.findActive {
		t.Fatal("ctrl+f did not enter find mode")
	}
	m.findInput.SetValue("body")
	mm, _ = m.updateFind(tea.KeyMsg{Type: tea.KeyEnter})
	m = mm.(model)
	if len(m.findMatches) != 2 || m.viewport.YOffset == 0 {
		t.Fatalf("find results: %#v offset=%d", m.findMatches, m.viewport.YOffset)
	}
}
