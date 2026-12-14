// stage1_consistency_test.go 验证 Stage 1 View 契约零 pluginapi 导入、SurfaceID 隔离、
// 真实手势签发拒绝路径、草稿按挂载与字段版本一致性、IME 预编辑保护、零重建稳定性及按压替换拦截。
package pluginsurface

import (
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestViewContractFieldsAndZeroPluginAPIImport(t *testing.T) {
	wSig := ui.NewSignal(float32(640))
	hSig := ui.NewSignal(float32(480))
	shownSig := ui.NewSignal(true)
	v := View{
		PluginID:           "com.plume.demo",
		SlotID:             "main-panel",
		SurfaceID:          "surf-1",
		InstanceGeneration: "gen-1",
		SessionID:          "sess-1",
		OwnerSessionID:     "sess-owner",
		PaneID:             "pane-1",
		WindowID:           "win-main",
		MountSeq:           7,
		TabID:              2,
		Width:              wSig,
		Height:             hSig,
		Shown:              shownSig,
		Popout:             true,
		InitialContext:     json.RawMessage(`{"ok":true}`),
		ExtraCount:         func() int { return 3 },
		ExpiresAt:          time.Unix(1700000000, 0),
		HostManagedMotion:  true,
		Call:               func(string, json.RawMessage, func(json.RawMessage, error)) {},
		Subscribe:          func(func(string, json.RawMessage)) func() { return func() {} },
		Gesture:            func(string, string) (string, error) { return "tok", nil },
	}
	if v.PluginID != "com.plume.demo" || v.MountSeq != 7 || v.TabID != 2 || !v.Popout || !v.HostManagedMotion || v.ExtraCount() != 3 {
		t.Fatalf("unexpected View fields: %+v", v)
	}

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "view.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse view.go imports failed: %v", err)
	}
	for _, imp := range file.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if strings.Contains(path, "pluginapi") || strings.Contains(path, "pluginsdk") {
			t.Fatalf("view.go must never import %q", path)
		}
		if path != "encoding/json" && path != "time" && path != "github.com/egoist/mygo/ui" {
			t.Fatalf("unexpected import in view.go: %q", path)
		}
	}
}

func TestSurfaceIDIdentitySortingAndActionRouting(t *testing.T) {
	var got []recordedSubmission
	st := NewState(func(owner, generation, surfaceID, sessionID string, ev uischema.ActionEvent) error {
		got = append(got, recordedSubmission{
			owner: owner, gen: generation, surfaceID: surfaceID, sessionID: sessionID, ev: ev,
		})
		return nil
	})

	makeSurf := func(surfaceID, sessionID string, rev uint64) Surface {
		return Surface{
			Owner: "com.plume.demo", OwnerName: "Demo", Generation: "g1",
			SurfaceID: surfaceID, SessionID: sessionID, Revision: rev,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotComposerAbove,
				ID:            "shared_doc",
				Title:         "Title-" + surfaceID,
				Nodes: []uischema.Node{
					{Kind: uischema.NodeButton, ID: "go", Label: "Run " + surfaceID},
				},
			},
		}
	}

	surfB := makeSurf("surf-b", "sess-1", 2)
	surfA := makeSurf("surf-a", "sess-1", 1)
	surfGlobal := makeSurf("surf-z", "", 1)
	st.SetSurfaces([]Surface{surfB, surfA, surfGlobal})

	ordered := st.Surfaces()
	if len(ordered) != 3 {
		t.Fatalf("expected 3 surfaces, got %d", len(ordered))
	}
	// Owner → SessionID → SurfaceID → Doc.ID 排序："" < "sess-1"，同会话 "surf-a" < "surf-b"。
	if ordered[0].SurfaceID != "surf-z" || ordered[1].SurfaceID != "surf-a" || ordered[2].SurfaceID != "surf-b" {
		t.Fatalf("unexpected surface sort order: %+v", ordered)
	}
	if surfaceDocKey(surfA) == surfaceDocKey(surfB) {
		t.Fatal("distinct SurfaceIDs must produce distinct surfaceDocKey")
	}
	// surfaceKeyPrefix 必须不含数据修订号。
	if surfaceKeyPrefix(makeSurf("surf-a", "sess-1", 1)) != surfaceKeyPrefix(makeSurf("surf-a", "sess-1", 99)) {
		t.Fatalf("surfaceKeyPrefix must not contain revision: r1=%q r99=%q",
			surfaceKeyPrefix(makeSurf("surf-a", "sess-1", 1)), surfaceKeyPrefix(makeSurf("surf-a", "sess-1", 99)))
	}

	if err := st.SubmitActionForRevision(surfB, "", "go"); err != nil {
		t.Fatalf("submit surfB failed: %v", err)
	}
	if len(got) != 1 || got[0].surfaceID != "surf-b" || got[0].sessionID != "sess-1" || got[0].ev.Revision != 2 {
		t.Fatalf("unexpected submission for surfB: %+v", got)
	}

	// SurfaceID 失配时严禁回落命中其他同 docID 表面。
	wrongSurf := surfB
	wrongSurf.SurfaceID = "surf-missing"
	if err := st.SubmitActionForRevision(wrongSurf, "", "go"); err == nil {
		t.Fatal("mismatched SurfaceID must be rejected")
	}
	if len(got) != 1 {
		t.Fatalf("mismatched SurfaceID must not dispatch callback, got %d", len(got))
	}
}

