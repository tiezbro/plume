// preferences_panel_upgrade_test.go 验证老版本面板会话持久化向单轨 ActiveKey/RestoreBlob 的无损升级、字段剥离与幂等性。
package prefs

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

var legacyFlatPanelTabKeys = []string{
	"filePath",
	"dir",
	"customTitle",
	"requestId",
	"turnKey",
	"singleFile",
	"scrollY",
	"showSource",
	"wrap",
}

func assertDiskPanelSessionsClean(t *testing.T, raw []byte) {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("回写后 preferences.json 无效: %v", err)
	}
	sessions, ok := doc["panelSessions"].(map[string]any)
	if !ok {
		t.Fatalf("回写后缺少 panelSessions 字段: %s", string(raw))
	}
	for sid, rawSess := range sessions {
		sessMap, ok := rawSess.(map[string]any)
		if !ok {
			t.Fatalf("panelSessions[%q] 结构异常: %#v", sid, rawSess)
		}
		if _, hasIdx := sessMap["activeIdx"]; hasIdx {
			t.Fatalf("panelSessions[%q] 不应残留 activeIdx: %s", sid, string(raw))
		}
		rawTabs, exists := sessMap["tabs"]
		if !exists {
			continue
		}
		tabs, ok := rawTabs.([]any)
		if !ok {
			t.Fatalf("panelSessions[%q].tabs 结构异常: %#v", sid, rawTabs)
		}
		for i, rawTab := range tabs {
			tabMap, ok := rawTab.(map[string]any)
			if !ok {
				t.Fatalf("panelSessions[%q].tabs[%d] 结构异常: %#v", sid, i, rawTab)
			}
			for _, flatKey := range legacyFlatPanelTabKeys {
				if _, leaked := tabMap[flatKey]; leaked {
					t.Fatalf("panelSessions[%q].tabs[%d] 不应残留旧扁平字段 %q: %s",
						sid, i, flatKey, string(raw))
				}
			}
		}
	}
}

