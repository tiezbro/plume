// types.go 定义「设置 › 流式对话」页面宿主契约、预览播放状态机、防抖重播调度与配置持久化编排。
package streaming

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
)

type previewPhase int

const (
	phaseIdle previewPhase = iota
	phaseWaiting
	phaseStreaming
	phaseDone
)

const (
	previewWaitDuration        = 680 * time.Millisecond
	previewWaitReducedDuration = 220 * time.Millisecond
	previewSliderDebounce      = 90 * time.Millisecond
)

// Host 定义流式对话设置页与设置主壳之间的最小双向回调契约。
type Host struct {
	ReadConfig      func() markdown.StreamTextConfig
	SaveConfig      func(markdown.StreamTextConfig)
	ResetAll        func()
	ReduceMotion    func() bool
	PushToast       func(ui.Toast)
	ActiveModelID   func() string
	ActiveModelName func() string
}

// State 持有流式对话设置页的预览播放状态、语言切换与定时器生命周期句柄。
type State struct {
	previewEn         bool
	previewLangInited bool
	lastUILocEn       bool
	userPickedLang    bool
	activeViews       int
	mountGen          uint64

	cfgSig         *ui.Signal[markdown.StreamTextConfig]
	previewEnSig   *ui.Signal[bool]
	phaseSig       *ui.Signal[previewPhase]
	previewTextSig *ui.Signal[string]
	previewDoneSig *ui.Signal[bool]
	previewRunSig  *ui.Signal[uint64]
	resetGenSig    *ui.Signal[uint64]

	host           Host
	lastSavedCfg   markdown.StreamTextConfig
	hasSavedCfg    bool
	pendingSave    bool
	pendingCfg     markdown.StreamTextConfig
	playGen        uint64
	cancelWait     func()
	cancelFeed     func()
	cancelDebounce func()
}

// NewState 创建流式对话设置页状态实例（响应式信号随视图挂载惰性创建并在卸载后回收）。
func NewState() *State {
	return &State{}
}

func (h Host) activeModel() (id, name string) {
	if h.ActiveModelID != nil {
		id = strings.TrimSpace(h.ActiveModelID())
	}
	if h.ActiveModelName != nil {
		name = strings.TrimSpace(h.ActiveModelName())
	}
	if name == "" {
		name = id
	}
	return id, name
}

// mount 绑定宿主回调、惰性初始化当前窗口归属的 MyGo 1.0 信号并注册作用域卸载清理。
func (st *State) mount(host Host, m locales.Messages) uint64 {
	st.host = host
	cfg := markdown.DefaultStreamTextConfig()
	if host.ReadConfig != nil {
		cfg = host.ReadConfig().Normalized()
	}
	uiIsEn := strings.EqualFold(strings.TrimSpace(m.SettingsStreamingReplay()), "Replay")
	syncLangOnPost := false
	if !st.previewLangInited {
		st.previewLangInited = true
		st.lastUILocEn = uiIsEn
		st.previewEn = uiIsEn
	} else if st.lastUILocEn != uiIsEn {
		st.lastUILocEn = uiIsEn
		if !st.userPickedLang {
			st.previewEn = uiIsEn
			syncLangOnPost = st.previewEnSig != nil && st.previewEnSig.Peek() != uiIsEn
		}
	}
	if st.cfgSig == nil {
		st.cfgSig = ui.NewSignal(cfg)
		st.previewEnSig = ui.NewSignal(st.previewEn)
		st.phaseSig = ui.NewSignal(phaseIdle)
		st.previewTextSig = ui.NewSignal("")
		st.previewDoneSig = ui.NewSignal(true)
		st.previewRunSig = ui.NewSignal(uint64(1))
		st.resetGenSig = ui.NewSignal(uint64(0))
		st.lastSavedCfg = cfg
		st.hasSavedCfg = true
		st.pendingSave = false
	} else if syncLangOnPost {
		targetEn := st.previewEn
		// 延迟到视图构建完成后同步预览语言信号，避免触发 MyGo OwnedWrites 诊断。
		ui.Current().Post(func() {
			if st.previewEnSig != nil && st.previewEnSig.Peek() != targetEn {
				st.previewEnSig.Set(targetEn)
			}
		})
	}
	st.activeViews++
	st.mountGen++
	gen := st.mountGen
	ui.OnCleanup(func() {
		if st.activeViews > 0 {
			st.activeViews--
		}
		// 因为 ui.DynamicOn 原地切语言时会先挂载新视图再清理旧视图，
		// 仅在全部视图卸载（activeViews==0）或当前仍是最新世代时停播，防止旧 cleanup 误杀新视图重播。
		if st.activeViews == 0 {
			st.Deactivate()
			st.cfgSig = nil
			st.previewEnSig = nil
			st.phaseSig = nil
			st.previewTextSig = nil
			st.previewDoneSig = nil
			st.previewRunSig = nil
			st.resetGenSig = nil
		} else if st.mountGen == gen {
			st.Deactivate()
		}
	})
	return gen
}