func TestRealHostGestureIssuerEnforcement(t *testing.T) {
	var dispatched []recordedSubmission
	st := NewState(func(owner, generation, surfaceID, sessionID string, ev uischema.ActionEvent) error {
		dispatched = append(dispatched, recordedSubmission{
			owner: owner, gen: generation, surfaceID: surfaceID, sessionID: sessionID, ev: ev,
		})
		return nil
	})

	surf := Surface{
		Owner: "com.plume.sec", Generation: "g2", SurfaceID: "sec-surface", SessionID: "sess-9", Revision: 3,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerAbove,
			ID:            "sec_form",
			Nodes: []uischema.Node{
				{Kind: uischema.NodeInput, ID: "name", Label: "名称", Required: true, Value: ""},
				{Kind: uischema.NodeButton, ID: "confirm", Label: "确认敏感操作", RequiresGesture: true},
			},
		},
	}
	st.SetSurfaces([]Surface{surf})

	// 1. 必填项为空时先失败，不得消耗宿主手势签发配额。
	issuerCalls := 0
	st.SetGestureIssuer(func(owner, generation, surfaceID, actionID, targetID string) (string, error) {
		issuerCalls++
		return "tok-should-not-issue", nil
	})
	if err := st.SubmitActionForRevision(surf, "", "confirm"); err == nil {
		t.Fatal("blank required input must fail before issuing gesture")
	}
	if issuerCalls != 0 {
		t.Fatalf("validation failure must not burn gesture issuer, got %d calls", issuerCalls)
	}

	// 填好必填值。
	d := st.ensureDraft(surf, "m1")
	nameKey := draftFieldKey{id: "name", kind: uischema.NodeInput}
	d.fields[nameKey].textSig.Set("valid-name")
	d.markFieldEdited(nameKey)

	// 2. 未注入手势签发器时必须拒绝。
	st.SetGestureIssuer(nil)
	if err := st.SubmitActionForRevision(surf, "m1", "confirm"); err == nil {
		t.Fatal("nil gesture issuer must reject RequiresGesture action")
	}

	// 3. 签发器返回错误或空令牌时必须拒绝。
	st.SetGestureIssuer(func(owner, generation, surfaceID, actionID, targetID string) (string, error) {
		return "", errors.New("rate limited")
	})
	if err := st.SubmitActionForRevision(surf, "m1", "confirm"); err == nil {
		t.Fatal("failing gesture issuer must reject action")
	}
	st.SetGestureIssuer(func(owner, generation, surfaceID, actionID, targetID string) (string, error) {
		return "   ", nil
	})
	if err := st.SubmitActionForRevision(surf, "m1", "confirm"); err == nil {
		t.Fatal("blank gesture token must reject action")
	}
	if len(dispatched) != 0 {
		t.Fatalf("rejected gesture attempts must never invoke callback, got %d", len(dispatched))
	}

	// 4. 签发器成功返回真实令牌时透传全部参数与令牌。
	var gotOwner, gotGen, gotSurf, gotAct, gotTarget string
	st.SetGestureIssuer(func(owner, generation, surfaceID, actionID, targetID string) (string, error) {
		gotOwner, gotGen, gotSurf, gotAct, gotTarget = owner, generation, surfaceID, actionID, targetID
		return "real-host-token-abc", nil
	})
	if err := st.SubmitActionForRevision(surf, "m1", "confirm"); err != nil {
		t.Fatalf("valid gesture submit failed: %v", err)
	}
	if gotOwner != "com.plume.sec" || gotGen != "g2" || gotSurf != "sec-surface" || gotAct != "confirm" || gotTarget != "sec_form" {
		t.Fatalf("unexpected gesture issuer arguments: (%q,%q,%q,%q,%q)", gotOwner, gotGen, gotSurf, gotAct, gotTarget)
	}
	if len(dispatched) != 1 || dispatched[0].ev.GestureToken != "real-host-token-abc" || dispatched[0].surfaceID != "sec-surface" {
		t.Fatalf("unexpected dispatched event: %+v", dispatched)
	}
}