func TestLoadPreferencesUpgradesAllLegacyPanelTabsToSingleTrackIdempotently(t *testing.T) {
	dir := t.TempDir()
	oldJSON := `{
  "theme": "dark",
  "panelSessions": {
    "s-full": {
      "open": true,
      "width": 520,
      "activeIdx": 3,
      "tabs": [
        {"kind": "files", "dir": "/repo/app"},
        {"kind": "git", "dir": "/repo/app"},
        {"kind": "terminal", "dir": "/repo/app", "customTitle": "Server"},
        {"kind": "terminal", "dir": "/repo/worker"},
        {"kind": "terminal"},
        {"kind": "preview", "filePath": "/repo/README.md", "scrollY": 124.5, "showSource": true, "wrap": false},
        {"kind": "preview", "filePath": "/repo/README.md"},
        {"kind": "preview", "showSource": true},
        {"kind": "preview", "wrap": true},
        {"kind": "plan", "title": "发布计划", "filePath": "/repo/PLAN.md", "requestId": "req-42", "showSource": true},
        {"kind": "review", "dir": "/repo/app", "title": "代码审查", "turnKey": "turn-7", "singleFile": "main.go"},
        {"kind": "tasks"},
        {"kind": "trace"},
        {"kind": "skinstudio"},
        {"kind": "side-chat", "title": "侧边聊天"},
        {"kind": "subagents", "title": "子智能体"},
        {"kind": "ext:demo:board", "title": "主看板"},
        {"kind": "ext:demo:board", "title": "副看板"}
      ]
    },
    "s-omitted-zero": {
      "open": true,
      "tabs": [
        {"kind": "files", "dir": ""},
        {"kind": "git", "dir": "/repo/only-git"}
      ]
    },
    "s-oob-idx": {
      "open": true,
      "activeIdx": 99,
      "tabs": [
        {"kind": "tasks"},
        {"kind": "trace"}
      ]
    },
    "s-neg-idx": {
      "open": true,
      "activeIdx": -3,
      "tabs": [
        {"kind": "plan", "title": "仅含标题旧计划"},
        {"kind": "review", "title": "仅含标题旧审查"}
      ]
    },
    "s-empty-with-idx": {
      "open": false,
      "activeIdx": 0
    }
  }
}`
	if err := WritePreferences(dir, []byte(oldJSON)); err != nil {
		t.Fatalf("写入旧偏好失败: %v", err)
	}

	got, err := LoadPreferences(dir)
	if err != nil {
		t.Fatalf("LoadPreferences 失败: %v", err)
	}

	full := got.PanelSessions["s-full"]
	if !full.Open || full.Width != 520 || full.ActiveKey != "terminal:2" {
		t.Fatalf("s-full 元数据或 ActiveKey 映射异常: open=%v width=%v activeKey=%q",
			full.Open, full.Width, full.ActiveKey)
	}

	wantTabs := []SavedPanelTab{
		{Key: "files", Kind: "files", Owner: "builtin", RestoreVersion: 1, RestoreBlob: json.RawMessage(`{"dir":"/repo/app"}`)},
		{Key: "git", Kind: "git", Owner: "builtin", RestoreVersion: 1, RestoreBlob: json.RawMessage(`{"dir":"/repo/app"}`)},
		{Key: "terminal:1", Kind: "terminal", Owner: "builtin", RestoreVersion: 1, RestoreBlob: json.RawMessage(`{"dir":"/repo/app","customTitle":"Server"}`)},
		{Key: "terminal:2", Kind: "terminal", Owner: "builtin", RestoreVersion: 1, RestoreBlob: json.RawMessage(`{"dir":"/repo/worker"}`)},
		{Key: "terminal:3", Kind: "terminal", Owner: "builtin"},
		{Key: "preview:/repo/README.md", Kind: "preview", Owner: "builtin", RestoreVersion: 1, RestoreBlob: json.RawMessage(`{"filePath":"/repo/README.md","scrollY":124.5,"showSource":true,"wrap":false}`)},
		{Key: "preview:/repo/README.md#2", Kind: "preview", Owner: "builtin", RestoreVersion: 1, RestoreBlob: json.RawMessage(`{"filePath":"/repo/README.md"}`)},
		{Key: "preview:1", Kind: "preview", Owner: "builtin", RestoreVersion: 1, RestoreBlob: json.RawMessage(`{"showSource":true}`)},
		{Key: "preview:2", Kind: "preview", Owner: "builtin", RestoreVersion: 1, RestoreBlob: json.RawMessage(`{"wrap":true}`)},
		{Key: "plan", Kind: "plan", Owner: "builtin", Title: "发布计划", RestoreVersion: 1, RestoreBlob: json.RawMessage(`{"title":"发布计划","filePath":"/repo/PLAN.md","requestId":"req-42","showSource":true}`)},
		{Key: "review", Kind: "review", Owner: "builtin", Title: "代码审查", RestoreVersion: 1, RestoreBlob: json.RawMessage(`{"dir":"/repo/app","title":"代码审查","turnKey":"turn-7","singleFile":"main.go"}`)},
		{Key: "tasks", Kind: "tasks", Owner: "builtin"},
		{Key: "trace", Kind: "trace", Owner: "builtin"},
		{Key: "skinstudio", Kind: "skinstudio", Owner: "builtin"},
		{Key: CanonicalPanelKindSideChat, Kind: CanonicalPanelKindSideChat, Owner: "plume.side-chat", Title: "侧边聊天"},
		{Key: CanonicalPanelKindSubagents, Kind: CanonicalPanelKindSubagents, Owner: "plume.subagents", Title: "子智能体"},
		{Key: "ext:demo:board", Kind: "ext:demo:board", Owner: "demo", Title: "主看板"},
		{Key: "ext:demo:board:2", Kind: "ext:demo:board", Owner: "demo", Title: "副看板"},
	}
	if !reflect.DeepEqual(full.Tabs, wantTabs) {
		t.Fatalf("s-full 标签归一化结果不符:\ngot = %#v\nwant= %#v", full.Tabs, wantTabs)
	}

	// 验证 preview wrap=false 显式指针与 wrap=nil 区分。
	var previewWithWrapFalse, previewWithWrapNil legacyPreviewRestoreBlobV1
	if err := DecodePanelRestoreBlob(full.Tabs[5].RestoreBlob, &previewWithWrapFalse); err != nil {
		t.Fatalf("解码 preview[5] blob 失败: %v", err)
	}
	if previewWithWrapFalse.Wrap == nil || *previewWithWrapFalse.Wrap {
		t.Fatalf("preview[5] 必须保留显式 wrap=false 指针: %+v", previewWithWrapFalse)
	}
	if err := DecodePanelRestoreBlob(full.Tabs[6].RestoreBlob, &previewWithWrapNil); err != nil {
		t.Fatalf("解码 preview[6] blob 失败: %v", err)
	}
	if previewWithWrapNil.Wrap != nil {
		t.Fatalf("preview[6] 未设置 wrap 时应为 nil: %+v", previewWithWrapNil)
	}

	// 验证 activeIdx 省略（兼容 0）、越界、负数与空 tabs 场景。
	omitted := got.PanelSessions["s-omitted-zero"]
	if omitted.ActiveKey != "files" || omitted.Tabs[0].RestoreVersion != 0 || len(omitted.Tabs[0].RestoreBlob) != 0 {
		t.Fatalf("s-omitted-zero 应回退首个标签且空 dir 不写空 RestoreBlob: %+v", omitted)
	}
	if oob := got.PanelSessions["s-oob-idx"]; oob.ActiveKey != "tasks" {
		t.Fatalf("s-oob-idx 越界 activeIdx 应回退 Tabs[0].Key: %+v", oob)
	}
	neg := got.PanelSessions["s-neg-idx"]
	if neg.ActiveKey != "plan" ||
		string(neg.Tabs[0].RestoreBlob) != `{"title":"仅含标题旧计划"}` || neg.Tabs[0].RestoreVersion != 1 ||
		string(neg.Tabs[1].RestoreBlob) != `{"title":"仅含标题旧审查"}` || neg.Tabs[1].RestoreVersion != 1 {
		t.Fatalf("s-neg-idx 应回退首个标签并无损打包仅含 title 的旧 plan/review: %+v", neg)
	}
	if emptySess := got.PanelSessions["s-empty-with-idx"]; emptySess.ActiveKey != "" || len(emptySess.Tabs) != 0 {
		t.Fatalf("s-empty-with-idx 不应伪造 ActiveKey 或标签: %+v", emptySess)
	}

	// 验证磁盘回写后零残留 activeIdx 与任何扁平叶子键。
	rewritten, err := os.ReadFile(PreferencesPath(dir))
	if err != nil {
		t.Fatalf("读取回写磁盘偏好失败: %v", err)
	}
	assertDiskPanelSessionsClean(t, rewritten)

	// 二次 LoadPreferences 与对回写带缩进 JSON 全新 Unmarshal 后的 UpgradeRawPreferences 必须严格幂等且 DeepEqual。
	fresh := DefaultPreferences()
	if err := json.Unmarshal(rewritten, &fresh); err != nil {
		t.Fatalf("全新反序列化回写 JSON 失败: %v", err)
	}
	upgradedFresh, err := UpgradeRawPreferences(rewritten, &fresh)
	if err != nil || upgradedFresh {
		t.Fatalf("带缩进回写 JSON 全新反序列化后二次升级必须幂等: upgraded=%v err=%v", upgradedFresh, err)
	}
	if !reflect.DeepEqual(fresh.PanelSessions, got.PanelSessions) {
		t.Fatalf("全新反序列化并归一化后 PanelSessions 不一致:\ngot = %#v\nwant= %#v", fresh.PanelSessions, got.PanelSessions)
	}

	reloaded, err := LoadPreferences(dir)
	if err != nil {
		t.Fatalf("二次 LoadPreferences 失败: %v", err)
	}
	if !reflect.DeepEqual(reloaded, got) {
		t.Fatalf("二次加载结果与首次不一致:\ngot = %#v\nwant= %#v", reloaded, got)
	}
	upgradedAgain, err := UpgradeRawPreferences(rewritten, &reloaded)
	if err != nil || upgradedAgain {
		t.Fatalf("回写后二次升级必须严格幂等: upgraded=%v err=%v", upgradedAgain, err)
	}
	if !reflect.DeepEqual(reloaded, got) {
		t.Fatalf("二次 UpgradeRawPreferences 不得改变内存状态")
	}
}

