// ssh_ui_test.go 使用 ui.NewTester 对 plume.ssh 三栏运维台、审批卡改命令、离页角标/通知、工具会话隔离与脱敏上送进行回归验证。
package ssh

import (
	"context"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/ssh"
	"plume/internal/ui/tokens/theme"
)

func assertCleanSSHSignals(t *testing.T, tt *ui.Tester) {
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

// mountSSHTestView 用 ui.Show 托管测试视图生命周期，确保独立 Tester 用完后可完整卸载响应式订阅。
func mountSSHTestView(width, height float32, view func()) (*ui.Tester, func()) {
	alive := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Show(alive, view)
	}, width, height)
	return tt, func() {
		alive.Set(false)
		tt.Frame()
	}
}

func TestSSHRailPageApprovalNotificationIsolationAndRedaction(t *testing.T) {
	app := &state.App{
		DataDir: t.TempDir(),
		Views:   map[string]*state.SessionView{},
	}
	app.MainWindow().ActivePluginRailPage = domain.RailPageID
	plug := New(app, nil)
	if err := plug.Activate(nil); err != nil {
		t.Fatalf("Activate 失败: %v", err)
	}
	defer func() { _ = plug.Deactivate(context.Background()) }()

	// 1. 加密主机库写入一台测试主机，验证三栏渲染不回显密码。
	host, err := plug.Store().Upsert(domain.HostInput{
		Name: "prod-api-01", Group: "生产", Address: "10.20.0.5", Port: 22, User: "ops", Password: "ultra-secret-ssh-pass",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = plug.Store().TrustHostKey("10.20.0.5:22", "ssh-ed25519", "SHA256:testfp123456")

	// 2. 验证独立运维助手会话不进入主侧栏列表，且 AllowToolForSession 严格仅对该会话放行 ssh_*。
	assistSID := plug.EnsureAssistantSession()
	if assistSID == "" {
		t.Fatal("EnsureAssistantSession 未返回会话 ID")
	}
	var assistSumFound bool
	for _, sess := range app.Sessions {
		if sess.ID == assistSID {
			assistSumFound = true
			if !sessions.IsHiddenSubsession(sess) {
				t.Fatalf("SSH 运维助手会话不得进入主侧栏列表: %+v", sess)
			}
		}
	}
	if !assistSumFound {
		t.Fatal("运维助手会话应注册在内存 Sessions 列表供 childchat 读取")
	}
	if !plug.AllowToolForSession(assistSID, domain.ToolNameRun) || !plug.AllowToolForSession(assistSID, domain.ToolNameSessions) {
		t.Fatal("运维助手会话应放行 ssh_sessions 与 ssh_run")
	}
	if plug.AllowToolForSession("normal-main-session", domain.ToolNameRun) || plug.AllowToolForSession("normal-main-session", domain.ToolNameSessions) {
		t.Fatal("普通主会话必须禁止使用 ssh_sessions 与 ssh_run")
	}
	if !plug.AllowToolForSession("normal-main-session", "read") {
		t.Fatal("不应拦截非 SSH 工具")
	}

	// 3. 模拟一条待批 ssh_run，验证：
	// - 活动栏红点 BadgeCount == 1
	// - 离页时 NotificationItems 为 Unread=true
	// - 回到 SSH 页在右栏输入框上方渲染强制审批卡并支持修改命令后批准
	decCh := make(chan domain.ApprovalDecision, 1)
	go func() {
		dec, _ := plug.Gate().Request(context.Background(), domain.ApprovalRequest{
			ID:              "apr-ui-1",
			SessionID:       assistSID,
			TargetSessionID: "ssh-live-1",
			HostID:          host.ID,
			HostName:        host.Name,
			User:            host.User,
			Addr:            "10.20.0.5:22",
			Fingerprint:     "SHA256:testfp123456",
			Command:         "systemctl restart nginx",
		})
		decCh <- dec
	}()

	deadline := time.After(2 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for plug.Gate().PendingCount() == 0 {
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("等待审批单入队超时")
		}
	}

	app.MainWindow().ActivePluginRailPage = "" // 模拟离开 SSH 页
	pages := plug.RailPages(locales.In("zh-Hans"))
	if len(pages) != 1 || pages[0].BadgeCount != 1 {
		t.Fatalf("待批 ssh_run 应显示活动栏红点角标 1，got=%+v", pages)
	}
	notifs := plug.NotificationItems(locales.In("zh-Hans"))
	if len(notifs) != 1 || !notifs[0].Unread {
		t.Fatalf("离页等批应在通知菜单产出未读项，got=%+v", notifs)
	}

	// 回到 SSH 页进行联合无头渲染（左侧自定义主侧栏 + 右侧主舞台；浅色 + 深色过渡）。
	app.MainWindow().ActivePluginRailPage = domain.RailPageID
	for _, mix := range []float32{0, 1} {
		pal := theme.Compute(mix > 0.5, theme.AccentBlue, 0.6)
		pal.DarkMix = mix
		pal.Reduced = true
		tester, unmount := mountSSHTestView(1280, 760, func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(248), s.Height(s.Fill)).Children(func() {
					plug.BuildRailPageSidebar(locales.In("zh-Hans"), stateplugins.PageSidebarReq{
						PageID: domain.RailPageID, Width: 248, StickyBg: pal.WindowBg, ReducedMotion: true,
					})
				})
				ui.Box().Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
					plug.BuildRailPage(locales.In("zh-Hans"), domain.RailPageID, 1032, 760)
				})
			})
		})
		tester.SetLocale("zh-Hans")
		tester.Frame()
		tester.Frame()
		if !tester.HasText("prod-api-01") || !tester.HasText("远程命令强制审批") {
			t.Fatalf("联合运维台缺少主机或强制审批卡文案: %v", tester.Texts())
		}
		if tester.HasText("ultra-secret-ssh-pass") {
			t.Fatal("界面渲染绝不允许回显主机明文密码")
		}
		assertCleanSSHSignals(t, tester)
		unmount()
	}

	// 修改审批卡草稿命令并点击批准。
	plug.approvalDrafts["apr-ui-1"] = "systemctl status nginx"
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	tester, unmount := mountSSHTestView(1280, 760, func() {
		plug.BuildRailPage(locales.In("zh-Hans"), domain.RailPageID, 1280, 760)
	})
	tester.SetLocale("zh-Hans")
	tester.Frame()
	if err := tester.Click("批准执行"); err != nil {
		t.Fatalf("点击审批卡「批准执行」失败: %v", err)
	}
	tester.Frame()
	assertCleanSSHSignals(t, tester)
	unmount()
	select {
	case dec := <-decCh:
		if !dec.Approved || dec.EditedCommand != "systemctl status nginx" {
			t.Fatalf("审批回执应携带修改后的命令，got=%+v", dec)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待审批回执超时")
	}

	// 4. 验证「问 AI」经 redact.Text 严格脱敏。
	sanitized := plug.AskAIFromActiveTerminal("ERROR Authorization: Bearer sk-ant-1234567890abcdef1234567890 password=mysecretpass")
	if strings.Contains(sanitized, "sk-ant-1234567890") || strings.Contains(sanitized, "mysecretpass") {
		t.Fatalf("AskAIFromActiveTerminal 未完成敏感凭据脱敏: %q", sanitized)
	}

	// 5. 验证导入预览弹窗（含公式行禁用勾选）与批量命令二次核验弹窗渲染，以及离页保活连接不断线。
	plug.tabs = append(plug.tabs, &sshTab{SessionID: "ssh-keep-1", HostID: host.ID, Name: host.Name, User: host.User, Addr: "10.20.0.5:22"})
	plug.activeTabID = "ssh-keep-1"
	app.MainWindow().ActivePluginRailPage = "" // 离开 SSH 页
	plug.syncMetricsActive()
	if plug.ActiveTabCount() != 1 {
		t.Fatalf("离开 SSH 页后必须保持底层会话不断线，got=%d", plug.ActiveTabCount())
	}
	app.MainWindow().ActivePluginRailPage = domain.RailPageID

	plug.SetTestImportPreview(domain.ImportPreview{
		FormulaCount: 1,
		Rows: []domain.ImportRow{
			{RowNum: 2, Name: "bad-formula", Address: "10.0.0.8", Port: 22, User: "ops", HasFormula: true, Selectable: false, Reason: "含公式单元格，已禁用勾选"},
		},
	})
	testerImp, unmountImp := mountSSHTestView(1280, 760, func() {
		plug.BuildRailPage(locales.In("zh-Hans"), domain.RailPageID, 1280, 760)
	})
	testerImp.SetLocale("zh-Hans")
	testerImp.Frame()
	if !testerImp.HasText("含公式单元格行已强制禁用勾选") {
		t.Fatalf("导入预览弹窗应渲染公式禁用警告，got=%v", testerImp.Texts())
	}
	assertCleanSSHSignals(t, testerImp)
	unmountImp()
	plug.importModal = nil

	// 批量执行二次确认弹窗渲染验证。
	plug.openBatchModal()
	plug.batchModal.SelectedHostIDs[host.ID] = true
	plug.batchModal.Command = "uptime"
	snap, serr := domain.PrepareBatchSnapshot(plug.Store(), plug.Pool(), []string{host.ID}, "uptime")
	if serr != nil {
		t.Fatalf("PrepareBatchSnapshot 失败: %v", serr)
	}
	plug.batchModal.Snapshot = &snap
	testerBatch, unmountBatch := mountSSHTestView(1280, 760, func() {
		plug.BuildRailPage(locales.In("zh-Hans"), domain.RailPageID, 1280, 760)
	})
	testerBatch.SetLocale("zh-Hans")
	testerBatch.Frame()
	if !testerBatch.HasText("SHA256:testfp123456") || !testerBatch.HasText("$ uptime") {
		t.Fatalf("批量二次确认弹窗应展示主机指纹与完整命令，got=%v", testerBatch.Texts())
	}
	assertCleanSSHSignals(t, testerBatch)
	unmountBatch()

	// 设置页摘要渲染验证（BuildSettingsBody 无 Context 1.0 契约）。
	testerSet, unmountSet := mountSSHTestView(640, 240, func() {
		plug.BuildSettingsBody(locales.In("zh-Hans"))
	})
	testerSet.SetLocale("zh-Hans")
	testerSet.Frame()
	if !testerSet.HasText("SSH 1") {
		t.Fatalf("设置摘要应显示活跃连接数 SSH 1，got=%v", testerSet.Texts())
	}
	assertCleanSSHSignals(t, testerSet)
	unmountSet()
}

