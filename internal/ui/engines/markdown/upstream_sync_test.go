// upstream_sync_test.go 覆盖从 MyGo beta.13 回移的流式增量解析、任务项缓存、HardBreaks 复制与代码块 TabSize 回归测试。
package markdown

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestUpstreamSyncStreamAppendAndCompleteTail(t *testing.T) {
	src := ui.NewSignal("")
	done := ui.NewSignal(false)
	var v *ViewElement
	opts := &Options{
		Reveal: &Reveal{
			Unit:         ByWord,
			Direct:       true,
			CompleteTail: true,
			Fade:         -1,
		},
	}
	tt := ui.NewTester(func() {
		v = Stream(src, done, opts)
	}, 600, 300)

	src.Set("Hello **wor")
	tt.Frame()
	if got := v.st.doc.Source(); !strings.Contains(got, "**wor**") {
		t.Fatalf("CompleteTail 应修补未闭合加粗，实际 doc=%q", got)
	}

	src.Set("Hello **world**!")
	tt.Frame()
	done.Set(true)
	tt.Frame()
	if got := v.st.doc.Source(); got != "Hello **world**!" {
		t.Fatalf("流式结束后应收敛为原文，实际 doc=%q", got)
	}

	// 同首字节就地编辑不递增 gen，切换首字节的新文档递增 gen。
	genBefore := v.st.gen
	src.Set("Hello updated!")
	tt.Frame()
	if v.st.gen != genBefore {
		t.Fatalf("同首字节编辑不应递增 gen：before=%d after=%d", genBefore, v.st.gen)
	}
	src.Set("Different document")
	tt.Frame()
	if v.st.gen != genBefore+1 {
		t.Fatalf("切换首字节文档应递增 gen：before=%d after=%d", genBefore, v.st.gen)
	}
	assertCleanTester(t, tt)
}

func TestUpstreamSyncStreamPureAppendPath(t *testing.T) {
	src := ui.NewSignal("First line\n")
	done := ui.NewSignal(false)
	var v *ViewElement
	opts := &Options{
		Reveal: &Reveal{
			Unit: ByWord,
			Fade: 100 * time.Millisecond,
		},
	}
	tt := ui.NewTester(func() {
		v = Stream(src, done, opts)
	}, 600, 300)
	tt.Advance(200 * time.Millisecond)

	verBefore := v.st.docVersion
	// 仅淡入推进但文本未变时不应重复解析递增 docVersion。
	tt.Advance(16 * time.Millisecond)
	if v.st.docVersion != verBefore {
		t.Fatalf("文本未变时不应递增 docVersion：before=%d after=%d", verBefore, v.st.docVersion)
	}

	src.Set("First line\nSecond paragraph appended.")
	tt.Advance(500 * time.Millisecond)
	done.Set(true)
	tt.Advance(200 * time.Millisecond)
	if got := v.st.doc.Source(); got != "First line\nSecond paragraph appended." {
		t.Fatalf("纯追加路径结果不符：got=%q", got)
	}
	if !v.Revealed().Peek() {
		t.Fatalf("流式结束且推进后应已完全显露")
	}
	assertCleanTester(t, tt)
}

func TestUpstreamSyncTaskListLazyLineAndLabelCache(t *testing.T) {
	src := ui.NewSignal("# Tasks\n\n- [ ] Alpha\n- [x] Beta\n")
	var gotLine int
	var gotChecked bool
	var clicks int
	opts := &Options{
		OnTask: func(line int, checked bool) {
			clicks++
			gotLine = line
			gotChecked = checked
		},
	}
	var v *ViewElement
	tt := ui.NewTester(func() {
		v = View(src, opts)
	}, 600, 300)
	tt.Frame()

	// 点击第一项（第 3 行）应惰性算出 1-based 行号 3 并请求勾选。
	tt.Click("Alpha")
	if clicks != 1 || gotLine != 3 || !gotChecked {
		t.Fatalf("点击第一项期望 (clicks=1, line=3, checked=true)，实际 (%d, %d, %v)", clicks, gotLine, gotChecked)
	}

	// 编辑第二项文案后，其缓存的无障碍标签应及时更新。
	src.Set("# Tasks\n\n- [ ] Alpha\n- [x] Beta updated\n")
	tt.Frame()
	listRow := v.st.root.kids.Peek()[1]
	secondItem := listRow.kids.Peek()[1]
	if got := secondItem.label.Peek(); got != "Beta updated" {
		t.Fatalf("任务项文案更新后标签应刷新：got=%q", got)
	}

	tt.Click("Beta updated")
	if clicks != 2 || gotLine != 4 || gotChecked {
		t.Fatalf("点击第二项期望 (clicks=2, line=4, checked=false)，实际 (%d, %d, %v)", clicks, gotLine, gotChecked)
	}
	assertCleanTester(t, tt)
}

func TestUpstreamSyncHardBreaksCopyMarkdown(t *testing.T) {
	mdSrc := "first line\nsecond line\r\nthird line\n\n```go\na := 1\nb := 2\n```\n"
	var softView, hardView *ViewElement
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			softView = View(mdSrc, &Options{HardBreaks: false})
			hardView = View(mdSrc, &Options{HardBreaks: true})
		})
	}, 600, 400)
	tt.Frame()

	if got := softView.st.copyMarkdown(nil); got != mdSrc {
		t.Fatalf("HardBreaks=false 应原样复制源码：got=%q", got)
	}
	wantFull := "first line\\\nsecond line\\\nthird line\n\n```go\na := 1\nb := 2\n```\n"
	if got := hardView.st.copyMarkdown(nil); got != wantFull {
		t.Fatalf("HardBreaks=true 整篇复制应保留段落软换行为硬换行且不改代码块：\ngot =%q\nwant=%q", got, wantFull)
	}

	// 局部选区复制也应把段落软换行转为 \\\n。
	var paraElem ui.Element
	for _, n := range hardView.st.elems {
		if n.row != nil && n.row.i == 1 {
			paraElem = n.el
			break
		}
	}
	if !paraElem.Valid() {
		t.Fatal("未找到首个段落元素")
	}
	paraText := "first line\nsecond line\nthird line"
	part := ui.SelectedText{Element: paraElem, Text: paraText, Start: 6, End: 17} // "line\nsecond"
	if got := hardView.st.copyMarkdown([]ui.SelectedText{part}); got != "line\\\nsecond" {
		t.Fatalf("HardBreaks=true 局部选区复制结果不符：got=%q", got)
	}
	assertCleanTester(t, tt)
}

func TestUpstreamSyncCodeBlockTabSize(t *testing.T) {
	src := "```go\n\tx\n```\n"
	var defBox, tab2Box ui.Element
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(500)).Children(func() {
			defBox = ui.Box().Children(func() {
				View(src, &Options{
					CodeBlock: func(b *CodeBlockView) {
						if b.tabSize() != 4 {
							t.Errorf("默认 tabSize = %v, want 4", b.tabSize())
						}
						DefaultCodeBlock(b)
					},
				})
			})
			tab2Box = ui.Box().Children(func() {
				View(src, &Options{
					CodeBlock: func(b *CodeBlockView) {
						b.TabSize = 2
						if b.tabSize() != 2 {
							t.Errorf("自定义 tabSize = %v, want 2", b.tabSize())
						}
						DefaultCodeBlock(b)
					},
				})
			})
		})
	}, 500, 300)
	tt.Frame()
	if !defBox.Valid() || !tab2Box.Valid() {
		t.Fatal("代码块容器应有效挂载")
	}
	assertCleanTester(t, tt)
}