func TestLoadPreferencesExplicitNewPanelFieldsWinAndStripLegacyKeys(t *testing.T) {
	dir := t.TempDir()
	oldJSON := `{
  "panelSessions": {
    "s-mixed": {
      "open": true,
      "activeIdx": 0,
      "activeKey": "side-chat",
      "tabs": [
        {
          "key": "files",
          "kind": "files",
          "owner": "builtin",
          "dir": "/repo/legacy-ignored",
          "restoreVersion": 2,
          "restoreBlob": {"dir": "/repo/explicit-new"}
        },
        {
          "kind": "preview",
          "filePath": "/repo/old.md",
          "restoreVersion": 1,
          "restoreBlob": {"filePath": "/repo/new.md", "wrap": false}
        },
        {
          "kind": "git",
          "dir": "/repo/from-legacy-when-null-blob",
          "restoreBlob": null
        },
        {
          "kind": "side-chat",
          "title": "侧聊"
        }
      ]
    },
    "s-explicit-key-precedence": {
      "open": true,
      "activeKey": "terminal:1",
      "tabs": [
        {"kind": "terminal"},
        {"key": "terminal:1", "kind": "terminal", "owner": "builtin"},
        {"key": "files", "kind": "files", "owner": "custom-owner"},
        {"key": "files", "kind": "files", "owner": "builtin"}
      ]
    }
  }
}`
	if err := WritePreferences(dir, []byte(oldJSON)); err != nil {
		t.Fatalf("写入混合偏好失败: %v", err)
	}

	got, err := LoadPreferences(dir)
	if err != nil {
		t.Fatalf("LoadPreferences 失败: %v", err)
	}

	mixed := got.PanelSessions["s-mixed"]
	if mixed.ActiveKey != CanonicalPanelKindSideChat {
		t.Fatalf("显式 activeKey 应优先于 activeIdx 且归一化旧协作种类: got=%q", mixed.ActiveKey)
	}
	if mixed.Tabs[0].RestoreVersion != 2 || string(mixed.Tabs[0].RestoreBlob) != `{"dir":"/repo/explicit-new"}` {
		t.Fatalf("显式 RestoreBlob 应优先于旧 dir 字段: %+v", mixed.Tabs[0])
	}
	if mixed.Tabs[1].Key != "preview:/repo/new.md" ||
		string(mixed.Tabs[1].RestoreBlob) != `{"filePath":"/repo/new.md","wrap":false}` {
		t.Fatalf("preview 应优先使用显式 RestoreBlob 及其 filePath 生成 Key: %+v", mixed.Tabs[1])
	}
	if mixed.Tabs[2].RestoreVersion != 1 || string(mixed.Tabs[2].RestoreBlob) != `{"dir":"/repo/from-legacy-when-null-blob"}` {
		t.Fatalf("null restoreBlob 不应阻断旧扁平字段打包: %+v", mixed.Tabs[2])
	}

	keySess := got.PanelSessions["s-explicit-key-precedence"]
	if keySess.ActiveKey != "terminal:1" {
		t.Fatalf("显式 activeKey 应原样保留: got=%q", keySess.ActiveKey)
	}
	if keySess.Tabs[0].Key != "terminal:2" || keySess.Tabs[1].Key != "terminal:1" {
		t.Fatalf("前置缺省 terminal 不应抢占后置显式 terminal:1: tabs=%+v", keySess.Tabs[:2])
	}
	if keySess.Tabs[2].Key != "files" || keySess.Tabs[2].Owner != "custom-owner" ||
		keySess.Tabs[3].Key != "files:2" || keySess.Tabs[3].Owner != "builtin" {
		t.Fatalf("显式 Owner 应保留且重复显式 Key 应确定性去重: tabs=%+v", keySess.Tabs[2:])
	}

	rewritten, err := os.ReadFile(PreferencesPath(dir))
	if err != nil {
		t.Fatalf("读取回写磁盘偏好失败: %v", err)
	}
	assertDiskPanelSessionsClean(t, rewritten)

	fresh := DefaultPreferences()
	if err := json.Unmarshal(rewritten, &fresh); err != nil {
		t.Fatalf("全新反序列化混合回写 JSON 失败: %v", err)
	}
	upgradedFresh, err := UpgradeRawPreferences(rewritten, &fresh)
	if err != nil || upgradedFresh {
		t.Fatalf("混合回写带缩进 JSON 全新反序列化后必须严格幂等: upgraded=%v err=%v", upgradedFresh, err)
	}
	if !reflect.DeepEqual(fresh.PanelSessions, got.PanelSessions) {
		t.Fatalf("混合回写全新反序列化 PanelSessions 不一致:\ngot = %#v\nwant= %#v", fresh.PanelSessions, got.PanelSessions)
	}

	reloaded, err := LoadPreferences(dir)
	if err != nil {
		t.Fatalf("二次 LoadPreferences 失败: %v", err)
	}
	if !reflect.DeepEqual(reloaded, got) {
		t.Fatalf("二次加载结果不一致:\ngot = %#v\nwant= %#v", reloaded, got)
	}
	upgradedAgain, err := UpgradeRawPreferences(rewritten, &reloaded)
	if err != nil || upgradedAgain {
		t.Fatalf("混合升级回写后必须严格幂等: upgraded=%v err=%v", upgradedAgain, err)
	}
}

