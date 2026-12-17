// builders.go 提供无副作用的动态分区条目映射辅助（PR/文件图标语义色、去重合并、路径归一化展示）。
package startpane

import (
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// BuildPRSection 将插件缓存的 PR 摘要切片映射为「拉取请求」动态分区快照。
func BuildPRSection(
	prs []state.StartPanePRItem,
	onOpenPR func(key string),
	onViewAll func(),
) SectionSnapshot {
	if len(prs) == 0 {
		return SectionSnapshot{ID: SectionPullRequests}
	}
	items := make([]SectionItem, 0, len(prs))
	running := false
	for _, raw := range prs {
		pr := raw
		ic := icons.GitPullRequest
		icColFn := func(cur theme.Palette) s.Color { return cur.Ok }
		switch pr.State {
		case "draft":
			ic = icons.GitPullRequestDraft
			icColFn = func(cur theme.Palette) s.Color { return cur.InkFaint }
		case "merged":
			ic = icons.GitMerge
			icColFn = func(cur theme.Palette) s.Color { return cur.Accent }
		case "closed":
			ic = icons.GitPullRequestClosed
			icColFn = func(cur theme.Palette) s.Color { return cur.Danger }
		}
		tone := ToneNeutral
		itemRunning := false
		switch pr.CheckState {
		case "success":
			tone = ToneOK
		case "failure":
			tone = ToneDanger
		case "pending":
			tone = ToneWarn
			itemRunning = true
			running = true
		}
		title := pr.Title
		if title == "" {
			title = fmt.Sprintf("PR #%d", pr.Number)
		}
		key := pr.Key
		items = append(items, SectionItem{
			Key:        key,
			Title:      title,
			Subtitle:   pr.Repo,
			Trailing:   fmt.Sprintf("#%d", pr.Number),
			Tooltip:    fmt.Sprintf("#%d %s (%s)", pr.Number, title, pr.Repo),
			SearchText: fmt.Sprintf("%s #%d %s", pr.Repo, pr.Number, title),
			Icon:       ic,
			IconColor:  icColFn,
			Tone:       tone,
			Running:    itemRunning,
			OnClick: func() {
				if onOpenPR != nil {
					onOpenPR(key)
				}
			},
		})
	}
	return SectionSnapshot{
		ID:         SectionPullRequests,
		Items:      items,
		TotalCount: len(items),
		Running:    running,
		OnViewAll:  onViewAll,
	}
}

// FileIconForName 返回精准的语言/文档 Lucide 图标（与项目文件树、Diff 面板图标体系一致）。
func FileIconForName(name string) *ui.SVG {
	look := icons.FileLookFor(filepath.Base(strings.TrimSpace(name)), false, false)
	if look.Icon != nil {
		return look.Icon
	}
	return icons.FileText
}

// BuildFileItemWithScratch 构造带精准文件图标、文件名主标题与相对目录灰字副标题的统一文件条目；
// 若位于当前会话 scratch 根目录内，则将副标题简洁展示为 `scratch/...` 且点击直达磁盘路径。
func BuildFileItemWithScratch(
	keyPrefix, absPath, cwd, scratchRoot, statusTag string,
	tone ItemTone,
	onOpen func(path string),
) SectionItem {
	name, dir := SplitFileDisplayWithScratch(absPath, cwd, scratchRoot)
	if name == "" {
		name = absPath
	}
	target := absPath
	return SectionItem{
		Key:        keyPrefix + "-" + filepath.ToSlash(target),
		Title:      name,
		Subtitle:   dir,
		Trailing:   statusTag,
		Tooltip:    target,
		SearchText: target + " " + dir + " " + name,
		Icon:       FileIconForName(name),
		Tone:       tone,
		OnClick: func() {
			if onOpen != nil {
				onOpen(target)
			}
		},
	}
}
