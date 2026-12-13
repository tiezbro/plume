// composer_autocomplete_scan.go 异步扫描工作区文件、本地命令与技能元数据并计算模糊匹配分值。
package composer

import (
	"cmp"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
)

func (a *view) ensureWorkspaceFilesLoaded() {
	a.ensureWorkspaceFilesLoadedFor(a.composerBinding(a.activePane()))
}
func (a *view) ensureWorkspaceFilesLoadedFor(pc paneComposer) {
	ac := pc.ac
	var roots []string
	if pc.cp != nil && pc.cp.IsPrimary() && !a.composer.Panes.IsSplit() && a.host.CurrentScopeRoots != nil {
		roots = a.host.CurrentScopeRoots()
	} else {
		if cwd := pc.cwd(); cwd != "" {
			roots = append(roots, cwd)
		}
		if proj := a.projectForSession(pc.sid()); proj != nil {
			for _, extra := range proj.ExtraFolders() {
				if extra != "" && !slices.Contains(roots, extra) {
					roots = append(roots, extra)
				}
			}
		}
	}
	key := strings.Join(roots, "\x00")
	if key == "" {
		if ac.FileCacheKey != "" || ac.FileCacheLoading || len(ac.Files) > 0 {
			ac.FileCacheKey = ""
			ac.FileCacheLoading = false
			ac.Files = nil
			ac.CachedItemsValid = false
			ac.FileCacheGen++
		}
		return
	}
	if (ac.FileCacheKey == key && time.Since(ac.FileCacheAt) < acCacheTTL) || (ac.FileCacheLoading && ac.FileCacheKey == key) {
		return
	}
	rt := a.runtime()
	if rt == nil {
		return
	}
	update := rt.DispatchFn()
	if update == nil {
		return
	}
	ac.FileCacheKey, ac.FileCacheLoading, ac.FileCacheGen = key, true, ac.FileCacheGen+1
	gen, notify := ac.FileCacheGen, a.host.NotifyPopoutWindows
	go func() {
		entries := scanWorkspaceEntries(roots, acMaxFiles)
		update(func() {
			if ac.FileCacheGen != gen {
				return
			}
			ac.FileCacheLoading = false
			ac.FileCacheAt = time.Now()
			ac.Files = entries
			ac.CachedItemsValid = false
			ac.FileCacheGen++
			a.signals.Notify(kit.DomainComposer, kit.DomainOverlays)
			if len(a.panels.SessionWindows) > 0 && notify != nil {
				notify()
			}
		})
	}()
}
func scanWorkspaceEntries(roots []string, limit int) []state.AcFileEntry {
	var out []state.AcFileEntry
	multi := len(roots) > 1
	for idx, root := range roots {
		root = filepath.Clean(root)
		rootLabel := ""
		if multi && idx > 0 {
			rootLabel = filepath.Base(root)
		}
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if p == root {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				switch name {
				case ".git", "node_modules", ".build", ".next", ".nuxt", "dist", "target", ".venv", "__pycache__", ".mygo":
					return filepath.SkipDir
				}
				if strings.HasPrefix(name, ".") && name != ".plume" && name != ".claude" && name != ".agents" && name != ".github" {
					return filepath.SkipDir
				}
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if rootLabel != "" {
				rel = rootLabel + "/" + rel
			}
			out = append(out, state.AcFileEntry{
				Rel:       rel,
				Abs:       p,
				IsDir:     d.IsDir(),
				RootLabel: rootLabel,
			})
			if len(out) >= limit {
				return fs.SkipAll
			}
			return nil
		})
		if len(out) >= limit {
			break
		}
	}
	return out
}

func (a *view) ensureLocalExtensionsLoaded() {
	a.refreshLocalExtensions(false)
}

func (a *view) ensureLocalExtensionsLoadedFor(pc paneComposer) {
	a.refreshLocalExtensionsFor(pc, false)
}

func (a *view) refreshLocalExtensions(force bool) {
	a.refreshLocalExtensionsFor(a.composerBinding(a.activePane()), force)
}

