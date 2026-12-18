// panel_preview_video_test.go 验证视频播放器时间格式化、音量/静音恢复、倍速循环、TabInspectSnapshot、错误回退、响应式渲染与音频控制条回同步。
package preview

import (
	"image"
	"image/color"
	"io"
	"math"
	"slices"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

type stubVideoDecoder struct {
	frames int
	idx    int
	step   time.Duration
	img    *image.RGBA
}

func newStubVideoDecoder(frames int, step time.Duration) *stubVideoDecoder {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 32, G: 64, B: 128, A: 255})
		}
	}
	return &stubVideoDecoder{frames: frames, step: step, img: img}
}

func (d *stubVideoDecoder) Duration() time.Duration {
	if d.frames <= 0 || d.step <= 0 {
		return 0
	}
	return time.Duration(d.frames) * d.step
}

func (d *stubVideoDecoder) Next() (ui.VideoFrame, error) {
	if d.idx >= d.frames {
		return ui.VideoFrame{}, io.EOF
	}
	d.idx++
	return ui.VideoFrame{Image: d.img, Duration: d.step}, nil
}

func (d *stubVideoDecoder) Rewind() error {
	d.idx = 0
	return nil
}

func (d *stubVideoDecoder) Seek(target time.Duration) (time.Duration, error) {
	if d.step <= 0 || d.frames <= 0 {
		d.idx = 0
		return 0, nil
	}
	i := int(target / d.step)
	if i < 0 {
		i = 0
	}
	if i >= d.frames {
		i = d.frames - 1
	}
	d.idx = i
	return time.Duration(i) * d.step, nil
}

