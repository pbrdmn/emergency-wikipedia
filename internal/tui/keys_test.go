package tui

import (
	"reflect"
	"testing"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	appmodel "github.com/pbrdmn/emergency-wikipedia/internal/model"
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
	m := model{screen: screenArticle, prev: screenResults, input: textinput.New()}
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
