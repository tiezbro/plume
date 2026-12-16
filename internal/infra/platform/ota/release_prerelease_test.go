// release_prerelease_test.go 验证 FetchGitHubPreviousBaselinesWithOptions 对预发布基线的可控包含与跳过 Draft / 非 SemVer 滚动标签。
package ota

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestFetchGitHubPreviousBaselinesIncludePrerelease(t *testing.T) {
	assetBody := []byte("fake-tar-zst-baseline")
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/wJiaaa/plume/releases":
			rels := []map[string]any{
				{
					"tag_name":   "ota-beta",
					"draft":      false,
					"prerelease": true,
					"assets": []map[string]any{
						{"name": "update-darwin-arm64.json", "browser_download_url": srv.URL + "/dl/manifest"},
					},
				},
				{
					"tag_name":   "v0.3.0",
					"draft":      false,
					"prerelease": true,
					"assets": []map[string]any{
						{"name": FullArchiveFileName("0.3.0", "darwin", "arm64"), "browser_download_url": srv.URL + "/dl/0.3.0"},
					},
				},
				{
					"tag_name":   "v0.2.0",
					"draft":      true,
					"prerelease": false,
					"assets": []map[string]any{
						{"name": FullArchiveFileName("0.2.0", "darwin", "arm64"), "browser_download_url": srv.URL + "/dl/0.2.0"},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(rels)
		case "/dl/0.3.0":
			_, _ = w.Write(assetBody)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 默认模式不包含 prerelease -> 返回空列表。
	gotDefault, err := FetchGitHubPreviousBaselinesWithOptions(context.Background(), GitHubBaselineOptions{
		Repo:              "wJiaaa/plume",
		CurrentVersion:    "0.3.1",
		GOOS:              "darwin",
		GOARCH:            "arm64",
		Limit:             3,
		CacheDir:          filepath.Join(t.TempDir(), "def"),
		APIBaseURL:        srv.URL,
		HTTPClient:        srv.Client(),
		IncludePrerelease: false,
	})
	if err != nil {
		t.Fatalf("default fetch failed: %v", err)
	}
	if len(gotDefault) != 0 {
		t.Fatalf("IncludePrerelease=false 时不应包含预发布基线，got=%+v", gotDefault)
	}

	// 开启 IncludePrerelease -> 拉取 v0.3.0 预发布基线，同时跳过 Draft(v0.2.0) 与非 SemVer(ota-beta)。
	gotPre, err := FetchGitHubPreviousBaselinesWithOptions(context.Background(), GitHubBaselineOptions{
		Repo:              "wJiaaa/plume",
		CurrentVersion:    "0.3.1",
		GOOS:              "darwin",
		GOARCH:            "arm64",
		Limit:             3,
		CacheDir:          filepath.Join(t.TempDir(), "pre"),
		APIBaseURL:        srv.URL,
		HTTPClient:        srv.Client(),
		IncludePrerelease: true,
	})
	if err != nil {
		t.Fatalf("prerelease fetch failed: %v", err)
	}
	if len(gotPre) != 1 || gotPre[0].Version != "0.3.0" {
		t.Fatalf("应精确拉取 1 条 v0.3.0 基线，got=%+v", gotPre)
	}
	raw, err := os.ReadFile(gotPre[0].Path)
	if err != nil || string(raw) != string(assetBody) {
		t.Fatalf("基线文件内容不匹配: err=%v raw=%q", err, string(raw))
	}
}
