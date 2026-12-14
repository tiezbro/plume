// sidebar_test.go 覆盖 BuildSidebar（V15b）与零双侧栏断言：
// 主舞台不自绘二级列表栏、三态筛选、分组折叠展开、悬停外链、搜索保焦、明暗与双语热切及自动选中不消耗未读。
package pullrequests

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

type prPageTestRPC struct {
	accounts         []prWSAccountView
	accountErrors    map[string]string
	fetchedAtUnix    int64
	items            []pluginapi.DiffWorkspaceItem
	details          map[string]pluginapi.DiffWorkspaceDetailResponse
	detailMetas      map[string]prWSDetailMetaResp
	patches          map[string]pluginapi.DiffWorkspacePatchResponse
	handoffCtx       *prWSHandoffContextResp
	listPageSize     int
	listErr          error
	listReqs         []pluginapi.DiffWorkspaceListRequest
	listCalls        int
	listRefreshCalls int
	accountsCalls    int
	detailCalls      []string
	detailMetaReqs   []prWSDetailMetaReq
	patchCalls       []string
	actionCalls      []pluginapi.DiffWorkspaceActionRequest
	openSettingsCt   int
	openSettingsToks []string
	openSettingsErr  error
	gestureCalls     []string
	gestureErr       error
	actionErr        error
	reviewDelay      bool
	pendingDone      func(json.RawMessage, error)
	pendingReq       pluginapi.DiffWorkspaceActionRequest
	patchDelay       map[string]bool
	pendingPatches   map[string]func(json.RawMessage, error)
	subHandlers      []func(string, json.RawMessage)
}

func newPRPageTestRPC() *prPageTestRPC {
	return &prPageTestRPC{
		details:        map[string]pluginapi.DiffWorkspaceDetailResponse{},
		detailMetas:    map[string]prWSDetailMetaResp{},
		patches:        map[string]pluginapi.DiffWorkspacePatchResponse{},
		patchDelay:     map[string]bool{},
		pendingPatches: map[string]func(json.RawMessage, error){},
	}
}

func (f *prPageTestRPC) emit(topic string, payload any) {
	raw, _ := json.Marshal(payload)
	for _, fn := range f.subHandlers {
		if fn != nil {
			fn(topic, raw)
		}
	}
}

func (f *prPageTestRPC) view(winID, slotID, surfaceID string, initCtx map[string]any, widthSig *ui.Signal[float32]) pluginsurface.View {
	var rawInit json.RawMessage
	if initCtx != nil {
		rawInit, _ = json.Marshal(initCtx)
	}
	var wReader ui.Reader[float32]
	if widthSig != nil {
		wReader = widthSig
	}
	return pluginsurface.View{
		PluginID:       "plume.pull-requests",
		SlotID:         slotID,
		SurfaceID:      surfaceID,
		WindowID:       winID,
		MountSeq:       1,
		Width:          wReader,
		InitialContext: rawInit,
		Call:           f.call,
		Gesture: func(kind, target string) (string, error) {
			f.gestureCalls = append(f.gestureCalls, kind+":"+target)
			if f.gestureErr != nil {
				return "", f.gestureErr
			}
			return "tok-" + kind, nil
		},
		Subscribe: func(receive func(string, json.RawMessage)) func() {
			idx := len(f.subHandlers)
			f.subHandlers = append(f.subHandlers, receive)
			return func() {
				if idx < len(f.subHandlers) {
					f.subHandlers[idx] = nil
				}
			}
		},
	}
}

