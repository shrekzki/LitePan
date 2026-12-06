package strmscrape

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"litepan/internal/domain"
	"litepan/internal/strm"
)

type sourceLocationTestFiles map[string][]domain.FileItem

func (f sourceLocationTestFiles) List(_ context.Context, _ int64, id string, _ bool) ([]domain.FileItem, error) {
	return f[id], nil
}

func TestLocateGroupSourcesVerifiesReferencesAndGroupsSeasons(t *testing.T) {
	task := &domain.StrmTask{AccountID: 7, ParentID: "library", Path: "/影视"}
	files := sourceLocationTestFiles{
		"":        {{ID: "library", Name: "影视", IsDir: true}},
		"library": {{ID: "show", Name: "剧集", IsDir: true}, {ID: "movie", Name: "电影", IsDir: true}},
		"show":    {{ID: "season", Name: "Season 01", IsDir: true}},
		"season":  {{ID: "episode", Name: "S01E01.mkv"}},
		"movie":   {{ID: "film", Name: "影片.mkv"}},
	}
	root := t.TempDir()
	entries := []struct{ path, url string }{
		{"剧集/Season 01/S01E01.strm", strm.BuildPathPlayURL("http://localhost", 7, "library", "剧集/Season 01/S01E01.mkv", "S01E01.mkv", "test", false, nil)},
		{"剧集/Season 01/S01E02.strm", strm.BuildPlayURL("http://localhost", 7, "episode", "S01E01.mkv", "test", false, nil)},
		{"电影/影片.strm", strm.BuildPlayURL("http://localhost", 7, "film", "影片.mkv", "test", false, nil)},
		{"电影/旧影片.strm", strm.BuildPlayURL("http://localhost", 7, "moved", "旧影片.mkv", "test", false, nil)},
	}
	var group workGroup
	for _, entry := range entries {
		file := filepath.Join(root, filepath.FromSlash(entry.path))
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(entry.url+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		group.entries = append(group.entries, strmEntry{absPath: file, relPath: entry.path})
	}
	got, err := locateGroupSources(context.Background(), task, group, files)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Locations) != 2 || got.Unresolved != 1 {
		t.Fatalf("unexpected result: %+v", got)
	}
	if got.Locations[0].Crumbs[2].ID != "show" || got.Locations[1].Crumbs[2].ID != "movie" {
		t.Fatalf("unexpected source paths: %+v", got.Locations)
	}
	task.ParentID = "replaced"
	if _, err := locateGroupSources(context.Background(), task, group, files); err == nil {
		t.Fatal("a replaced task directory should be rejected")
	}
}
