package strmscrape

import (
	"context"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"litepan/internal/domain"
	"litepan/internal/strm"
)

type SourceCrumb struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type SourceLocation struct {
	AccountID int64         `json:"account_id"`
	Crumbs    []SourceCrumb `json:"crumbs"`
}

type SourceLocations struct {
	Locations  []SourceLocation `json:"locations"`
	Unresolved int              `json:"unresolved"`
}

type sourceDirectoryLister interface {
	List(context.Context, int64, string, bool) ([]domain.FileItem, error)
}

func (s *Service) LocateSources(ctx context.Context, taskID int64, itemID string, files sourceDirectoryLister) (SourceLocations, error) {
	task, root, err := s.resolveTask(ctx, taskID)
	if err != nil {
		return SourceLocations{}, err
	}
	group, err := findWorkByID(root, itemID)
	if err != nil {
		return SourceLocations{}, err
	}
	return locateGroupSources(ctx, task, group, files)
}

func locateGroupSources(ctx context.Context, task *domain.StrmTask, group workGroup, files sourceDirectoryLister) (SourceLocations, error) {
	result := SourceLocations{Locations: []SourceLocation{}}
	cache := make(map[string][]domain.FileItem)
	list := func(id string) ([]domain.FileItem, error) {
		if items, ok := cache[id]; ok {
			return items, nil
		}
		items, err := files.List(ctx, task.AccountID, id, true)
		if err == nil {
			cache[id] = items
		}
		return items, err
	}

	crumbs := []SourceCrumb{{Name: "根目录"}}
	crumbs, err := resolveSourceCrumbs(crumbs, sourcePathParts(task.Path), list, true)
	if err != nil {
		return result, err
	}
	if normalizeSourceRoot(crumbs[len(crumbs)-1].ID) != normalizeSourceRoot(task.ParentID) {
		return result, domain.Errorf(domain.CodeNotFound, "任务源目录已变化，请检查 STRM 任务")
	}

	seen := make(map[string]bool)
	for _, entry := range group.entries {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		ref, ok := readSourceReference(entry.absPath)
		if !ok || ref.AccountID != task.AccountID ||
			(ref.PathBased && normalizeSourceRoot(ref.RootID) != normalizeSourceRoot(task.ParentID)) {
			result.Unresolved++
			continue
		}
		relative := filepath.ToSlash(entry.relPath)
		if ref.PathBased {
			relative = ref.RelativePath
		}
		parent := path.Dir(relative)
		folder, err := resolveSourceCrumbs(crumbs, sourcePathParts(parent), list, !ref.PathBased)
		if err != nil || !sourceContainsFile(folder, ref, path.Base(relative), list) {
			result.Unresolved++
			continue
		}

		for len(folder) > len(crumbs) && isStructuralWorkSubdir(folder[len(folder)-1].Name) {
			folder = folder[:len(folder)-1]
		}
		id := folder[len(folder)-1].ID
		if !seen[id] {
			seen[id] = true
			result.Locations = append(result.Locations, SourceLocation{AccountID: task.AccountID, Crumbs: folder})
		}
	}
	return result, nil
}

func normalizeSourceRoot(id string) string {
	if id == "0" {
		return ""
	}
	return id
}

func sourcePathParts(value string) []string {
	value = strings.Trim(value, "/")
	if value == "" || value == "." {
		return nil
	}
	return strings.Split(value, "/")
}

func resolveSourceCrumbs(base []SourceCrumb, parts []string, list func(string) ([]domain.FileItem, error), sanitized bool) ([]SourceCrumb, error) {
	if len(parts) > 64 {
		return nil, domain.Errorf(domain.CodeValidation, "源目录层级过深")
	}
	crumbs := append([]SourceCrumb(nil), base...)
	for _, name := range parts {
		if name == "" || name == "." || name == ".." {
			return nil, domain.Errorf(domain.CodeValidation, "源目录路径无效")
		}
		items, err := list(crumbs[len(crumbs)-1].ID)
		if err != nil {
			return nil, err
		}
		var matched *domain.FileItem
		for i := range items {
			item := &items[i]
			if !item.IsDir || item.ID == "" || (item.Name != name && (!sanitized || strm.SafeName(item.Name) != name)) {
				continue
			}
			if matched != nil {
				return nil, domain.Errorf(domain.CodeValidation, "源目录名称有歧义")
			}
			matched = item
		}
		if matched == nil {
			return nil, domain.Errorf(domain.CodeNotFound, "源目录不存在：%s", name)
		}
		crumbs = append(crumbs, SourceCrumb{ID: matched.ID, Name: matched.Name})
	}
	return crumbs, nil
}

func sourceContainsFile(folder []SourceCrumb, ref strm.PlayReference, fileName string, list func(string) ([]domain.FileItem, error)) bool {
	items, err := list(folder[len(folder)-1].ID)
	if err != nil {
		return false
	}
	for _, item := range items {
		if !item.IsDir && ((ref.PathBased && item.Name == fileName) || (!ref.PathBased && item.ID == ref.FileID)) {
			return true
		}
	}
	return false
}

func readSourceReference(name string) (strm.PlayReference, bool) {
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16*1024 {
		return strm.PlayReference{}, false
	}
	f, err := os.Open(name)
	if err != nil {
		return strm.PlayReference{}, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 16*1024))
	if err != nil {
		return strm.PlayReference{}, false
	}
	return strm.ParsePlayReference(string(data))
}
