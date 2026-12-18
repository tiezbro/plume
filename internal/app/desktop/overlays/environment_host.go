// environment_host.go 承载会话右上角环境卡片的宿主装配、本机编辑器目标读取、会话引用采集与顶栏开关/浮层挂载。
package overlays

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/desktop/media"
	envreg "plume/internal/app/desktop/overlays/environment"
	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
)

func (a *view) focusMainWindowIf(fromPopout bool) {
	if !fromPopout {
		return
	}
	if a.app.RT.HasDispatch() {
		a.app.RT.Dispatch(func() {})
	}
	if a.app.Host.FocusMainWindow != nil {
		a.app.Host.FocusMainWindow()
	}
}

// environmentOpenTargets 从同一份缓存快照组装「打开方式」列表和默认目标。
func (a *view) environmentOpenTargets(m locales.Messages) ([]envview.OpenTarget, string) {
	eds, _ := kit.CachedInstalledEditors()
	targets := make([]envview.OpenTarget, 0, len(eds)+1)
	for _, ed := range eds {
		targets = append(targets, envview.OpenTarget{
			ID:    ed.ID,
			Label: ed.Name,
			Icon:  ed.Bitmap,
		})
	}
	targets = append(targets, envview.OpenTarget{
		ID:    kit.PreferredEditorReveal,
		Label: kit.PreferredEditorRevealLabel(m),
	})

	if editor, ok := kit.SelectPreferredEditor(eds, a.app.Prefs.PreferredEditor); ok {
		return targets, editor.ID
	}
	return targets, kit.PreferredEditorReveal
}

func (a *view) openCWDWithTarget(targetID, cwd string) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return
	}
	if targetID == kit.PreferredEditorReveal {
		mygo.Shell.ShowItemInFolder(cwd)
		return
	}
	editors := kit.DetectInstalledEditors()
	editor, found := kit.SelectPreferredEditor(editors, a.app.Prefs.PreferredEditor)
	for _, candidate := range editors {
		if candidate.ID == targetID {
			editor, found = candidate, true
			break
		}
	}
	if found {
		if err := kit.OpenPathInEditor(editor, cwd, 0); err != nil {
			a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
		}
		return
	}
	a.app.OpenLocalPath(cwd)
}

func (a *view) saveEnvironmentCardPrefs(next envview.Prefs) {
	norm := next.Normalized()
	a.app.Prefs.EnvironmentCard = &norm
	a.app.SavePreferences()
	mainWin := a.app.MainWindow()
	mainWin.NotifyEnvCardChanged()
	if curWin := a.app.CurrentWindow(); curWin != nil && curWin != mainWin {
		curWin.NotifyEnvCardChanged()
	}
	a.app.Signals.Notify(kit.DomainSettings)
}