func TestFormatVideoDuration(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{-3 * time.Second, "0:00"},
		{0, "0:00"},
		{9 * time.Second, "0:09"},
		{65 * time.Second, "1:05"},
		{10*time.Minute + 2*time.Second, "10:02"},
		{time.Hour + 5*time.Minute + 9*time.Second, "1:05:09"},
		{12*time.Hour + 34*time.Minute + 56*time.Second, "12:34:56"},
	}
	for _, tc := range cases {
		if got := formatVideoDuration(tc.in); got != tc.want {
			t.Fatalf("formatVideoDuration(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestVideoVolumeMuteRestoreAndLevel(t *testing.T) {
	reduced := false
	ctrl := newVideoPlayerCtrl(nil, "demo.mp4", func() bool { return reduced }, nil, nil)
	if ctrl.volumeSig.Peek() != defaultVideoVolume || ctrl.mutedSig.Peek() {
		t.Fatalf("默认音量应为 %.1f 且非静音，got vol=%.2f muted=%v", defaultVideoVolume, ctrl.volumeSig.Peek(), ctrl.mutedSig.Peek())
	}
	if lv := videoVolumeLevel(false, 0.8); lv != 2 {
		t.Fatalf("0.8 音量级别应为 2，got=%d", lv)
	}
	if lv := videoVolumeLevel(false, 0.25); lv != 1 {
		t.Fatalf("0.25 音量级别应为 1，got=%d", lv)
	}
	if lv := videoVolumeLevel(true, 0.8); lv != 0 {
		t.Fatalf("静音级别应为 0，got=%d", lv)
	}

	// 拖到 0 自动静音，取消静音恢复之前的非零音量（0.8）。
	ctrl.setVolume(0, false)
	if !ctrl.mutedSig.Peek() || ctrl.volumeSig.Peek() != 0 {
		t.Fatalf("拖到 0 应自动静音，got vol=%.2f muted=%v", ctrl.volumeSig.Peek(), ctrl.mutedSig.Peek())
	}
	ctrl.toggleMute(false)
	if ctrl.mutedSig.Peek() || math.Abs(ctrl.volumeSig.Peek()-defaultVideoVolume) > 1e-6 {
		t.Fatalf("取消静音应恢复 %.1f，got vol=%.2f muted=%v", defaultVideoVolume, ctrl.volumeSig.Peek(), ctrl.mutedSig.Peek())
	}

	// 当 lastNonZeroVol 为 0 时，取消静音应回退 restoreVideoVolume（0.5）。
	ctrl.lastNonZeroVol = 0
	ctrl.setVolume(0, true)
	ctrl.toggleMute(false)
	if ctrl.mutedSig.Peek() || math.Abs(ctrl.volumeSig.Peek()-restoreVideoVolume) > 1e-6 {
		t.Fatalf("lastNonZeroVol=0 时取消静音应恢复 %.1f，got vol=%.2f muted=%v", restoreVideoVolume, ctrl.volumeSig.Peek(), ctrl.mutedSig.Peek())
	}

	// 减弱动效下静音应弹出提示 HUD。
	reduced = true
	ctrl.toggleMute(false)
	if !ctrl.mutedSig.Peek() || !ctrl.hudVisibleSig.Peek() || ctrl.hudTextSig.Peek() != locales.PreviewVideoMutedReducedHint() {
		t.Fatalf("减弱动效静音应显示提示，got muted=%v vis=%v text=%q", ctrl.mutedSig.Peek(), ctrl.hudVisibleSig.Peek(), ctrl.hudTextSig.Peek())
	}
}

func TestVideoRateCycle(t *testing.T) {
	want := []float64{1.25, 1.5, 2, 0.5, 0.75, 1}
	cur := 1.0
	for _, w := range want {
		cur = nextVideoRate(cur)
		if math.Abs(cur-w) > 1e-6 {
			t.Fatalf("nextVideoRate 期望 %v，got %v", w, cur)
		}
	}
	if got := nextVideoRate(0); got != 1.25 {
		t.Fatalf("非法倍率 0 应从 1x 步进到 1.25x，got %v", got)
	}
	if got := formatVideoRate(1.0); got != "1x" {
		t.Fatalf("formatVideoRate(1.0) = %q, want 1x", got)
	}
	if got := formatVideoRate(0.75); got != "0.75x" {
		t.Fatalf("formatVideoRate(0.75) = %q, want 0.75x", got)
	}
}

func TestVideoTabInspectSnapshotAndClearMediaErr(t *testing.T) {
	vp, err := ui.NewVideoPlayer(newStubVideoDecoder(10, 100*time.Millisecond))
	if err != nil {
		t.Fatalf("NewVideoPlayer: %v", err)
	}
	vp.Pause()

	h := &Host{}
	st := &TabState{
		Path:        "clip.mp4",
		Mode:        ModeVideo,
		VideoPlayer: vp,
		MediaErr:    "decode failed",
	}
	h.setTabState(11, st)

	snap, ok := InspectTab(h, 11)
	if !ok || !snap.HasVideoPlayer {
		t.Fatalf("InspectTab 应报告 HasVideoPlayer=true，got ok=%v snap=%+v", ok, snap.HasVideoPlayer)
	}

	st.ClearMediaResources()
	if st.MediaErr != "" || st.VideoPlayer != nil {
		t.Fatalf("ClearMediaResources 应释放 VideoPlayer 并清零 MediaErr，got err=%q vp=%v", st.MediaErr, st.VideoPlayer)
	}
	snapAfter, ok := InspectTab(h, 11)
	if !ok || snapAfter.HasVideoPlayer {
		t.Fatalf("清理后 HasVideoPlayer 应为 false，got ok=%v has=%v", ok, snapAfter.HasVideoPlayer)
	}
}

func TestVideoNilPlayerErrorFallbackAndResponsiveRender(t *testing.T) {
	a := &state.App{CurrentID: "sess-video-test"}
	v := newView(a, &Host{})
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true

	// 1. 空播放器同步错误回退卡渲染：零 Untracked / StaticEffects。
	errState := &TabState{
		Path:     "broken.mp4",
		Mode:     ModeVideo,
		MediaErr: "unsupported codec",
	}
	ttErr := ui.NewTester(func() {
		theme.With(pal, func() {
			v.buildVideoPreviewPane(21, errState)
		})
	}, 480, 320)
	ttErr.Frame()
	if untracked := ttErr.Untracked(); len(untracked) > 0 {
		t.Fatalf("错误回退卡存在 Untracked 读取：%v", untracked)
	}
	if static := ttErr.StaticEffects(); len(static) > 0 {
		t.Fatalf("错误回退卡存在 StaticEffects：%v", static)
	}
	if owned := ttErr.OwnedWrites(); len(owned) > 0 {
		t.Fatalf("错误回退卡存在 OwnedWrites：%v", owned)
	}
	if !slices.Contains(ttErr.Texts(), "unsupported codec") {
		t.Fatalf("错误回退卡应展示具体错误摘要，got=%v", ttErr.Texts())
	}

	// 2. 真实 VideoPlayer 控制条渲染 + 窄屏切换：零 Untracked / StaticEffects。
	vp, err := ui.NewVideoPlayer(newStubVideoDecoder(20, 500*time.Millisecond))
	if err != nil {
		t.Fatalf("NewVideoPlayer: %v", err)
	}
	vp.Pause()
	vp.SetVolume(defaultVideoVolume)
	t.Cleanup(vp.Close)

	st := &TabState{
		Path:        "sample.mp4",
		Mode:        ModeVideo,
		VideoPlayer: vp,
	}
	mounted := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Show(mounted.Get, func() {
				v.buildVideoPreviewPane(22, st)
			})
		})
	}, 520, 320)
	tt.Frame()
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("视频播放器宽屏存在 Untracked 读取：%v", untracked)
	}
	if static := tt.StaticEffects(); len(static) > 0 {
		t.Fatalf("视频播放器宽屏存在 StaticEffects：%v", static)
	}
	if owned := tt.OwnedWrites(); len(owned) > 0 {
		t.Fatalf("视频播放器宽屏存在 OwnedWrites：%v", owned)
	}

	// 窄屏（< 380px）切换同样应保持零 Untracked / StaticEffects / OwnedWrites。
	tt.Resize(340, 240)
	tt.Frame()
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("视频播放器窄屏存在 Untracked 读取：%v", untracked)
	}
	if static := tt.StaticEffects(); len(static) > 0 {
		t.Fatalf("视频播放器窄屏存在 StaticEffects：%v", static)
	}

	// 点击播放、切换全屏、再退出全屏。
	if err := tt.Click(locales.PreviewMediaPlay()); err != nil {
		t.Fatalf("点击播放按钮失败：%v", err)
	}
	tt.Frame()
	if !vp.Playing() {
		t.Fatalf("点击播放按钮后 VideoPlayer 应进入播放态")
	}
	if err := tt.Click(locales.PreviewVideoFullscreen()); err != nil {
		t.Fatalf("点击全屏按钮失败：%v", err)
	}
	tt.Frame()
	if _, ok := tt.Find(locales.PreviewVideoExitFullscreen()); !ok {
		t.Fatalf("进入全屏后应显示退出全屏按钮")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if _, ok := tt.Find(locales.PreviewVideoExitFullscreen()); ok {
		t.Fatalf("按 Escape 后应退出全屏浮层")
	}

	// 卸载应自动暂停。
	vp.Play()
	mounted.Set(false)
	tt.Frame()
	if vp.Playing() {
		t.Fatalf("视频预览卸载后 VideoPlayer 必须暂停")
	}

	// ResetPopoutState 与 openPreviewExternally 均须暂停视频。
	h := &Host{}
	h.setTabState(22, st)
	vp.Play()
	ResetPopoutState(h, 22, nil)
	if vp.Playing() {
		t.Fatalf("ResetPopoutState 必须暂停 VideoPlayer")
	}
	a.Host.OpenPathFn = func(string) error { return nil }
	a.Host.RevealPathFn = func(string) {}
	vp.Play()
	v.openPreviewExternally(st)
	if vp.Playing() {
		t.Fatalf("openPreviewExternally 必须暂停 VideoPlayer")
	}
}