func TestNormalizeLegacyPanelSessionsInMemoryHandlesActiveKeyAndDuplicates(t *testing.T) {
	p := Preferences{
		PanelSessions: map[string]SavedPanelState{
			"s-active": {
				Open:      true,
				ActiveKey: "subagents",
				Tabs: []SavedPanelTab{
					{Kind: "subagents"},
					{Kind: "preview", RestoreVersion: 1, RestoreBlob: json.RawMessage(`{ "filePath" : "/repo/a.md" }`)},
					{Kind: "preview", RestoreVersion: 1, RestoreBlob: json.RawMessage(`{"filePath":"/repo/a.md"}`)},
				},
			},
		},
	}
	if !p.NormalizeLegacyPanelSessions() {
		t.Fatal("首次内存归一化应返回 true")
	}
	sess := p.PanelSessions["s-active"]
	if sess.ActiveKey != CanonicalPanelKindSubagents {
		t.Fatalf("内存归一化应同步升级 ActiveKey: got=%q", sess.ActiveKey)
	}
	if sess.Tabs[1].Key != "preview:/repo/a.md" || sess.Tabs[2].Key != "preview:/repo/a.md#2" {
		t.Fatalf("内存归一化应按 RestoreBlob.filePath 去重生成 preview Key: %+v", sess.Tabs)
	}
	if string(sess.Tabs[1].RestoreBlob) != `{"filePath":"/repo/a.md"}` {
		t.Fatalf("内存归一化应紧凑化 RestoreBlob: got=%q", string(sess.Tabs[1].RestoreBlob))
	}
	if p.NormalizeLegacyPanelSessions() {
		t.Fatal("二次内存归一化应严格幂等返回 false")
	}
}

