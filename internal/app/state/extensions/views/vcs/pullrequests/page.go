// page.go 提供「拉取请求」右侧主舞台唯一导出入口 BuildPage（V15），
// 严格仅绘制右侧主舞台（未连接账号引导、空态、PR 详情与确认弹窗），绝不自绘第二条左侧列表侧栏，
// 并承载本包共享的本地化读取、相对时间、安全外链校验、Agent 交接与语义配色纯辅助函数。
package pullrequests

import (
	"encoding/json"
	"math"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type prStageKey struct {
	signedOut  bool
	selectedID string
}

// BuildPage 渲染「拉取请求」右侧主舞台（V15），经 pluginsurface.View 与 deps 对接异步 RPC、
// 按需 DiffStateCache 及受控宿主动作回写；左侧 PR 列表由 BuildSidebar（V15b）独占承担。
func BuildPage(v pluginsurface.View, deps Deps) {
	c := ui.Current()
	r := theme.Reader()
	ic := prWSParseInitContext(v.InitialContext)
	ws := acquirePRWorkspace(prWSWindowKey(v, ic), ic.Query)
	ws.ensureDiffCache(deps)
	ws.applyInitFilters(ic)

	reducedFn := prWSReducedFn(r, ic.ReducedMotion)
	disposed := false
	isDisposed := func() bool { return disposed }

	ws.pageMountSeq++
	pageMountSeq := ws.pageMountSeq
	ws.applyResult = deps.ApplyResult
	ws.handoffToAgent = deps.HandoffToAgent
	ws.editorTheme = deps.EditorTheme
	ws.pageCall = v.Call
	stopPeriodic := ws.registerPeriodicSource(c, v.Shown, v.Call, isDisposed)

	var unsub func()
	if v.Subscribe != nil {
		unsub = v.Subscribe(func(topic string, payload json.RawMessage) {
			if disposed {
				return
			}
			ws.handleSubscribeEvent(topic, payload, prWSWallNow(c), v.Call, isDisposed, true)
		})
	}
	ui.OnCleanup(func() {
		disposed = true
		stopPeriodic()
		if unsub != nil {
			unsub()
		}
		if ws.pageMountSeq == pageMountSeq {
			ws.pageCall = nil
			ws.applyResult = nil
			ws.handoffToAgent = nil
			ws.editorTheme = nil
		}
		releasePRWorkspace(ws)
	})

	selectedMemo := ui.NewMemo(func() string {
		_ = ws.revSig.Get()
		return ws.selectedID
	})
	firstSelected := true
	ui.Watch(selectedMemo.Get, func(selID, _ string) {
		if firstSelected {
			firstSelected = false
			return
		}
		if disposed || selID == "" {
			return
		}
		ws.loadDetail(selID, false, v.Call, isDisposed)
	})

	firstReload := true
	ui.Watch(ws.reloadDetailSig.Get, func(_, _ uint64) {
		if firstReload {
			firstReload = false
			return
		}
		if disposed || ws.selectedID == "" {
			return
		}
		ws.loadDetail(ws.selectedID, true, v.Call, isDisposed)
	})

	if v.Shown != nil {
		firstShown := true
		ui.Watch(v.Shown.Get, func(shown, prev bool) {
			if firstShown {
				firstShown = false
				return
			}
			if disposed || !shown || prev {
				return
			}
			ws.maybeStaleOrOfflineRefresh(c, v.Call, isDisposed)
		})
	}
	if deps.WindowFocused != nil {
		firstFocus := true
		ui.Watch(deps.WindowFocused, func(focused, prev bool) {
			if firstFocus {
				firstFocus = false
				return
			}
			if disposed || !focused || prev || (v.Shown != nil && !v.Shown.Peek()) {
				return
			}
			ws.maybeStaleOrOfflineRefresh(c, v.Call, isDisposed)
		})
	}

	// 因为视图构建期同步 RPC 回调写 Signal 会触发 OwnedWrites，所以首屏查询经 c.Post 在首帧后发起。
	if c != nil {
		c.Post(func() {
			if disposed {
				return
			}
			if q := strings.TrimSpace(ic.Query); q != "" && ws.filterQuerySig.Peek() == "" {
				ws.setFilterQuery(q)
			}
			if !ws.listLoaded && !ws.listLoading {
				ws.loadList(false, prWSWallNow(c), v.Call, isDisposed)
			}
			if !ws.accountsKnown {
				ws.loadAccounts(v.Call, isDisposed)
			}
			if ws.selectedID != "" {
				ws.loadDetail(ws.selectedID, false, v.Call, isDisposed)
			}
		})
	}

	widthFn := func() float32 {
		if v.Width != nil {
			if w := v.Width.Get(); w > 0 {
				return w
			}
		}
		if c != nil {
			if w := c.Size().Get().Width; w > 0 {
				return w
			}
		}
		return 800
	}

	stageMemo := ui.NewMemo(func() prStageKey {
		_ = ws.revSig.Get()
		if !ws.hasAccounts() {
			return prStageKey{signedOut: true}
		}
		return prStageKey{selectedID: ws.selectedID}
	})

	ui.Row().Key("pr-page").Style(
		s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	).Children(func() {
		ui.DynamicOn(stageMemo.Get, func(sk prStageKey) {
			if sk.signedOut {
				buildSignedOutStagePane(r, ws, v, isDisposed)
				return
			}
			if sk.selectedID == "" {
				buildEmptyDetailPane(r)
				return
			}
			buildDetailPane(r, c, ws, v, deps, sk.selectedID, widthFn, reducedFn, isDisposed)
		})
	})

	ui.Show(func() bool {
		_ = ws.revSig.Get()
		return ws.pendingConfirm != nil
	}, func() {
		buildReviewConfirmDialog(r, c, ws, v.Call, isDisposed)
	})
}

func buildSignedOutStagePane(
	r ui.Reader[theme.Palette],
	ws *prWorkspaceState,
	v pluginsurface.View,
	isDisposed func() bool,
) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
	ui.Column().Key("pr-stage-signed-out").Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
		s.Padding(theme.Space24), s.Gap(theme.Space12), s.Align(s.Center), s.Justify(s.Center),
	).Children(func() {
		ui.Icon(icons.GitPullRequestArrow).Style(s.Width(24), s.Height(24), s.TextColor(inkFaint))
		ui.Text(prWSLocFn(locales.Messages.PrEmptyNoAccountsTitle)).Style(
			s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.TextAlign(s.Center),
		)
		ui.Text(prWSLocFn(locales.Messages.PrHostsSupported)).Style(
			s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.TextAlign(s.Center),
		)
		action.Button(action.ButtonSpec{
			Key:     "pr-stage-open-hosting-settings",
			Label:   prWSLocFn(locales.Messages.PrEmptyAddAccount),
			Icon:    icons.UserPlus,
			Tone:    action.ToneOutline,
			Size:    action.SizeMD,
			OnClick: func() { ws.openHostingSettings(v, isDisposed) },
		})
		ui.DynamicOn(func() string {
			_ = ws.revSig.Get()
			return ws.settingsErr
		}, func(errMsg string) {
			if errMsg == "" {
				return
			}
			ui.Text(errMsg).Style(s.FontSize(theme.FontCaption), s.TextColor(danger), s.TextAlign(s.Center))
		})
	})
}

