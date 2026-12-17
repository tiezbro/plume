// media_u04_views_closure_test.go 回归验证 M048：desktop/media 通过实时 views 闭包读取当前会话视图表而非冻结初始化时的 map 头。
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
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(imgPath, []byte("fake-png"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 构造 view 时 a.Views 故意为 nil，验证后续经 EnsureSessionView 初始化与摘除都能被同一 view 实时观测。
	a := &state.App{DataDir: dir}
	v := newView(a)

	sv, created := a.EnsureSessionView("s-live")
	if !created || sv == nil {
		t.Fatal("EnsureSessionView 应按需创建视图")
	}
	sv.Queue = []session.QueueItem{
		{Attachments: []llm.Content{{Type: "image", Path: "queued-img.png"}}},
	}
	sv.Messages = []*state.ChatMessage{
		{Id: 7, Text: "![shot](shot.png)"},
	}

	keep := v.activeDraftMediaKeepSet()
	if !keep["queued-img.png"] {
		t.Fatalf("views 闭包应实时观测到后初始化的 Views 媒体引用：keep=%+v", keep)
	}

	var openedText string
	v.openMarkdownLocal = func(_, _, mdText, _, _ string) { openedText = mdText }
	v.openMarkdownImageLightbox("s-live", "pane-1", dir, 7, "shot.png", "shot")
	if openedText != "![shot](shot.png)" {
		t.Fatalf("views 闭包应实时定位到后登记会话的消息正文：got=%q", openedText)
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