func (f *prPageTestRPC) call(method string, args json.RawMessage, done func(json.RawMessage, error)) {
	if done == nil {
		return
	}
	switch method {
	case prRPCAccountsList:
		f.accountsCalls++
		raw, _ := json.Marshal(prWSAccountsListResp{
			Accounts:      f.accounts,
			AccountErrors: f.accountErrors,
			FetchedAtUnix: f.fetchedAtUnix,
		})
		done(raw, nil)
	case prRPCHandoffContext:
		if f.handoffCtx != nil {
			raw, _ := json.Marshal(*f.handoffCtx)
			done(raw, nil)
			return
		}
		done(nil, errors.New("handoff context not configured"))
	case prRPCOpenSettings:
		var req struct {
			GestureToken string `json:"gestureToken"`
		}
		dec := json.NewDecoder(strings.NewReader(string(args)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			done(nil, err)
			return
		}
		f.openSettingsCt++
		f.openSettingsToks = append(f.openSettingsToks, req.GestureToken)
		if f.openSettingsErr != nil {
			done(nil, f.openSettingsErr)
			return
		}
		done(json.RawMessage(`{"ok":true}`), nil)
	case prRPCDetailMeta:
		var req prWSDetailMetaReq
		_ = json.Unmarshal(args, &req)
		f.detailMetaReqs = append(f.detailMetaReqs, req)
		key := req.AccountID + "::" + strings.ToLower(req.Owner+"/"+req.Repo)
		if meta, ok := f.detailMetas[key]; ok {
			raw, _ := json.Marshal(meta)
			done(raw, nil)
			return
		}
		done(nil, errors.New("detail meta not found"))
	case pluginapi.DiffWorkspaceRPCList:
		var req pluginapi.DiffWorkspaceListRequest
		_ = json.Unmarshal(args, &req)
		f.listReqs = append(f.listReqs, req)
		f.listCalls++
		if req.Refresh {
			f.listRefreshCalls++
		}
		if f.listErr != nil {
			done(nil, f.listErr)
			return
		}
		hint := ""
		if len(f.items) == 0 && len(f.accounts) == 0 {
			hint = "尚未连接代码托管账号"
		}
		pageItems := append([]pluginapi.DiffWorkspaceItem(nil), f.items...)
		hasMore := false
		nextCursor := ""
		if f.listPageSize > 0 && len(pageItems) > f.listPageSize {
			start := req.Offset
			if req.Cursor != "" {
				var cur int
				for _, ch := range req.Cursor {
					if ch >= '0' && ch <= '9' {
						cur = cur*10 + int(ch-'0')
					}
				}
				start = cur
			}
			if start > len(pageItems) {
				start = len(pageItems)
			}
			end := start + f.listPageSize
			if end > len(pageItems) {
				end = len(pageItems)
			}
			pageItems = pageItems[start:end]
			if end < len(f.items) {
				hasMore = true
				nextCursor = string(rune('0'+end/10)) + string(rune('0'+end%10))
				if end < 10 {
					nextCursor = string(rune('0' + end))
				}
			}
		}
		raw, _ := json.Marshal(pluginapi.DiffWorkspaceListResponse{
			Items:      pageItems,
			Total:      len(f.items),
			Offset:     req.Offset,
			Limit:      pluginapi.MaxViewListLimit,
			HasMore:    hasMore,
			NextCursor: nextCursor,
			EmptyHint:  hint,
		})
		done(raw, nil)
	case pluginapi.DiffWorkspaceRPCDetail:
		var req pluginapi.DiffWorkspaceDetailRequest
		_ = json.Unmarshal(args, &req)
		f.detailCalls = append(f.detailCalls, req.ItemID)
		if det, ok := f.details[req.ItemID]; ok {
			raw, _ := json.Marshal(det)
			done(raw, nil)
			return
		}
		done(nil, errors.New("detail not found"))
	case pluginapi.DiffWorkspaceRPCPatch:
		var req pluginapi.DiffWorkspacePatchRequest
		_ = json.Unmarshal(args, &req)
		key := req.ItemID + "\x00" + req.FilePath
		f.patchCalls = append(f.patchCalls, key)
		if f.patchDelay[key] {
			f.pendingPatches[key] = done
			return
		}
		if p, ok := f.patches[key]; ok {
			raw, _ := json.Marshal(p)
			done(raw, nil)
			return
		}
		done(nil, errors.New("patch not found"))
	case pluginapi.DiffWorkspaceRPCAction:
		var req pluginapi.DiffWorkspaceActionRequest
		_ = json.Unmarshal(args, &req)
		f.actionCalls = append(f.actionCalls, req)
		switch req.ActionID {
		case prActionMarkRead:
			for i := range f.items {
				if f.items[i].ID == req.ItemID {
					f.items[i].Unread = false
				}
			}
			unread := false
			raw, _ := json.Marshal(pluginapi.DiffWorkspaceActionResponse{OK: true, Unread: &unread})
			done(raw, nil)
		case prActionOpenExternal:
			urlStr := ""
			for _, it := range f.items {
				if it.ID == req.ItemID {
					urlStr = it.URL
					break
				}
			}
			raw, _ := json.Marshal(pluginapi.DiffWorkspaceActionResponse{OK: true, OpenURL: urlStr})
			done(raw, nil)
		case prActionReviewWithAgent, prActionAskAgent:
			prompt := "read_pull_request " + req.ItemID
			raw, _ := json.Marshal(pluginapi.DiffWorkspaceActionResponse{
				OK:         true,
				PromptText: prompt,
				DraftText:  prompt,
			})
			done(raw, nil)
		case string(prReviewApprove), string(prReviewRequestChanges), string(prReviewComment):
			if f.reviewDelay {
				f.pendingReq = req
				f.pendingDone = done
				return
			}
			if f.actionErr != nil {
				done(nil, f.actionErr)
				return
			}
			raw, _ := json.Marshal(pluginapi.DiffWorkspaceActionResponse{
				OK:            true,
				RefreshDetail: true,
				RefreshList:   req.ActionID != string(prReviewComment),
			})
			done(raw, nil)
		default:
			done(nil, errors.New("unsupported action"))
		}
	default:
		done(nil, errors.New("unknown method: "+method))
	}
}

func prPageTestAssertCleanSignals(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在反应体内写信号 OwnedWrites=%v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在静态无依赖 Effect StaticEffects=%v", se)
	}
}

