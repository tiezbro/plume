// preview_media_pause_regression_test.go 回归验证：
// PanelPreview 音频正在播放时，折叠右侧面板（closePanel）或切换到其他面板标签（Select）必须立即通过 Leaf.SetVisible(false) 暂停播放，绝不后台继续出声。
package frame

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/audio"

	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
)

func writeTestSilentWAV(t *testing.T) string {
	t.Helper()
	const (
		sampleRate = 8000
		numSamples = sampleRate * 2 // 2 秒静音 PCM，确保测试期间不会自然播完
		dataSize   = numSamples * 2
	)
	buf := make([]byte, 44+dataSize)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(buf[22:24], 1) // mono
	binary.LittleEndian.PutUint32(buf[24:28], sampleRate)
	binary.LittleEndian.PutUint32(buf[28:32], sampleRate*2)
	binary.LittleEndian.PutUint16(buf[32:34], 2)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataSize))
	p := filepath.Join(t.TempDir(), "test_audio.wav")
	if err := os.WriteFile(p, buf, 0o600); err != nil {
		t.Fatalf("write wav: %v", err)
	}
	return p
}

type testAudioPreviewLeaf struct {
	players map[int]*audio.Player
}

func (l *testAudioPreviewLeaf) Restore(_ statewf.PanelTabRef, _ int, _ json.RawMessage) error {
	return nil
}
func (l *testAudioPreviewLeaf) Snapshot(_ int) (statewf.PanelLeafSnapshot, bool) {
	return statewf.PanelLeafSnapshot{}, false
}
func (l *testAudioPreviewLeaf) SetVisible(tabID int, visible bool) {
	if !visible {
		if ap := l.players[tabID]; ap != nil {
			ap.Pause()
		}
	}
}
func (l *testAudioPreviewLeaf) Dispose(tabID int) {
	if ap := l.players[tabID]; ap != nil {
		ap.Pause()
		delete(l.players, tabID)
	}
}

func TestPanelPreviewAudioPausesOnClosePanelAndSwitchTab(t *testing.T) {
	wavPath := writeTestSilentWAV(t)
	f, err := os.Open(wavPath)
	if err != nil {
		t.Fatalf("open wav: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	ap, err := audio.OpenStream(f)
	if err != nil {
		t.Skipf("音频输出设备在当前无头环境不可用，跳过真实播放器校验：%v", err)
	}
	t.Cleanup(ap.Close)
	ap.SetVolume(0)

	a := &state.App{CurrentID: "sess-audio-pause"}
	ctrl := NewController(a, &Host{})
	leaf := &testAudioPreviewLeaf{players: map[int]*audio.Player{}}
	ctrl.RegisterLeaf(state.PanelPreview, leaf)

	prevRef, ok := ctrl.Open(OpenRequest{Kind: state.PanelPreview, Key: "preview:" + wavPath, OpenPanel: true})
	if !ok {
		t.Fatal("打开预览标签失败")
	}
	leaf.players[prevRef.ID] = ap
	filesRef, ok := ctrl.Open(OpenRequest{Kind: state.PanelFiles, OpenPanel: true})
	if !ok {
		t.Fatal("打开文件标签失败")
	}
	ctrl.Select(prevRef.ID)

	// 1. 播放中切换去其他面板标签（Select）：必须立即暂停。
	ap.Play()
	if !ap.Playing() {
		t.Skip("无头音频后端未进入 Playing 状态，跳过")
	}
	ctrl.Select(filesRef.ID)
	if ap.Playing() {
		t.Fatalf("从音频预览切去其他面板标签后 AudioPlayer 必须立即暂停，禁止后台继续出声")
	}

	// 2. 切回音频预览继续播放，随后折叠右侧面板（closePanel）：必须立即暂停。
	ctrl.Select(prevRef.ID)
	ap.Play()
	ctrl.closePanel()
	if ap.Playing() {
		t.Fatalf("折叠右侧面板（closePanel）后 AudioPlayer 必须立即暂停，禁止后台继续出声")
	}
}