func TestSSHSidebarInteractionsAndNoDuplicateColumn(t *testing.T) {
	app := &state.App{DataDir: t.TempDir(), Views: map[string]*state.SessionView{}}
	app.MainWindow().ActivePluginRailPage = domain.RailPageID
	plug := New(app, nil)
	if err := plug.Activate(nil); err != nil {
		t.Fatalf("Activate 失败: %v", err)
	}
	defer func() { _ = plug.Deactivate(context.Background()) }()

	if !plug.HasRailPageSidebar(domain.RailPageID) || plug.HasRailPageSidebar("other") {
		t.Fatal("HasRailPageSidebar 应仅对 ssh 页面返回 true")
	}

	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	m := locales.In("zh-Hans")

	// 1. 验证 BuildRailPage 不再自绘二级主机库栏（零重复新建主机/收起主机库控件）。
	stageOnly, unmountStage := mountSSHTestView(1032, 760, func() {
		plug.BuildRailPage(m, domain.RailPageID, 1032, 760)
	})
	stageOnly.SetLocale("zh-Hans")
	stageOnly.Frame()
	if stageOnly.HasText(m.SshHostsAdd()) || stageOnly.HasText(m.SshHostsBatch()) {
		t.Fatalf("BuildRailPage 不得再渲染二级主机库侧栏，got=%v", stageOnly.Texts())
	}
	assertCleanSSHSignals(t, stageOnly)
	unmountStage()

	// 2. 空态渲染 + 点击顶部「新建主机」胶囊弹出新建弹窗。
	tester, unmount := mountSSHTestView(1280, 760, func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(248), s.Height(s.Fill)).Children(func() {
				plug.BuildRailPageSidebar(m, stateplugins.PageSidebarReq{
					PageID: domain.RailPageID, Width: 248, StickyBg: pal.WindowBg, ReducedMotion: true,
				})
			})
			ui.Box().Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
				plug.BuildRailPage(m, domain.RailPageID, 1032, 760)
			})
		})
	})
	defer unmount()
	tester.SetLocale("zh-Hans")
	tester.Frame()
	if !tester.HasText(m.SshHostsEmpty()) {
		t.Fatalf("空主机库应展示引导提示，got=%v", tester.Texts())
	}
	if err := tester.Click(m.SshHostsAdd()); err != nil {
		t.Fatalf("点击新建主机胶囊失败: %v", err)
	}
	tester.Frame()
	if plug.hostModal == nil || !tester.HasText(m.SshHostSave()) {
		t.Fatalf("点击新建主机后应打开表单弹窗，texts=%v", tester.Texts())
	}
	if pwdNode, ok := tester.AccessNamed(m.SshHostFieldPassword()); !ok || !pwdNode.Password {
		t.Fatalf("主机表单密码输入必须启用 Password 掩码语义，got ok=%v node=%+v", ok, pwdNode)
	}
	plug.closeHostModal()
	tester.Frame()

	// 3. 写入收藏、分组与未分组主机，验证分组展示、分组折叠/展开、搜索过滤、悬停操作按钮（收藏/编辑不回显密码）与批量命令弹窗。
	if _, err := plug.Store().Upsert(domain.HostInput{
		Name: "prod-web-01", Group: "生产", Address: "10.0.1.11", Port: 22, User: "ops", Password: "secret-password-1", Tags: []string{"nginx"}, Favorite: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := plug.Store().Upsert(domain.HostInput{
		Name: "prod-db-01", Group: "生产", Address: "10.0.1.12", Port: 22, User: "dba", Password: "secret-password-2",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := plug.Store().Upsert(domain.HostInput{
		Name: "dev-box", Address: "192.168.1.9", Port: 2222, User: "dev", Password: "secret-password-3",
	}); err != nil {
		t.Fatal(err)
	}
	plug.notifyHosts()
	tester.Frame()
	for _, want := range []string{m.SidebarSectionPinned(), "prod-web-01", "生产", "prod-db-01", "未分组", "dev-box"} {
		if !tester.HasText(want) {
			t.Fatalf("自定义侧栏缺少预期分组或主机 %q，texts=%v", want, tester.Texts())
		}
	}

	// 折叠「生产」分组再展开。
	if err := tester.Click("生产"); err != nil {
		t.Fatalf("点击「生产」分组折叠失败: %v", err)
	}
	tester.Frame()
	tester.Frame()
	if !plug.isHostSectionCollapsed("grp-生产") {
		t.Fatal("点击「生产」分组标题后应进入折叠态")
	}
	if err := tester.Click("生产"); err != nil {
		t.Fatalf("点击「生产」分组展开失败: %v", err)
	}
	tester.Frame()
	if plug.isHostSectionCollapsed("grp-生产") {
		t.Fatal("再次点击「生产」分组标题后应恢复展开态")
	}

	// 悬停 prod-db-01 主机行，浮出编辑按钮并点击打开编辑弹窗，核验明文密码绝不回显。
	rRow, ok := tester.Find("prod-db-01")
	if !ok {
		t.Fatalf("未找到主机行 prod-db-01，texts=%v", tester.Texts())
	}
	tester.MoveTo(ui.Point{X: rRow.X + rRow.W/2, Y: rRow.Y + rRow.H/2})
	tester.Frame()
	if err := tester.Click(m.SshHostEditTitle()); err != nil {
		t.Fatalf("悬停后点击编辑主机按钮失败: %v", err)
	}
	tester.Frame()
	if plug.hostModal == nil || plug.hostModal.Name != "prod-db-01" || plug.hostModal.Password != "" {
		t.Fatalf("编辑主机弹窗状态异常（密码必须为空）: %+v", plug.hostModal)
	}
	if tester.HasText("secret-password-2") {
		t.Fatal("编辑主机弹窗绝不得回显明文密码")
	}
	plug.closeHostModal()
	tester.Frame()

	// 搜索过滤命中与无命中空态。
	plug.setHostSearch("dev-box")
	tester.Frame()
	if !tester.HasText("dev-box") || tester.HasText("prod-db-01") {
		t.Fatalf("搜索过滤 dev-box 结果不符: %v", tester.Texts())
	}
	plug.setHostSearch("non-existent-host")
	tester.Frame()
	if !tester.HasText("未找到匹配的主机") {
		t.Fatalf("无命中搜索应展示空提示: %v", tester.Texts())
	}
	plug.setHostSearch("")
	tester.Frame()

	// 点击工具条「批量命令」弹出二次核验弹窗。
	if err := tester.Click(m.SshHostsBatch()); err != nil {
		t.Fatalf("点击批量命令失败: %v", err)
	}
	tester.Frame()
	if plug.batchModal == nil || !tester.HasText(m.SshBatchTitle()) {
		t.Fatalf("点击批量命令应弹出批量执行弹窗，texts=%v", tester.Texts())
	}
	assertCleanSSHSignals(t, tester)
}

func TestSSHInteractiveFormsSearchMetricsAndSFTPRetainedMode(t *testing.T) {
	app := &state.App{DataDir: t.TempDir(), Views: map[string]*state.SessionView{}}
	app.MainWindow().ActivePluginRailPage = domain.RailPageID
	plug := New(app, nil)
	if err := plug.Activate(nil); err != nil {
		t.Fatalf("Activate 失败: %v", err)
	}
	defer func() { _ = plug.Deactivate(context.Background()) }()

	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true
	m := locales.In("zh-Hans")

	// 预先插入一台活跃连接标签与 SFTP 列表，验证监控条细粒度更新与 SFTP 抽屉交互。
	tab := &sshTab{SessionID: "ssh-live-99", HostID: "h-99", Name: "edge-node", User: "root", Addr: "10.0.0.99:22"}
	plug.tabs = []*sshTab{tab}
	plug.activeTabID = tab.SessionID
	plug.sftpOpen = true
	plug.sftpState.sessionID = tab.SessionID
	plug.sftpState.cwd = "/var/log"
	plug.sftpState.entries = []domain.SFTPEntry{
		{Name: "nginx", Path: "/var/log/nginx", IsDir: true},
		{Name: "app.log", Path: "/var/log/app.log", IsDir: false, Size: 2048},
	}

	tester, unmount := mountSSHTestView(1280, 760, func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(248), s.Height(s.Fill)).Children(func() {
				plug.BuildRailPageSidebar(m, stateplugins.PageSidebarReq{
					PageID: domain.RailPageID, Width: 248, StickyBg: pal.WindowBg, ReducedMotion: true,
				})
			})
			ui.Box().Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
				plug.BuildRailPage(m, domain.RailPageID, 1032, 760)
			})
		})
	})
	defer unmount()
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 1. 验证 5s 监控条细粒度刷新：更新 CPU/MEM 后监控条即时呈现新数值。
	plug.onMetricsUpdate(tab.SessionID, domain.MetricsSnapshot{
		CPUPercent: 42.5, MemUsedBytes: 2 << 30, MemTotalBytes: 8 << 30,
	})
	tester.Frame()
	if !tester.HasText("CPU 42.5%") || !tester.HasText("MEM 2.0G/8.0G") {
		t.Fatalf("监控条未响应 onMetricsUpdate，texts=%v", tester.Texts())
	}

	// 2. 验证 SFTP 抽屉目录/文件渲染、选中、改名按钮进入编辑态后按 Esc 退出、收起抽屉。
	if !tester.HasText("/var/log") || !tester.HasText("app.log") || !tester.HasText("2.0K") {
		t.Fatalf("SFTP 抽屉未正确渲染路径与文件条目，texts=%v", tester.Texts())
	}
	if err := tester.Click("app.log"); err != nil {
		t.Fatalf("点击选中 SFTP 文件行失败: %v", err)
	}
	tester.Frame()
	if plug.sftpState.selectedPath != "/var/log/app.log" {
		t.Fatalf("点击 SFTP 文件行后 selectedPath 未更新，got=%q", plug.sftpState.selectedPath)
	}
	plug.sftpState.renamingPath = "/var/log/app.log"
	plug.sftpState.renameDraft = "app.log"
	plug.notifySFTP()
	tester.Frame()
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if plug.sftpState.renamingPath != "" {
		t.Fatalf("SFTP 原位改名按 Esc 应取消编辑态，got=%q", plug.sftpState.renamingPath)
	}
	if err := tester.Click(m.SshTermSFTP()); err != nil {
		t.Fatalf("点击 SFTP 开关收起抽屉失败: %v", err)
	}
	tester.Frame()
	if plug.sftpOpen || tester.HasText("app.log") {
		t.Fatalf("点击 SFTP 按钮后抽屉应关闭，sftpOpen=%v", plug.sftpOpen)
	}

	// 3. 验证主机新建表单端到端交互：非法端口内联提示 -> 修正后保存并即时显示在侧栏 + 搜索框键盘输入与 Esc 清空。
	if err := tester.Click(m.SshHostsAdd()); err != nil {
		t.Fatalf("打开新建主机弹窗失败: %v", err)
	}
	tester.Frame()
	if err := tester.Click(m.SshHostFieldName()); err != nil {
		t.Fatalf("聚焦主机名输入框失败: %v", err)
	}
	tester.Type("canary-01")
	if err := tester.Click(m.SshHostFieldAddress()); err != nil {
		t.Fatalf("聚焦主机地址输入框失败: %v", err)
	}
	tester.Type("10.88.0.1")
	if err := tester.Click(m.SshHostFieldPort()); err != nil {
		t.Fatalf("聚焦端口输入框失败: %v", err)
	}
	tester.Type("99999")
	if err := tester.Click(m.SshHostSave()); err != nil {
		t.Fatalf("点击保存触发端口校验失败: %v", err)
	}
	tester.Frame()
	if !tester.HasText("端口须为 1-65535") || plug.hostModal == nil {
		t.Fatalf("非法端口应展示内联错误且保持弹窗打开，texts=%v", tester.Texts())
	}
	plug.hostModal.Port = "22"
	plug.hostModal.User = "ops"
	plug.hostModal.Password = "secret-form-pass"
	if err := tester.Click(m.SshHostSave()); err != nil {
		t.Fatalf("修正端口后保存主机失败: %v", err)
	}
	tester.Frame()
	if plug.hostModal != nil || !tester.HasText("canary-01") {
		t.Fatalf("保存后应关闭弹窗并在左侧主机库即时显示 canary-01，modal=%v texts=%v", plug.hostModal, tester.Texts())
	}
	if tester.HasText("secret-form-pass") {
		t.Fatal("保存后界面绝不得回显密码")
	}

	// 键盘输入搜索与 Escape 清空。
	if err := tester.Click(m.SshHostsSearchPlaceholder()); err != nil {
		t.Fatalf("聚焦主机搜索框失败: %v", err)
	}
	tester.Type("not-found-xyz")
	tester.Frame()
	if !tester.HasText("未找到匹配的主机") {
		t.Fatalf("键盘搜索无命中应展示空提示，texts=%v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if plug.hostSearch != "" || !tester.HasText("canary-01") {
		t.Fatalf("搜索框按 Esc 应清空并还原主机列表，hostSearch=%q texts=%v", plug.hostSearch, tester.Texts())
	}
	assertCleanSSHSignals(t, tester)
}
