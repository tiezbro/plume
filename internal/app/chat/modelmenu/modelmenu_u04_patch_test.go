// modelmenu_u04_patch_test.go 回归验证 U04/M025：无持久化宿主时模型选择经 PatchSessionSummary 局部补丁且不覆写其他字段。
package modelmenu

import (
	"testing"

	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func TestU04ModelMenuFallbackUsesPatchSessionSummaryAndPreservesOtherFields(t *testing.T) {
	a := &state.App{
		CurrentID: "s1",
		Models: []state.ComposerModel{
			{Id: "native/a", Name: "Model A"},
			{Id: "native/b", Name: "Model B"},
		},
		Sessions: []session.Summary{
			{
				ID:        "s1",
				Title:     "保留标题",
				Pinned:    true,
				Unread:    true,
				ProjectID: "p1",
				CWD:       "/tmp/p1",
				Model:     "native/a",
			},
		},
	}
	a.EnsurePanes().Primary.SessionID = "s1"

	rev0 := a.SessionListRevision()
	ChooseModel(a, nil, 1)
	rev1 := a.SessionListRevision()
	if rev1 != rev0+1 {
		t.Fatalf("无持久化宿主切换模型应经 PatchSessionSummary 推进修订号：before=%d after=%d", rev0, rev1)
	}
	ChooseThinkingEffortForCurrent(a, nil, llm.ThinkingHigh)
	rev2 := a.SessionListRevision()
	if rev2 != rev1+1 {
		t.Fatalf("切换思考档位应经 PatchSessionSummary 推进修订号：before=%d after=%d", rev1, rev2)
	}

	got, ok := a.FindSession("s1")
	if !ok {
		t.Fatal("s1 应仍存在")
	}
	if got.Model != "native/b" || got.ThinkingEffort != string(llm.ThinkingHigh) {
		t.Fatalf("模型或思考档位未更新：got=%+v", got)
	}
	if got.Title != "保留标题" || !got.Pinned || !got.Unread || got.ProjectID != "p1" || got.CWD != "/tmp/p1" {
		t.Fatalf("模型局部补丁不应影响其他侧栏或项目字段：got=%+v", got)
	}

	// 对不存在/已删除的会话 ID 执行回落补丁，不得创建摘要或推进修订号。
	a.CurrentID = "deleted-session"
	a.EnsurePanes().Primary.SessionID = "deleted-session"
	ChooseModel(a, nil, 0)
	if a.SessionListRevision() != rev2 || len(a.Sessions) != 1 {
		t.Fatalf("缺失目标不应修改 Sessions 或推进修订号：rev=%d/%d len=%d", a.SessionListRevision(), rev2, len(a.Sessions))
	}
}
