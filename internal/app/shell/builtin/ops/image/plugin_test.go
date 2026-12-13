package image

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/image"
)

func assertCleanImageSignals(t *testing.T, tr *ui.Tester) {
	t.Helper()
	if got := tr.Untracked(); len(got) > 0 {
		t.Fatalf("expected zero Untracked signal reads, got %v", got)
	}
	if got := tr.OwnedWrites(); len(got) > 0 {
		t.Fatalf("expected zero OwnedWrites, got %v", got)
	}
	if got := tr.StaticEffects(); len(got) > 0 {
		t.Fatalf("expected zero StaticEffects, got %v", got)
	}
}

func TestImagePluginCardsGalleryLineageAndActions(t *testing.T) {
	dir := t.TempDir()
	var openedSession, stoppedSession string
	var attached []string
	app := &state.App{DataDir: dir}
	host := &Host{
		OpenSession:     func(sid string) { openedSession = sid },
		StopSession:     func(sid string) { stoppedSession = sid },
		AttachFilePaths: func(paths []string) { attached = append(attached, paths...) },
	}

	plg := New(app, host)
	reg := stateplugins.NewRegistry()
	if err := reg.Register(plg); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := reg.ActivateAll(nil); err != nil {
		t.Fatalf("activate: %v", err)
	}

	if len(plg.AgentTools()) != 1 || plg.AgentTools()[0].Definition().Name != domain.ToolName {
		t.Fatal("expected image_generate agent tool registered")
	}
	if !plg.MatchToolCard(stateplugins.ToolCardReq{ToolName: domain.ToolName}) {
		t.Fatal("expected MatchToolCard true for image_generate")
	}

	rec1 := domain.Record{
		ID:          "img-1",
		SessionID:   "sess-main",
		ToolCallID:  "call-1",
		Prompt:      "morning forest mist",
		Model:       "gpt-image-1",
		AspectRatio: "16:9",
		MediaPath:   "abc123.png",
		MediaType:   "image/png",
		CreatedAt:   time.Now().Add(-2 * time.Hour),
	}
	rec2 := domain.Record{
		ID:            "img-2",
		SessionID:     "sess-main",
		ToolCallID:    "call-2",
		Prompt:        "add golden sunbeams",
		Model:         "gpt-image-1",
		AspectRatio:   "16:9",
		MediaPath:     "def456.png",
		MediaType:     "image/png",
		ParentImageID: "img-1",
		CreatedAt:     time.Now().Add(-1 * time.Hour),
	}
	recChild := domain.Record{
		ID:              "img-child",
		SessionID:       "sess-sub",
		ParentSessionID: "sess-main",
		Prompt:          "subsession hidden",
		Model:           "gpt-image-1",
		MediaPath:       "sub789.png",
		CreatedAt:       time.Now(),
	}
	if err := plg.Store().Add(rec1, rec2, recChild); err != nil {
		t.Fatalf("add records: %v", err)
	}

	// 验证画廊按天过滤子会话
	groups := plg.Store().ListTopLevelByDay("")
	count := 0
	for _, g := range groups {
		count += len(g.Records)
	}
	if count != 2 {
		t.Fatalf("expected 2 non-subsession records, got %d", count)
	}

	// 验证流光进度卡、错误卡、完成卡及画廊详情页真渲染不 panic
	m := locales.In("zh-Hans")
	detBytes, _ := json.Marshal(domain.ToolOutputDetails{
		Prompt:  rec2.Prompt,
		Model:   rec2.Model,
		Records: []domain.Record{rec2},
	})
	plg.openInGallery(rec2)
	plg.OnSessionEvent(stateplugins.SessionEvent{Kind: stateplugins.EventTurnStarted, SessionID: "sess-main"})

	tester := ui.NewTester(func() {
		ui.Column().Key("root").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			plg.BuildToolCard(m, stateplugins.ToolCardReq{
				CallID: "call-p", ToolName: domain.ToolName, Done: false, Width: 600,
				Input: json.RawMessage(`{"aspect_ratio":"16:9","count":2}`),
			})
			plg.BuildToolCard(m, stateplugins.ToolCardReq{
				CallID: "call-e", ToolName: domain.ToolName, Done: true, IsError: true, Result: "quota exceeded", Width: 600,
			})
			plg.BuildToolCard(m, stateplugins.ToolCardReq{
				CallID: "call-2", ToolName: domain.ToolName, Done: true, Details: detBytes, Width: 600,
			})
			plg.BuildRailPage(m, galleryRailPageID, 960, 640)
		})
	}, 960, 640)
	tester.Frame()
	assertCleanImageSignals(t, tester)

	// 验证改图草稿回送、跳回对话定位与停止会话
	plg.sendEditDraftToSession(m, rec2, "make sky purple")
	if openedSession != "sess-main" || app.Composer.PendingDraft != "make sky purple" || len(attached) != 1 {
		t.Fatalf("unexpected edit draft handoff: sess=%q draft=%q att=%v", openedSession, app.Composer.PendingDraft, attached)
	}
	plg.locateInTranscript(rec2)
	if app.MainWindow().ActivePluginRailPage != "" {
		t.Fatal("expected gallery page closed after locateInTranscript")
	}
	if host.StopSession("sess-main"); stoppedSession != "sess-main" {
		t.Fatal("expected StopSession invoked")
	}

	// 验证会话删除事件清理画廊记录
	plg.OnSessionEvent(stateplugins.SessionEvent{Kind: stateplugins.EventSessionDeleted, SessionID: "sess-main"})
	if len(plg.Store().ListTopLevelByDay("")) != 0 {
		t.Fatal("expected gallery records pruned on session deletion")
	}
}