// populateEnvironmentRefHost 从当前会话消息流按序去重采集文件引用与图片缩略图（零同步磁盘 I/O）并挂接预览/灯箱回调。
func (a *view) populateEnvironmentRefHost(host *envview.Host, sv *state.SessionView) {
	if host == nil || sv == nil || len(sv.Messages) == 0 {
		return
	}
	seenFiles := make(map[string]struct{})
	seenImages := make(map[string]struct{})
	var refFiles []envview.ReferenceFile
	var refImages []envview.ReferenceImage
	var dedupedImages []llm.Content
	var approvedPlans []envview.ApprovedPlanRef

	addImage := func(img llm.Content) {
		path, data := strings.TrimSpace(img.Path), strings.TrimSpace(img.Data)
		key := path
		if key == "" {
			key = data
		}
		if key == "" {
			return
		}
		if _, dup := seenImages[key]; dup {
			return
		}
		seenImages[key] = struct{}{}
		var bmp *ui.Bitmap
		if path != "" {
			bmp, _ = media.MediaThumbBitmapState(a.app, path, state.MediaThumbSmallMax)
		} else {
			bmp, _ = a.inlineImageBitmapState(data)
		}
		imgName := strings.TrimSpace(img.Name)
		if imgName == "" {
			imgName = strings.TrimSpace(img.Label)
		}
		if imgName == "" && strings.TrimSpace(img.SourcePath) != "" {
			imgName = filepath.Base(strings.TrimSpace(img.SourcePath))
		}
		refImages = append(refImages, envview.ReferenceImage{Key: key, Name: imgName, Bitmap: bmp})
		dedupedImages = append(dedupedImages, img)
	}

	for _, msg := range sv.Messages {
		if msg == nil {
			continue
		}
		if msg.Mine {
			for _, f := range msg.FileRefs {
				p := strings.TrimSpace(f.Path)
				if p == "" {
					continue
				}
				if _, dup := seenFiles[p]; dup {
					continue
				}
				seenFiles[p] = struct{}{}
				name := strings.TrimSpace(f.Name)
				if name == "" {
					name = filepath.Base(p)
				}
				refFiles = append(refFiles, envview.ReferenceFile{Name: name, Path: p})
			}
			for _, img := range msg.Images {
				addImage(img)
			}
		}
		for _, img := range msg.ToolImages {
			addImage(img)
		}
	}

	if cachedPlans := a.cachedApprovedPlansForEnv(sv); len(cachedPlans) > 0 {
		approvedPlans = make([]envview.ApprovedPlanRef, 0, len(cachedPlans))
		for _, pl := range cachedPlans {
			approvedPlans = append(approvedPlans, envview.ApprovedPlanRef{
				Title:    pl.Title,
				FilePath: pl.File,
				Markdown: pl.Plan,
			})
		}
	}

	host.RefFiles = refFiles
	host.RefImages = refImages
	host.ApprovedPlans = approvedPlans
	popoutPaneID := a.app.WindowPopoutPaneID()
	fromPopout := popoutPaneID != ""
	if len(refFiles) > 0 {
		host.OnOpenFile = func(path string) {
			if a.host.OpenFilePreview != nil {
				a.host.OpenFilePreview(path)
			}
			a.focusMainWindowIf(fromPopout)
		}
	}
	if len(dedupedImages) > 0 {
		host.OnOpenImage = func(index int) { a.openContentImagesLightboxFor(popoutPaneID, dedupedImages, index) }
	}
	if len(approvedPlans) > 0 && a.host.OpenPlanPanel != nil {
		sid := sv.Id
		host.OnOpenPlan = func(pl envview.ApprovedPlanRef) {
			a.host.OpenPlanPanel(sid, "", pl.Title, pl.FilePath, pl.Markdown)
			a.focusMainWindowIf(fromPopout)
		}
	}
}

func (a *view) cachedApprovedPlansForEnv(sv *state.SessionView) []statewf.ApprovedPlanEntry {
	if sv == nil {
		return nil
	}
	var sigBuf strings.Builder
	fmt.Fprintf(&sigBuf, "m:%d", len(sv.Messages))
	for i, msg := range sv.Messages {
		if msg == nil || msg.Mine {
			continue
		}
		for j, tc := range msg.ToolCalls {
			if tc != nil && tc.Name == "submit_plan" && !tc.IsError && len(tc.Details) > 0 {
				fmt.Fprintf(&sigBuf, "|%d:%d:%s:%d", i, j, tc.Id, len(tc.Details))
			}
		}
	}
	sig := sigBuf.String()
	sid := sv.UiKey()
	a.app.AgentRuntime.Workflow.EnsureInit()
	if cached, ok := a.app.AgentRuntime.Workflow.ApprovedPlansCache[sid]; ok && cached.Signature == sig {
		return cached.Items
	}
	var out []statewf.ApprovedPlanEntry
	for _, msg := range sv.Messages {
		if msg == nil || msg.Mine {
			continue
		}
		for _, tc := range msg.ToolCalls {
			if tc == nil || tc.Name != "submit_plan" || tc.IsError || len(tc.Details) == 0 {
				continue
			}
			var det workflow.PlanDetails
			if json.Unmarshal(tc.Details, &det) == nil && det.Status == "approved" {
				out = append(out, statewf.ApprovedPlanEntry{
					ToolCallID: tc.Id,
					Title:      det.Title,
					Plan:       det.Plan,
					File:       det.File,
					Notes:      det.Notes,
					Handoff:    det.Handoff,
					Model:      det.HandoffModel,
				})
			}
		}
	}
	a.app.AgentRuntime.Workflow.ApprovedPlansCache[sid] = statewf.ApprovedPlansCacheEntry{
		Signature: sig,
		Items:     out,
	}
	return out
}

