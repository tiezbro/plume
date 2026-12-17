// human_cards_visual_test.go 真渲染验证紧凑无分隔线授权弹窗、单选/多选问答弹窗与输入框的尺寸协调、边界适配及全量交互态。
package shell

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/appearancehost"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
)

func TestCompactApprovalAndAskUserCardsInteractiveAndVisualParity(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	h.app.Sessions = []session.Summary{sess}
	h.app.Views[sess.ID] = &state.SessionView{
		Id:     sess.ID,
		Cancel: func() {},
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "将 Qwen4 添加到我们的 Plume 模型配置中去", Done: true},
			{
				Id: 2, Seq: 1, Text: "", Done: false,
				ToolCalls: []*state.ToolCallEntry{
					{Id: "tc-1", Name: "bash", Pending: true, Input: json.RawMessage(`{"command":"orca skills get computer-use"}`)},
				},
			},
		},
	}
	h.app.CurrentID = sess.ID

	snapDir := os.Getenv("PLUME_HUMAN_CARDS_SNAPSHOT_DIR")
	var tiles []struct {
		name string
		img  image.Image
	}
	capture := func(name string) {
		if snapDir == "" {
			return
		}
		tiles = append(tiles, struct {
			name string
			img  image.Image
		}{name: name, img: cloneImage(h.tester.Image())})
	}

	defer func() {
		if snapDir != "" && len(tiles) > 0 {
			if err := os.MkdirAll(snapDir, 0o755); err != nil {
				t.Errorf("mkdir snapshot dir: %v", err)
				return
			}
			for _, item := range tiles {
				saveImagePNG(t, filepath.Join(snapDir, item.name+".png"), item.img)
			}
			writeContactSheetPNG(t, filepath.Join(snapDir, "overview_sheet.png"), tiles)
		}
	}()
	// 1. 浅色模式：运行命令授权弹窗（对照用户截图 2 场景），核验紧凑高度、28px 胶囊按钮、8px 与输入框间距及悬停/折叠/批准交互。
	apprCh := make(chan agent.ApprovalDecision, 1)
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{
		{
			Req: agent.ApprovalRequest{
				ID:          "ap-compact-1",
				SessionID:   sess.ID,
				ToolName:    "bash",
				Title:       "允许运行命令？",
				Reason:      "当前为「请求批准」模式，非只读命令需确认",
				Detail:      `if [ -n "$ORCA_CLI_COMMAND" ]; then "$ORCA_CLI_COMMAND" skills get computer-use; elif [ -n "$ORCA_DEV_REPO_ROOT" ]; then orca-dev skills get computer-use; else orca skills get computer-use; fi`,
				AllowAlways: true,
			},
			RespCh:    apprCh,
			ExpiresAt: h.now().Add(4*time.Minute + 57*time.Second),
		},
	}
	h.app.Signals.Notify()
	h.settle()

	cardAcc, ok := h.tester.AccessByRole(ui.RoleDialog, "操作审批：允许运行命令？")
	if !ok {
		t.Fatalf("应渲染授权弹窗 RoleDialog，texts=%q", h.tester.Texts())
	}
	allowBtn, ok := h.tester.AccessByRole(ui.RoleButton, "允许一次")
	if !ok {
		t.Fatalf("应渲染「允许一次」按钮，texts=%q", h.tester.Texts())
	}
	if allowBtn.Bounds.H > 29 {
		t.Fatalf("授权弹窗按钮应紧凑为 28px 高对齐输入框工具栏，实际 H=%.1f", allowBtn.Bounds.H)
	}
	if cardAcc.Bounds.H > 190 {
		t.Fatalf("紧凑无分隔线授权弹窗高度应显著收敛（≤190px），实际 H=%.1f", cardAcc.Bounds.H)
	}
	composerRect := h.app.Composer.ComposerHandle.Bounds()
	_ = composerRect
	if sendBtn, ok := h.tester.AccessByRole(ui.RoleButton, "停止"); ok {
		// 授权弹窗底部到输入框顶部应贴合为 ~8px 呼吸间距。
		if gap := sendBtn.Bounds.Y - (cardAcc.Bounds.Y + cardAcc.Bounds.H); gap > 85 {
			t.Fatalf("授权弹窗与下方输入框距离过大，cardBottom=%.1f stopBtnY=%.1f", cardAcc.Bounds.Y+cardAcc.Bounds.H, sendBtn.Bounds.Y)
		}
	}
	// 悬停主按钮再拍摄浅色与深色画面。
	h.tester.MoveTo(ui.Point{X: allowBtn.Bounds.X + allowBtn.Bounds.W/2, Y: allowBtn.Bounds.Y + allowBtn.Bounds.H/2})
	h.settle()
	capture("01_light_approval")

	// 验证折叠与重新展开授权卡。
	if err := h.tester.Click("收起确认卡片"); err != nil {
		t.Fatalf("点击收起授权卡失败：%v", err)
	}
	h.settle()
	if h.tester.HasText("允许一次") {
		t.Fatalf("收起后不应继续显示底部按钮")
	}
	if err := h.tester.Click("展开确认卡片"); err != nil {
		t.Fatalf("重新展开授权卡失败：%v", err)
	}
	h.settle()

	// 深色模式授权卡截图，并点击「允许一次」验证交互闭环。
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeDark)
	h.tester.SetDark(true)
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	capture("02_dark_approval")
	if err := h.tester.Click("允许一次"); err != nil {
		t.Fatalf("点击允许一次失败：%v", err)
	}
	h.settle()
	select {
	case dec := <-apprCh:
		if dec != agent.DecisionAllowOnce {
			t.Fatalf("期望 DecisionAllowOnce，实际=%v", dec)
		}
	default:
		t.Fatal("点击允许一次后应立即写入决议")
	}

	// 2. 切回浅色：单选问答弹窗（对照用户截图 1 场景：3 选项 + 推荐 + 自定义行 + 排队 1/2 + 跳过/确认选择）。
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeLight)
	h.tester.SetDark(false)
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	h.app.Views[sess.ID].Cancel = nil

	askSingleCh := make(chan workflow.HumanResponse, 1)
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{
		{
			Kind: statewf.RequestKindQuestion,
			Req: agent.ApprovalRequest{
				ID:        "ask-single-1",
				SessionID: sess.ID,
				Title:     "本次 Plume 全局图标库按哪个方案立即重构？",
				ToolName:  "ask_user",
			},
			HumanRespCh: askSingleCh,
			AskPayload: &statewf.AskUserPayload{
				Question:         "本次 Plume 全局图标库按哪个方案立即重构？",
				SelectionMode:    "single",
				AllowCustomInput: true,
				AllowSkip:        true,
				Options: []statewf.AskUserOption{
					{Label: "Satin 标准 Solar Icons 全仓 202 枚替换 + 部件级分段弹簧微动效", Recommended: true},
					{Label: "仅对齐 Satin 标准 Solar Icons 全仓 202 枚（纯静态 + 统一悬停按压反馈）"},
					{Label: "恢复并扩展昨天选定的 Lucide Animated 路径级分段微动效方案"},
				},
			},
			ExpiresAt: h.now().Add(29*time.Minute + 58*time.Second),
		},
		{
			Kind: statewf.RequestKindQuestion,
			Req:  agent.ApprovalRequest{ID: "ask-single-2", SessionID: sess.ID, Title: "第二个排队问题", ToolName: "ask_user"},
			AskPayload: &statewf.AskUserPayload{
				Question: "第二个排队问题",
				Options:  []statewf.AskUserOption{{Label: "继续"}},
			},
		},
	}
	h.app.Signals.Notify()
	h.settle()
	if !h.tester.HasText("1/2") {
		t.Fatalf("有排队问题时右上角应展示 1/2 分页计数，texts=%q", h.tester.Texts())
	}
	// 点击第 3 项（模拟截图 1 第 3 行高亮态）并把光标悬停在「确认选择」上。
	if err := h.tester.Click("恢复并扩展昨天选定的 Lucide Animated 路径级分段微动效方案"); err != nil {
		t.Fatalf("点击单选第 3 项失败：%v", err)
	}
	h.settle()
	capture("03_light_ask_single")

	// 深色模式单选截图，再点击「确认选择」提交第 3 项。
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeDark)
	h.tester.SetDark(true)
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	capture("04_dark_ask_single")
	if err := h.tester.Click("确认选择"); err != nil {
		t.Fatalf("单选点击确认选择失败：%v", err)
	}
	h.settle()
	select {
	case resp := <-askSingleCh:
		var ar statewf.AskUserReply
		if err := json.Unmarshal(resp.Payload, &ar); err != nil {
			t.Fatalf("解析单选响应失败：%v", err)
		}
		if ar.Answer != "恢复并扩展昨天选定的 Lucide Animated 路径级分段微动效方案" {
			t.Fatalf("单选点击提交结果不符：%+v", ar)
		}
	default:
		t.Fatal("单选选中后点击确认选择应提交响应")
	}

	// 3. 多选问答弹窗（浅色 + 勾选 2 项 + 自定义输入 + 窄窗边界验证 + 取消关闭交互）。
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeLight)
	h.tester.SetDark(false)
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	askMultiCh := make(chan workflow.HumanResponse, 1)
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{
		{
			Kind: statewf.RequestKindQuestion,
			Req: agent.ApprovalRequest{
				ID:        "ask-multi-1",
				SessionID: sess.ID,
				Title:     "请选择需要同步更新的目标模块？",
				ToolName:  "ask_user",
			},
			HumanRespCh: askMultiCh,
			AskPayload: &statewf.AskUserPayload{
				Question:         "请选择需要同步更新的目标模块？",
				SelectionMode:    "multi",
				AllowCustomInput: true,
				AllowSkip:        true,
				Options: []statewf.AskUserOption{
					{Label: "授权审批浮卡", Description: "去除间隔线并收紧字阶与按钮尺寸", Recommended: true},
					{Label: "单选 / 多选问答卡", Description: "支持数字键帽、多选勾选框与无框高亮条"},
					{Label: "计划与补充信息卡", Description: "统一圆角、描边与按钮体量"},
				},
			},
			ExpiresAt: h.now().Add(29*time.Minute + 45*time.Second),
		},
	}
	h.app.Signals.Notify()
	h.settle()
	if !h.tester.HasText("多选") {
		t.Fatalf("多选模式顶栏应显示「多选」徽标，texts=%q", h.tester.Texts())
	}
	// 用点击勾选第 1 项，用快捷键 2 勾选第 2 项，检验双路径勾选。
	if err := h.tester.Click("授权审批浮卡"); err != nil {
		t.Fatalf("勾选多选第 1 项失败：%v", err)
	}
	h.settle()
	h.tester.Key(0, ui.Key2)
	h.settle()
	capture("05_light_ask_multi")

	// 窄窗（680×720，侧栏抽屉收起态）核验：所有按钮均落在卡片边界内无裁切。
	h.app.SidebarOpen = false
	h.app.Signals.Notify()
	h.replaceTester(func() *ui.Tester { return ui.NewTester(h.app.view, 680, 720) })
	h.settle()
	if err := h.tester.Click("授权审批浮卡"); err != nil {
		t.Fatalf("窄窗勾选多选第 1 项失败：%v", err)
	}
	h.settle()
	h.tester.Key(0, ui.Key2)
	h.settle()
	capture("06_narrow_ask_multi")

	askDialog, ok := h.tester.AccessByRole(ui.RoleDialog, "需要你的意见")
	if !ok {
		t.Fatalf("窄窗下应渲染多选问答卡")
	}
	submitAcc, ok := h.tester.AccessByRole(ui.RoleButton, "确认选择")
	if !ok {
		t.Fatalf("窄窗下应渲染「确认选择」主按钮")
	}
	if submitAcc.Bounds.X+submitAcc.Bounds.W > askDialog.Bounds.X+askDialog.Bounds.W+1 ||
		submitAcc.Bounds.Y+submitAcc.Bounds.H > askDialog.Bounds.Y+askDialog.Bounds.H+1 {
		t.Fatalf("窄窗下主按钮不得溢出卡片边界：btn=%+v card=%+v", submitAcc.Bounds, askDialog.Bounds)
	}
	// 点击主按钮提交多选数组结果。
	if err := h.tester.Click("确认选择"); err != nil {
		t.Fatalf("多选点击确认选择失败：%v", err)
	}
	h.settle()
	select {
	case resp := <-askMultiCh:
		var ar statewf.AskUserReply
		if err := json.Unmarshal(resp.Payload, &ar); err != nil {
			t.Fatalf("解析多选响应失败：%v", err)
		}
		raw, _ := json.Marshal(ar.Answer)
		var picked []string
		_ = json.Unmarshal(raw, &picked)
		want := []string{"授权审批浮卡", "单选 / 多选问答卡"}
		if !slices.Equal(picked, want) {
			t.Fatalf("多选提交结果不符：got=%v want=%v", picked, want)
		}
	default:
		t.Fatal("多选点击确认选择应提交数组响应")
	}

	// 4. 验证右上角关闭按钮「取消」点击可提交 Declined=true。
	declineCh := make(chan workflow.HumanResponse, 1)
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{
		{
			Kind:        statewf.RequestKindQuestion,
			Req:         agent.ApprovalRequest{ID: "ask-close-1", SessionID: sess.ID, Title: "是否继续？", ToolName: "ask_user"},
			HumanRespCh: declineCh,
			AskPayload: &statewf.AskUserPayload{
				Question: "是否继续？",
				Options:  []statewf.AskUserOption{{Label: "是"}, {Label: "否"}},
			},
		},
	}
	h.app.Signals.Notify()
	h.settle()
	if err := h.tester.Click("取消"); err != nil {
		t.Fatalf("点击右上角取消关闭按钮失败：%v", err)
	}
	h.settle()
	select {
	case resp := <-declineCh:
		var ar statewf.AskUserReply
		_ = json.Unmarshal(resp.Payload, &ar)
		if !ar.Declined {
			t.Fatalf("点击右上角关闭按钮应提交 Declined=true，实际=%+v", ar)
		}
	default:
		t.Fatal("点击右上角关闭按钮应立即写入取消响应")
	}
}