func (ws *prWorkspaceState) handleSubscribeEvent(
	topic string,
	payload json.RawMessage,
	now time.Time,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	disposed func() bool,
	isPage bool,
) {
	t := strings.ToLower(strings.TrimSpace(topic))
	if t == "" {
		return
	}
	var body struct {
		ItemID        string `json:"itemId,omitempty"`
		SelectItemID  string `json:"selectItemId,omitempty"`
		RefreshDetail bool   `json:"refreshDetail,omitempty"`
	}
	_ = json.Unmarshal(payload, &body)

	if sel := prWSFirstNonEmpty(body.SelectItemID, body.ItemID); sel != "" {
		ws.selectPR(sel, false, nil, disposed)
		if isPage {
			ws.loadDetail(sel, body.RefreshDetail, callFn, disposed)
		}
	}

	switch t {
	case "diff_workspace.updated", "diff_workspace.changed", "pullrequests.updated", "pr.updated":
		ws.loadList(false, now, callFn, disposed)
		ws.loadAccounts(callFn, disposed)
		if isPage && body.RefreshDetail && ws.selectedID != "" {
			ws.loadDetail(ws.selectedID, true, callFn, disposed)
		}
	case prEventAccountsChanged, "accounts.changed":
		// 账号变更后清空去重时间戳并强制刷新，确保立即绕过 45 秒陈旧窗口。
		ws.lastFetchedAt = time.Time{}
		ws.loadAccounts(callFn, disposed)
		ws.loadList(true, now, callFn, disposed)
	case "host.window_focused":
		if !ws.listLoading && ws.hasAccounts() && (ws.lastNetworkErr || ws.lastFetchedAt.IsZero() || now.Sub(ws.lastFetchedAt) >= prStaleRefreshWindow) {
			ws.loadList(true, now, callFn, disposed)
		}
	}
}

