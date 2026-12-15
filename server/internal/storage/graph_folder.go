package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
)

func (g *graph) item(ref Ref) string {
	if ref.Item != "" {
		return g.drive + "/items/" + url.PathEscape(ref.Item)
	}
	return g.byPath(ref.Key)
}

func (g *graph) byPath(key string) string {
	parts := strings.Split(key, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return g.folder + ":/" + strings.Join(parts, "/")
}

// An existing date directory needs one GET regardless of its depth.
// Only a missing directory requires checking parents.
func (g *graph) ensureFolder(ctx context.Context, dir string) (string, error) {
	if dir == "." {
		return g.folder, nil
	}
	endpoint := g.byPath(dir)
	res, err := g.request(ctx, "GET", endpoint, true, nil, 0, 0, 0)
	if err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusNotFound {
		return g.folderResult(res)
	}
	res.Body.Close()
	parent, err := g.ensureFolder(ctx, path.Dir(dir))
	if err != nil {
		return "", err
	}
	data, _ := json.Marshal(map[string]any{"name": path.Base(dir), "folder": struct{}{}, "@microsoft.graph.conflictBehavior": "fail"})
	res, err = g.request(ctx, "POST", parent+"/children", true, bytes.NewReader(data), 0, int64(len(data)), 0)
	if err != nil {
		return "", err
	}
	if res.StatusCode == http.StatusConflict {
		// Another upload may have created the same directory. Verify it is a folder.
		res.Body.Close()
		res, err = g.request(ctx, "GET", endpoint, true, nil, 0, 0, 0)
		if err != nil {
			return "", err
		}
	}
	return g.folderResult(res)
}

func (g *graph) folderResult(res *http.Response) (string, error) {
	defer res.Body.Close()
	var item struct {
		ID     string    `json:"id"`
		Folder *struct{} `json:"folder"`
	}
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("SharePoint folder unavailable (HTTP %d)", res.StatusCode)
	}
	if decodeResponse(res, &item) != nil || item.ID == "" {
		return "", errors.New("无法解析 Microsoft Graph 返回的目录信息")
	}
	if item.Folder == nil {
		return "", errors.New("SharePoint 目标不是文件夹")
	}
	return g.drive + "/items/" + url.PathEscape(item.ID), nil
}