func (a *view) refreshLocalExtensionsFor(pc paneComposer, force bool) {
	ac, sid, cwd, dataDir := pc.ac, pc.sid(), pc.cwd(), a.dataDir()
	key := cwd + "\x00" + dataDir
	if !force && ((ac.ExtCacheKey == key && time.Since(ac.ExtCacheAt) < acCacheTTL) || (ac.ExtCacheLoading && ac.ExtCacheKey == key)) {
		return
	}
	rt := a.runtime()
	if rt == nil {
		return
	}
	update := rt.DispatchFn()
	if update == nil {
		return
	}
	ac.ExtCacheKey, ac.ExtCacheLoading = key, true
	ac.ExtCacheGen++
	gen := ac.ExtCacheGen
	skillMgr := a.skillManager()
	notify := a.host.NotifyPopoutWindows
	go func() {
		cmds, skills := discoverLocalCommands(cwd, dataDir), discoverManagedSkills(skillMgr, cwd, dataDir)
		update(func() {
			if ac.ExtCacheGen != gen || a.sessionCWD(sid)+"\x00"+a.dataDir() != key {
				return
			}
			ac.ExtCacheLoading = false
			ac.ExtCacheAt = time.Now()
			ac.Commands = cmds
			ac.Skills = skills
			ac.CachedItemsValid = false
			ac.ExtCacheGen++
			a.signals.Notify(kit.DomainComposer, kit.DomainOverlays)
			if len(a.panels.SessionWindows) > 0 && notify != nil {
				notify()
			}
		})
	}()
}

// discoverLocalCommands 委托 internal/core/commands 按四层优先级加载工作区与个人 Markdown 命令。
func discoverLocalCommands(cwd, dataDir string) []commands.DiskCommand {
	return commands.LoadForWorkspace(dataDir, cwd).Commands
}

func diskCommandsToEntries(cmds []commands.DiskCommand) []commands.Entry {
	out := make([]commands.Entry, 0, len(cmds))
	for i := range cmds {
		cmd := cmds[i]
		diskCopy := cmd
		out = append(out, commands.Entry{
			Name:         cmd.Name,
			Description:  cmd.Description,
			ArgumentHint: cmd.ArgumentHint,
			Action:       commands.ActionNone,
			Disk:         &diskCopy,
		})
	}
	return out
}

func unreadableCommandMatch(dataDir, cwd string, diags []commands.Diagnostic, diskEntries []commands.Entry, invName string) bool {
	if len(diags) == 0 {
		return false
	}
	sources := commands.Sources(dataDir, cwd)
	var unreadable []commands.Entry
	for _, d := range diags {
		if d.Problem != commands.ProblemUnreadable {
			continue
		}
		name := ""
		for _, src := range sources {
			if src.Dir == "" {
				continue
			}
			rel, err := filepath.Rel(src.Dir, d.Path)
			if err != nil || strings.HasPrefix(rel, "..") {
				continue
			}
			if len(rel) >= 3 && strings.EqualFold(rel[len(rel)-3:], ".md") {
				rel = rel[:len(rel)-3]
			}
			name = strings.ToLower(strings.ReplaceAll(filepath.ToSlash(rel), "/", ":"))
			break
		}
		if name != "" && commands.ValidCommandName(name) {
			unreadable = append(unreadable, commands.Entry{Name: name, Source: d.Path})
		}
	}
	if len(unreadable) == 0 {
		return false
	}
	combined := commands.DedupeEntries(diskEntries, unreadable)
	resolved, found := commands.ResolveEntry(combined, invName)
	return found && resolved.Disk == nil && resolved.Source != ""
}