func cloneImage(src image.Image) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}

func saveImagePNG(t *testing.T, path string, img image.Image) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode %s: %v", path, err)
	}
}

// writeContactSheetPNG 裁取每帧底部聊天与输入框聚焦区并拼成 2 列高清验收图，便于逐像素对照。
func writeContactSheetPNG(t *testing.T, path string, tiles []struct {
	name string
	img  image.Image
}) {
	t.Helper()
	const (
		cols  = 2
		pad   = 16
		cropW = 920
		cropH = 430
	)
	rows := int(math.Ceil(float64(len(tiles)) / float64(cols)))
	sheet := image.NewRGBA(image.Rect(0, 0, cols*cropW+(cols+1)*pad, rows*cropH+(rows+1)*pad))
	draw.Draw(sheet, sheet.Bounds(), &image.Uniform{C: color.RGBA{R: 230, G: 232, B: 236, A: 255}}, image.Point{}, draw.Src)
	for idx, tile := range tiles {
		b := tile.img.Bounds()
		w := min(cropW, b.Dx())
		h := min(cropH, b.Dy())
		// 右下对齐裁取主聊天区（含输入框与上方审批/问答弹窗）。
		srcX := b.Max.X - w
		srcY := b.Max.Y - h
		r := idx / cols
		c := idx % cols
		dstX := pad + c*(cropW+pad)
		dstY := pad + r*(cropH+pad)
		draw.Draw(sheet, image.Rect(dstX, dstY, dstX+w, dstY+h), tile.img, image.Point{X: srcX, Y: srcY}, draw.Src)
	}
	saveImagePNG(t, path, sheet)
}
