// media_u04_views_closure_test.go 回归验证 M048：desktop/media 通过实时 App.Views 读取当前会话视图表而非冻结初始化时的 map 头。
package media

import (
	"os"
	"path/filepath"
	"testing"

	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func TestU04MediaReadsLiveViewsClosureAfterMapInitAndDetach(t *testing.T) {
	dataDir := t.TempDir()
	workDir := t.TempDir()
	for _, name := range []string{"shot.png", "shot2.png"} {
		if err := os.WriteFile(filepath.Join(workDir, name), []byte("fake-png"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 构造 view 时 a.Views 故意为 nil，验证后续经 EnsureSessionView 初始化与摘除都能被同一 view 实时观测。
	a := &state.App{DataDir: dataDir}
	v := newView(a)

	sv, created := a.EnsureSessionView("s-live")
	if !created || sv == nil {
		t.Fatal("EnsureSessionView 应按需创建视图")
	}
	sv.Queue = []session.QueueItem{
		{Attachments: []llm.Content{{Type: "image", Path: "queued-img.png"}}},
	}
	sv.Messages = []*state.ChatMessage{
		{Id: 7, Text: "![shot](shot.png) ![second](shot2.png)"},
	}

	keep := v.activeDraftMediaKeepSet()
	if !keep["queued-img.png"] {
		t.Fatalf("应实时观测到后初始化的 Views 媒体引用：keep=%+v", keep)
	}

	v.openMarkdownImageLightbox("s-live", "pane-1", workDir, 7, "shot.png", "fallback")
	lb := a.WindowForPaneID("pane-1").Lightbox.Active
	if lb == nil || lb.PaneID != "pane-1" || len(lb.Images) != 2 || lb.Images[0].Title != "shot" {
		t.Fatalf("应实时定位到后登记会话的消息正文并采集多图打开灯箱：got=%+v", lb)
	}

	// 摘除后再次读取，不得残留已摘除视图的媒体引用。
	if !a.DetachSessionView("s-live", sv) {
		t.Fatal("DetachSessionView 应成功摘除视图")
	}
	keepAfter := v.activeDraftMediaKeepSet()
	if keepAfter["queued-img.png"] {
		t.Fatalf("摘除视图后不应再保留其队列媒体引用：keep=%+v", keepAfter)
	}
}