func TestDraftMountIsolationEditSeqEchoFailureAndSecretWipe(t *testing.T) {
	var failSubmit bool
	var lastEv uischema.ActionEvent
	st := NewState(func(owner, generation, surfaceID, sessionID string, ev uischema.ActionEvent) error {
		lastEv = ev
		if failSubmit {
			return errors.New("dispatch rejected")
		}
		return nil
	})

	makeForm := func(gen string, rev uint64, cleanVal, dirtyVal, secretVal string, includeToggle bool) Surface {
		nodes := []uischema.Node{
			{Kind: uischema.NodeInput, ID: "clean_fld", Label: "干净字段", Value: cleanVal},
			{Kind: uischema.NodeInput, ID: "edit_fld", Label: "编辑字段", Value: dirtyVal},
			{Kind: uischema.NodeInput, ID: "api_key", Label: "密钥", Secret: true, Value: secretVal},
		}
		if includeToggle {
			nodes = append(nodes,
				uischema.Node{Kind: uischema.NodeToggle, ID: "flag", Label: "开关", Value: false},
				uischema.Node{Kind: uischema.NodeButton, ID: "save", Label: "保存"},
			)
		} else {
			nodes = append(nodes, uischema.Node{Kind: uischema.NodeButton, ID: "save", Label: "保存"})
		}
		return Surface{
			Owner: "com.plume.cfg", Generation: gen, SurfaceID: "cfg-surf", SessionID: "s1", Revision: rev,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotComposerAbove,
				ID:            "cfg_doc",
				Nodes:         nodes,
			},
		}
	}

	s1 := makeForm("g1", 1, "server-1", "orig-1", "", true)
	st.SetSurfaces([]Surface{s1})

	// 1. 同一文档的两个本地挂载 mount-a 与 mount-b 草稿完全隔离。
	dA := st.ensureDraft(s1, "mount-a")
	dB := st.ensureDraft(s1, "mount-b")
	cleanKey := draftFieldKey{id: "clean_fld", kind: uischema.NodeInput}
	editKey := draftFieldKey{id: "edit_fld", kind: uischema.NodeInput}
	secKey := draftFieldKey{id: "api_key", kind: uischema.NodeInput}
	flagKey := draftFieldKey{id: "flag", kind: uischema.NodeToggle}

	dA.fields[editKey].textSig.Set("local-a")
	dA.markFieldEdited(editKey)
	dA.fields[secKey].textSig.Set("sk-top-secret")
	dA.markFieldEdited(secKey)
	if dB.fields[editKey].textSig.Peek() != "orig-1" || dB.fields[editKey].dirty {
		t.Fatal("mount-b draft must stay isolated from mount-a edits")
	}

	// 2. rev 2 抵达：干净字段跟随发布值，脏字段保持本地值。
	s2 := makeForm("g1", 2, "server-2", "server-override", "", true)
	st.SetSurfaces([]Surface{s2})
	if dA.fields[cleanKey].textSig.Peek() != "server-2" {
		t.Fatalf("clean field must follow published value, got %q", dA.fields[cleanKey].textSig.Peek())
	}
	if dA.fields[editKey].textSig.Peek() != "local-a" || !dA.fields[editKey].dirty {
		t.Fatalf("dirty field must preserve local value, got %q dirty=%v", dA.fields[editKey].textSig.Peek(), dA.fields[editKey].dirty)
	}
	if dB.fields[editKey].textSig.Peek() != "server-override" {
		t.Fatalf("mount-b clean field must follow published value, got %q", dB.fields[editKey].textSig.Peek())
	}

	// 3. 提交失败：保留草稿与脏标记，不记录待确认 submittedSeq。
	failSubmit = true
	if err := st.SubmitActionForRevision(s2, "mount-a", "save"); err == nil {
		t.Fatal("expected submission error")
	}
	if !dA.fields[editKey].dirty || dA.fields[editKey].hasSubmitted || dA.fields[secKey].textSig.Peek() != "sk-top-secret" {
		t.Fatalf("failed submission must preserve dirty draft: %+v", dA.fields[editKey])
	}

	// 4. 投递排队成功（onAction 返回 nil）：记录 editSeq/submittedSeq，但不直接清脏标记。
	failSubmit = false
	if err := st.SubmitActionForRevision(s2, "mount-a", "save"); err != nil {
		t.Fatalf("submit failed: %v", err)
	}
	if string(lastEv.Values["edit_fld"]) != `"local-a"` {
		t.Fatalf("submitted value mismatch: %s", string(lastEv.Values["edit_fld"]))
	}
	if !dA.fields[editKey].dirty || !dA.fields[editKey].hasSubmitted || dA.fields[editKey].submittedSeq != dA.fields[editKey].editSeq {
		t.Fatalf("queued submission must keep dirty until receipt/echo: %+v", dA.fields[editKey])
	}

	// 5. 提交后若再次编辑（editSeq > submittedSeq），先前提交值的权威回显不得清脏或覆盖新输入。
	dA.fields[editKey].textSig.Set("local-a-v2")
	dA.markFieldEdited(editKey)
	s3 := makeForm("g1", 3, "server-3", "local-a", "", true)
	st.SetSurfaces([]Surface{s3})
	if !dA.fields[editKey].dirty || dA.fields[editKey].textSig.Peek() != "local-a-v2" {
		t.Fatalf("stale echo must not clear newer edit: val=%q dirty=%v", dA.fields[editKey].textSig.Peek(), dA.fields[editKey].dirty)
	}

	// 6. 再次提交最新 editSeq（rev 3），合规插件在 rev 4 仅回发 Secret 空值 ""，随后 AckActionResult(rev 3, true) 必须清零 Secret 且脱脏；同时移除 flag 字段。
	if err := st.SubmitActionForRevision(s3, "mount-a", "save"); err != nil {
		t.Fatalf("second submit failed: %v", err)
	}
	s4 := makeForm("g1", 4, "server-3", "local-a-v2", "", false) // 移除 flag 字段，Secret 保持 "" 不回显明文
	st.SetSurfaces([]Surface{s4})
	if dA.fields[editKey].dirty || dA.fields[editKey].hasSubmitted {
		t.Fatalf("authoritative echo matching submittedSeq must clear dirty: %+v", dA.fields[editKey])
	}
	if _, exists := dA.fields[flagKey]; exists {
		t.Fatal("removed field must be deleted from draft")
	}
	// 合规插件 rev 4 未回显明文凭据前，Secret 仍等待回执；收到 rev 3 成功回执后立即清零 textSig、submittedText 并脱脏。
	st.AckActionResult(s3.Owner, s3.Generation, s3.SurfaceID, s3.SessionID, s3.Document.ID, s3.Revision, true)
	if dA.fields[secKey].textSig.Peek() != "" || dA.fields[secKey].dirty || dA.fields[secKey].hasSubmitted || dA.fields[secKey].submittedText != "" {
		t.Fatalf("successful AckActionResult must immediately wipe secret input and copy: val=%q dirty=%v sub=%v subText=%q",
			dA.fields[secKey].textSig.Peek(), dA.fields[secKey].dirty, dA.fields[secKey].hasSubmitted, dA.fields[secKey].submittedText)
	}
	if draftIsDirty(s4.Document.Nodes, dA) {
		t.Fatal("draftIsDirty must report clean after AckActionResult clears secret field")
	}

	// 7. 失败回执：清空 hasSubmitted 与 submittedText 明文副本，但保留草稿与 dirty 供重试；期间继续编辑的成功回执亦须清空旧副本并保留新草稿。
	dA.fields[secKey].textSig.Set("sk-retry-1")
	dA.markFieldEdited(secKey)
	if err := st.SubmitActionForRevision(s4, "mount-a", "save"); err != nil {
		t.Fatalf("submit rev 4 failed: %v", err)
	}
	// 错误的修订号不得提前消耗本次在途提交。
	st.AckActionResult(s4.Owner, s4.Generation, s4.SurfaceID, s4.SessionID, s4.Document.ID, s4.Revision+99, false)
	if !dA.fields[secKey].hasSubmitted {
		t.Fatal("mismatched revision AckActionResult must be ignored")
	}
	st.AckActionResult(s4.Owner, s4.Generation, s4.SurfaceID, s4.SessionID, s4.Document.ID, s4.Revision, false)
	if !dA.fields[secKey].dirty || dA.fields[secKey].textSig.Peek() != "sk-retry-1" ||
		dA.fields[secKey].hasSubmitted || dA.fields[secKey].submittedText != "" {
		t.Fatalf("failed AckActionResult must preserve draft but clear submittedText copy: val=%q dirty=%v sub=%v subText=%q",
			dA.fields[secKey].textSig.Peek(), dA.fields[secKey].dirty, dA.fields[secKey].hasSubmitted, dA.fields[secKey].submittedText)
	}

	// 提交后再编辑（editSeq > submittedSeq）：收到旧提交成功回执时必须清空旧 submittedText 副本，且保留新输入与脏态。
	if err := st.SubmitActionForRevision(s4, "mount-a", "save"); err != nil {
		t.Fatalf("resubmit rev 4 failed: %v", err)
	}
	dA.fields[secKey].textSig.Set("sk-newer-edit")
	dA.markFieldEdited(secKey)
	st.AckActionResult(s4.Owner, s4.Generation, s4.SurfaceID, s4.SessionID, s4.Document.ID, s4.Revision, true)
	if !dA.fields[secKey].dirty || dA.fields[secKey].textSig.Peek() != "sk-newer-edit" ||
		dA.fields[secKey].hasSubmitted || dA.fields[secKey].submittedText != "" {
		t.Fatalf("AckActionResult after newer edit must clear old copy while keeping newer draft: val=%q dirty=%v sub=%v subText=%q",
			dA.fields[secKey].textSig.Peek(), dA.fields[secKey].dirty, dA.fields[secKey].hasSubmitted, dA.fields[secKey].submittedText)
	}

	// 8. 实例换代（g1 -> g2）时旧草稿安全字段立即清零并销毁。
	secSigRef := dA.fields[secKey].textSig
	st.SetSurfaces([]Surface{makeForm("g2", 1, "server-3", "local-a-v2", "", false)})
	if secSigRef.Peek() != "" {
		t.Fatalf("generation change must immediately wipe secret signal, got %q", secSigRef.Peek())
	}
	if _, exists := st.drafts[dA.id]; exists {
		t.Fatal("old generation draft must be pruned")
	}
}