func TestVideoScrubberZeroDurationAndMediaControlBarResync(t *testing.T) {
	vp, err := ui.NewVideoPlayer(newStubVideoDecoder(10, 0))
	if err != nil {
		t.Fatalf("NewVideoPlayer: %v", err)
	}
	vp.Pause()
	t.Cleanup(vp.Close)

	ctrl := newVideoPlayerCtrl(vp, "live.mp4", func() bool { return true }, nil, nil)
	if ctrl.displayFraction() != 0 {
		t.Fatalf("dur <= 0 时进度比例必须恒为 0，got=%v", ctrl.displayFraction())
	}
	ctrl.seekTo(5*time.Second, false)
	if ctrl.displayPosSig.Peek() != 0 {
		t.Fatalf("dur <= 0 时 seekTo 不应推进进度，got=%v", ctrl.displayPosSig.Peek())
	}
	if got := clampMediaSeekSeconds(10*time.Second, 0); got != 0 {
		t.Fatalf("clampMediaSeekSeconds(10s, 0) = %v, want 0", got)
	}
	if got := clampMediaSeekSeconds(15*time.Second, 10*time.Second); got != 10 {
		t.Fatalf("clampMediaSeekSeconds(15s, 10s) = %v, want 10", got)
	}

	// buildMediaControlBar 渲染与 dur <= 0 禁用态 + 位置变更回同步。
	a := &state.App{CurrentID: "sess-media-bar"}
	v := newView(a, &Host{})
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	posSig := ui.NewSignal(0 * time.Second)
	durSig := ui.NewSignal(0 * time.Second)
	seekCalls := 0
	var lastSeek time.Duration
	acceptSeek := true
	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			v.buildMediaControlBar("test-bar", mediaControlSpec{
				playing:  func() bool { return false },
				pos:      posSig.Get,
				dur:      durSig.Get,
				muted:    func() bool { return false },
				loop:     func() bool { return false },
				rate:     func() float64 { return 1 },
				onToggle: func() {},
				onSeek: func(d time.Duration) {
					seekCalls++
					lastSeek = d
					if acceptSeek {
						posSig.Set(d)
					}
				},
				onMute: func() {},
				onLoop: func() {},
				onRate: func(float64) {},
			})
		})
	}, 420, 80)
	tt.Frame()
	if untracked := tt.Untracked(); len(untracked) > 0 {
		t.Fatalf("buildMediaControlBar 存在 Untracked 读取：%v", untracked)
	}
	if static := tt.StaticEffects(); len(static) > 0 {
		t.Fatalf("buildMediaControlBar 存在 StaticEffects：%v", static)
	}

	// dur <= 0 时滑块应禁用，点击不应触发 onSeek。
	sliderRect, ok := tt.Find(locales.MediaSeekSliderLabel())
	if !ok {
		t.Fatalf("未找到音频进度条滑块")
	}
	tt.ClickAt(sliderRect.Center())
	tt.Frame()
	if seekCalls != 0 {
		t.Fatalf("dur <= 0 时点击进度条不应触发 onSeek，got=%d", seekCalls)
	}

	// 设置有效时长并点击中点应提交 seek；当后端拒绝更新位置时，松手后应回同步到真实 posSig。
	durSig.Set(30 * time.Second)
	posSig.Set(6 * time.Second)
	tt.Frame()
	tt.Frame()
	sliderRect, _ = tt.Find(locales.MediaSeekSliderLabel())
	tt.ClickAt(sliderRect.Center())
	tt.Frame()
	if seekCalls != 1 || lastSeek < 12*time.Second || lastSeek > 18*time.Second {
		t.Fatalf("dur=30s 点击中点应 seek 到约 15s，got calls=%d last=%v", seekCalls, lastSeek)
	}
	if !slices.Contains(tt.Texts(), "00:30") {
		t.Fatalf("音频控制条应展示总时长 00:30，got=%v", tt.Texts())
	}

	// 若后端忽略本次 seek，松手后的异步回同步必须回到真实位置，而不是卡在拖动值。
	acceptSeek = false
	posSig.Set(9 * time.Second)
	tt.Frame()
	tt.ClickAt(ui.Point{X: sliderRect.X + sliderRect.W*0.8, Y: sliderRect.Y + sliderRect.H/2})
	tt.Frame()
	tt.Frame()
	if !slices.Contains(tt.Texts(), "00:09") {
		t.Fatalf("松手后应回同步到真实位置 00:09，got=%v", tt.Texts())
	}
}