// SyncHost 在外部偏好变更（如全局重置或跨窗口同步）时刷新内部配置信号；拖动草稿期不覆盖用户进行中的调参。
func (st *State) SyncHost(host Host) {
	if st == nil {
		return
	}
	st.host = host
	if host.ReadConfig == nil || st.cfgSig == nil || st.pendingSave {
		return
	}
	cfg := host.ReadConfig().Normalized()
	st.lastSavedCfg = cfg
	st.hasSavedCfg = true
	if st.cfgSig.Peek() != cfg {
		st.cfgSig.Set(cfg)
	}
}

// FlushPendingSave 在离页、关闭弹窗或切换效果前立即收束尚未落盘的滑块预览草稿，确保不丢最后一次调整。
func (st *State) FlushPendingSave() {
	if st == nil || !st.pendingSave {
		return
	}
	cfg := st.pendingCfg.Normalized()
	st.pendingSave = false
	if st.hasSavedCfg && st.lastSavedCfg == cfg {
		return
	}
	st.lastSavedCfg = cfg
	st.hasSavedCfg = true
	if st.host.SaveConfig != nil {
		st.host.SaveConfig(cfg)
	}
}

// Deactivate 在切离流式设置页或关闭设置弹窗前先收束待落盘偏好，再取消所有预览计时器防止后台空转。
func (st *State) Deactivate() {
	if st == nil {
		return
	}
	st.FlushPendingSave()
	st.cancelTimers()
	st.playGen++
	st.mountGen++
}

func (st *State) cancelTimers() {
	if st.cancelDebounce != nil {
		st.cancelDebounce()
		st.cancelDebounce = nil
	}
	if st.cancelWait != nil {
		st.cancelWait()
		st.cancelWait = nil
	}
	if st.cancelFeed != nil {
		st.cancelFeed()
		st.cancelFeed = nil
	}
}

func (st *State) isReduced() bool {
	return st.host.ReduceMotion != nil && st.host.ReduceMotion()
}

// previewStory 返回当前预览语言对应的用户提示词、AI 灯塔故事正文、追问占位词与思考态文案。
func (st *State) previewStory(_ locales.Messages) (prompt, reply, placeholder, thinking string) {
	if st.previewEn {
		en := locales.In("en")
		return en.SettingsStreamingPreviewPromptEn(),
			en.SettingsStreamingPreviewReplyEn(),
			en.SettingsStreamingPreviewPlaceholder(),
			en.SettingsStreamingPreviewThinkingEn()
	}
	zh := locales.In("zh-Hans")
	return zh.SettingsStreamingPreviewPromptZh(),
		zh.SettingsStreamingPreviewReplyZh(),
		zh.SettingsStreamingPreviewPlaceholder(),
		zh.SettingsStreamingPreviewThinking()
}

// SetPreviewEnglish 切换预览卡片语言（EN / 中文）并立即重播预览。
func (st *State) SetPreviewEnglish(c *ui.Context, m locales.Messages, targetEn bool) {
	if st == nil || st.previewEnSig == nil {
		return
	}
	st.userPickedLang = true
	if st.previewEnSig.Peek() == targetEn {
		return
	}
	st.previewEn = targetEn
	st.previewEnSig.Set(targetEn)
	st.StartReplay(c, m, true)
}

