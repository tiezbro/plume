// browser_steps.go 承载浏览器批量交互流水线（RunBrowserActSteps）、设置变更流水线（ApplyBrowserSettingsMutation）、
// 截图安全原子落盘（SaveBrowserScreenshotToFile）与未获批页面阻断提示文案格式化。
package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/state/extensions/browserdata"
	"plume/internal/infra/storage/atomicfile"
)

// formatUnapprovedBrowserPageMessage 将 CheckPageApproved 返回的规范站点键转换为面向用户的清晰阻断提示，
// 严禁把 about:blank / about:srcdoc / 裸站点键或本机路径直接暴露为 Message。
func formatUnapprovedBrowserPageMessage(siteKey, curURL, localPath string) (string, string) {
	msg := "当前页面尚未完成导航或仍是空白页，请先打开目标网址并等待加载完成后再重试。"
	respURL := ""
	if _, origin, _, isHTTP := deskweb.NormalizeOrigin(cmp.Or(siteKey, curURL)); isHTTP {
		return "目标站点 " + origin + " 尚未获批，请先通过 browser_open 或在面板批准后再继续。", curURL
	}
	lower := strings.ToLower(curURL)
	if strings.TrimSpace(localPath) != "" ||
		strings.HasPrefix(lower, "file://") ||
		strings.HasPrefix(lower, deskweb.LocalScheme+"://") {
		return "当前本地页面尚未获批，请先通过 browser_open 审批后再继续。", curURL
	}
	return msg, respURL
}

// RunBrowserActSteps 串行执行一组浏览器交互动作，覆盖崩溃恢复、wait_for、导航落稳、跨源守卫与步进锁刷新。
func RunBrowserActSteps(
	ctx context.Context,
	mgr *deskweb.BrowserManager,
	poolSID string,
	actor deskweb.AgentActor,
	info deskweb.TabInfo,
	handle deskweb.BrowserPageHandle,
	steps []pluginapi.WebBrowserActRequest,
) (pluginapi.WebBrowserActResponse, bool, error) {
	var dialogs []deskweb.DialogRecord
	var lastOut deskweb.ActOutcome
	for i, step := range steps {
		actReq := toDeskActRequest(step)
		mgr.SetTabAgentLock(poolSID, info.ID, actor, deskweb.DescribeActLabel(actReq), i+1, len(steps))
		beforeURL := cmp.Or(strings.TrimSpace(handle.URL()), info.URL)
		var out deskweb.ActOutcome
		var sErr error
		if actReq.Action == "reload" {
			if cp, ok := handle.(interface {
				IsCrashed() bool
				RecoverCrash()
			}); ok && cp.IsCrashed() {
				cp.RecoverCrash()
				out = deskweb.ActOutcome{OK: true, Message: "recovered"}
			} else {
				out, sErr = handle.Act(ctx, actReq)
			}
		} else if actReq.Action == "wait_for" {
			out, sErr = deskweb.RunWaitForCondition(ctx, handle, actReq)
		} else {
			out, sErr = handle.Act(ctx, actReq)
		}
		if sErr != nil {
			return pluginapi.WebBrowserActResponse{}, false, sErr
		}
		dialogs = deskweb.MergeDialogs(dialogs, out.Dialogs)
		lastOut = out
		if !out.OK {
			return buildActFailResp(info, handle, step.Action, out, i, len(steps), dialogs), false, nil
		}
		navSnap, _, navErr := deskweb.SettleNavigationAfterAct(ctx, mgr, handle, actReq.Action, beforeURL, out.MayNavigate)
		afterURL := cmp.Or(strings.TrimSpace(navSnap.URL), strings.TrimSpace(handle.URL()))
		if navErr == nil && afterURL != "" && afterURL != beforeURL {
			mgr.ClearPopupLoginResult(poolSID, info.ID)
			info.LastPopupLogin = nil
		}
		if navErr == nil && afterURL != "" {
			allowed, reason := deskweb.CheckAgentNavigation(beforeURL, afterURL, func(o string) bool {
				return mgr.IsOriginApproved(poolSID, o)
			})
			if !allowed {
				return pluginapi.WebBrowserActResponse{
					TabID:          info.ID,
					URL:            afterURL,
					Title:          cmp.Or(handle.Title(), info.Title),
					Action:         step.Action,
					Denied:         true,
					Message:        reason,
					CompletedSteps: i + 1,
					TotalSteps:     len(steps),
					Dialogs:        toAPIDialogs(dialogs),
				}, false, nil
			}
		}
		if i+1 < len(steps) {
			if pErr := deskweb.PaceBatchVisualStep(ctx, handle, step.Action, steps[i+1].Action); pErr != nil {
				return pluginapi.WebBrowserActResponse{}, false, pErr
			}
		}
	}
	resp := pluginapi.WebBrowserActResponse{
		TabID:          info.ID,
		URL:            cmp.Or(handle.URL(), info.URL),
		Title:          cmp.Or(handle.Title(), info.Title),
		Action:         steps[len(steps)-1].Action,
		OK:             true,
		Message:        lastOut.Message,
		TargetText:     lastOut.TargetText,
		CompletedSteps: len(steps),
		TotalSteps:     len(steps),
		Dialogs:        toAPIDialogs(dialogs),
	}
	if lastOut.Value != nil {
		if raw, mErr := json.Marshal(lastOut.Value); mErr == nil {
			resp.Value = raw
		}
	}
	return resp, true, nil
}