func (ws *prWorkspaceState) openHostingSettings(v pluginsurface.View, disposed func() bool) {
	if disposed != nil && disposed() {
		return
	}
	m := prWSLocNow()
	if v.Call == nil || v.Gesture == nil {
		ws.settingsErr = m.GitMutationFailedToast(m.PrOpenHostingSettings(), m.NotifyStatusFailed())
		ws.bump()
		return
	}
	tok, err := v.Gesture("openPanel", "settings")
	if err != nil {
		ws.settingsErr = prWSFormatRPCErr(err)
		ws.bump()
		return
	}
	tok = strings.TrimSpace(tok)
	if tok == "" {
		ws.settingsErr = m.GitMutationFailedToast(m.PrOpenHostingSettings(), m.NotifyStatusFailed())
		ws.bump()
		return
	}
	req := struct {
		GestureToken string `json:"gestureToken"`
	}{GestureToken: tok}
	ws.settingsErr = ""
	ws.bump()
	v.Call(prRPCOpenSettings, prWSMarshalArgs(req), func(_ json.RawMessage, callErr error) {
		if disposed != nil && disposed() {
			return
		}
		if callErr != nil {
			ws.settingsErr = prWSFormatRPCErr(callErr)
			ws.bump()
		}
	})
}

func (ws *prWorkspaceState) applyActionResponse(resp pluginapi.DiffWorkspaceActionResponse) {
	if ws != nil && ws.applyResult != nil {
		_ = ws.applyResult(resp)
	}
}

func (ws *prWorkspaceState) openURL(raw string) {
	u := strings.TrimSpace(raw)
	if u == "" {
		return
	}
	if !prWSSafeHTTPURL(u) {
		ws.applyActionResponse(pluginapi.DiffWorkspaceActionResponse{
			OK:      false,
			Message: "已拦截不安全外链：仅允许打开 http:// 或 https:// 链接",
		})
		return
	}
	ws.applyActionResponse(pluginapi.DiffWorkspaceActionResponse{
		OK:      true,
		OpenURL: u,
	})
}

func (ws *prWorkspaceState) openExternalPRURL(
	itemID, rawURL string,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	disposed func() bool,
) {
	u := strings.TrimSpace(rawURL)
	if u != "" && !prWSSafeHTTPURL(u) {
		ws.openURL(u)
		return
	}
	if callFn == nil || strings.TrimSpace(itemID) == "" {
		ws.openURL(u)
		return
	}
	req := pluginapi.DiffWorkspaceActionRequest{
		ItemID:   itemID,
		ActionID: prActionOpenExternal,
	}
	callFn(pluginapi.DiffWorkspaceRPCAction, prWSMarshalArgs(req), func(raw json.RawMessage, err error) {
		if disposed != nil && disposed() {
			return
		}
		if err != nil {
			if u != "" {
				ws.openURL(u)
				return
			}
			ws.applyActionResponse(pluginapi.DiffWorkspaceActionResponse{OK: false, Message: err.Error()})
			return
		}
		resp, decErr := prWSDecodeJSON[pluginapi.DiffWorkspaceActionResponse](raw)
		if decErr != nil {
			ws.applyActionResponse(pluginapi.DiffWorkspaceActionResponse{OK: false, Message: decErr.Error()})
			return
		}
		if resp.OpenURL != "" && !prWSSafeHTTPURL(resp.OpenURL) {
			ws.openURL(resp.OpenURL)
			return
		}
		if resp.OpenURL == "" && u != "" {
			resp.OpenURL = u
		}
		ws.applyActionResponse(resp)
	})
}