func prPageTestStepFrames(tt *ui.Tester, n int) {
	for range n {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
}

func prPageTestSampleItems(now time.Time) ([]prWSAccountView, []pluginapi.DiffWorkspaceItem, map[string]pluginapi.DiffWorkspaceDetailResponse) {
	accts := []prWSAccountView{
		{ID: "acct-1", Platform: "github", BaseURL: "https://github.com", Label: "公司 GitHub", Username: "reviewer", Enabled: true, HasToken: true},
	}
	pr10 := pluginapi.DiffWorkspaceItem{
		ID: "acct-1::acme/core#10", Title: "Fix deadlock", Repo: "acme/core", Number: 10, State: "open",
		Author: "bob", BranchHead: "fix/deadlock", BranchBase: "main", Unread: true,
		UpdatedAtUnix: now.Unix(), URL: "https://github.com/acme/core/pull/10",
		Meta: map[string]string{
			"accountId":    "acct-1",
			"accountLabel": "公司 GitHub",
			"platform":     "github",
			"groups":       "waiting_review",
			"checks":       "failure",
		},
	}
	pr11 := pluginapi.DiffWorkspaceItem{
		ID: "acct-1::acme/web#11", Title: "Add sidebar", Repo: "acme/web", Number: 11, State: "open",
		Author: "reviewer", BranchHead: "feat/sidebar", BranchBase: "main", Unread: false,
		UpdatedAtUnix: now.Add(-time.Minute).Unix(), URL: "https://github.com/acme/web/pull/11",
		Meta: map[string]string{
			"accountId":    "acct-1",
			"accountLabel": "公司 GitHub",
			"platform":     "github",
			"groups":       "authored",
			"checks":       "success",
		},
	}
	details := map[string]pluginapi.DiffWorkspaceDetailResponse{
		pr10.ID: {
			Item: pr10,
			Body: "Fix lock ordering.",
			Checks: []pluginapi.DiffWorkspaceCheck{
				{Name: "unit-test", Status: "completed", Conclusion: "failure"},
			},
			Comments: []pluginapi.DiffWorkspaceComment{
				{ID: "1", Author: "alice", Body: "Looks close!", CreatedAtUnix: now.Add(-10 * time.Minute).Unix()},
			},
			Files: []pluginapi.DiffWorkspaceFile{
				{
					Path:        "lock.go",
					Status:      "modified",
					Added:       2,
					Removed:     1,
					Version:     "sha-10",
					InlinePatch: "@@ -1 +1,2 @@\n-old\n+new1\n+new2",
				},
			},
			TotalFiles: 1,
		},
		pr11.ID: {
			Item: pr11,
			Body: "Sidebar body.",
		},
	}
	return accts, []pluginapi.DiffWorkspaceItem{pr10, pr11}, details
}

func TestSidebarInteractionsAndNoDuplicateColumn(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	rpc := newPRPageTestRPC()
	rpc.accounts, rpc.items, rpc.details = prPageTestSampleItems(now)

	var openedURLs []string
	deps := Deps{
		ApplyResult: func(resp pluginapi.DiffWorkspaceActionResponse) error {
			if resp.OpenURL != "" {
				openedURLs = append(openedURLs, resp.OpenURL)
			}
			return nil
		},
	}

	msg := locales.In("zh-Hans")
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)

	// 1. 主舞台 BuildPage 绝不渲染二级左侧 PR 列表栏（零重复搜索框 / 零三态筛选按钮）。
	winStageOnly := "win-sidebar-stage-only"
	stageOnly := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Current().Root().Style(s.Background(pal.Shell))
		BuildPage(rpc.view(winStageOnly, "pull-requests", "pr-stage", map[string]any{"reducedMotion": true}, nil), deps)
	}, 960, 720)
	t.Cleanup(stageOnly.Close)
	stageOnly.SetLocale("zh-Hans")
	prPageTestStepFrames(stageOnly, 3)

	if stageOnly.HasText(msg.PrSearchPlaceholder()) || stageOnly.HasText(msg.PrFilterReviewing()) {
		t.Fatalf("BuildPage 不得再渲染二级 PR 列表侧栏，texts=%q", stageOnly.Texts())
	}
	prPageTestAssertCleanSignals(t, stageOnly)

	// 2. 独立左侧主侧栏 BuildSidebar：验证三态筛选、分组折叠展开、悬停外链、搜索过滤与无命中空态。
	winSide := "win-sidebar-only"
	sideTester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Current().Root().Style(s.Background(pal.WindowBg))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildSidebar(rpc.view(winSide, "pull-requests-sidebar", "pr-side", map[string]any{"reducedMotion": true}, nil))
		})
	}, 248, 720)
	t.Cleanup(sideTester.Close)
	sideTester.SetLocale("zh-Hans")
	prPageTestStepFrames(sideTester, 4)

	ws := prWorkspaces[winSide]
	if ws == nil {
		t.Fatal("期望活动工作区状态已注册")
	}
	ws.applyResult = deps.ApplyResult

	// 三态筛选：切到「由我创建」仅显示 Add sidebar，不显示 Fix deadlock。
	if err := sideTester.Click(msg.PrGroupAuthored()); err != nil {
		t.Fatalf("点击「由我创建」筛选失败: %v", err)
	}
	prPageTestStepFrames(sideTester, 3)
	if sideTester.HasText("Fix deadlock") || !sideTester.HasText("Add sidebar") {
		t.Fatalf("authored 筛选下应仅展示由我创建的 PR，texts=%q", sideTester.Texts())
	}
	if err := sideTester.Click(msg.PrFilterAll()); err != nil {
		t.Fatalf("切回全部筛选失败: %v", err)
	}
	prPageTestStepFrames(sideTester, 3)

	// 折叠「等你审查」分组再展开。
	if err := sideTester.Click(msg.PrGroupWaitingReview()); err != nil {
		t.Fatalf("点击「等你审查」分组头折叠失败: %v", err)
	}
	prPageTestStepFrames(sideTester, 3)
	if !ws.groupCollapsed[prGroupWaitingReview] {
		t.Fatal("点击「等你审查」分组头后应进入折叠态")
	}
	if err := sideTester.Click(msg.PrGroupWaitingReview()); err != nil {
		t.Fatalf("再次点击「等你审查」分组头展开失败: %v", err)
	}
	prPageTestStepFrames(sideTester, 3)
	if ws.groupCollapsed[prGroupWaitingReview] {
		t.Fatal("再次点击「等你审查」分组头后应恢复展开态")
	}

	// 悬停 PR 行浮现外部链接按钮并点击触发 open_external。
	rowRect, ok := sideTester.Find("Add sidebar")
	if !ok {
		t.Fatalf("未找到 PR 行 Add sidebar，texts=%q", sideTester.Texts())
	}
	sideTester.MoveTo(ui.Point{X: rowRect.X + 20, Y: rowRect.Y + rowRect.H/2})
	prPageTestStepFrames(sideTester, 2)
	if err := sideTester.Click(msg.PrOpenExternal()); err != nil {
		t.Fatalf("悬停 PR 行后点击外部链接按钮失败: %v", err)
	}
	prPageTestStepFrames(sideTester, 2)
	if len(openedURLs) != 1 || openedURLs[0] != "https://github.com/acme/web/pull/11" {
		t.Fatalf("期望打开 PR #11 外链，got=%v", openedURLs)
	}

	// 搜索过滤命中与无命中空态。
	ws.setFilterQuery("deadlock")
	prPageTestStepFrames(sideTester, 2)
	if !sideTester.HasText("Fix deadlock") || sideTester.HasText("Add sidebar") {
		t.Fatalf("搜索 deadlock 过滤结果异常，texts=%q", sideTester.Texts())
	}
	ws.setFilterQuery("non-existent-pr-xyz")
	prPageTestStepFrames(sideTester, 2)
	if !sideTester.HasText(msg.PrEmptyListTitle()) {
		t.Fatalf("无命中搜索应展示空态提示，texts=%q", sideTester.Texts())
	}
	prPageTestAssertCleanSignals(t, sideTester)
}