func TestNativeSettingsSecretSaveBarClearsOnAckActionResult(t *testing.T) {
	st := NewState(func(owner, generation, surfaceID, sessionID string, ev uischema.ActionEvent) error {
		return nil // 模拟 Runtime.OnAction 异步排队成功
	})
	makeSettings := func(rev uint64) Surface {
		return Surface{
			Owner: "com.plume.vault", OwnerName: "凭据插件", Generation: "g1", SurfaceID: "vault-settings", Revision: rev,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotNativeSettings,
				ID:            "vault_cfg",
				Title:         "凭据设置",
				Nodes: []uischema.Node{
					{Kind: uischema.NodeInput, ID: "api_token", Label: "API 令牌", Secret: true, Value: ""},
					{Kind: uischema.NodeButton, ID: "save_vault", Label: "保存凭据", Style: uischema.StylePrimary},
				},
			},
		}
	}
	st.SetSurfaces([]Surface{makeSettings(1)})

	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			st.BuildNativeSettings("com.plume.vault")
		})
	}, 640, 480)
	defer tt.Close()
	tt.Frame()

	if err := tt.Click("API 令牌"); err != nil {
		t.Fatalf("click secret input failed: %v", err)
	}
	tt.Type("sk-live-secret")
	tt.Frame()
	if !tt.HasText("有未保存的更改") {
		t.Fatalf("expected dirty save bar after typing secret, texts=%q", tt.Texts())
	}

	if err := tt.Click("保存凭据"); err != nil {
		t.Fatalf("click save button failed: %v", err)
	}
	tt.Frame()
	// 仅排队成功且插件 rev 2 仅回发空值 "" 时，在真实回执到达前仍保留待确认状态。
	st.SetSurfaces([]Surface{makeSettings(2)})
	tt.Frame()
	if !tt.HasText("有未保存的更改") {
		t.Fatalf("save bar must remain dirty until AckActionResult arrives, texts=%q", tt.Texts())
	}

	// 真实回执到达后：安全输入清零且保存栏退出脏态。
	st.AckActionResult("com.plume.vault", "g1", "vault-settings", "", "vault_cfg", 1, true)
	tt.Frame()
	if tt.HasText("有未保存的更改") {
		t.Fatalf("save bar must clear after AckActionResult(true), texts=%q", tt.Texts())
	}
	draft := findSingleDraftForDoc(t, st, "com.plume.vault", "vault_cfg")
	if draft == nil {
		t.Fatal("expected mounted draft")
	}
	secField := draft.fields[draftFieldKey{id: "api_token", kind: uischema.NodeInput}]
	if secField.textSig.Peek() != "" || secField.submittedText != "" || secField.dirty {
		t.Fatalf("secret field must be wiped after AckActionResult(true): val=%q sub=%q dirty=%v",
			secField.textSig.Peek(), secField.submittedText, secField.dirty)
	}
	assertCleanReactive(t, tt)
}