func (ws *prWorkspaceState) handoffPRToAgent(
	itemID string,
	isReview bool,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	disposed func() bool,
) {
	if callFn == nil || strings.TrimSpace(itemID) == "" {
		return
	}
	actionID := prActionAskAgent
	if isReview {
		actionID = prActionReviewWithAgent
	}
	req := pluginapi.DiffWorkspaceActionRequest{
		ItemID:   itemID,
		ActionID: actionID,
	}
	callFn(pluginapi.DiffWorkspaceRPCAction, prWSMarshalArgs(req), func(raw json.RawMessage, err error) {
		if disposed != nil && disposed() {
			return
		}
		if err != nil {
			ws.applyActionResponse(pluginapi.DiffWorkspaceActionResponse{OK: false, Message: err.Error()})
			return
		}
		resp, decErr := prWSDecodeJSON[pluginapi.DiffWorkspaceActionResponse](raw)
		if decErr != nil {
			ws.applyActionResponse(pluginapi.DiffWorkspaceActionResponse{OK: false, Message: decErr.Error()})
			return
		}
		if resp.OK && strings.TrimSpace(resp.Message) == "" {
			resp.Message = prWSLocNow().PrDraftFilledToast()
		}
		ws.dispatchAgentHandoff(itemID, actionID, resp, callFn, disposed)
	})
}

// prWSSafeHTTPURL 仅放行带合法主机的无凭据 http:// 与 https:// 链接，
// 严格拦截 file://、smb://、javascript:、UNC 路径（\\server\share、//server/share）及控制字符。
func prWSSafeHTTPURL(raw string) bool {
	u := strings.TrimSpace(raw)
	if u == "" || strings.HasPrefix(u, `\\`) || strings.HasPrefix(u, "//") {
		return false
	}
	for _, r := range u {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	parsed, err := url.Parse(u)
	if err != nil || parsed == nil || parsed.Opaque != "" {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if strings.TrimSpace(parsed.Hostname()) == "" || parsed.User != nil {
		return false
	}
	return pluginapi.IsSafeHTTPURL(u)
}

func prWSLocFn(fn func(locales.Messages) string) func() string {
	return func() string { return fn(locales.In(locales.ActiveLocale())) }
}

func prWSLocNow() locales.Messages {
	return locales.In(ui.Untrack(locales.ActiveLocale))
}

func prWSReducedFn(r ui.Reader[theme.Palette], force bool) func() bool {
	tr := theme.ReducedOf(r)
	return func() bool { return force || tr() }
}

func prWSWallNow(c *ui.Context) time.Time {
	if c != nil {
		if now := c.Now(); now.Year() >= 2000 {
			return now
		}
	}
	return time.Now()
}

func prWSSessionAge(m locales.Messages, at, now time.Time) string {
	minutes := int(math.Round(now.Sub(at).Minutes()))
	if minutes < 1 {
		return m.RelativeTimeJustNow()
	}
	if minutes < 60 {
		return m.RelativeTimeMinutes(minutes)
	}
	hours := int(math.Round(float64(minutes) / 60.0))
	if hours < 24 {
		return m.RelativeTimeHours(hours)
	}
	days := int(math.Round(float64(hours) / 24.0))
	if days < 30 {
		return m.RelativeTimeDays(days)
	}
	months := int(math.Round(float64(days) / 30.0))
	if months < 12 {
		return m.RelativeTimeMonths(months)
	}
	years := int(math.Round(float64(months) / 12.0))
	return m.RelativeTimeYears(years)
}

func prWSInitialAvatar(r ui.Reader[theme.Palette], name string, size float32) {
	initial := "?"
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		rn, _ := utf8.DecodeRuneInString(trimmed)
		initial = strings.ToUpper(string(rn))
	}
	ui.Box().Style(
		s.Width(size), s.Height(size), s.Radius(size/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Card })),
	).Children(func() {
		ui.Text(initial).Style(
			s.FontSize(max(float32(9), size*0.54)), s.FontWeight(theme.WeightMedium), s.SingleLine(true),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
		)
	})
}

