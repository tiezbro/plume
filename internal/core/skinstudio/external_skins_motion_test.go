// external_skins_motion_test.go 使用两个独立主题插件夹具验证皮肤动效声明的透传、去重、深拷贝隔离与卸载撤回。
package skinstudio

import (
	"path/filepath"
	"testing"

	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestStoreExternalSkinsMotionTwoPluginsLifecycle(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(filepath.Join(dir, "skins.json"), nil)

	speedFast := 115
	paperManifest, err := uischema.DecodeSkinManifest([]byte(`{
		"id": "default",
		"name": "Paper Minimal",
		"light": {"accent": "#2563EB"},
		"dark": {"accent": "#60A5FA"},
		"motion": {"preset": "clear", "speedPercent": 115, "surfaceRhythm": "quick"}
	}`))
	if err != nil {
		t.Fatalf("decode paper manifest: %v", err)
	}
	focusManifest, err := uischema.DecodeSkinManifest([]byte(`{
		"id": "default",
		"name": "Velvet Focus",
		"dark": {"accent": "#7C3AED"},
		"motion": {"preset": "focus", "speedPercent": 95, "surfaceRhythm": "soft"}
	}`))
	if err != nil {
		t.Fatalf("decode focus manifest: %v", err)
	}

	paperSkins, err := ConvertPluginSkinManifest("vendor.paper", paperManifest)
	if err != nil || len(paperSkins) != 2 {
		t.Fatalf("convert paper skins: len=%d err=%v", len(paperSkins), err)
	}
	focusSkins, err := ConvertPluginSkinManifest("vendor.focus", focusManifest)
	if err != nil || len(focusSkins) != 1 {
		t.Fatalf("convert focus skins: len=%d err=%v", len(focusSkins), err)
	}

	st.SetExternalSkins("vendor.paper", paperSkins)
	st.SetExternalSkins("vendor.focus", focusSkins)

	view, err := st.View()
	if err != nil {
		t.Fatalf("View failed: %v", err)
	}
	presets := view.ExternalMotionPresets()
	if len(presets) != 2 {
		t.Fatalf("双插件同名 skinID 应隔离并合并明暗变体为 2 条预设，got=%+v", presets)
	}
	pPaper, ok := view.FindExternalMotionPreset("vendor.paper", "default")
	if !ok || pPaper.SkinName != "Paper Minimal" || pPaper.Motion.Preset != "clear" || pPaper.Motion.SpeedPercent != speedFast {
		t.Fatalf("vendor.paper 预设不符: ok=%v got=%+v", ok, pPaper)
	}
	pFocus, ok := view.FindExternalMotionPreset("vendor.focus", "default")
	if !ok || pFocus.SkinName != "Velvet Focus" || pFocus.Motion.Preset != "focus" || pFocus.Motion.SurfaceRhythm != "soft" {
		t.Fatalf("vendor.focus 预设不符: ok=%v got=%+v", ok, pFocus)
	}

	// 验证深拷贝隔离：外部修改返回结构体不得污染 Store 内部快照。
	pPaper.Motion.SpeedPercent = 85
	recheckView, _ := st.View()
	recheck, _ := recheckView.FindExternalMotionPreset("vendor.paper", "default")
	if recheck.Motion.SpeedPercent != speedFast {
		t.Fatalf("深拷贝隔离失效，Store 内部值被外部篡改: got=%d", recheck.Motion.SpeedPercent)
	}

	// 卸载 vendor.paper 后，其动效建议立即消失，vendor.focus 不受影响。
	st.SetExternalSkins("vendor.paper", nil)
	after, err := st.View()
	if err != nil {
		t.Fatalf("View after remove failed: %v", err)
	}
	if _, exists := after.FindExternalMotionPreset("vendor.paper", "default"); exists {
		t.Fatalf("卸载插件后动效建议未撤回")
	}
	if _, exists := after.FindExternalMotionPreset("vendor.focus", "default"); !exists {
		t.Fatalf("卸载一个插件不应影响其他插件动效建议")
	}
}