func TestZeroRebuildPreservesFocusAndIMEPreeditAcrossRevisionUpdates(t *testing.T) {
	st := NewState(nil)
	makeDoc := func(rev uint64, statusText, cleanVal, dirtyVal string, insertBefore bool) Surface {
		nodes := []uischema.Node{
			{Kind: uischema.NodeText, Text: statusText},
			{Kind: uischema.NodeBadge, Text: "rev", Tone: uischema.ToneInfo},
			{Kind: uischema.NodeProgress, Label: "进度", Value: float64(rev * 20), Max: 100},
			{Kind: uischema.NodeInput, ID: "clean_in", Label: "干净输入", Value: cleanVal},
			{Kind: uischema.NodeInput, ID: "ime_in", Label: "中文输入", Value: "ime-init"},
			{Kind: uischema.NodeInput, ID: "edit_in", Label: "编辑输入", Value: dirtyVal},
		}
		if insertBefore {
			nodes = append([]uischema.Node{{Kind: uischema.NodeCallout, Key: "extra-note", Title: "新增提示", Text: "前置插槽"}}, nodes...)
		}
		return Surface{
			Owner: "com.plume.live", OwnerName: "实时插件", Generation: "g1", SurfaceID: "live-1", Revision: rev,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotComposerAbove,
				ID:            "live_card",
				Title:         "实时卡片",
				Nodes:         nodes,
			},
		}
	}

	st.SetSurfaces([]Surface{makeDoc(1, "状态一", "srv-1", "init", false)})
	tt := ui.NewTester(func() {
		c := ui.Current()
		p := testPalette(false)
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			st.BuildSlot(uischema.SlotComposerAbove)
		})
	}, 640, 720)
	defer tt.Close()
	tt.Frame()

	// 1. 聚焦编辑输入框并键入前缀。
	if err := tt.Click("编辑输入"); err != nil {
		t.Fatalf("click edit input failed: %v", err)
	}
	tt.Type("-one")
	tt.Frame()

	// 2. 推进到 rev 2（同结构仅更新文本/进度/干净字段发布值）：必须零 Remake，焦点与草稿不受打断。
	remakesBefore := len(tt.Remakes())
	st.SetSurfaces([]Surface{makeDoc(2, "状态二", "srv-2", "srv-overwrite", false)})
	tt.Frame()
	for _, r := range tt.Remakes()[remakesBefore:] {
		if r.Remade() {
			t.Fatalf("same-structure revision update must not remake controls: %s made %d (%s)", r.At, r.Made, r.Cause)
		}
	}
	if !tt.HasText("状态二") || !tt.HasText("40%") {
		t.Fatalf("reactive text/progress did not update: %q", tt.Texts())
	}
	tt.Type("-two")
	tt.Frame()

	draft := findSingleDraftForDoc(t, st, "com.plume.live", "live_card")
	if draft == nil {
		t.Fatal("expected mounted draft")
	}
	if got := draft.fields[draftFieldKey{id: "edit_in", kind: uischema.NodeInput}].textSig.Peek(); got != "init-one-two" {
		t.Fatalf("dirty input lost focus or text across rev update: got %q, want %q", got, "init-one-two")
	}
	if got := draft.fields[draftFieldKey{id: "clean_in", kind: uischema.NodeInput}].textSig.Peek(); got != "srv-2" {
		t.Fatalf("clean sibling input did not follow rev 2 value: got %q, want %q", got, "srv-2")
	}

	// 3. 在前方插入新兄弟节点：按稳定 ID 保留 edit_in 焦点不丢。
	st.SetSurfaces([]Surface{makeDoc(3, "状态三", "srv-3", "srv-overwrite", true)})
	tt.Frame()
	tt.Type("-three")
	tt.Frame()
	if got := draft.fields[draftFieldKey{id: "edit_in", kind: uischema.NodeInput}].textSig.Peek(); got != "init-one-two-three" {
		t.Fatalf("input lost focus when sibling inserted before it: got %q", got)
	}

	// 4. IME 预编辑保护：聚焦干净输入框并进入 Compose 组合态，新修订推送时不得覆写。
	if err := tt.Click("中文输入"); err != nil {
		t.Fatalf("click ime input failed: %v", err)
	}
	tt.Compose("nihao", 5)
	tt.Frame()
	imeField := draft.fields[draftFieldKey{id: "ime_in", kind: uischema.NodeInput}]
	if !imeField.isComposing() {
		t.Fatal("expected TextInputElement.Composing() to report true during IME preedit")
	}
	s4 := makeDoc(4, "状态四", "srv-4", "srv-overwrite", true)
	for i := range s4.Document.Nodes {
		if s4.Document.Nodes[i].ID == "ime_in" {
			s4.Document.Nodes[i].Value = "server-clobber"
		}
	}
	st.SetSurfaces([]Surface{s4})
	tt.Frame()
	if imeField.textSig.Peek() != "ime-init" {
		t.Fatalf("IME composing field must not be overwritten by rev 4, got %q", imeField.textSig.Peek())
	}

	assertCleanReactive(t, tt)
}