func TestVideoControllerShortcutsAndTimers(t *testing.T) {
	vp, err := ui.NewVideoPlayer(newStubVideoDecoder(100, 100*time.Millisecond))
	if err != nil {
		t.Fatalf("NewVideoPlayer: %v", err)
	}
	vp.Pause()
	vp.SetVolume(0.5)
	t.Cleanup(vp.Close)

	var ctrl *videoPlayerCtrl
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			ctrl = newVideoPlayerCtrl(vp, "movie.mp4", func() bool { return false }, nil, nil)
			ctrl.bind(ui.Current())
			ui.OnCleanup(ctrl.dispose)
		})
	}, 400, 240)
	tt.Frame()

	// 修饰键组合不得劫持。
	if ctrl.handleKey(ui.KeyEvent{Key: ui.KeyF, Mods: ui.Cmd}, true) {
		t.Fatalf("带修饰键的 Cmd+F 不应被视频播放器消费")
	}

	// K / Space 切换播放与暂停，2s 后进入 idle；悬停控制条时顺延不隐藏。
	if !ctrl.handleKey(ui.KeyEvent{Key: ui.KeyK}, false) || !vp.Playing() {
		t.Fatalf("按 K 应开始播放")
	}
	ctrl.hoverCtrlSig.Set(true)
	tt.Advance(2100 * time.Millisecond)
	if ctrl.idleSig.Peek() {
		t.Fatalf("悬停控制条期间不应进入 idle")
	}
	ctrl.hoverCtrlSig.Set(false)
	tt.Advance(2100 * time.Millisecond)
	if !ctrl.idleSig.Peek() {
		t.Fatalf("离开控制条并静止 2s 后应进入 idle")
	}

	// 右键快进 5s 唤醒并弹 HUD，700ms 后隐藏。
	ctrl.handleKey(ui.KeyEvent{Key: ui.KeyRight}, false)
	if ctrl.idleSig.Peek() || !ctrl.hudVisibleSig.Peek() || ctrl.hudTextSig.Peek() != locales.PreviewVideoSeekForward() {
		t.Fatalf("按 Right 应唤醒并显示快进 HUD，got idle=%v vis=%v text=%q", ctrl.idleSig.Peek(), ctrl.hudVisibleSig.Peek(), ctrl.hudTextSig.Peek())
	}
	tt.Advance(800 * time.Millisecond)
	if ctrl.hudVisibleSig.Peek() {
		t.Fatalf("HUD 应在 700ms 后自动隐藏")
	}

	// 倍速与循环同步到 VideoPlayer 与信号。
	ctrl.cycleRate()
	if vp.Rate() != 1.25 || ctrl.rateSig.Peek() != 1.25 {
		t.Fatalf("cycleRate 应同步 1.25x，got vp=%v sig=%v", vp.Rate(), ctrl.rateSig.Peek())
	}
	ctrl.toggleLoop()
	if !vp.Loop() || !ctrl.loopSig.Peek() {
		t.Fatalf("toggleLoop 应同步 true，got vp=%v sig=%v", vp.Loop(), ctrl.loopSig.Peek())
	}

	// F 进入全屏，Escape 在 allowEscape=true 时退出。
	ctrl.handleKey(ui.KeyEvent{Key: ui.KeyF}, false)
	if !ctrl.fullscreenSig.Peek() {
		t.Fatalf("按 F 应进入全屏")
	}
	if ctrl.handleKey(ui.KeyEvent{Key: ui.KeyEscape}, false) {
		t.Fatalf("非全屏层 allowEscape=false 不应消费 Escape")
	}
	if !ctrl.handleKey(ui.KeyEvent{Key: ui.KeyEscape}, true) || ctrl.fullscreenSig.Peek() {
		t.Fatalf("全屏层按 Escape 应退出全屏")
	}

	// Space 暂停并清理 idle。
	ctrl.handleKey(ui.KeyEvent{Key: ui.KeySpace}, false)
	if vp.Playing() || ctrl.idleSig.Peek() {
		t.Fatalf("按 Space 应暂停并取消 idle，got playing=%v idle=%v", vp.Playing(), ctrl.idleSig.Peek())
	}
}

