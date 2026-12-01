package tui

import (
	"testing"

	appmodel "github.com/pbrdmn/emergency-wikipedia/internal/model"
	"github.com/pbrdmn/emergency-wikipedia/internal/store"
)

func TestBookmarkTreeRows(t *testing.T) {
	m := model{
		bookmarks: []store.Bookmark{
			{SearchResult: appmodel.SearchResult{ID: 1, Title: "Root"}, EntryID: 1, FolderID: 0},
			{SearchResult: appmodel.SearchResult{ID: 2, Title: "Child"}, EntryID: 2, FolderID: 2},
		},
		bookmarkFolders: []appmodel.BookmarkFolder{
			{ID: 1, Name: "A", Position: 0},
			{ID: 2, ParentID: 1, Name: "B", Position: 0},
		},
		expanded: map[int64]bool{1: true, 2: true},
	}
	m.rebuildBookmarkRows()
	if len(m.bookmarkRows) != 4 {
		t.Fatalf("rows = %#v", m.bookmarkRows)
	}
	if m.bookmarkRows[0].IsFolder || m.bookmarkRows[0].Entry.Title != "Root" || m.bookmarkRows[0].Depth != 0 {
		t.Fatalf("root row = %#v", m.bookmarkRows[0])
	}
	if !m.bookmarkRows[1].IsFolder || m.bookmarkRows[1].Folder.Name != "A" || m.bookmarkRows[1].Depth != 0 {
		t.Fatalf("folder row = %#v", m.bookmarkRows[1])
	}
	if !m.bookmarkRows[2].IsFolder || m.bookmarkRows[2].Folder.Name != "B" || m.bookmarkRows[2].Depth != 1 {
		t.Fatalf("nested folder row = %#v", m.bookmarkRows[2])
	}
	if m.bookmarkRows[3].Entry.Title != "Child" || m.bookmarkRows[3].Depth != 2 {
		t.Fatalf("child row = %#v", m.bookmarkRows[3])
	}

	m.expanded[1] = false
	m.rebuildBookmarkRows()
	if len(m.bookmarkRows) != 2 {
		t.Fatalf("collapsed rows = %#v", m.bookmarkRows)
	}
}