func (a *view) environmentHostFor(
	m locales.Messages,
	sessionID string,
	sv *state.SessionView,
	envState *envview.State,
	envRt *envview.RuntimeState,
	includeDetails bool,
) envview.Host {
	win := a.app.CurrentWindow()
	if envState == nil {
		envState = &win.EnvCard
	}
	if envRt == nil {
		envRt = &win.EnvRuntime
	}
	cwd := a.app.SessionCWD(sessionID)
	proj := a.app.ProjectForSession(sessionID)
	host := envview.Host{
		ContextHost: envview.ContextHost{
			SessionID:  sessionID,
			CWD:        cwd,
			HasProject: proj != nil,
			Running:    a.app.IsRunning(sessionID),
			Reduced:    a.app.ReduceMotion(),
			Prefs: func() envview.Prefs {
				_ = a.app.Signals.Watch(kit.DomainSettings)
				_ = win.OverlaySignals().EnvCardRev.Get()
				return a.app.Prefs.EnvironmentCardPrefs()
			},
			OnSavePrefs:     a.saveEnvironmentCardPrefs,
			Mode:            envview.ResolveCardMode(envState.LastStageWidth),
			HasOpenSubMenu:  func() bool { return envRt.ScriptsMenuOpen || envRt.PluginsMenuOpen },
			OnCloseSubMenus: func() { envRt.CloseMenus() },
		},
	}
	if !includeDetails {
		return host
	}
	host.OpenTargets, host.SelectedOpenID = a.environmentOpenTargets(m)
	host.OnOpenProject = a.openCWDWithTarget
	host.OnSelectOpenTarget = func(targetID string) {
		a.app.Prefs.PreferredEditor = strings.TrimSpace(targetID)
		a.app.SavePreferences()
		if a.host.NotifyPopoutWindows != nil {
			a.host.NotifyPopoutWindows()
		}
	}
	if a.host.PopulateEnvironmentGitHost != nil {
		a.host.PopulateEnvironmentGitHost(&host, cwd)
	}
	a.populateEnvironmentRefHost(&host, sv)
	return host
}

const repoScriptsCacheTTL = 10 * time.Second

// loadCachedImportableScripts 异步只读缓存仓库根目录 .plume/scripts.json 中的可导入脚本，
// 绝不每帧扫盘且绝不自动执行；已配置的脚本按名称去重过滤。
func (a *view) loadCachedImportableScripts(projectRoot string, configured []corescripts.ProjectScript) []corescripts.ProjectScript {
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		return nil
	}
	cache := &a.app.AgentRuntime.RepoScriptsCache
	fresh := cache.Root == root && !cache.At.IsZero() && time.Since(cache.At) < repoScriptsCacheTTL
	if !fresh && (!cache.Loading || cache.Root != root) {
		if cache.Root != root {
			cache.Root = root
			cache.Scripts = nil
			cache.At = time.Time{}
		}
		cache.Gen++
		gen := cache.Gen
		if !a.app.RT.HasDispatch() {
			res := corescripts.LoadRepoScripts(root)
			cache.Scripts = res.Scripts
			cache.At = time.Now()
			cache.Loading = false
		} else {
			cache.Loading = true
			update := a.app.RT.Dispatch
			go func() {
				res := corescripts.LoadRepoScripts(root)
				update(func() {
					if a.app.AgentRuntime.RepoScriptsCache.Gen != gen {
						return
					}
					a.app.AgentRuntime.RepoScriptsCache.Scripts = res.Scripts
					a.app.AgentRuntime.RepoScriptsCache.At = time.Now()
					a.app.AgentRuntime.RepoScriptsCache.Loading = false
					a.app.NotifyAllEnvCardsChanged()
				})
			}()
		}
	}
	if cache.Root != root || len(cache.Scripts) == 0 {
		return nil
	}
	return corescripts.FilterImportableScripts(configured, cache.Scripts)
}

