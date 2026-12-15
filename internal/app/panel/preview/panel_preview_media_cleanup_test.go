// panel_preview_media_cleanup_test.go 验证音频预览视图卸载（ui.OnCleanup）自动暂停播放。
package preview

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/ui/tokens/theme"
)

func writePreviewTestWAV(t *testing.T) string {
	t.Helper()
	const sampleRate, numSamples = 8000, 16000
	const dataSize = numSamples * 2
	buf := make([]byte, 44+dataSize)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], 1)
	binary.LittleEndian.PutUint32(buf[24:28], sampleRate)
	binary.LittleEndian.PutUint32(buf[28:32], sampleRate*2)
	binary.LittleEndian.PutUint16(buf[32:34], 2)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataSize))
	p := filepath.Join(t.TempDir(), "cleanup_audio.wav")
	if err := os.WriteFile(p, buf, 0o600); err != nil {
		t.Fatalf("write wav: %v", err)
	}
	return p
}

func TestAudioPreviewUnmountPausesPlayback(t *testing.T) {
	wavPath := writePreviewTestWAV(t)
	ap, af, err := openAudioPreview(wavPath)
	if err != nil {
		t.Skipf("音频设备不可用，跳过：%v", err)
	}
	t.Cleanup(func() {
		ap.Close()
		_ = af.Close()
	})
	ap.SetVolume(0)

	a := &state.App{CurrentID: "sess-prev-cleanup"}
	st := &TabState{
		Path:        wavPath,
		Mode:        ModeAudio,
		AudioPlayer: ap,
		SizeBytes:   32044,
	}
	v := newView(a, &Host{})

	mounted := ui.NewSignal(true)
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Show(mounted.Get, func() {
				v.buildAudioPreviewPane(7, st)
			})
		})
	}, 420, 320)
	tt.Frame()

	ap.Play()
	if !ap.Playing() {
		t.Skip("无头音频后端未进入 Playing 状态，跳过")
	}
	// 卸载音频预览视图：ui.OnCleanup 必须自动调用 ap.Pause()。
	mounted.Set(false)
	tt.Frame()
	if ap.Playing() {
		t.Fatalf("音频预览视图卸载后 AudioPlayer 必须立即暂停")
	}

	// 面板叶子隐藏（Leaf.SetVisible(false)）：同样必须立即暂停音频。
	h := &Host{}
	h.setTabState(7, st)
	leaf := NewLeaf(a, h)
	ap.Play()
	leaf.SetVisible(7, false)
	if ap.Playing() {
		t.Fatalf("preview Leaf.SetVisible(false) 必须立即暂停 AudioPlayer")
	}
}
