// collect_workspace.go 聚合内容/工作区类动态分区快照（文档、产物、链接、修改的文件、上传内容、使用过的技能）。
package startpane

import (
	"fmt"
	"strings"

	"plume/internal/app/state"
	"plume/internal/app/state/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/ui/tokens/icons"
)

func collectDocumentsSection(paths []string, cwd, scratchRoot string, cb CollectCallbacks) SectionSnapshot {
	if len(paths) == 0 {
		return SectionSnapshot{ID: SectionDocuments}
	}
	items := make([]SectionItem, 0, len(paths))
	for _, p := range paths {
		items = append(items, BuildFileItemWithScratch("doc", p, cwd, scratchRoot, "", ToneNeutral, cb.OpenFilePreview))
	}
	return SectionSnapshot{
		ID:         SectionDocuments,
		Items:      items,
		TotalCount: len(items),
	}
}

func collectArtifactsSection(cwd, scratchRoot string, plug state.StartPanePluginSnapshot, artifactPaths []string, cb CollectCallbacks) SectionSnapshot {
	var items []SectionItem
	for _, raw := range plug.PreviewArtifacts {
		art := raw
		snapID := art.ID
		snapSID := art.SessionID
		trailing := ""
		if art.Draft {
			trailing = "draft"
		}
		items = append(items, SectionItem{
			Key:        "preview-" + snapID,
			Title:      art.Title,
			Trailing:   trailing,
			SearchText: art.Title,
			Icon:       icons.LayoutGrid,
			OnClick: func() {
				if cb.OpenPreviewArtifact != nil {
					cb.OpenPreviewArtifact(snapSID, snapID)
					return
				}
				if cb.LaunchKind != nil {
					cb.LaunchKind(state.PanelTabKind("preview"))
				}
			},
		})
	}
	if len(plug.ImageArtifacts) > 0 {
		imgContents := make([]llm.Content, 0, len(plug.ImageArtifacts))
		for _, img := range plug.ImageArtifacts {
			imgContents = append(imgContents, llm.Content{Type: "image", Path: img.FullPath, Name: img.Title})
		}
		for idx, raw := range plug.ImageArtifacts {
			img := raw
			i := idx
			items = append(items, SectionItem{
				Key:        "img-" + img.ID,
				Title:      img.Title,
				Trailing:   img.SizeLabel,
				Tooltip:    img.FullPath,
				SearchText: img.Title + " " + img.FullPath,
				Icon:       icons.FileImage,
				OnClick: func() {
					if cb.OpenImagesLightbox != nil {
						cb.OpenImagesLightbox(imgContents, i)
						return
					}
					if cb.OpenFilePreview != nil {
						cb.OpenFilePreview(img.FullPath)
					}
				},
			})
		}
	}
	for _, fp := range artifactPaths {
		items = append(items, BuildFileItemWithScratch("art", fp, cwd, scratchRoot, "", ToneNeutral, cb.OpenFilePreview))
	}
	return SectionSnapshot{
		ID:         SectionArtifacts,
		Items:      items,
		TotalCount: len(items),
	}
}

func collectLinksSection(shiftHeld func() bool, sid, cwd string, browserLinks []state.StartPaneLinkItem, msgLinks []string, cb CollectCallbacks) SectionSnapshot {
	seen := map[string]struct{}{}
	var items []SectionItem
	addLink := func(title, rawURL string) {
		u := strings.TrimSpace(rawURL)
		if u == "" {
			return
		}
		if _, dup := seen[u]; dup {
			return
		}
		seen[u] = struct{}{}
		disp, host := FormatLinkDisplay(title, u)
		target := u
		items = append(items, SectionItem{
			Key:        "link-" + target,
			Title:      disp,
			Subtitle:   host,
			Tooltip:    target,
			SearchText: title + " " + target,
			Icon:       icons.Globe,
			OnClick: func() {
				shift := shiftHeld()
				if cb.OpenURL != nil {
					_ = cb.OpenURL(target, sid, shift)
					return
				}
				if cb.OpenBrowserOmnibox != nil {
					cb.OpenBrowserOmnibox(sid, cwd, target)
				}
			},
		})
	}
	for _, b := range browserLinks {
		addLink(b.Title, b.URL)
	}
	for _, u := range msgLinks {
		addLink("", u)
	}
	return SectionSnapshot{
		ID:         SectionLinks,
		Items:      items,
		TotalCount: len(items),
	}
}