// StartReplay 立即重启预览播放；showWait 为 true 时先展示三叶玫瑰曲线等待态再开始流式输出。
func (st *State) StartReplay(c *ui.Context, m locales.Messages, showWait bool) {
	if st == nil || c == nil || st.cfgSig == nil {
		return
	}
	st.cancelTimers()
	st.playGen++
	gen := st.playGen

	_, reply, _, _ := st.previewStory(m)
	st.previewRunSig.Set(st.previewRunSig.Peek() + 1)
	st.previewTextSig.Set("")
	st.previewDoneSig.Set(false)

	startFeed := func() {
		if st.playGen != gen {
			return
		}
		st.phaseSig.Set(phaseStreaming)
		st.feedChunks(c, gen, reply)
	}

	if !showWait {
		startFeed()
		return
	}

	st.phaseSig.Set(phaseWaiting)
	waitDur := previewWaitDuration
	if st.isReduced() {
		waitDur = previewWaitReducedDuration
	}
	st.cancelWait = c.After(waitDur, func() {
		st.cancelWait = nil
		startFeed()
	})
}

// feedChunks 以不均匀分片速率向 Markdown 引擎喂入预览故事，真实还原网络 token 到达抖动并交由 0.4s 缓冲节拍器平滑释出。
func (st *State) feedChunks(c *ui.Context, gen uint64, reply string) {
	if st.playGen != gen {
		return
	}
	if reply == "" {
		st.previewDoneSig.Set(true)
		st.phaseSig.Set(phaseDone)
		return
	}
	runes := []rune(reply)
	total := len(runes)
	pos := 0
	step := 0

	var pump func()
	pump = func() {
		st.cancelFeed = nil
		if st.playGen != gen {
			return
		}
		cfg := st.cfgSig.Peek()
		speed := max(20, cfg.ActiveSpeed())
		// 伪随机抖动间隔（24–56ms），避免机械均匀步进。
		jitter := int(hashStep(gen, step) % 5)
		intervalMs := 24 + jitter*8
		// 喂料均值略高于目标速率（1.45×），确保 0.4s 缓冲节拍器始终有充足蓄水按 Speed 稳定释出。
		baseChars := max(1, int(float64(speed)*float64(intervalMs)/1000.0*1.45+0.5))
		// 在基数附近施加 0.6×–1.5× 不均匀分片波动。
		varScale := 0.6 + float64(hashStep(gen+17, step)%10)*0.1
		chunk := max(1, int(float64(baseChars)*varScale+0.5))
		pos = min(total, pos+chunk)
		step++

		// 切分位置按 UTF-8 rune 边界安全截取。
		st.previewTextSig.Set(string(runes[:pos]))
		if pos >= total {
			st.previewDoneSig.Set(true)
			return
		}
		st.cancelFeed = c.After(time.Duration(intervalMs)*time.Millisecond, pump)
	}

	// 首片即时吐出（保证切离等待态后立刻看到首个单元出现，无空白断档）。
	firstChunk := min(total, max(1, min(4, utf8.RuneCountInString(reply))))
	pos = firstChunk
	st.previewTextSig.Set(string(runes[:pos]))
	if pos >= total {
		st.previewDoneSig.Set(true)
		return
	}
	st.cancelFeed = c.After(32*time.Millisecond, pump)
}

// StopPreview 停止当前预览流式播放并令已到达正文平稳落定，按钮切换回重播态。
func (st *State) StopPreview() {
	if st == nil {
		return
	}
	st.cancelTimers()
	st.playGen++
	// 停止播放时确保信号仍存活（若页面已卸载则直接忽略）。
	if st.previewDoneSig == nil || st.phaseSig == nil {
		return
	}
	st.previewDoneSig.Set(true)
	st.phaseSig.Set(phaseDone)
}

// NotifyRevealed 在预览 Markdown 全部字形完成入场落定时由 ViewElement.Revealed 触发，将播放状态收束为完成态。
func (st *State) NotifyRevealed(revealed bool) {
	if st == nil || !revealed || st.previewDoneSig == nil || st.phaseSig == nil {
		return
	}
	if st.previewDoneSig.Peek() && st.phaseSig.Peek() == phaseStreaming {
		st.phaseSig.Set(phaseDone)
	}
}