// discoverLocalSkills 扫描项目与个人技能目录中的 */SKILL.md。
func discoverLocalSkills(cwd, dataDir string) []state.LocalSkill {
	home, _ := os.UserHomeDir()
	type dirSource struct {
		dir        string
		sourceKind string
	}
	var dirs []dirSource
	if cwd != "" {
		dirs = append(dirs,
			dirSource{filepath.Join(cwd, ".plume", "skills"), acSourceProject},
			dirSource{filepath.Join(cwd, ".agents", "skills"), acSourceProject},
			dirSource{filepath.Join(cwd, ".claude", "skills"), acSourceProject},
		)
	}
	if dataDir != "" {
		dirs = append(dirs, dirSource{filepath.Join(dataDir, "skills"), acSourcePersonal})
	}
	if home != "" {
		dirs = append(dirs,
			dirSource{filepath.Join(home, ".agents", "skills"), acSourcePersonal},
			dirSource{filepath.Join(home, ".claude", "skills"), acSourcePersonal},
		)
	}

	seen := map[string]bool{}
	var out []state.LocalSkill
	for _, ds := range dirs {
		entries, err := os.ReadDir(ds.dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if !ent.IsDir() {
				continue
			}
			skillFile := filepath.Join(ds.dir, ent.Name(), "SKILL.md")
			if _, err := os.Stat(skillFile); err != nil {
				continue
			}
			fmName, fmDesc := parseSkillFrontmatter(skillFile)
			name := strings.TrimSpace(fmName)
			if name == "" {
				name = ent.Name()
			}
			key := strings.ToLower(name)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, state.LocalSkill{Name: name, Description: strings.TrimSpace(fmDesc), Path: skillFile, SourceKind: ds.sourceKind})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
func parseSkillFrontmatter(path string) (name, desc string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	s := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if !strings.HasPrefix(s, "---\n") {
		return "", firstNonEmptyLine(s)
	}
	rest := s[4:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "", firstNonEmptyLine(s)
	}
	for _, line := range strings.Split(rest[:end], "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), ":"); ok {
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "name":
				name = v
			case "description":
				desc = v
			}
		}
	}
	return name, desc
}
func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(strings.TrimLeft(line, "#")); line != "" {
			if r := []rune(line); len(r) > 80 {
				return string(r[:80]) + "…"
			}
			return line
		}
	}
	return ""
}
func acMatchScore(query, target string) (int, bool) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return 1, true
	}
	t, base := strings.ToLower(target), strings.ToLower(filepath.Base(target))
	switch {
	case base == q || t == q:
		return 100, true
	case strings.HasPrefix(base, q):
		return 80, true
	case strings.HasPrefix(t, q):
		return 70, true
	case strings.Contains(base, q):
		return 50, true
	case strings.Contains(t, q):
		return 30, true
	default:
		qi, qRunes := 0, []rune(q)
		for _, r := range t {
			if r == qRunes[qi] {
				if qi++; qi == len(qRunes) {
					return 15, true
				}
			}
		}
		return 0, false
	}
}

// HasPluginDollarCommand 检查是否存在由外部插件注册的 `$name` 命令（用于提交时免模型放行）。
func HasPluginDollarCommand(a *state.App, name string) bool {
	if a == nil || a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil || strings.TrimSpace(name) == "" {
		return false
	}
	for _, cc := range a.RT.Ext.Plugins.CommandContributors() {
		if dc, ok := cc.(dollarCommandContributor); ok {
			for _, e := range dc.DollarCommands(locales.Messages{}) {
				if strings.EqualFold(e.Name, name) {
					return true
				}
			}
		}
	}
	return false
}

// ExecutePluginDollarCommand 查找并分发执行由外部插件注册的 `$name` 命令。
func ExecutePluginDollarCommand(a *state.App, sessionID, name, args string) bool {
	if a == nil {
		return false
	}
	return executePluginDollarCommand(a.RT, sessionID, name, args)
}

func executePluginDollarCommand(rt *state.Runtime, sessionID, name, args string) bool {
	if rt == nil || rt.Ext == nil || rt.Ext.Plugins == nil {
		return false
	}
	for _, cc := range rt.Ext.Plugins.CommandContributors() {
		if dc, ok := cc.(dollarCommandContributor); ok && dc.ExecuteDollarCommand(sessionID, name, args) {
			return true
		}
	}
	return false
}
func (a *view) guardUnsupportedCompactFor(sessionID, raw string) bool {
	trimmed := strings.TrimSpace(raw)
	inv, isSlash := commands.ParseInvocation(trimmed)
	_, isAt := commands.ParseAtCompactCommand(trimmed)
	if !(isSlash && inv.Trigger == '/' && inv.Name == "compact") && !isAt {
		return false
	}
	model, ok := a.contextTargetModel(cmp.Or(sessionID, a.currentID()))
	if !ok || model.EngineMeta().SupportsCompact() {
		return false
	}
	name := cmp.Or(strings.TrimSpace(model.Provider), strings.TrimSpace(model.Name), model.Id)
	msg := "当前引擎 " + name + " 不支持 /compact 上下文压缩"
	if loc := strings.ToLower(strings.TrimSpace(i18n.Locale())); loc != "" && !strings.HasPrefix(loc, "zh") {
		msg = "Current engine " + name + " does not support /compact"
	}
	a.pushToast(ui.Toast{Title: msg, Type: "warning"})
	return true
}