func collectOverviewSkillsUsed(sv *state.SessionView, cwd string) []envreg.SkillItem {
	if sv == nil || len(sv.Messages) == 0 {
		return nil
	}
	idxByName := map[string]int{}
	var out []envreg.SkillItem
	add := func(name, fp string) {
		name = strings.TrimSpace(name)
		fp = strings.TrimSpace(fp)
		if name == "" {
			return
		}
		disp := shortenOverviewSkillPath(fp, cwd)
		low := strings.ToLower(name)
		if idx, exists := idxByName[low]; exists {
			if out[idx].FilePath == "" && fp != "" {
				out[idx].FilePath = fp
				out[idx].DisplayPath = disp
			}
			return
		}
		idxByName[low] = len(out)
		out = append(out, envreg.SkillItem{Name: name, FilePath: fp, DisplayPath: disp})
	}
	for _, msg := range sv.Messages {
		if msg == nil {
			continue
		}
		if msg.Mine {
			for _, sk := range extractEnvDollarSkills(msg.Text) {
				add(sk, "")
			}
		}
		for _, tc := range msg.ToolCalls {
			if tc == nil || len(tc.Input) == 0 {
				continue
			}
			var fields map[string]any
			if json.Unmarshal(tc.Input, &fields) != nil {
				continue
			}
			lowName := strings.ToLower(strings.TrimSpace(tc.Name))
			if lowName == "skill" || lowName == "load_skill" || lowName == "use_skill" {
				for _, k := range []string{"name", "skill", "skill_name"} {
					if v, ok := fields[k].(string); ok {
						add(v, "")
					}
				}
			}
			for _, k := range []string{"path", "file_path", "filePath", "target_file", "Path"} {
				if v, ok := fields[k].(string); ok {
					if sk := skillNameFromPath(v); sk != "" {
						add(sk, v)
					}
				}
			}
		}
	}
	return out
}

func shortenOverviewSkillPath(fp, cwd string) string {
	fp = strings.TrimSpace(fp)
	if fp == "" {
		return ""
	}
	if cwd = strings.TrimSpace(cwd); cwd != "" {
		if rel, err := filepath.Rel(cwd, fp); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	clean := filepath.ToSlash(fp)
	parts := strings.Split(strings.Trim(clean, "/"), "/")
	if len(parts) >= 2 {
		return parts[len(parts)-2] + "/" + parts[len(parts)-1]
	}
	return filepath.Base(clean)
}

func skillNameFromPath(raw string) string {
	clean := filepath.ToSlash(strings.TrimSpace(raw))
	if !strings.HasSuffix(strings.ToLower(clean), "/skill.md") {
		return ""
	}
	parent := filepath.Base(filepath.Dir(clean))
	if parent == "" || parent == "." || parent == "/" || strings.EqualFold(parent, "skills") {
		return ""
	}
	return parent
}

func extractEnvDollarSkills(text string) []string {
	var out []string
	n := len(text)
	for i := 0; i < n; i++ {
		if text[i] != '$' {
			continue
		}
		if i > 0 && isEnvSkillChar(text[i-1]) {
			continue
		}
		j := i + 1
		if j >= n || !((text[j] >= 'a' && text[j] <= 'z') || (text[j] >= 'A' && text[j] <= 'Z')) {
			continue
		}
		for j < n && isEnvSkillChar(text[j]) {
			j++
		}
		if name := text[i+1 : j]; len(name) >= 2 && len(name) <= 48 {
			out = append(out, name)
		}
		i = j - 1
	}
	return out
}

func isEnvSkillChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '-' || b == '_'
}