func TestSidebarFilterPreservesSearchFocusAndReactiveLocale(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	rpc := newPRPageTestRPC()
	rpc.accounts, rpc.items, rpc.details = prPageTestSampleItems(now)

	palLight := theme.Compute(false, theme.AccentBlue, 0.5)
	palLight.Reduced = true
	palDark := theme.Compute(true, theme.AccentBlue, 0.5)
	palDark.Reduced = true
	palSig := ui.NewSignal(palLight)
	msg := locales.In("zh-Hans")

	winID := "win-sidebar-focus-locale"
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildSidebar(rpc.view(winID, "pull-requests-sidebar", "pr-side", map[string]any{"reducedMotion": true}, nil))
	}, 260, 720)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	prPageTestStepFrames(tt, 4)

	// 1. 聚焦搜索框并连续键入过滤关键字：搜索框保持聚焦且列表精准过滤。
	if err := tt.Click(msg.PrSearchPlaceholder()); err != nil {
		t.Fatalf("点击侧栏搜索框失败: %v", err)
	}
	prPageTestStepFrames(tt, 2)
	tt.Type("dead")
	prPageTestStepFrames(tt, 3)

	if !tt.HasText("Fix deadlock") || tt.HasText("Add sidebar") {
		t.Fatalf("输入 dead 后侧栏应仅展示匹配条目，texts=%q", tt.Texts())
	}
	// 继续追加输入验证未失焦。
	tt.Type("lock")
	prPageTestStepFrames(tt, 2)
	ws := prWorkspaces[winID]
	if got := ws.filterQuerySig.Peek(); got != "deadlock" {
		t.Fatalf("连续输入期间搜索框失焦或重建，got query=%q", got)
	}

	// 2. Escape 清空搜索，热切深色主题与英文语言，分组标题实时切换为英文。
	tt.Key(0, ui.KeyEscape)
	palSig.Set(palDark)
	tt.SetLocale("en")
	prPageTestStepFrames(tt, 3)

	if got := ws.filterQuerySig.Peek(); got != "" {
		t.Fatalf("按 Escape 应清空搜索框，got=%q", got)
	}
	if !tt.HasText(locales.In("en").PrGroupWaitingReview()) {
		t.Fatalf("热切至英文后分组标题应实时更新，texts=%q", tt.Texts())
	}
	prPageTestAssertCleanSignals(t, tt)
}

