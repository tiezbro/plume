// scratch_dedup_test.go 覆盖 UI-17：验证「开始」面板对同一会话内 scratch:// 虚拟路径、单斜杠变形、行区间后缀与物理绝对路径的规范化去重与简洁展示。
package startpane_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"plume/internal/app/panel/frame/startpane"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/workspace/filechanges"
)

func TestUI17StartPaneDeduplicatesScratchVirtualAndPhysicalPaths(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "plume-data")
	sid := "sess-ui17-dedup"
	physCh1 := filepath.Join(dataDir, "scratch", sid, "paper", "ch01.md")
	physCh2 := filepath.Join(dataDir, "scratch", sid, "paper", "ch02.md")

	inWrite1, _ := json.Marshal(map[string]any{"path": "scratch://paper/ch01.md", "content": "# ch1"})
	inEdit1, _ := json.Marshal(map[string]any{"path": "scratch:/paper/ch01.md", "old_string": "a", "new_string": "b"})
	inRead1, _ := json.Marshal(map[string]any{"path": "SCRATCH://paper/ch01.md:1-80"})
	inWrite2, _ := json.Marshal(map[string]any{"path": "scratch://paper/ch02.md", "content": "# ch2"})
	inEscape, _ := json.Marshal(map[string]any{"path": "scratch://../../hooks.json", "content": "{}"})

	sv := &state.SessionView{
		Id: sid,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "写两章草稿"},
			{
				Id:  2,
				Seq: 1,
				ToolCalls: []*state.ToolCallEntry{
					{Id: "tc-1", Name: "write", Input: inWrite1, DiffPath: physCh1, Done: true},
					{Id: "tc-2", Name: "edit", Input: inEdit1, DiffPath: physCh1, Done: true},
					{Id: "tc-3", Name: "read", Input: inRead1, Done: true},
					{Id: "tc-4", Name: "write", Input: inWrite2, Done: true},
					{Id: "tc-5", Name: "write", Input: inEscape, Done: true},
				},
			},
		},
		TouchedFiles: map[string]bool{
			physCh1: true,
			"/legacy/home/.plume-mygo/scratch/" + sid + "/paper/ch01.md": true,
			"scratch://paper/ch01.md":                                    true,
		},
	}

	a := &state.App{
		DataDir:   dataDir,
		CurrentID: sid,
		Views:     map[string]*state.SessionView{sid: sv},
	}
	a.AgentRuntime.Workflow.Delivery = &statewf.DeliveryCache{
		Entries: map[string]*statewf.DeliveryEntry{
			sid + ":1": {
				SessionID: sid,
				Summary: filechanges.Summary{
					Files: []filechanges.ChangedFile{
						{Path: physCh1, Added: 24},
						{Path: "scratch://paper/ch01.md", Added: 10},
					},
				},
			},
		},
	}

	var opened []string
	var sp state.StartPaneState
	var cache startpane.HarvestCache
	sections := startpane.CollectAllSections(a, &sp, &cache, sid, "/workspace/demo", state.StartPanePluginSnapshot{}, startpane.CollectCallbacks{
		OpenFilePreview: func(path string) { opened = append(opened, path) },
	})

	findSec := func(id startpane.SectionID) startpane.SectionSnapshot {
		for _, sec := range sections {
			if sec.ID == id {
				return sec
			}
		}
		t.Fatalf("未找到分区 %s", id)
		return startpane.SectionSnapshot{}
	}

	docs := findSec(startpane.SectionDocuments)
	if docs.TotalCount != 2 || len(docs.Items) != 2 {
		t.Fatalf("文档分区应严格去重为 2 项（ch01.md + ch02.md），实际=%d items=%+v", docs.TotalCount, docs.Items)
	}
	mods := findSec(startpane.SectionModifiedFiles)
	if mods.TotalCount != 2 || len(mods.Items) != 2 {
		t.Fatalf("修改的文件分区应严格去重为 2 项（ch01.md + ch02.md），实际=%d items=%+v", mods.TotalCount, mods.Items)
	}

	for _, sec := range []startpane.SectionSnapshot{docs, mods} {
		for _, it := range sec.Items {
			if it.Subtitle != "scratch/paper" {
				t.Fatalf("分区 %s 条目 %q 副标题应简洁展示为 scratch/paper，实际=%q", sec.ID, it.Title, it.Subtitle)
			}
		}
	}

	docs.Items[0].OnClick()
	docs.Items[1].OnClick()
	if len(opened) != 2 || opened[0] != physCh1 || opened[1] != physCh2 {
		t.Fatalf("点击文档预览应打开规范物理绝对路径 [%q, %q]，实际=%v", physCh1, physCh2, opened)
	}
}