func prWSStatusIconAndColor(pal theme.Palette, item pluginapi.DiffWorkspaceItem) (*ui.SVG, s.Color) {
	switch strings.ToUpper(strings.TrimSpace(item.State)) {
	case "MERGED":
		return icons.GitMerge, pal.Violet
	case "CLOSED":
		return icons.GitPullRequestClosed, pal.Danger
	default:
		if item.Draft {
			return icons.GitPullRequestDraft, pal.InkFaint
		}
		return icons.GitPullRequest, pal.Ok
	}
}

func prWSCheckStateFromString(raw string) prWSCheckState {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "failure", "failed", "error", "timed_out", "cancelled", "action_required":
		return prCheckFailure
	case "success", "passed", "neutral", "skipped":
		return prCheckSuccess
	case "pending", "in_progress", "queued", "running", "waiting":
		return prCheckPending
	default:
		return prCheckNone
	}
}

func prWSCheckStateFromItem(item pluginapi.DiffWorkspaceItem) prWSCheckState {
	return prWSCheckStateFromString(item.Meta["checks"])
}

func prWSCheckStateFromCheck(ch pluginapi.DiffWorkspaceCheck) prWSCheckState {
	if st := prWSCheckStateFromString(ch.Conclusion); st != prCheckNone {
		return st
	}
	if st := prWSCheckStateFromString(ch.Status); st != prCheckNone {
		return st
	}
	return prCheckPending
}

func prWSHasFailedChecks(checks []pluginapi.DiffWorkspaceCheck) bool {
	for _, ch := range checks {
		if prWSCheckStateFromCheck(ch) == prCheckFailure {
			return true
		}
	}
	return false
}

func prWSCheckDotColor(pal theme.Palette, st prWSCheckState) s.Color {
	switch st {
	case prCheckSuccess:
		return pal.Ok
	case prCheckFailure:
		return pal.Danger
	default:
		return pal.InkFaint
	}
}

func prWSCheckItemLook(pal theme.Palette, m locales.Messages, st prWSCheckState) (*ui.SVG, s.Color, string) {
	switch st {
	case prCheckSuccess:
		return icons.Check, pal.Ok, m.PrCheckPassed()
	case prCheckFailure:
		return icons.Close, pal.Danger, m.PrCheckFailed()
	default:
		return icons.CircleDashed, pal.InkFaint, m.PrCheckPending()
	}
}

func prWSChecksSummaryText(
	pal theme.Palette,
	m locales.Messages,
	agg prWSCheckState,
	checks []pluginapi.DiffWorkspaceCheck,
) (string, s.Color) {
	if len(checks) == 0 {
		switch agg {
		case prCheckFailure:
			return m.PrEnvCheckFailure(), pal.Danger
		case prCheckSuccess:
			return m.PrEnvCheckSuccess(), pal.Ok
		case prCheckPending:
			return m.PrEnvCheckPending(), pal.InkFaint
		default:
			return m.PrNoChecks(), pal.InkFaint
		}
	}
	failed := 0
	pending := 0
	for _, ch := range checks {
		switch prWSCheckStateFromCheck(ch) {
		case prCheckFailure:
			failed++
		case prCheckPending:
			pending++
		}
	}
	if failed > 0 {
		return m.PrChecksFailedSummary(failed, len(checks)), pal.Danger
	}
	if pending > 0 {
		return m.PrChecksRunningSummary(pending, len(checks)), pal.InkFaint
	}
	return m.PrChecksPassedSummary(len(checks)), pal.Ok
}

func prWSMergeStatusLabel(m locales.Messages, item pluginapi.DiffWorkspaceItem, mergeableOverride string) string {
	switch strings.ToUpper(strings.TrimSpace(item.State)) {
	case "MERGED":
		return m.PrStateMerged()
	case "CLOSED":
		return m.PrStateClosed()
	}
	if item.Draft {
		return m.PrStateDraft()
	}
	mergeable := prWSFirstNonEmpty(mergeableOverride, item.Meta["mergeable"])
	if strings.EqualFold(mergeable, "CONFLICTING") {
		return m.PrStateConflicted()
	}
	return m.PrStateReviewable()
}