func TestDecodePanelRestoreBlob(t *testing.T) {
	type sample struct {
		Dir  string `json:"dir"`
		Wrap *bool  `json:"wrap"`
	}

	if err := DecodePanelRestoreBlob(json.RawMessage(`{"dir":"/repo"}`), nil); err == nil {
		t.Fatal("nil dst 必须返回错误")
	}

	dst := sample{Dir: "keep"}
	if err := DecodePanelRestoreBlob(nil, &dst); err != nil || dst.Dir != "keep" {
		t.Fatalf("空 raw 应返回 nil 并保持 dst 不变: err=%v dst=%+v", err, dst)
	}
	if err := DecodePanelRestoreBlob(json.RawMessage("  null \n"), &dst); err != nil || dst.Dir != "keep" {
		t.Fatalf("null raw 应返回 nil 并保持 dst 不变: err=%v dst=%+v", err, dst)
	}

	var decoded sample
	if err := DecodePanelRestoreBlob(json.RawMessage(`{"dir":"/repo/x","wrap":false}`), &decoded); err != nil {
		t.Fatalf("合法 blob 解码失败: %v", err)
	}
	if decoded.Dir != "/repo/x" || decoded.Wrap == nil || *decoded.Wrap {
		t.Fatalf("解码结果异常: %+v", decoded)
	}

	if err := DecodePanelRestoreBlob(json.RawMessage(`{invalid`), &decoded); err == nil {
		t.Fatal("非法 JSON 必须返回错误")
	}
}