// PreviewConfig 在滑块拖动或按键步进期间仅更新轻量本地预览信号并按需防抖重播，绝不触发主线程全量落盘与跨窗通知。
func (st *State) PreviewConfig(c *ui.Context, m locales.Messages, next markdown.StreamTextConfig) {
	if st == nil || st.cfgSig == nil {
		return
	}
	norm := next.Normalized()
	st.cfgSig.Set(norm)
	st.pendingSave = true
	st.pendingCfg = norm
	if c == nil {
		return
	}
	// 正在流式播放时，Markdown 渲染层会直接读取最新 cfgSig，避免反复撕裂重建预览节点；
	// 已播放完毕时在最后一次量化变化后 90ms 触发一次轻量重播。
	if st.phaseSig != nil && st.phaseSig.Peek() == phaseStreaming {
		return
	}
	st.scheduleDebouncedReplay(c, m, false)
}

// CommitConfig 在一次有效滑块拖动或键盘编辑结束时提交最新配置，相对上次已落盘值有变化时仅调用 1 次 SaveConfig。
func (st *State) CommitConfig(c *ui.Context, m locales.Messages, next markdown.StreamTextConfig) {
	if st == nil || st.cfgSig == nil {
		return
	}
	norm := next.Normalized()
	st.cfgSig.Set(norm)
	st.pendingSave = false
	changed := !st.hasSavedCfg || st.lastSavedCfg != norm
	st.lastSavedCfg = norm
	st.hasSavedCfg = true
	if changed && st.host.SaveConfig != nil {
		st.host.SaveConfig(norm)
	}
	if c != nil && changed {
		st.scheduleDebouncedReplay(c, m, false)
	}
}

func (st *State) scheduleDebouncedReplay(c *ui.Context, m locales.Messages, showWait bool) {
	if st.cancelDebounce != nil {
		st.cancelDebounce()
		st.cancelDebounce = nil
	}
	st.cancelDebounce = c.After(previewSliderDebounce, func() {
		st.cancelDebounce = nil
		st.StartReplay(c, m, showWait)
	})
}

// ApplyConfig 保存并同步离散选项（切换效果 Tab、入场粒度、等待指示器）的最新流式配置并重播。
func (st *State) ApplyConfig(c *ui.Context, m locales.Messages, next markdown.StreamTextConfig, showWait, debounced bool) {
	if st == nil || st.cfgSig == nil {
		return
	}
	st.FlushPendingSave()
	norm := next.Normalized()
	st.cfgSig.Set(norm)
	st.pendingSave = false
	st.lastSavedCfg = norm
	st.hasSavedCfg = true
	if st.host.SaveConfig != nil {
		st.host.SaveConfig(norm)
	}
	if c == nil {
		return
	}
	if !debounced {
		st.StartReplay(c, m, showWait)
		return
	}
	st.scheduleDebouncedReplay(c, m, showWait)
}

// ResetAllEffects 恢复全部 5 种效果参数、粒度、速率与等待指示器到初始默认值，并递增重置代数使在途滑块手势立即失效。
func (st *State) ResetAllEffects(c *ui.Context, m locales.Messages) {
	if st == nil {
		return
	}
	st.pendingSave = false
	if st.host.ResetAll != nil {
		st.host.ResetAll()
	}
	def := markdown.DefaultStreamTextConfig()
	st.lastSavedCfg = def
	st.hasSavedCfg = true
	if st.cfgSig != nil {
		st.cfgSig.Set(def)
	}
	if st.resetGenSig != nil {
		st.resetGenSig.Set(st.resetGenSig.Peek() + 1)
	}
	if st.host.SaveConfig != nil && st.host.ResetAll == nil {
		st.host.SaveConfig(def)
	}
	st.StartReplay(c, m, true)
	if st.host.PushToast != nil {
		st.host.PushToast(ui.Toast{Title: m.SettingsStreamingResetAllToast(), Type: "info"})
	}
}

func hashStep(seed uint64, step int) uint64 {
	x := seed ^ uint64(step+1)*0x9e3779b97f4a7c15
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	return x ^ (x >> 31)
}