func TestImagePluginResolveModelAndSessionMetaZeroRace(t *testing.T) {
	uiQueue := make(chan func(), 128)
	stopUI := make(chan struct{})
	uiDone := make(chan struct{})

	app := &state.App{
		DataDir: t.TempDir(),
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(fn func()) {
				select {
				case uiQueue <- fn:
				case <-stopUI:
				}
			},
		}),
	}
	t.Cleanup(func() { app.RT.Close(0, nil, nil) })

	go func() {
		defer close(uiDone)
		for {
			select {
			case <-stopUI:
				return
			case fn := <-uiQueue:
				// 即使激活和查询连续入队，首个回调也必须看到完整配置。每次读取前都在 UI 线程替换快照。
				app.Prefs.ImageModel = "openai/gpt-image-1"
				app.Providers = []llm.ProviderConfig{{
					ID: "openai", Enabled: true, BaseURL: "https://api.example.com/v1", APIKey: "sk-test",
					Models: []llm.ProviderModel{{ModelID: "gpt-image-1", Name: "GPT Image"}},
				}}
				app.ChatgptProviders = nil
				app.Gateway.BaseURL = "https://gw.example.com"
				app.Sessions = []session.Summary{{ID: "s-img", Title: "海报设计"}}
				fn()
			}
		}
	}()

	plg := New(app, nil)
	actDone := make(chan error, 1)
	uiQueue <- func() { actDone <- plg.Activate(nil) }
	if err := <-actDone; err != nil {
		close(stopUI)
		<-uiDone
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				ep, err := plg.resolveModelEndpoint(context.Background(), "")
				if err != nil || ep.ModelID != "gpt-image-1" || ep.BaseURL != "https://api.example.com/v1" {
					t.Errorf("resolveModelEndpoint 异常：ep=%+v err=%v", ep, err)
					return
				}
				meta := plg.sessionMetaFor("s-img")
				if meta.Title != "海报设计" {
					t.Errorf("sessionMetaFor 异常：meta=%+v", meta)
					return
				}
			}
		}()
	}
	wg.Wait()

	close(stopUI)
	<-uiDone
	_ = plg.Deactivate(context.Background())
}

func TestImagePluginDownloadAtomicAndApplyComposerDraft(t *testing.T) {
	dataDir := t.TempDir()
	mediaDir := domain.MediaDir(dataDir)
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	payload := []byte("fake-png-atomic-bytes-123456")
	if err := os.WriteFile(filepath.Join(mediaDir, "pic.png"), payload, 0o600); err != nil {
		t.Fatal(err)
	}

	outDir := t.TempDir()
	dstPath := filepath.Join(outDir, "exported.png")
	doneCh := make(chan struct{})
	var gotSID, gotText string
	var gotAppend bool
	var gotAttach []string

	app := &state.App{
		DataDir: dataDir,
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(fn func()) {
				fn()
				select {
				case <-doneCh:
				default:
					close(doneCh)
				}
			},
		}),
		Host: state.HostBridgeState{
			SaveFileDialog: func(mygo.SaveDialogOptions) (string, error) {
				return dstPath, nil
			},
		},
	}
	app.Composer.Input = "原主屏草稿"
	t.Cleanup(func() { app.RT.Close(0, nil, nil) })
	plg := New(app, &Host{
		ApplyComposerDraft: func(sessionID, text string, appendMode bool, attachPaths []string) {
			gotSID, gotText, gotAppend = sessionID, text, appendMode
			gotAttach = append([]string(nil), attachPaths...)
		},
	})
	m := locales.In("zh-Hans")
	rec := domain.Record{ID: "r1", SessionID: "sess-right", Prompt: "sunset", MediaPath: "pic.png"}

	// 1. 验证原子写盘无残留临时文件
	plg.downloadRecordImage(m, rec)
	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待画廊下载回调超时")
	}
	written, err := os.ReadFile(dstPath)
	if err != nil || !bytes.Equal(written, payload) {
		t.Fatalf("原子写盘内容不匹配：err=%v got=%q", err, written)
	}
	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), ".plume-img-") {
			t.Fatalf("原子写盘后不应残留临时文件：%s", ent.Name())
		}
	}

	// 2. 验证 sendEditDraftToSession 改走 Host.ApplyComposerDraft(sid, draftText, false, attachPaths)
	plg.sendEditDraftToSession(m, rec, "把天空改成极光")
	wantFull := filepath.Join(mediaDir, "pic.png")
	if gotSID != "sess-right" || gotText != "把天空改成极光" || gotAppend || len(gotAttach) != 1 || gotAttach[0] != wantFull {
		t.Fatalf("ApplyComposerDraft 参数异常：sid=%q text=%q append=%v attach=%v", gotSID, gotText, gotAppend, gotAttach)
	}
	if app.Composer.Input != "原主屏草稿" {
		t.Fatalf("走 ApplyComposerDraft 时不应篡改单屏 app.Composer.Input，实际=%q", app.Composer.Input)
	}
}