func TestPanelUpgradeEmptyTabsDanglingActiveKeyAndRestoreVersionEdgeCases(t *testing.T) {
	t.Run("empty_and_null_tabs_with_legacy_or_dangling_active_key", func(t *testing.T) {
		dir := t.TempDir()
		rawJSON := `{
  "panelSessions": {
    "s-empty-idx": {"open": false, "activeIdx": 0, "tabs": []},
    "s-empty-dangling": {"open": true, "activeKey": "files", "tabs": []},
    "s-null-dangling": {"open": true, "activeIdx": 1, "activeKey": "terminal:1", "tabs": null}
  }
}`
		if err := WritePreferences(dir, []byte(rawJSON)); err != nil {
			t.Fatal(err)
		}
		got, err := LoadPreferences(dir)
		if err != nil {
			t.Fatalf("LoadPreferences 失败: %v", err)
		}
		for _, sid := range []string{"s-empty-idx", "s-empty-dangling", "s-null-dangling"} {
			sess := got.PanelSessions[sid]
			if sess.ActiveKey != "" || sess.Tabs != nil {
				t.Fatalf("%s 应清空 ActiveKey 并将空切片归一化为 nil: %#v", sid, sess)
			}
		}

		rewritten, err := os.ReadFile(PreferencesPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		assertDiskPanelSessionsClean(t, rewritten)

		fresh := DefaultPreferences()
		if err := json.Unmarshal(rewritten, &fresh); err != nil {
			t.Fatal(err)
		}
		if upgraded, err := UpgradeRawPreferences(rewritten, &fresh); err != nil || upgraded {
			t.Fatalf("空/null tabs 回写后全新反序列化必须幂等: upgraded=%v err=%v", upgraded, err)
		}
		reloaded, err := LoadPreferences(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(reloaded, got) {
			t.Fatalf("空/null tabs 首二次加载 DeepEqual 不一致:\ngot = %#v\nwant= %#v", reloaded, got)
		}
	})

	t.Run("clean_empty_and_null_tabs_do_not_trigger_upgrade", func(t *testing.T) {
		raw := []byte(`{
  "panelSessions": {
    "s-empty-clean": {"open": false, "tabs": []},
    "s-null-clean": {"open": false, "tabs": null}
  }
}`)
		p := DefaultPreferences()
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		upgraded, err := UpgradeRawPreferences(raw, &p)
		if err != nil || upgraded {
			t.Fatalf("仅含空/null tabs 且无旧字段时不应触发写盘升级: upgraded=%v err=%v", upgraded, err)
		}
		if p.PanelSessions["s-empty-clean"].Tabs != nil || p.PanelSessions["s-null-clean"].Tabs != nil {
			t.Fatalf("内存中空 tabs 应归一化为 nil: %#v", p.PanelSessions)
		}
	})

	t.Run("dangling_active_key_and_restore_version_normalization", func(t *testing.T) {
		dir := t.TempDir()
		rawJSON := `{
  "panelSessions": {
    "s-dangling-with-idx": {
      "open": true,
      "activeKey": "ghost",
      "activeIdx": 1,
      "tabs": [
        {"key": "files", "kind": "files", "owner": "builtin", "restoreBlob": {"dir": "/repo/missing-ver"}},
        {"key": "git", "kind": "git", "owner": "builtin", "restoreVersion": 1, "restoreBlob": null}
      ]
    },
    "s-dangling-no-idx": {
      "open": true,
      "activeKey": "ghost",
      "tabs": [
        {"key": "tasks", "kind": "tasks", "owner": "builtin", "restoreVersion": 1},
        {"key": "trace", "kind": "trace", "owner": "builtin"}
      ]
    }
  }
}`
		if err := WritePreferences(dir, []byte(rawJSON)); err != nil {
			t.Fatal(err)
		}
		got, err := LoadPreferences(dir)
		if err != nil {
			t.Fatalf("LoadPreferences 失败: %v", err)
		}

		withIdx := got.PanelSessions["s-dangling-with-idx"]
		if withIdx.ActiveKey != "git" {
			t.Fatalf("悬空 activeKey 且带合法 activeIdx 应回退 Tabs[1].Key: got=%q", withIdx.ActiveKey)
		}
		if withIdx.Tabs[0].RestoreVersion != PanelRestoreBlobVersionV1 ||
			string(withIdx.Tabs[0].RestoreBlob) != `{"dir":"/repo/missing-ver"}` {
			t.Fatalf("有非空 restoreBlob 但缺 restoreVersion 时应补齐为 1: %+v", withIdx.Tabs[0])
		}
		if withIdx.Tabs[1].RestoreVersion != 0 || len(withIdx.Tabs[1].RestoreBlob) != 0 {
			t.Fatalf("restoreBlob=null 且无旧扁平字段时应清空 blob 并归零 restoreVersion: %+v", withIdx.Tabs[1])
		}

		noIdx := got.PanelSessions["s-dangling-no-idx"]
		if noIdx.ActiveKey != "tasks" {
			t.Fatalf("悬空 activeKey 且无 activeIdx 应回退 Tabs[0].Key: got=%q", noIdx.ActiveKey)
		}
		if noIdx.Tabs[0].RestoreVersion != 0 {
			t.Fatalf("无 restoreBlob 但带非零 restoreVersion 时应归零: %+v", noIdx.Tabs[0])
		}

		rewritten, err := os.ReadFile(PreferencesPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		assertDiskPanelSessionsClean(t, rewritten)

		fresh := DefaultPreferences()
		if err := json.Unmarshal(rewritten, &fresh); err != nil {
			t.Fatal(err)
		}
		if upgraded, err := UpgradeRawPreferences(rewritten, &fresh); err != nil || upgraded {
			t.Fatalf("修复后回写带缩进 JSON 全新反序列化必须幂等: upgraded=%v err=%v", upgraded, err)
		}
		if !reflect.DeepEqual(fresh.PanelSessions, got.PanelSessions) {
			t.Fatalf("全新反序列化 PanelSessions 不一致:\ngot = %#v\nwant= %#v", fresh.PanelSessions, got.PanelSessions)
		}
		reloaded, err := LoadPreferences(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(reloaded, got) {
			t.Fatalf("二次 LoadPreferences 结果不一致:\ngot = %#v\nwant= %#v", reloaded, got)
		}
	})

	t.Run("direct_memory_normalize_fixes_dangling_and_empty_active_key", func(t *testing.T) {
		p := Preferences{
			PanelSessions: map[string]SavedPanelState{
				"s-dangling": {
					Open:      true,
					ActiveKey: "nonexistent",
					Tabs: []SavedPanelTab{
						{Key: "files", Kind: "files", Owner: BuiltinPanelOwner},
						{Key: "git", Kind: "git", Owner: BuiltinPanelOwner},
					},
				},
				"s-empty": {
					Open:      false,
					ActiveKey: "ghost",
					Tabs:      []SavedPanelTab{},
				},
			},
		}
		if !p.NormalizeLegacyPanelSessions() {
			t.Fatal("内存归一化遇到悬空 ActiveKey 应返回 true")
		}
		if p.PanelSessions["s-dangling"].ActiveKey != "files" {
			t.Fatalf("悬空 ActiveKey 应回退 Tabs[0].Key: %+v", p.PanelSessions["s-dangling"])
		}
		if p.PanelSessions["s-empty"].ActiveKey != "" || p.PanelSessions["s-empty"].Tabs != nil {
			t.Fatalf("空 Tabs 会话应清空悬空 ActiveKey 并将空切片归一化为 nil: %#v", p.PanelSessions["s-empty"])
		}
		if p.NormalizeLegacyPanelSessions() {
			t.Fatal("二次内存归一化必须严格幂等返回 false")
		}
	})
}