// ApplyBrowserSettingsMutation 统一处理 CapBrowser 的 settings 写、同步、清数据与 Profile 枚举操作。
func ApplyBrowserSettingsMutation(
	ctx context.Context,
	svc *deskweb.Service,
	req pluginapi.WebBrowserSettingsRequest,
	spawn func(func()),
	lifeCtx func() context.Context,
) ([]deskweb.ChromeProfileInfo, error) {
	store := svc.BrowserSettings()
	var profiles []deskweb.ChromeProfileInfo
	switch req.Op {
	case "update":
		if req.Settings == nil {
			return nil, errors.New("invalid settings")
		}
		in := req.Settings
		updated, err := store.Update(func(cur *deskweb.BrowserSettings) {
			cur.DefaultOpenLinks = in.DefaultOpenLinks
			if in.DefaultZoom > 0 {
				cur.DefaultZoom = in.DefaultZoom
			}
			// 设置页回传完整快照，修改缩放等无关选项时须保留起始页引擎 ID 与原自定义 URL。
			engine, template := cur.PluginSearchEngine()
			newEngine := strings.TrimSpace(in.SearchEngine)
			newTemplate := strings.TrimSpace(in.CustomSearchURL)
			if newEngine != "" && (newEngine != engine || newTemplate != template) {
				cur.SearchEngine = newEngine
			}
			if newTemplate != template {
				cur.CustomSearchURL = newTemplate
			}
			cur.ChromeCookieSync = in.ChromeCookieSync
			cur.ChromeSyncConfirmed = in.ChromeSyncConfirmed
			cur.ChromeProfile = strings.TrimSpace(in.ChromeProfile)
		})
		if err != nil {
			return nil, err
		}
		if !updated.ChromeCookieSync || updated.ChromeSyncConfirmed {
			apply := svc.ChromeSyncer().RequestConfiguration(updated.ChromeCookieSync, updated.ChromeProfile)
			if spawn != nil {
				spawn(func() {
					base := context.Background()
					if lifeCtx != nil && lifeCtx() != nil {
						base = lifeCtx()
					}
					// Chrome 同步后台应用结果通过 OnChromeSyncStatus 回调呈现给设置页。
					_ = apply(base)
				})
			}
		}
	case "sync_chrome":
		cur := store.Get()
		if err := svc.ChromeSyncer().RetryOrSync(ctx, svc.LifeCtx(), cur.ChromeCookieSync, cur.ChromeProfile); err != nil {
			return nil, err
		}
	case "clear_site_data":
		if err := svc.ChromeSyncer().ClearSynced(); err != nil {
			return nil, err
		}
		if drv, ok := svc.PageDriver().(interface{ ClearSiteData() error }); ok {
			if err := drv.ClearSiteData(); err != nil {
				return nil, err
			}
		}
	case "list_profiles":
		var err error
		profiles, err = deskweb.ListChromeProfiles()
		if err != nil {
			return nil, nil
		}
	}
	return profiles, nil
}

// SaveBrowserScreenshotToFile 将截图 PNG 安全原子落盘至工作区或指定路径，严禁越权写入敏感路径。
func SaveBrowserScreenshotToFile(cwd, rawPath string, pngBytes []byte) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || len(pngBytes) == 0 {
		return "", nil
	}
	target := trimmed
	if !filepath.IsAbs(target) {
		base := strings.TrimSpace(cwd)
		if base == "" {
			return "", errors.New("savePath requires workspace cwd or absolute path")
		}
		target = filepath.Join(base, target)
	}
	cleaned := filepath.Clean(target)
	if strings.Contains(trimmed, "..") {
		if base := strings.TrimSpace(cwd); base != "" {
			rel, err := filepath.Rel(filepath.Clean(base), cleaned)
			if err != nil || strings.HasPrefix(rel, "..") {
				return "", deskweb.ErrPathTraversal
			}
		}
	}
	if browserdata.IsSensitiveBrowserTarget("", cleaned) {
		return "", deskweb.ErrSensitivePath
	}
	if err := os.MkdirAll(filepath.Dir(cleaned), 0o700); err != nil {
		return "", err
	}
	if err := atomicfile.WritePrivate(cleaned, pngBytes); err != nil {
		return "", err
	}
	return cleaned, nil
}