func TestSidebarAutoSelectDoesNotClearUnreadUntilUserClicks(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	rpc := newPRPageTestRPC()
	rpc.accounts, rpc.items, rpc.details = prPageTestSampleItems(now)

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)

	winID := "win-sidebar-unread"
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(250), s.NoShrink(true), s.Height(s.Fill)).Children(func() {
				BuildSidebar(rpc.view(winID, "pull-requests-sidebar", "pr-side", map[string]any{"reducedMotion": true}, nil))
			})
			ui.Box().Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
				BuildPage(rpc.view(winID, "pull-requests", "pr-page", map[string]any{"reducedMotion": true}, nil), Deps{})
			})
		})
	}, 1020, 720)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	prPageTestStepFrames(tt, 4)

	ws := prWorkspaces[winID]
	if ws.selectedID != "acct-1::acme/core#10" {
		t.Fatalf("首屏应自动选中首个可见 PR #10，实际=%q", ws.selectedID)
	}
	// 首屏自动选中绝不能发起 mark_read RPC 或清除未读状态。
	for _, act := range rpc.actionCalls {
		if act.ActionID == prActionMarkRead {
			t.Fatalf("首屏自动选中严禁调用 mark_read，实际收到=%+v", rpc.actionCalls)
		}
	}
	if !rpc.items[0].Unread {
		t.Fatal("首屏自动选中后 PR #10 必须仍保持未读态")
	}

	// 用户显式点击 PR 行后才发送 mark_read 并清除未读态。
	rowRect, ok := tt.Find("acme/core #10")
	if !ok {
		t.Fatalf("未找到 PR #10 侧栏行，texts=%q", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: rowRect.X + 10, Y: rowRect.Y + rowRect.H/2})
	prPageTestStepFrames(tt, 3)

	marked := false
	for _, act := range rpc.actionCalls {
		if act.ActionID == prActionMarkRead && act.ItemID == "acct-1::acme/core#10" {
			marked = true
			break
		}
	}
	if !marked {
		t.Fatalf("用户显式点击 PR 行后应调用 mark_read，实际动作=%+v", rpc.actionCalls)
	}
	if rpc.items[0].Unread {
		t.Fatal("用户显式点击后 PR #10 应清除未读状态")
	}
	prPageTestAssertCleanSignals(t, tt)
}

