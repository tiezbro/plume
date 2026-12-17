// wire_builtin_views.go 是全部 27 项内置原生视图（V01–V25，含 V13b 与 V15b）在生产代码中的唯一静态注册位置。
// 每个槽位只声明 (PluginID, Slot, SlotID) 键并绑定对应宿主包导出的受控依赖工厂与真实渲染函数，不承载任何业务逻辑。
package shell

import (
	"cmp"
	"errors"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/pluginui"
	viewsreview "plume/internal/app/state/extensions/views/collab/review"
	viewssessions "plume/internal/app/state/extensions/views/collab/sessions"
	viewssidechat "plume/internal/app/state/extensions/views/collab/sidechat"
	viewsspawn "plume/internal/app/state/extensions/views/collab/spawnsession"
	viewssubagents "plume/internal/app/state/extensions/views/collab/subagents"
	viewsimage "plume/internal/app/state/extensions/views/ops/image"
	viewsssh "plume/internal/app/state/extensions/views/ops/ssh"
	viewsusage "plume/internal/app/state/extensions/views/ops/usage"
	viewscheduled "plume/internal/app/state/extensions/views/scheduled"
	viewspr "plume/internal/app/state/extensions/views/vcs/pullrequests"
	viewworktree "plume/internal/app/state/extensions/views/vcs/worktree"
	viewsbrowser "plume/internal/app/state/extensions/views/web/browser"
	collabreview "plume/internal/plugin/builtin/collab/review"
	collabsessions "plume/internal/plugin/builtin/collab/sessions"
	collabsidechat "plume/internal/plugin/builtin/collab/sidechat"
	collabspawnsession "plume/internal/plugin/builtin/collab/spawnsession"
	collabsubagents "plume/internal/plugin/builtin/collab/subagents"
	opsimage "plume/internal/plugin/builtin/ops/image"
	opsssh "plume/internal/plugin/builtin/ops/ssh"
	opsusage "plume/internal/plugin/builtin/ops/usage"
	scheduledplugin "plume/internal/plugin/builtin/scheduled"
	vcspr "plume/internal/plugin/builtin/vcs/pullrequests"
	vcsworktree "plume/internal/plugin/builtin/vcs/worktree"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	webpreview "plume/internal/plugin/builtin/web/preview"
	"plume/internal/ui/engines/pluginsurface"
)