func TestVideoFlightGeometryAndChromeAlpha(t *testing.T) {
	// 16:9 落 520x720 内联容器（起点 x=760, y=40）
	box := ui.Rect{X: 760, Y: 40, W: 520, H: 720}
	orig := computeVideoContentRect(box, 640, 360)
	if math.Abs(float64(orig.W-520)) > 0.01 || math.Abs(float64(orig.H-292.5)) > 0.01 || math.Abs(float64(orig.X-760)) > 0.01 || math.Abs(float64(orig.Y-253.75)) > 0.01 {
		t.Fatalf("16:9 内联矩形偏差：got=%+v", orig)
	}
	// 竖屏 9:16 落 1280x720
	vert := computeVideoContentRect(ui.Rect{W: 1280, H: 720}, 900, 1600)
	if math.Abs(float64(vert.H-720)) > 0.01 || math.Abs(float64(vert.W-405)) > 0.01 {
		t.Fatalf("9:16 居中矩形偏差：got=%+v", vert)
	}
	// nat=0 兜底返回原容器
	if fb := computeVideoContentRect(box, 0, 0); fb != box {
		t.Fatalf("nat=0 应返回原容器，got=%+v", fb)
	}

	// t=0 与内联画面精确重合，t=1 精确落定 target
	target := computeVideoContentRect(ui.Rect{W: 1280, H: 760}, 640, 360)
	tr0, op0 := computeVideoFlightPose(videoFlightOrigin{rect: orig, valid: true}, target, 0)
	gotW0, gotH0 := target.W*tr0.Scale, target.H*tr0.Scale
	gotCX0, gotCY0 := target.X+target.W/2+tr0.X, target.Y+target.H/2+tr0.Y
	wantCX0, wantCY0 := orig.X+orig.W/2, orig.Y+orig.H/2
	if op0 != 1 || math.Abs(float64(gotW0-orig.W)) > 0.01 || math.Abs(float64(gotH0-orig.H)) > 0.01 || math.Abs(float64(gotCX0-wantCX0)) > 0.01 || math.Abs(float64(gotCY0-wantCY0)) > 0.01 {
		t.Fatalf("t=0 姿态未与内联重合：tr=%+v got=(cx=%.2f cy=%.2f %.2fx%.2f) want=(cx=%.2f cy=%.2f %.2fx%.2f)", tr0, gotCX0, gotCY0, gotW0, gotH0, wantCX0, wantCY0, orig.W, orig.H)
	}
	tr1, op1 := computeVideoFlightPose(videoFlightOrigin{rect: orig, valid: true}, target, 1)
	if op1 != 1 || math.Abs(float64(tr1.X)) > 0.01 || math.Abs(float64(tr1.Y)) > 0.01 || math.Abs(float64(tr1.Scale-1)) > 0.01 {
		t.Fatalf("t=1 姿态未落定 target：tr=%+v op=%.2f", tr1, op1)
	}
	// origin 无效降级 0.92 -> 1.0 微缩淡入
	trFb, opFb := computeVideoFlightPose(videoFlightOrigin{}, target, 0)
	if math.Abs(float64(trFb.Scale-videoFlightFallbackScale)) > 0.01 || opFb != 0 {
		t.Fatalf("origin 无效降级异常：tr=%+v op=%.2f", trFb, opFb)
	}
	// 控件错峰与阴影钟形
	if a, _ := videoFlightChromeAlpha(0.65, true); a != 0 {
		t.Fatalf("放大 t=0.65 控件应仍透明（留出内联栏淡出空白），got=%.2f", a)
	}
	if a, _ := videoFlightChromeAlpha(0.5, false); a != 0 {
		t.Fatalf("缩小 t=0.5 控件应已淡隐，got=%.2f", a)
	}
	if videoFlightShadowAlpha(true, 0) != 0 || videoFlightShadowAlpha(true, 1) != 0 || videoFlightShadowAlpha(false, 0.5) != 0 || math.Abs(float64(videoFlightShadowAlpha(true, 0.5)-1)) > 0.01 {
		t.Fatalf("阴影钟形曲线异常")
	}
}

