package pluginapi

import (
	"errors"
	"testing"
)

func TestV25AppearanceCapabilitiesAndNativeSlots(t *testing.T) {
	if !ValidCapability(CapAppearanceRead) || !ValidCapability(CapAppearanceWrite) {
		t.Fatal("appearance capabilities must be valid")
	}
	if !ValidUISlotKind(UISlotSidebarFooter) || !ValidUISlotKind(UISlotModal) {
		t.Fatal("sidebar_footer_item and modal slots must be valid")
	}
	if IsMountableViewSlot(UISlotSidebarFooter) || IsMountableViewSlot(UISlotModal) {
		t.Fatal("sidebar_footer_item and modal must not be classified as HTML mountable view slots")
	}

	validJSON := `{
		"manifestVersion": 2,
		"id": "com.plumeai.skin-studio",
		"version": "1.0.0",
		"displayName": "Skin Studio",
		"api": {"major": 2, "minMinor": 5, "maxMinor": 5},
		"runtime": "native-bin",
		"artifacts": {
			"darwin-arm64": {"path": "bin/darwin-arm64/plugin", "sha256": "` + validSHA + `"}
		},
		"capabilities": [
			{"name": "appearance.read"},
			{"name": "appearance.write"},
			{"name": "ui.publish"},
			{"name": "ui.host_action"}
		],
		"uiSlots": [
			{"kind": "sidebar_footer_item", "id": "skin-quick", "title": "Skin Studio", "icon": "palette", "modalSlotId": "skin-modal", "order": 10},
			{"kind": "modal", "id": "skin-modal", "title": "Skin Studio", "icon": "palette"}
		]
	}`
	m, err := ParseManifest([]byte(validJSON))
	if err != nil {
		t.Fatalf("ParseManifest valid v2.5 failed: %v", err)
	}
	if len(m.UISlots) != 2 || m.UISlots[0].ModalSlotID != "skin-modal" {
		t.Fatalf("unexpected parsed uiSlots: %+v", m.UISlots)
	}

	// 拒绝为 sidebar_footer_item 或 modal 声明 HTML entry。
	badEntryCases := []string{
		`{
			"manifestVersion": 2, "id": "com.example.badfooter", "version": "1.0.0", "displayName": "Bad",
			"api": {"major": 2, "minMinor": 5, "maxMinor": 5}, "runtime": "native-bin",
			"artifacts": {"darwin-arm64": {"path": "bin/darwin-arm64/plugin", "sha256": "` + validSHA + `"}},
			"uiAssets": [{"path": "ui/index.html", "sha256": "` + validSHA + `"}],
			"uiSlots": [{"kind": "sidebar_footer_item", "id": "f", "entry": "ui/index.html"}]
		}`,
		`{
			"manifestVersion": 2, "id": "com.example.badmodal", "version": "1.0.0", "displayName": "Bad",
			"api": {"major": 2, "minMinor": 5, "maxMinor": 5}, "runtime": "native-bin",
			"artifacts": {"darwin-arm64": {"path": "bin/darwin-arm64/plugin", "sha256": "` + validSHA + `"}},
			"uiAssets": [{"path": "ui/index.html", "sha256": "` + validSHA + `"}],
			"uiSlots": [{"kind": "modal", "id": "m", "entry": "ui/index.html"}]
		}`,
		`{
			"manifestVersion": 2, "id": "com.example.missingmodal", "version": "1.0.0", "displayName": "Bad",
			"api": {"major": 2, "minMinor": 5, "maxMinor": 5}, "runtime": "native-bin",
			"artifacts": {"darwin-arm64": {"path": "bin/darwin-arm64/plugin", "sha256": "` + validSHA + `"}},
			"uiSlots": [{"kind": "sidebar_footer_item", "id": "f", "modalSlotId": "no-such-modal"}]
		}`,
		`{
			"manifestVersion": 2, "id": "com.example.wrongslotmodalid", "version": "1.0.0", "displayName": "Bad",
			"api": {"major": 2, "minMinor": 5, "maxMinor": 5}, "runtime": "native-bin",
			"artifacts": {"darwin-arm64": {"path": "bin/darwin-arm64/plugin", "sha256": "` + validSHA + `"}},
			"uiSlots": [{"kind": "modal", "id": "m", "modalSlotId": "m"}]
		}`,
	}
	for i, raw := range badEntryCases {
		_, err := ParseManifest([]byte(raw))
		var perr *Error
		if !errors.As(err, &perr) || perr.Code != CodeInvalidManifest {
			t.Fatalf("case %d: expected CodeInvalidManifest, got %v", i, err)
		}
	}
}