// bindBuiltinNativeViews 在 pluginui.Manager 上一次性静态登记全部 27 项内置插件原生视图入口（V01–V25 + V13b + V15b）。
func (a *app) bindBuiltinNativeViews(mgr *pluginui.Manager) error {
	if a == nil || mgr == nil {
		return pluginui.ErrManagerClosed
	}
	reg := func(pid string, slot pluginapi.UISlotKind, slotID string, fn pluginui.NativeViewRenderer) error {
		return mgr.RegisterNativeView(pluginui.NativeViewKey{PluginID: pid, Slot: slot, SlotID: slotID}, fn)
	}

	wtDeps := viewworktree.Deps{
		Reveal:            func(sid string) error { return a.sessions.RevealWorktreePath(sid, false) },
		RevealRoot:        func(sid string) error { return a.sessions.RevealWorktreePath(sid, true) },
		NotifyError:       a.actions.PushErrorToast,
		UIFontSize:        func() float32 { return cmp.Or(a.SettingsSignals().FontSize.Get(), a.Prefs.FontSizeValue()) },
		ApplyDiffComments: a.turns.ApplyWorktreeDiffComments,
		PickRootDir:       a.sessions.PickWorktreeRootDir,
		ArchiveSession:    a.sessions.ArchiveWorktreeSession,
	}
	subOverlay := func(v pluginsurface.View) func(bool) {
		return func(open bool) { mgr.SetSurfaceOverlayOpen(v.SurfaceID, open) }
	}

	return errors.Join(
		// V01–V03：工作树与定时任务
		reg(vcsworktree.PluginID, pluginapi.UISlotComposerChip, vcsworktree.ComposerChipSlotID, func(v pluginsurface.View) {
			viewworktree.BuildChip(v, wtDeps)
		}),
		reg(vcsworktree.PluginID, pluginapi.UISlotNativeSettings, vcsworktree.SettingsSlotID, func(v pluginsurface.View) {
			viewworktree.BuildSettings(v, wtDeps)
		}),
		reg(scheduledplugin.PluginID, pluginapi.UISlotPage, scheduledplugin.RailPageID, viewscheduled.BuildPage),

		// V04–V14 及 V13b：协作审阅、会话、派生、侧聊与子智能体
		reg(collabreview.PluginID, pluginapi.UISlotToolCard, "review-brief-card", func(v pluginsurface.View) {
			viewsreview.BuildBrief(v, a.collab.NewReviewViewDeps(v))
		}),
		reg(collabsessions.PluginID, pluginapi.UISlotToolCard, collabsessions.SendMessageCardSlotID, func(v pluginsurface.View) {
			viewssessions.BuildReceipt(v, a.collab.NewSessionsViewDeps())
		}),
		reg(collabspawnsession.PluginID, pluginapi.UISlotRequestCard, collabspawnsession.OfferRequestSlotID, func(v pluginsurface.View) {
			viewsspawn.BuildOffer(v, a.collab.NewSpawnSessionViewDeps(v))
		}),
		reg(collabspawnsession.PluginID, pluginapi.UISlotToolCard, collabspawnsession.SpawnToolCardSlotID, func(v pluginsurface.View) {
			viewsspawn.BuildToolCard(v, a.collab.NewSpawnSessionViewDeps(v))
		}),
		reg(collabspawnsession.PluginID, pluginapi.UISlotComposerAbove, collabspawnsession.ComposerAboveSlotID, func(v pluginsurface.View) {
			viewsspawn.BuildComposer(v, a.collab.NewSpawnSessionViewDeps(v))
		}),
		reg(collabsidechat.PluginID, pluginapi.UISlotPanel, collabsidechat.PanelSlotID, func(v pluginsurface.View) {
			viewssidechat.BuildPanel(v, a.collab.NewSideChatViewDeps(v))
		}),
		reg(collabsidechat.PluginID, pluginapi.UISlotToolCard, collabsidechat.DispatchCardSlotID, func(v pluginsurface.View) {
			viewssidechat.BuildDispatch(v, a.collab.NewSideChatViewDeps(v))
		}),
		reg(collabsidechat.PluginID, pluginapi.UISlotNativeSettings, collabsidechat.SettingsSlotID, func(v pluginsurface.View) {
			viewssidechat.BuildSettings(v, a.collab.NewSideChatViewDeps(v))
		}),
		reg(collabsubagents.PluginID, pluginapi.UISlotPanel, collabsubagents.PanelSlotID, func(v pluginsurface.View) {
			viewssubagents.BuildPanel(v, a.collab.NewSubagentsViewDeps(v, subOverlay(v)))
		}),
		reg(collabsubagents.PluginID, pluginapi.UISlotToolCard, collabsubagents.ToolCardSlotID, func(v pluginsurface.View) {
			viewssubagents.BuildTask(v, a.collab.NewSubagentsViewDeps(v, subOverlay(v)))
		}),
		reg(collabsubagents.PluginID, pluginapi.UISlotAgentDelivery, collabsubagents.DeliverySlotID, func(v pluginsurface.View) {
			viewssubagents.BuildDelivery(v, a.collab.NewSubagentsViewDeps(v, subOverlay(v)))
		}),
		reg(collabsubagents.PluginID, pluginapi.UISlotNativeSettings, collabsubagents.SettingsSlotID, func(v pluginsurface.View) {
			viewssubagents.BuildSettings(v, a.collab.NewSubagentsViewDeps(v, subOverlay(v)))
		}),

		// V15–V18 及 V15b：拉取请求与图像画廊/工具卡
		reg(vcspr.PluginID, pluginapi.UISlotPage, vcspr.RailPageID, func(v pluginsurface.View) {
			viewspr.BuildPage(v, a.actions.PullRequestsDeps(v))
		}),
		reg(vcspr.PluginID, pluginapi.UISlotPageSidebar, vcspr.PageSidebarSlotID, func(v pluginsurface.View) {
			viewspr.BuildSidebarWithDeps(v, a.actions.PullRequestsSidebarDeps())
		}),
		reg(vcspr.PluginID, pluginapi.UISlotNativeSettings, "settings", func(v pluginsurface.View) {
			viewspr.BuildAccountsWithDeps(v, a.actions.PullRequestsAccountsDeps())
		}),
		reg(opsimage.PluginID, pluginapi.UISlotPage, "gallery", func(v pluginsurface.View) {
			viewsimage.BuildGallery(v, a.actions.ImageDeps(v, true))
			a.actions.WatchImageGalleryRunningSessions(mgr, v)
		}),
		reg(opsimage.PluginID, pluginapi.UISlotToolCard, "image-card", func(v pluginsurface.View) {
			viewsimage.BuildCard(v, a.actions.ImageDeps(v, false))
		}),

		// V19–V20：SSH 主页与主机侧栏
		reg(opsssh.PluginID, pluginapi.UISlotPage, opsssh.RailPageID, func(v pluginsurface.View) {
			viewsssh.BuildPage(v, a.ssh.NativeDeps(v))
		}),
		reg(opsssh.PluginID, pluginapi.UISlotPageSidebar, opsssh.SidebarSlotID, viewsssh.BuildSidebar),

		// V21–V25：网页预览、内置浏览器与使用统计设置页
		reg(webpreview.PluginID, pluginapi.UISlotToolCard, webpreview.CardSlotID, a.web.BuildPreviewCard),
		reg(webpreview.PluginID, pluginapi.UISlotPanel, webpreview.PanelSlotID, a.web.BuildPreviewPanel),
		reg(webbrowser.PluginID, pluginapi.UISlotPanel, webbrowser.PanelSlotID, a.web.BuildBrowserPanel),
		reg(webbrowser.PluginID, pluginapi.UISlotNativeSettings, webbrowser.SettingsSlotID, viewsbrowser.BuildSettings),
		reg(opsusage.PluginID, pluginapi.UISlotSettings, opsusage.SettingsSlotID, func(v pluginsurface.View) {
			viewsusage.BuildSettings(v, a.actions.UsageDeps())
		}),
	)
}
