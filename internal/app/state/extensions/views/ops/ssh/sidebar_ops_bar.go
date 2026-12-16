// sidebar_ops_bar.go 渲染 SSH 主机侧栏双行紧凑操作栏（批量命令、Excel 导入、本机 ~/.ssh/config 一键导入、模板下载与刷新），确保 248px 窄侧栏下所有文字完整零截断。
package ssh

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func (st *sidebarState) buildOpsBar() {
	kp := st.keyPrefix
	batchLbl := func() string { return sidebarMessages(st.ctx).SshHostsBatch() }
	importLbl := func() string { return sidebarMessages(st.ctx).SshHostsImport() }
	cfgLbl := func() string { return sidebarMessages(st.ctx).SshHostImportLocalConfig() }
	expLbl := func() string { return sidebarMessages(st.ctx).SshHostsExportTemplate() }
	refLbl := func() string { return sidebarMessages(st.ctx).SshSftpRefresh() }

	ui.Column().Key(kp+"ssh-left-actions").Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Row().Key(kp+"ssh-left-actions-row1").Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
			st.buildOpsButton(kp+"ssh-batch-open-btn", batchLbl, icons.Terminal, nil, func() { st.ws.RequestBatchModal() })
			st.buildOpsButton(kp+"ssh-import-xlsx-btn", importLbl, icons.FileSpreadsheet, nil, func() { st.ws.RequestImportModal() })
		})
		ui.Row().Key(kp+"ssh-left-actions-row2").Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
			st.buildOpsButton(
				kp+"ssh-import-config-btn",
				cfgLbl,
				icons.FileCode,
				st.importingConfigSig.Get,
				st.importLocalSSHConfig,
			)
			action.IconButton(action.IconSpec{
				Key:              kp + "ssh-export-tpl-btn",
				Icon:             icons.Download,
				Label:            expLbl,
				Tooltip:          expLbl,
				TooltipPlacement: theme.TooltipBottom,
				Size:             28,
				IconSize:         14,
				ShrinkZero:       true,
				OnClick:          func() { st.ws.RequestExportTemplate() },
			})
			action.IconButton(action.IconSpec{
				Key:              kp + "ssh-refresh-hosts-btn",
				Icon:             icons.RefreshCw,
				Label:            refLbl,
				Tooltip:          refLbl,
				TooltipPlacement: theme.TooltipBottom,
				Size:             28,
				IconSize:         14,
				ShrinkZero:       true,
				OnClick:          func() { st.triggerManualRefresh() },
			})
		})
	})
}

func (st *sidebarState) buildOpsButton(key string, labelFn func() string, icon *ui.SVG, disabled func() bool, onClick func()) {
	r := theme.Reader()
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:              key,
		Label:            labelFn,
		Tooltip:          labelFn,
		TooltipPlacement: theme.TooltipBottom,
		Tone:             primitive.ToneBare,
		Radius:           primitive.RadiusBtn,
		Height:           28,
		Padding:          s.Padding(0, 6),
		Disabled:         disabled,
		ExtraStyle: []s.Attr{
			s.Grow(1), s.MinWidth(0),
			s.Dynamic(func() s.Attr {
				cur := r.Get()
				return s.Of(
					s.Background(cur.Ink.Alpha(theme.Lerp(0.025, 0.065, cur.DarkMix))),
					s.TextColor(cur.InkMuted),
					s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
					s.Pressed(s.Background(cur.Elevated), s.TextColor(cur.Ink)),
					theme.HoverWithAttr(motion.ButtonTransitionSpec(), cur.Animating),
				)
			}),
			theme.LivePressMotionState(),
		},
		OnClick: onClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(5), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				action.AnimatedIconGroup(key+"-ic", icon, 13.5, s.Color{})
				ui.Text(labelFn).Style(s.FontSize(12), s.FontWeight(theme.WeightRegular), s.SingleLine(true), s.MinWidth(0))
			})
		},
	})
}