func TestVideoFullscreenFlightInterruptAndLayerOrder(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 640, 360))
	dec := &stubVideoDecoder{frames: 40, step: 100 * time.Millisecond, img: img}
	vp, err := ui.NewVideoPlayer(dec)
	if err != nil {
		t.Fatalf("NewVideoPlayer: %v", err)
	}
	vp.Pause()
	t.Cleanup(vp.Close)

	a := &state.App{CurrentID: "sess-fs-flight"}
	v := newView(a, &Host{})
	st := &TabState{Path: "clip.mp4", Mode: ModeVideo, VideoPlayer: vp}
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = false
	bgClicks := 0

	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Box().Style(s.Width(760), s.Height(s.Fill), s.Background(s.RGB(245, 245, 247))).Children(func() {
					ui.Box().Key("bg-btn").Label("底层测试按钮").Style(s.Width(120), s.Height(40), s.Margin(24)).OnClick(func() {
						bgClicks++
					})
				})
				ui.Column().Style(s.Width(520), s.Height(s.Fill)).Children(func() {
					ui.Box().Style(s.Height(40), s.Width(s.Fill), s.Background(s.RGB(255, 255, 255)))
					v.buildVideoPreviewPane(31, st)
				})
			})
		})
	}, 1280, 760)
	defer tt.Close()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	stepFrames := func(n int, dt time.Duration) {
		for range n {
			tt.Advance(dt)
			tt.Frame()
		}
	}

	// 1. 点击全屏 -> 推进 160ms（放大途中）-> Esc 半途折返
	if err := tt.Click(locales.PreviewVideoFullscreen()); err != nil {
		t.Fatalf("点击全屏失败：%v", err)
	}
	stepFrames(10, 16*time.Millisecond)
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	stepFrames(3, 16*time.Millisecond)

	// 退出途中模态锁必须已解除，底层按钮可直接点击命中
	if err := tt.Click("底层测试按钮"); err != nil || bgClicks != 1 {
		t.Fatalf("退出飞回途中模态锁未解除：err=%v bgClicks=%d", err, bgClicks)
	}
	stepFrames(25, 16*time.Millisecond)
	if _, ok := tt.Find(locales.PreviewVideoExitFullscreen()); ok {
		t.Fatalf("退出飞回落定后全屏浮层应已卸载")
	}

	// 2. 再次进入全屏 -> 稳态 -> 点击退出全屏 -> 100ms 途中再按 F 半途折返 -> 稳态 -> 再次点击退出全屏验证层序未倒挂
	if err := tt.Click(locales.PreviewVideoFullscreen()); err != nil {
		t.Fatalf("二次点击全屏失败：%v", err)
	}
	stepFrames(26, 16*time.Millisecond)
	if err := tt.Click(locales.PreviewVideoExitFullscreen()); err != nil {
		t.Fatalf("稳态点击退出全屏失败：%v", err)
	}
	stepFrames(6, 16*time.Millisecond)
	tt.Key(0, ui.KeyF)
	stepFrames(24, 16*time.Millisecond)
	if err := tt.Click(locales.PreviewVideoExitFullscreen()); err != nil {
		t.Fatalf("半途折返后点击退出全屏被遮挡失败：%v", err)
	}
	stepFrames(30, 16*time.Millisecond)
	if _, ok := tt.Find(locales.PreviewVideoExitFullscreen()); ok {
		t.Fatalf("最终退出后全屏浮层应已卸载")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("全屏 FLIP 全程存在 Untracked：%v", u)
	}
	if o := tt.OwnedWrites(); len(o) > 0 {
		t.Fatalf("全屏 FLIP 全程存在 OwnedWrites：%v", o)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("全屏 FLIP 全程存在 StaticEffects：%v", se)
	}
}