func TestSidebarMultiAccountPlatformRepoStateFilter(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	rpc := newPRPageTestRPC()
	rpc.accounts = []prWSAccountView{
		{ID: "acct-gh", Platform: "github", Label: "GitHub Work", Username: "me", Enabled: true, HasToken: true},
		{ID: "acct-gl", Platform: "gitlab", Label: "GitLab Corp", Username: "me", Enabled: true, HasToken: true},
	}
	rpc.items = []pluginapi.DiffWorkspaceItem{
		{
			ID: "acct-gh::org/alpha#1", Title: "Alpha Feature", Repo: "org/alpha", Number: 1, State: "open",
			UpdatedAtUnix: now.Unix(),
			Meta:          map[string]string{"accountId": "acct-gh", "platform": "github", "groups": "waiting_review"},
		},
		{
			ID: "acct-gl::team/beta#2", Title: "Beta Draft", Repo: "team/beta", Number: 2, State: "open", Draft: true,
			UpdatedAtUnix: now.Add(-time.Minute).Unix(),
			Meta:          map[string]string{"accountId": "acct-gl", "platform": "gitlab", "groups": "waiting_review"},
		},
	}

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)

	winID := "win-sidebar-multi-acct"
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildSidebar(rpc.view(winID, "pull-requests-sidebar", "pr-side", map[string]any{"reducedMotion": true}, nil))
	}, 260, 720)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	prPageTestStepFrames(tt, 4)

	if !tt.HasText("GitHub Work") || !tt.HasText("GitLab Corp") {
		t.Fatalf("多账号场景应展示账号筛选胶囊，texts=%q", tt.Texts())
	}
	if err := tt.Click("GitLab Corp"); err != nil {
		t.Fatalf("点击 GitLab 账号胶囊失败: %v", err)
	}
	prPageTestStepFrames(tt, 2)
	if tt.HasText("Alpha Feature") || !tt.HasText("Beta Draft") {
		t.Fatalf("按账号筛选 GitLab 后结果不符，texts=%q", tt.Texts())
	}

	// 验证平台/仓库/状态纯筛选函数精确工作。
	ws := prWorkspaces[winID]
	ws.filterAccount = ""
	ws.filterPlatform = "github"
	if got := ws.visibleGrouped(""); len(got.waitingReview) != 1 || !strings.Contains(got.waitingReview[0].ID, "acct-gh") {
		t.Fatalf("按平台筛选 github 失败: %+v", got)
	}
	ws.filterPlatform = ""
	ws.filterRepo = "team/beta"
	if got := ws.visibleGrouped(""); len(got.waitingReview) != 1 || got.waitingReview[0].Repo != "team/beta" {
		t.Fatalf("按仓库筛选 team/beta 失败: %+v", got)
	}
	ws.filterRepo = ""
	ws.filterState = "draft"
	if got := ws.visibleGrouped(""); len(got.waitingReview) != 1 || !got.waitingReview[0].Draft {
		t.Fatalf("按草稿状态筛选失败: %+v", got)
	}
	prPageTestAssertCleanSignals(t, tt)
}

