// locale_roundtrip_test.go 验证后台任务面板与调用轨迹面板在中文→英文→中文热切换时零重建原位更新。
package diagnostics

import (
	"testing"
	"time"
	"unicode"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	statediag "plume/internal/app/state/diagnostics"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

// TestDiagnosticsPanelsLocaleRoundTrip 验证后台任务与调用轨迹双面板中英双语热切零重建原位更新。
func TestDiagnosticsPanelsLocaleRoundTrip(t *testing.T) {
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	zh := locales.In("zh-Hans")
	en := locales.In("en")

	tasksSt := &statediag.JobsPanelState{}
	traceSt := &statediag.TracePanelState{}

	rootBuilds := 0
	tt := ui.NewTester(func() {
		rootBuilds++
		theme.With(pal, func() {
			ui.Column().Children(func() {
				BuildTasksPanel(tasksSt, TasksHost{})
				BuildTracePanel(traceSt, TraceHost{})
			})
		})
	}, 960, 860)
	defer tt.Close()
	defer tt.SetLocale("")

	tt.SetLocale("zh-Hans")
	tt.Frame()
	for _, want := range []string{"后台任务", zh.DiagFilterAll(), zh.DiagJobRunning(), zh.DiagJobEnded(), "调用轨迹", zh.DiagTraceEmpty()} {
		if !tt.HasText(want) {
			t.Fatalf("初始中文面板缺少词条 %q，texts=%v", want, tt.Texts())
		}
	}

	tt.SetLocale("en")
	tt.Frame()
	if rootBuilds != 1 {
		t.Fatalf("切换英文触发根视图重建：rootBuilds=%d", rootBuilds)
	}
	for _, want := range []string{"Background Tasks", en.DiagFilterAll(), en.DiagJobRunning(), en.DiagJobEnded(), "Execution Trace", en.DiagTraceEmpty()} {
		if !tt.HasText(want) {
			t.Fatalf("切换英文后未原位更新 %q，texts=%v", want, tt.Texts())
		}
	}
	for _, stale := range []string{"后台任务", zh.DiagFilterAll(), zh.DiagJobRunning(), "调用轨迹", zh.DiagTraceEmpty()} {
		if tt.HasText(stale) {
			t.Fatalf("切换英文后残留中文词条 %q，texts=%v", stale, tt.Texts())
		}
	}

	tt.SetLocale("zh-Hans")
	tt.Frame()
	if rootBuilds != 1 {
		t.Fatalf("切回中文触发根视图重建：rootBuilds=%d", rootBuilds)
	}
	for _, want := range []string{"后台任务", zh.DiagFilterAll(), "调用轨迹", zh.DiagTraceEmpty()} {
		if !tt.HasText(want) {
			t.Fatalf("切回中文后未恢复 %q，texts=%v", want, tt.Texts())
		}
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("static effects: %v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("owned writes: %v", ow)
	}
}

func TestDiagnosticsMigratedButtonsAndExportLocaleRoundTrip(t *testing.T) {
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	zh := locales.In("zh-Hans")
	en := locales.In("en")
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

	jobs := []bgjobs.JobSnapshot{{
		ID:        "job-dev",
		SessionID: "s1",
		Kind:      bgjobs.KindCommand,
		Command:   "pnpm dev",
		Status:    bgjobs.StatusRunning,
		LogPath:   "/tmp/job-dev.log",
		StartedAt: now.Add(-10 * time.Second),
	}}
	st := &statediag.JobsPanelState{SessionID: "s1"}
	st.SetEndpoints("s1", map[string][]bgjobs.ServiceEndpoint{
		"job-dev": {{Host: "127.0.0.1", Port: 5173, URL: "http://127.0.0.1:5173/", IsHTTP: true}},
	}, "", now)
	st.OpenFullLog(jobs[0])
	st.SetFullLogResult("job-dev", "server ready\n", false, "")
	host := TasksHost{
		SessionID:      func() string { return "s1" },
		Shown:          true,
		Reduced:        true,
		Now:            now,
		Jobs:           func() []bgjobs.JobSnapshot { return jobs },
		OnOpenExternal: func(string) {},
		OnOpenFile:     func(string) error { return nil },
	}

	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			BuildTasksPanel(st, host)
			BuildTasksOverlays(st, host)
		})
	}, 960, 860)
	defer tt.Close()
	defer tt.SetLocale("")

	tt.SetLocale("zh-Hans")
	tt.Frame()
	if !tt.HasText(zh.DiagOpenInBrowser()) || !tt.HasText(zh.DiagOpenInEditor()) {
		t.Fatalf("中文态后台任务缺少在浏览器中打开/用编辑器打开按钮，texts=%v", tt.Texts())
	}

	tt.SetLocale("en")
	tt.Frame()
	if !tt.HasText(en.DiagOpenInBrowser()) || !tt.HasText(en.DiagOpenInEditor()) {
		t.Fatalf("英文态未更新 Open in browser / Open in editor，texts=%v", tt.Texts())
	}
	if tt.HasText(zh.DiagOpenInBrowser()) || tt.HasText(zh.DiagOpenInEditor()) {
		t.Fatalf("英文态残留中文按钮文案，texts=%v", tt.Texts())
	}
	for _, txt := range []string{en.DiagOpenInBrowser(), en.DiagOpenInEditor()} {
		for _, r := range txt {
			if unicode.Is(unicode.Han, r) {
				t.Fatalf("英文按钮词条残留中文: %q", txt)
			}
		}
	}

	tt.SetLocale("zh-Hans")
	tt.Frame()
	if !tt.HasText(zh.DiagOpenInBrowser()) || !tt.HasText(zh.DiagOpenInEditor()) {
		t.Fatalf("切回中文后按钮文案未恢复，texts=%v", tt.Texts())
	}

	// 验证导出调用轨迹对话框标题跟随当前语言。
	var gotTitle string
	capDlg := func(opts mygo.SaveDialogOptions) (string, error) {
		gotTitle = opts.Title
		return "", nil
	}
	tt.SetLocale("zh-Hans")
	_ = SaveTraceExport(capDlg, "json", "s1.json", []byte("{}"))
	if gotTitle != zh.DiagExportTraceTitle() {
		t.Fatalf("中文态导出标题不符: got=%q want=%q", gotTitle, zh.DiagExportTraceTitle())
	}
	tt.SetLocale("en")
	_ = SaveTraceExport(capDlg, "json", "s1.json", []byte("{}"))
	if gotTitle != en.DiagExportTraceTitle() {
		t.Fatalf("英文态导出标题不符: got=%q want=%q", gotTitle, en.DiagExportTraceTitle())
	}
	for _, r := range gotTitle {
		if unicode.Is(unicode.Han, r) {
			t.Fatalf("英文态导出标题残留中文: %q", gotTitle)
		}
	}
	tt.SetLocale("zh-Hans")
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("static effects: %v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("owned writes: %v", ow)
	}
}