func TestPressReplaceReleaseAndUnpaintedKeyboardRejection(t *testing.T) {
	var submitted []recordedSubmission
	st := NewState(func(owner, generation, surfaceID, sessionID string, ev uischema.ActionEvent) error {
		submitted = append(submitted, recordedSubmission{
			owner: owner, gen: generation, surfaceID: surfaceID, sessionID: sessionID, ev: ev,
		})
		return nil
	})

	makeBtnCard := func(docID, actID, label string, rev uint64) Surface {
		return Surface{
			Owner: "com.plume.btn", Generation: "g1", SurfaceID: "btn-surf", Revision: rev,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotComposerAbove,
				ID:            docID,
				Nodes: []uischema.Node{
					{Kind: uischema.NodeButton, ID: actID, Label: label, Style: uischema.StylePrimary},
				},
			},
		}
	}

	st.SetSurfaces([]Surface{makeBtnCard("card_a", "act_old", "执行操作", 1)})
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			st.BuildSlot(uischema.SlotComposerAbove)
		})
	}, 480, 320)
	defer tt.Close()
	tt.Frame()

	// 1. 按下 rev 1 后后台更新到 rev 2 且期间触发了 Frame 重绘，松手仍必须拒绝旧按压。
	rect, ok := tt.Find("执行操作")
	if !ok {
		t.Fatal("cannot find button")
	}
	pt := ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2}
	tt.Press(pt, 0)
	st.SetSurfaces([]Surface{makeBtnCard("card_a", "act_old", "执行操作", 2)})
	tt.Frame()
	tt.Release(pt)
	if len(submitted) != 0 {
		t.Fatalf("press started on rev 1 must be rejected even after Frame drew rev 2: %+v", submitted)
	}

	// 2. 按下 card_a/act_old 后文档被替换为 card_b/act_danger，松手不得把旧点击改投到新动作。
	tt.Press(pt, 0)
	st.SetSurfaces([]Surface{makeBtnCard("card_b", "act_danger", "危险删除", 1)})
	tt.Release(pt)
	if len(submitted) != 0 {
		t.Fatalf("replaced doc between press and release must not retarget click: %+v", submitted)
	}
	tt.Frame()

	// 3. 取消按压后重新点击最新 rev 1 必须正常提交。
	rectB, ok := tt.Find("危险删除")
	if !ok {
		t.Fatal("cannot find replacement button")
	}
	ptB := ui.Point{X: rectB.X + rectB.W/2, Y: rectB.Y + rectB.H/2}
	tt.Press(ptB, 0)
	tt.CancelPress()
	tt.Frame()
	if err := tt.Click("危险删除"); err != nil {
		t.Fatalf("click after cancel failed: %v", err)
	}
	if len(submitted) != 1 || submitted[0].ev.DocumentID != "card_b" || submitted[0].ev.ActionID != "act_danger" {
		t.Fatalf("unexpected click after cancel: %+v", submitted)
	}

	// 4. 后台推送 rev 2 但尚未 Frame 绘制时，键盘 Enter 仍按屏幕上已绘制的 rev 1 核验并拒绝。
	if err := tt.Focus("危险删除"); err != nil {
		t.Fatalf("focus button failed: %v", err)
	}
	st.SetSurfaces([]Surface{makeBtnCard("card_b", "act_danger", "危险删除", 2)})
	tt.Key(0, ui.KeyEnter)
	if len(submitted) != 1 {
		t.Fatalf("unpainted rev 2 must not be submitted via Enter before Frame, got %+v", submitted)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	if len(submitted) != 2 || submitted[1].ev.Revision != 2 {
		t.Fatalf("painted rev 2 must submit on Enter, got %+v", submitted)
	}

	assertCleanReactive(t, tt)
}