func TestSidebarInitQueryAndOpenSettingsGestureError(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	rpc := newPRPageTestRPC()
	rpc.accounts, rpc.items, rpc.details = prPageTestSampleItems(now)
	msg := locales.In("zh-Hans")

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)

	winID := "win-sidebar-init-query-settings"
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildSidebar(rpc.view(winID, "pull-requests-sidebar", "pr-side", map[string]any{
			"query":         "deadlock",
			"reducedMotion": true,
		}, nil))
	}, 260, 720)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	prPageTestStepFrames(tt, 4)

	// MF-01：InitialContext.query 在构造 filterQuerySig 时直接初始化，首屏生效且 OwnedWrites==0。
	if !tt.HasText("Fix deadlock") || tt.HasText("Add sidebar") {
		t.Fatalf("InitialContext.query=deadlock 应立即过滤列表，texts=%q", tt.Texts())
	}

	// MF-03：仅挂 BuildSidebar（无 ws.applyResult）点击设置按钮应经 v.Gesture("openPanel","settings") 调 pr.open_settings。
	if err := tt.Click(msg.SettingsNavHosting()); err != nil {
		t.Fatalf("点击侧栏设置按钮失败: %v", err)
	}
	prPageTestStepFrames(tt, 2)
	if rpc.openSettingsCt != 1 || len(rpc.openSettingsToks) != 1 || rpc.openSettingsToks[0] != "tok-openPanel" {
		t.Fatalf("侧栏设置按钮应携带手势令牌调用 pr.open_settings，ct=%d toks=%v", rpc.openSettingsCt, rpc.openSettingsToks)
	}
	if len(rpc.gestureCalls) != 1 || rpc.gestureCalls[0] != "openPanel:settings" {
		t.Fatalf("侧栏设置按钮手势必须精确绑定 openPanel:settings，got=%v", rpc.gestureCalls)
	}

	// 后端或手势报错必须显式反馈在侧栏，不得静默吞错。
	rpc.openSettingsErr = errors.New("hosting settings unavailable")
	if err := tt.Click(msg.SettingsNavHosting()); err != nil {
		t.Fatalf("再次点击侧栏设置按钮失败: %v", err)
	}
	prPageTestStepFrames(tt, 2)
	if !tt.HasText("hosting settings unavailable") {
		t.Fatalf("pr.open_settings 失败时侧栏应展示可见错误，texts=%q", tt.Texts())
	}
	prPageTestAssertCleanSignals(t, tt)
}