func collectModifiedFilesSection(
	delivery *workflow.DeliveryCache, workspace *state.WorkspaceUIState,
	sid, cwd, scratchRoot string, editedPaths []string, cb CollectCallbacks,
) SectionSnapshot {
	seen := map[string]struct{}{}
	var items []SectionItem
	addMod := func(absPath, tag string, tone ItemTone) {
		abs := ResolveSessionPath(absPath, cwd, scratchRoot)
		if abs == "" {
			return
		}
		if _, dup := seen[abs]; dup {
			return
		}
		seen[abs] = struct{}{}
		items = append(items, BuildFileItemWithScratch("mod", abs, cwd, scratchRoot, tag, tone, cb.OpenFilePreview))
	}

	if delivery != nil && sid != "" {
		for _, ent := range delivery.Entries {
			if ent == nil || ent.SessionID != sid {
				continue
			}
			for _, f := range ent.Summary.Files {
				tag, tone := "M", ToneWarn
				switch {
				case f.Added > 0 && f.Removed == 0:
					tag, tone = "A", ToneOK
				case f.Removed > 0 && f.Added == 0:
					tag, tone = "D", ToneDanger
				}
				addMod(f.Path, tag, tone)
			}
		}
	}
	for _, fp := range editedPaths {
		addMod(fp, "M", ToneWarn)
	}

	var gitChanges []gitutil.FileChange
	if cwd != "" && workspace.WorkspaceCache != nil {
		if ent := workspace.WorkspaceCache[cwd]; ent != nil && ent.HasGit && ent.GitStatus.IsRepo {
			gitChanges = ent.GitStatus.Changes
		}
	}
	for _, ch := range gitChanges {
		tag, tone := gitChangeBadge(ch)
		addMod(ch.Path, tag, tone)
	}

	var onViewAll func()
	if cb.CanOpenGitPanel && cb.OpenGitPanel != nil {
		onViewAll = cb.OpenGitPanel
	}
	return SectionSnapshot{
		ID:         SectionModifiedFiles,
		Items:      items,
		TotalCount: len(items),
		OnViewAll:  onViewAll,
	}
}

func gitChangeBadge(ch gitutil.FileChange) (string, ItemTone) {
	if ch.Untracked || ch.Index == 'A' {
		return "A", ToneOK
	}
	if ch.Index == 'D' || ch.WorkTree == 'D' {
		return "D", ToneDanger
	}
	if ch.Index == 'R' {
		return "R", ToneAccent
	}
	return "M", ToneWarn
}

func collectUploadsSection(cwd, scratchRoot string, images []llm.Content, files []string, cb CollectCallbacks) SectionSnapshot {
	var items []SectionItem
	for idx, raw := range images {
		img := raw
		i := idx
		title := strings.TrimSpace(img.Name)
		if title == "" {
			title = strings.TrimSpace(img.Label)
		}
		sub := ""
		if p := strings.TrimSpace(img.SourcePath); p != "" {
			n, d := SplitFileDisplay(p, cwd)
			if title == "" {
				title = n
			}
			sub = d
		} else if p := strings.TrimSpace(img.Path); p != "" {
			n, d := SplitFileDisplay(p, cwd)
			if title == "" {
				title = n
			}
			sub = d
		}
		if title == "" {
			title = fmt.Sprintf("Image #%d", idx+1)
		}
		items = append(items, SectionItem{
			Key:        fmt.Sprintf("up-img-%d", idx),
			Title:      title,
			Subtitle:   sub,
			Tooltip:    img.Path,
			SearchText: title + " " + img.Path,
			Icon:       icons.Image,
			OnClick: func() {
				if cb.OpenImagesLightbox != nil {
					cb.OpenImagesLightbox(images, i)
					return
				}
				if cb.OpenFilePreview != nil && strings.TrimSpace(img.Path) != "" {
					cb.OpenFilePreview(img.Path)
				}
			},
		})
	}
	for _, fp := range files {
		items = append(items, BuildFileItemWithScratch("up-file", fp, cwd, scratchRoot, "", ToneNeutral, cb.OpenFilePreview))
	}
	return SectionSnapshot{
		ID:         SectionUploads,
		Items:      items,
		TotalCount: len(items),
	}
}

func collectSkillsUsedSection(skills []state.LocalSkill, skillNames []string, cb CollectCallbacks) SectionSnapshot {
	if len(skillNames) == 0 {
		return SectionSnapshot{ID: SectionSkillsUsed}
	}
	metaByName := make(map[string]state.LocalSkill, len(skills))
	for _, skill := range skills {
		key := strings.ToLower(strings.TrimSpace(skill.Name))
		if key != "" {
			metaByName[key] = skill
		}
	}
	items := make([]SectionItem, 0, len(skillNames))
	for _, raw := range skillNames {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		meta := metaByName[strings.ToLower(name)]
		skillPath := strings.TrimSpace(meta.Path)
		items = append(items, SectionItem{
			Key:        "skill-" + strings.ToLower(name),
			Title:      name,
			Tooltip:    meta.Description,
			SearchText: name + " " + meta.Description + " " + skillPath,
			Icon:       icons.FileText,
			OnClick: func() {
				if skillPath != "" && cb.OpenFilePreview != nil {
					cb.OpenFilePreview(skillPath)
				}
			},
		})
	}
	return SectionSnapshot{
		ID:         SectionSkillsUsed,
		Items:      items,
		TotalCount: len(items),
	}
}
