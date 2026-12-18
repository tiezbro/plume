// composition_boundary_test.go 锁定主壳组合根 AST 边界回归（G001）、
// 双次插件运行时接线与关闭幂等性（A019）以及中途初始化失败 LIFO 回滚契约（A020）。
package shell

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/appearancehost"
	"plume/internal/app/shell/pluginops/capabilities"
	"plume/internal/app/state"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/appearance/background"
	"plume/internal/core/session"
	opsessioncards "plume/internal/plugin/builtin/ops/sessioncards"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/plugin/runtime/extproviders"
	"plume/internal/ui/engines/pluginsurface"
)

const (
	shellRootImportPath     = "plume/internal/app/shell"
	pluginOpsImportPrefix   = "plume/internal/app/shell/pluginops"
	retiredBuiltinPrefix    = "plume/internal/app/shell/builtin"
	publicPkgImportPrefix   = "github.com/wJiaaa/plume/pkg"
	stateImportPath         = "plume/internal/app/state"
	mygoRootImportPath      = "github.com/egoist/mygo"
	mygoUIImportPath        = "github.com/egoist/mygo/ui"
	expectedDeletedFieldCnt = 14
	expectedDeletedImpCnt   = 4
	expectedPluginOpsLeaves = 5
)

type shellBoundarySpec struct {
	ForbiddenAppFields       []string
	ForbiddenPanelHostFields []string
	ForbiddenRootImports     []string
	AllowedRootExports       map[string]bool
	RetiredTurnhostExports   []string
	PluginOpsSameDomain      map[string]map[string]bool
	PluginOpsAllowedDomains  map[string]map[string]bool
	PluginOpsExactAllow      map[string]map[string]bool
}

func stringSet(items ...string) map[string]bool {
	out := make(map[string]bool, len(items))
	for _, item := range items {
		out[item] = true
	}
	return out
}

func unionStringSets(sets ...map[string]bool) map[string]bool {
	out := make(map[string]bool)
	for _, s := range sets {
		for k, v := range s {
			if v {
				out[k] = true
			}
		}
	}
	return out
}

func defaultShellBoundarySpec() shellBoundarySpec {
	coreDomains := stringSet(
		"core/agent",
		"core/appearance",
		"core/commands",
		"core/llm",
		"core/providers",
		"core/session",
		"core/workspace",
	)
	return shellBoundarySpec{
		// D001-D005、D007-D014：已从主壳 app 移除的 13 个旧字段。
		ForbiddenAppFields: []string{
			"startTurnFn",            // D001
			"cmdBridge",              // D002
			"sshHost",                // D003
			"webHost",                // D004
			"webInspectCancels",      // D005
			"visiblePluginCards",     // D007
			"frameVisibleCodeBlocks", // D008
			"scheduledSched",         // D009
			"scheduledEnabled",       // D010
			"scheduledRunning",       // D011
			"buildBackdropLayer",     // D012
			"claimStewardFn",         // D013
			"stopStewardFn",          // D014
		},
		// D006：已从 panelHosts 移除的旧浏览器面板控制器字段。
		ForbiddenPanelHostFields: []string{
			"browserCtrl", // D006
		},
		// I001-I004：已从主壳根包全部生产文件移除的 4 个旧包导入。
		ForbiddenRootImports: []string{
			"plume/internal/plugin/runtime/capext/sshhost", // I001
			"plume/internal/core/workspace/gitutil",        // I002
			"plume/internal/core/agent/prompt",             // I003
			"plume/internal/plugin/runtime/extproviders",   // I004
		},
		// 主壳根包仅保留两个对外启动/注册入口，禁止新增或回流导出类型别名。
		AllowedRootExports: stringSet(
			"Run",
			"RegisterBuiltinContractPlugins",
		),
		// turnhost 严禁残留已退役浏览器控制器或宿主导出类型/别名。
		RetiredTurnhostExports: []string{
			"BrowserPanelController",
			"NewBrowserStartPageDeps",
			"BrowserStartPageDeps",
			"BrowserViewportStack",
			"BrowserViewportHandle",
			"WebHost",
			"SSHHost",
			"ScheduledHost",
		},
		// 与 scripts/ci/lib/check_imports.py 中 TIER_B_SAME_DOMAIN_DAG["app/shell"] 对齐。
		PluginOpsSameDomain: map[string]map[string]bool{
			"pluginops/capabilities": stringSet("turnhost", "turnhost/sessionops"),
			"pluginops/actions":      stringSet("pluginui", "turnhost", "turnhost/sessionops"),
			"pluginops/collab":       stringSet("sessionctl", "turnctl", "turnhost"),
			"pluginops/ssh":          stringSet("pluginui"),
			"pluginops/web":          stringSet("pluginui", "turnhost", "turnhost/sessionops"),
		},
		// 与 scripts/ci/lib/check_imports.py 中 PLUGINOPS_ALLOWED_TARGET_DOMAINS 对齐。
		PluginOpsAllowedDomains: map[string]map[string]bool{
			"pluginops/capabilities": unionStringSets(coreDomains, stringSet(
				"infra", "pkg:pluginapi", "pkg:uischema", "plugin/runtime", "app/state", "app/state/*",
			)),
			"pluginops/actions": unionStringSets(coreDomains, stringSet(
				"infra", "ui", "pkg:pluginapi", "pkg:uischema", "plugin/runtime", "app/state", "app/state/*",
			)),
			"pluginops/collab": unionStringSets(coreDomains, stringSet(
				"infra", "ui", "pkg:pluginapi", "pkg:uischema", "plugin/runtime", "app/state", "app/state/*",
			)),
			"pluginops/ssh": stringSet(
				"infra", "ui", "core/workspace", "core/session", "core/commands",
				"pkg:pluginapi", "plugin/runtime", "app/state",
			),
			"pluginops/web": stringSet(
				"infra", "ui", "core/session", "core/workspace", "core/commands",
				"pkg:pluginapi", "pkg:uischema", "plugin/runtime", "app/state",
			),
		},
		// 与 scripts/ci/lib/check_imports.py 中 PLUGINOPS_EXACT_CROSS_DOMAIN_ALLOW 对齐。
		PluginOpsExactAllow: map[string]map[string]bool{
			"pluginops/capabilities": stringSet(),
			"pluginops/actions": stringSet(
				"plume/internal/app/desktop/media",
				"plume/internal/app/desktop/bridge/web",
				"plume/internal/plugin/builtin/ops/image",
				"plume/internal/plugin/builtin/ops/usage",
				"plume/internal/plugin/builtin/vcs/pullrequests",
				"plume/internal/plugin/builtin/vcs/worktree",
			),
			"pluginops/collab": stringSet(
				"plume/internal/app/chat/transcript",
				"plume/internal/plugin/engine",
				"plume/internal/plugin/builtin/collab/review",
				"plume/internal/plugin/builtin/collab/sessions",
				"plume/internal/plugin/builtin/collab/sidechat",
				"plume/internal/plugin/builtin/collab/spawnsession",
				"plume/internal/plugin/builtin/collab/subagents",
				"plume/internal/plugin/builtin/scheduled",
			),
			"pluginops/ssh": stringSet(
				"plume/internal/plugin/builtin/ops/ssh",
				"plume/internal/app/state/extensions/views/ops/ssh",
				"plume/internal/app/state/kit",
				"plume/internal/app/state/kit/pane",
			),
			"pluginops/web": stringSet(
				"plume/internal/app/desktop/bridge/web",
				"plume/internal/plugin/builtin/web/browser",
				"plume/internal/plugin/builtin/web/preview",
				"plume/internal/app/state/extensions/views/web/browser",
				"plume/internal/app/state/extensions/views/web/preview",
				"plume/internal/app/state/extensions/browserdata",
				"plume/internal/app/state/extensions/plugins",
				"plume/internal/app/state/kit",
				"plume/internal/app/state/prefs",
				"plume/internal/app/state/workflow",
			),
		},
	}
}

func validateBoundarySpec(spec shellBoundarySpec) error {
	uniqueFields := map[string]bool{}
	for _, f := range spec.ForbiddenAppFields {
		if strings.TrimSpace(f) != "" {
			uniqueFields["app."+f] = true
		}
	}
	for _, f := range spec.ForbiddenPanelHostFields {
		if strings.TrimSpace(f) != "" {
			uniqueFields["panelHosts."+f] = true
		}
	}
	if len(uniqueFields) != expectedDeletedFieldCnt {
		return fmt.Errorf("boundary spec incomplete: D001-D014 expected %d unique fields, got %d", expectedDeletedFieldCnt, len(uniqueFields))
	}
	uniqueImports := map[string]bool{}
	for _, imp := range spec.ForbiddenRootImports {
		if strings.TrimSpace(imp) != "" {
			uniqueImports[imp] = true
		}
	}
	if len(uniqueImports) != expectedDeletedImpCnt {
		return fmt.Errorf("boundary spec incomplete: I001-I004 expected %d unique imports, got %d", expectedDeletedImpCnt, len(uniqueImports))
	}
	requiredLeaves := []string{
		"pluginops/capabilities",
		"pluginops/actions",
		"pluginops/collab",
		"pluginops/ssh",
		"pluginops/web",
	}
	if len(spec.PluginOpsSameDomain) != expectedPluginOpsLeaves ||
		len(spec.PluginOpsAllowedDomains) != expectedPluginOpsLeaves ||
		len(spec.PluginOpsExactAllow) != expectedPluginOpsLeaves {
		return fmt.Errorf("boundary spec incomplete: expected %d pluginops leaves across all rule maps", expectedPluginOpsLeaves)
	}
	for _, leaf := range requiredLeaves {
		if _, ok := spec.PluginOpsSameDomain[leaf]; !ok {
			return fmt.Errorf("boundary spec missing same-domain rules for %s", leaf)
		}
		if _, ok := spec.PluginOpsAllowedDomains[leaf]; !ok {
			return fmt.Errorf("boundary spec missing cross-domain rules for %s", leaf)
		}
		if _, ok := spec.PluginOpsExactAllow[leaf]; !ok {
			return fmt.Errorf("boundary spec missing exact-allow rules for %s", leaf)
		}
	}
	return nil
}

type parsedGoFile struct {
	path string
	file *ast.File
}

func parseProductionGoFiles(dir string) ([]parsedGoFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	var files []parsedGoFile
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		full := filepath.Join(dir, name)
		af, err := parser.ParseFile(fset, full, nil, 0)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", full, err)
		}
		files = append(files, parsedGoFile{path: full, file: af})
	}
	return files, nil
}

func collectPackageStructs(files []parsedGoFile) map[string]*ast.StructType {
	structs := map[string]*ast.StructType{}
	for _, pf := range files {
		for _, decl := range pf.file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				if st, ok := ts.Type.(*ast.StructType); ok {
					structs[ts.Name.Name] = st
				}
			}
		}
	}
	return structs
}

func embeddedTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return embeddedTypeName(t.X)
	case *ast.SelectorExpr:
		return t.Sel.Name
	default:
		return ""
	}
}

func checkStructForbiddenFields(
	structName string,
	structs map[string]*ast.StructType,
	forbidden map[string]bool,
) []string {
	st, ok := structs[structName]
	if !ok || st == nil {
		return []string{fmt.Sprintf("root package missing required struct %q", structName)}
	}
	var violations []string
	visited := map[string]bool{}
	var walk func(owner string, cur *ast.StructType)
	walk = func(owner string, cur *ast.StructType) {
		if cur == nil || cur.Fields == nil || visited[owner] {
			return
		}
		visited[owner] = true
		for _, field := range cur.Fields.List {
			if len(field.Names) == 0 {
				embName := embeddedTypeName(field.Type)
				if forbidden[embName] {
					violations = append(violations, fmt.Sprintf("%s embeds forbidden field/type %q", owner, embName))
				}
				if sub, exists := structs[embName]; exists {
					walk(owner+"."+embName, sub)
				}
				continue
			}
			for _, id := range field.Names {
				if forbidden[id.Name] {
					violations = append(violations, fmt.Sprintf("%s contains forbidden field %q", owner, id.Name))
				}
			}
		}
	}
	walk(structName, st)
	return violations
}

func isProjectImportPath(imp string) bool {
	return imp == "plume" || strings.HasPrefix(imp, "plume/") ||
		imp == publicPkgImportPrefix || strings.HasPrefix(imp, publicPkgImportPrefix+"/")
}

func classifyShellBoundaryDomain(pkg string) (domain string, shellRel string, ok bool) {
	if pkg == retiredBuiltinPrefix || strings.HasPrefix(pkg, retiredBuiltinPrefix+"/") {
		return "", "", false
	}
	if pkg == "plume" {
		return "root", "", true
	}
	if pkg == publicPkgImportPrefix+"/pluginapi" {
		return "pkg:pluginapi", "", true
	}
	if pkg == publicPkgImportPrefix+"/uischema" {
		return "pkg:uischema", "", true
	}
	if pkg == publicPkgImportPrefix+"/pluginsdk" || strings.HasPrefix(pkg, publicPkgImportPrefix+"/pluginsdk/") {
		return "pkg:pluginsdk", "", true
	}
	if strings.HasPrefix(pkg, publicPkgImportPrefix+"/internal/") {
		return "pkg:internal", "", true
	}
	if pkg == stateImportPath {
		return "app/state", "", true
	}
	if strings.HasPrefix(pkg, stateImportPath+"/") {
		return "app/state/*", "", true
	}
	if strings.HasPrefix(pkg, "plume/internal/infra/") {
		return "infra", "", true
	}
	if strings.HasPrefix(pkg, "plume/internal/ui/") {
		return "ui", "", true
	}
	if pkg == "plume/internal/plugin/host" || strings.HasPrefix(pkg, "plume/internal/plugin/host/") {
		return "plugin/host", "", true
	}
	if pkg == "plume/internal/plugin/launcher" || strings.HasPrefix(pkg, "plume/internal/plugin/launcher/") {
		return "plugin/launcher", "", true
	}
	for _, sub := range []string{"agent", "appearance", "commands", "llm", "providers", "session", "workspace"} {
		base := "plume/internal/core/" + sub
		if pkg == base || strings.HasPrefix(pkg, base+"/") {
			return "core/" + sub, "", true
		}
	}
	if strings.HasPrefix(pkg, "plume/internal/plugin/builtin/") {
		return "plugin/builtin", "", true
	}
	for _, sub := range []string{"engine", "harness", "cli", "runtime"} {
		base := "plume/internal/plugin/" + sub
		if pkg == base || strings.HasPrefix(pkg, base+"/") {
			return "plugin/" + sub, "", true
		}
	}
	for _, dom := range []string{"chat", "desktop", "panel", "settings", "sidebar"} {
		if strings.HasPrefix(pkg, "plume/internal/app/"+dom+"/") {
			return "app/" + dom, "", true
		}
	}
	if pkg == shellRootImportPath {
		return "app/shell", "", true
	}
	if pkg == pluginOpsImportPrefix {
		return "", "", false
	}
	if strings.HasPrefix(pkg, shellRootImportPath+"/") {
		return "app/shell", strings.TrimPrefix(pkg, shellRootImportPath+"/"), true
	}
	return "", "", false
}

func fileImportAliases(f *ast.File) map[string]string {
	aliases := map[string]string{}
	for _, imp := range f.Imports {
		pathVal, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		if imp.Name != nil && imp.Name.Name != "_" && imp.Name.Name != "." {
			aliases[imp.Name.Name] = pathVal
			continue
		}
		parts := strings.Split(pathVal, "/")
		aliases[parts[len(parts)-1]] = pathVal
	}
	return aliases
}

func checkCapabilitiesBackendSignature(capDir string) []string {
	files, err := parseProductionGoFiles(capDir)
	if err != nil {
		return []string{fmt.Sprintf("parse pluginops/capabilities: %v", err)}
	}
	structs := collectPackageStructs(files)
	structAliases := map[string]map[string]string{}
	for _, pf := range files {
		al := fileImportAliases(pf.file)
		for _, decl := range pf.file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok {
					if _, isStruct := ts.Type.(*ast.StructType); isStruct {
						structAliases[ts.Name.Name] = al
					}
				}
			}
		}
	}

	var violations []string
	visitedStructs := map[string]bool{}
	var inspectType func(ctxLabel string, expr ast.Expr, aliases map[string]string)
	inspectType = func(ctxLabel string, expr ast.Expr, aliases map[string]string) {
		if expr == nil {
			return
		}
		ast.Inspect(expr, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.SelectorExpr:
				if id, ok := node.X.(*ast.Ident); ok {
					impPath := aliases[id.Name]
					sel := node.Sel.Name
					if impPath == stateImportPath && (sel == "App" || sel == "WindowScope") {
						violations = append(violations, fmt.Sprintf("%s references forbidden %s.%s", ctxLabel, impPath, sel))
					}
					if impPath == mygoRootImportPath || impPath == mygoUIImportPath ||
						strings.HasPrefix(impPath, mygoUIImportPath+"/") {
						violations = append(violations, fmt.Sprintf("%s references forbidden GUI/window type %s.%s", ctxLabel, impPath, sel))
					}
					if strings.Contains(sel, "Window") && (impPath == stateImportPath || strings.HasPrefix(impPath, stateImportPath+"/")) {
						violations = append(violations, fmt.Sprintf("%s references forbidden window type %s.%s", ctxLabel, impPath, sel))
					}
				}
			case *ast.Ident:
				if st, exists := structs[node.Name]; exists && !visitedStructs[node.Name] {
					visitedStructs[node.Name] = true
					subAliases := structAliases[node.Name]
					if st.Fields != nil {
						for _, f := range st.Fields.List {
							inspectType(ctxLabel+"->"+node.Name, f.Type, subAliases)
						}
					}
				}
			}
			return true
		})
	}

	foundNewBackend := false
	foundBackendDeps := false
	for _, pf := range files {
		aliases := fileImportAliases(pf.file)
		for _, decl := range pf.file.Decls {
			if fd, ok := decl.(*ast.FuncDecl); ok && fd.Recv == nil && fd.Name.Name == "NewBackend" {
				foundNewBackend = true
				for _, imp := range pf.file.Imports {
					if impPath, err := strconv.Unquote(imp.Path.Value); err == nil {
						if impPath == mygoRootImportPath || impPath == mygoUIImportPath || strings.HasPrefix(impPath, mygoUIImportPath+"/") {
							violations = append(violations, fmt.Sprintf("NewBackend file %s imports forbidden GUI package %q", filepath.Base(pf.path), impPath))
						}
					}
				}
				if fd.Type.Params != nil {
					for _, p := range fd.Type.Params.List {
						inspectType("capabilities.NewBackend.param", p.Type, aliases)
					}
				}
				if fd.Type.Results != nil {
					for _, r := range fd.Type.Results.List {
						inspectType("capabilities.NewBackend.result", r.Type, aliases)
					}
				}
			}
			if gd, ok := decl.(*ast.GenDecl); ok && gd.Tok == token.TYPE {
				for _, spec := range gd.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok && ts.Name.Name == "BackendDeps" {
						foundBackendDeps = true
						inspectType("capabilities.BackendDeps", ts.Type, aliases)
					}
				}
			}
		}
	}
	if !foundNewBackend {
		violations = append(violations, "pluginops/capabilities missing required constructor NewBackend")
	}
	if !foundBackendDeps {
		violations = append(violations, "pluginops/capabilities missing required struct BackendDeps")
	}
	return violations
}

func checkShellCompositionBoundary(shellDir string, spec shellBoundarySpec) []string {
	if err := validateBoundarySpec(spec); err != nil {
		return []string{err.Error()}
	}
	var violations []string

	// 1. 扫描主壳根包生产文件：D001-D014、I001-I004、无退役导出类型别名。
	rootFiles, err := parseProductionGoFiles(shellDir)
	if err != nil {
		return []string{fmt.Sprintf("parse root shell dir %s: %v", shellDir, err)}
	}
	if len(rootFiles) == 0 {
		return []string{fmt.Sprintf("root shell dir %s contains no production go files", shellDir)}
	}
	rootStructs := collectPackageStructs(rootFiles)
	violations = append(violations, checkStructForbiddenFields("app", rootStructs, stringSet(spec.ForbiddenAppFields...))...)
	violations = append(violations, checkStructForbiddenFields("panelHosts", rootStructs, stringSet(spec.ForbiddenPanelHostFields...))...)

	forbiddenImports := stringSet(spec.ForbiddenRootImports...)
	for _, pf := range rootFiles {
		base := filepath.Base(pf.path)
		for _, imp := range pf.file.Imports {
			impPath, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			if forbiddenImports[impPath] {
				violations = append(violations, fmt.Sprintf("root file %s imports forbidden package %q", base, impPath))
			}
		}
		for _, decl := range pf.file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil && d.Name.IsExported() && !spec.AllowedRootExports[d.Name.Name] {
					violations = append(violations, fmt.Sprintf("root file %s exports unexpected function %q", base, d.Name.Name))
				}
			case *ast.GenDecl:
				for _, s := range d.Specs {
					switch sp := s.(type) {
					case *ast.TypeSpec:
						if sp.Name.IsExported() {
							violations = append(violations, fmt.Sprintf("root file %s exports forbidden type/alias %q", base, sp.Name.Name))
						}
					case *ast.ValueSpec:
						for _, id := range sp.Names {
							if id.IsExported() && !spec.AllowedRootExports[id.Name] {
								violations = append(violations, fmt.Sprintf("root file %s exports unexpected value %q", base, id.Name))
							}
						}
					}
				}
			}
		}
	}

	// 2. 扫描 turnhost 生产文件：BrowserPanelTabSnapshot 必须为正式定义类型且无退役导出类型别名。
	turnhostDir := filepath.Join(shellDir, "turnhost")
	turnhostFiles, err := parseProductionGoFiles(turnhostDir)
	if err != nil {
		violations = append(violations, fmt.Sprintf("parse turnhost dir: %v", err))
	} else {
		retiredTurnhost := stringSet(spec.RetiredTurnhostExports...)
		foundBrowserSnapStruct := false
		for _, pf := range turnhostFiles {
			base := filepath.Base(pf.path)
			for _, decl := range pf.file.Decls {
				switch d := decl.(type) {
				case *ast.FuncDecl:
					if d.Recv == nil && retiredTurnhost[d.Name.Name] {
						violations = append(violations, fmt.Sprintf("turnhost/%s exports retired symbol %q", base, d.Name.Name))
					}
				case *ast.GenDecl:
					for _, s := range d.Specs {
						switch sp := s.(type) {
						case *ast.TypeSpec:
							if sp.Name.Name == "BrowserPanelTabSnapshot" {
								if sp.Assign.IsValid() {
									violations = append(violations, fmt.Sprintf("turnhost/%s defines BrowserPanelTabSnapshot as alias instead of real struct", base))
								} else {
									foundBrowserSnapStruct = true
								}
							}
							if retiredTurnhost[sp.Name.Name] {
								violations = append(violations, fmt.Sprintf("turnhost/%s exports retired type/alias %q", base, sp.Name.Name))
							}
						case *ast.ValueSpec:
							for _, id := range sp.Names {
								if retiredTurnhost[id.Name] {
									violations = append(violations, fmt.Sprintf("turnhost/%s exports retired value %q", base, id.Name))
								}
							}
						}
					}
				}
			}
		}
		if !foundBrowserSnapStruct {
			violations = append(violations, "turnhost missing canonical BrowserPanelTabSnapshot struct definition")
		}
	}

	// 若存在 turnctl，确保 BrowserPanelTabSnapshot 不在 turnctl 保留重复别名或重复定义。
	turnctlDir := filepath.Join(shellDir, "turnctl")
	if info, statErr := os.Stat(turnctlDir); statErr == nil && info.IsDir() {
		if tcFiles, tcErr := parseProductionGoFiles(turnctlDir); tcErr == nil {
			for _, pf := range tcFiles {
				for _, decl := range pf.file.Decls {
					gd, ok := decl.(*ast.GenDecl)
					if !ok || gd.Tok != token.TYPE {
						continue
					}
					for _, s := range gd.Specs {
						if ts, ok := s.(*ast.TypeSpec); ok && ts.Name.Name == "BrowserPanelTabSnapshot" {
							violations = append(violations, fmt.Sprintf("turnctl/%s must not redeclare/alias BrowserPanelTabSnapshot", filepath.Base(pf.path)))
						}
					}
				}
			}
		}
	}

	// 3. 扫描 5 个 pluginops/* 叶子包的最小同域/跨域导入边界。
	leaves := make([]string, 0, len(spec.PluginOpsSameDomain))
	for leaf := range spec.PluginOpsSameDomain {
		leaves = append(leaves, leaf)
	}
	slices.Sort(leaves)
	for _, leaf := range leaves {
		leafDir := filepath.Join(shellDir, filepath.FromSlash(leaf))
		leafFiles, err := parseProductionGoFiles(leafDir)
		if err != nil {
			violations = append(violations, fmt.Sprintf("parse %s: %v", leaf, err))
			continue
		}
		if len(leafFiles) == 0 {
			violations = append(violations, fmt.Sprintf("%s contains no production go files", leaf))
			continue
		}
		allowedSame := spec.PluginOpsSameDomain[leaf]
		allowedDomains := spec.PluginOpsAllowedDomains[leaf]
		exactAllow := spec.PluginOpsExactAllow[leaf]

		for _, pf := range leafFiles {
			base := filepath.Base(pf.path)
			for _, imp := range pf.file.Imports {
				impPath, err := strconv.Unquote(imp.Path.Value)
				if err != nil || !isProjectImportPath(impPath) {
					continue
				}
				if impPath == shellRootImportPath {
					violations = append(violations, fmt.Sprintf("%s/%s reverse-imports root shell package %q", leaf, base, impPath))
					continue
				}
				if impPath == pluginOpsImportPrefix || strings.HasPrefix(impPath, pluginOpsImportPrefix+"/") {
					violations = append(violations, fmt.Sprintf("%s/%s imports sibling/parent pluginops package %q", leaf, base, impPath))
					continue
				}
				dom, rel, known := classifyShellBoundaryDomain(impPath)
				if !known {
					violations = append(violations, fmt.Sprintf("%s/%s imports unclassified or retired package %q", leaf, base, impPath))
					continue
				}
				if dom == "app/shell" {
					if !allowedSame[rel] {
						violations = append(violations, fmt.Sprintf("%s/%s disallowed same-domain shell import %q", leaf, base, impPath))
					}
					continue
				}
				if !exactAllow[impPath] && !allowedDomains[dom] {
					violations = append(violations, fmt.Sprintf("%s/%s disallowed cross-domain import %q (domain=%s)", leaf, base, impPath, dom))
				}
			}
		}
	}

	// 4. 校验 capabilities.NewBackend 与 BackendDeps 签名绝不依赖 *state.App 或任何窗口类型。
	violations = append(violations, checkCapabilitiesBackendSignature(filepath.Join(shellDir, "pluginops", "capabilities"))...)

	// 5. 校验 pluginops/collab 生产代码严禁直接赋值兄弟控制器回调 WakeCollabSession / OnSessionLoaded。
	violations = append(violations, checkCollabNoControllerCallbackWrites(filepath.Join(shellDir, "pluginops", "collab"))...)

	return violations
}

func checkCollabNoControllerCallbackWrites(collabDir string) []string {
	files, err := parseProductionGoFiles(collabDir)
	if err != nil {
		return []string{fmt.Sprintf("parse pluginops/collab: %v", err)}
	}
	forbidden := stringSet("WakeCollabSession", "OnSessionLoaded")
	var violations []string
	for _, pf := range files {
		base := filepath.Base(pf.path)
		ast.Inspect(pf.file, func(n ast.Node) bool {
			assign, ok := n.(*ast.AssignStmt)
			if !ok {
				return true
			}
			for _, lhs := range assign.Lhs {
				if sel, ok := lhs.(*ast.SelectorExpr); ok && forbidden[sel.Sel.Name] {
					violations = append(violations, fmt.Sprintf("pluginops/collab/%s directly assigns sibling controller callback %q", base, sel.Sel.Name))
				}
			}
			return true
		})
	}
	return violations
}

func writeBoundaryFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func writeValidShellBoundaryFixture(t *testing.T, dir string) {
	t.Helper()
	writeBoundaryFile(t, dir, "app.go", `package shell

import "plume/internal/app/state"

type panelHosts struct {
	plan int
}

type app struct {
	state.App
	panels panelHosts
}

func Run() {}
func RegisterBuiltinContractPlugins() {}
`)
	writeBoundaryFile(t, dir, "turnhost/snapshot.go", `package turnhost

type BrowserPanelTabSnapshot struct {
	TabID string
}
`)
	writeBoundaryFile(t, dir, "turnctl/runner.go", `package turnctl

import "plume/internal/app/shell/turnhost"

var _ turnhost.BrowserPanelTabSnapshot
`)
	writeBoundaryFile(t, dir, "pluginops/capabilities/backend.go", `package capabilities

import (
	"plume/internal/app/state"
	"plume/internal/core/session"
)

type BackendDeps struct {
	RT    *state.Runtime
	Store *session.Store
}

type Backend struct{}

func NewBackend(deps BackendDeps) *Backend { return &Backend{} }
`)
	writeBoundaryFile(t, dir, "pluginops/actions/host.go", `package actions

import "plume/internal/app/shell/pluginui"

var _ = pluginui.ExternalSlotEntry{}
`)
	writeBoundaryFile(t, dir, "pluginops/collab/host.go", `package collab

import "plume/internal/app/shell/turnhost"

var _ turnhost.BrowserPanelTabSnapshot
`)
	writeBoundaryFile(t, dir, "pluginops/ssh/host.go", `package ssh

import "plume/internal/app/shell/pluginui"

var _ = pluginui.ExternalSlotEntry{}
`)
	writeBoundaryFile(t, dir, "pluginops/web/host.go", `package web

import "plume/internal/app/shell/turnhost"

var _ turnhost.BrowserPanelTabSnapshot
`)
}

// TestShellCompositionBoundary 验证 G001：主壳根包与 pluginops/*、turnhost 生产文件满足最终组合根 AST 边界，
// 并以隔离 t.TempDir() 反例夹具验证校验器对移文件、反向导入、退役别名、签名泄漏与清单漏项均能报错检出。
func TestShellCompositionBoundary(t *testing.T) {
	spec := defaultShellBoundarySpec()

	t.Run("production_repo", func(t *testing.T) {
		violations := checkShellCompositionBoundary(".", spec)
		if len(violations) > 0 {
			t.Fatalf("主壳组合根 AST 边界违规 (%d):\n  - %s", len(violations), strings.Join(violations, "\n  - "))
		}
	})

	t.Run("fixture_baseline_valid", func(t *testing.T) {
		dir := t.TempDir()
		writeValidShellBoundaryFixture(t, dir)
		if violations := checkShellCompositionBoundary(dir, spec); len(violations) > 0 {
			t.Fatalf("最小合法边界夹具不应报错，got: %v", violations)
		}
	})

	t.Run("negative_same_package_file_move_field", func(t *testing.T) {
		// 1) 同包把 app 结构迁入另一文件并塞入旧字段 D001，仍须检出。
		dir1 := t.TempDir()
		writeValidShellBoundaryFixture(t, dir1)
		writeBoundaryFile(t, dir1, "app.go", `package shell

type panelHosts struct{ plan int }
func Run() {}
`)
		writeBoundaryFile(t, dir1, "moved_app.go", `package shell

type app struct {
	startTurnFn func()
}
`)
		if violations := checkShellCompositionBoundary(dir1, spec); len(violations) == 0 || !strings.Contains(strings.Join(violations, "\n"), "startTurnFn") {
			t.Fatalf("同包移文件重引 D001 字段必须检出失败，got=%v", violations)
		}

		// 2) 通过同包嵌入辅助结构体藏匿 D009 旧字段，仍须递归检出。
		dir2 := t.TempDir()
		writeValidShellBoundaryFixture(t, dir2)
		writeBoundaryFile(t, dir2, "app.go", `package shell

type panelHosts struct{ plan int }
type app struct {
	*legacySchedHolder
}
func Run() {}
`)
		writeBoundaryFile(t, dir2, "moved_embed.go", `package shell

type legacySchedHolder struct {
	scheduledSched any
}
`)
		if violations := checkShellCompositionBoundary(dir2, spec); len(violations) == 0 || !strings.Contains(strings.Join(violations, "\n"), "scheduledSched") {
			t.Fatalf("同包嵌入结构体隐藏 D009 字段必须检出失败，got=%v", violations)
		}
	})

	t.Run("negative_same_package_file_move_aliased_import", func(t *testing.T) {
		dir := t.TempDir()
		writeValidShellBoundaryFixture(t, dir)
		writeBoundaryFile(t, dir, "moved_import.go", `package shell

import sshalias "plume/internal/plugin/runtime/capext/sshhost"

var _ = sshalias.Service{}
`)
		violations := checkShellCompositionBoundary(dir, spec)
		if len(violations) == 0 || !strings.Contains(strings.Join(violations, "\n"), "capext/sshhost") {
			t.Fatalf("同包新文件带别名重引 I001 导入必须检出失败，got=%v", violations)
		}
	})

	t.Run("negative_reverse_sibling_and_cross_domain_imports", func(t *testing.T) {
		cases := []struct {
			name     string
			relPath  string
			code     string
			wantText string
		}{
			{
				name:     "reverse_root_shell_import",
				relPath:  "pluginops/web/backref.go",
				code:     "package web\n\nimport _ \"plume/internal/app/shell\"\n",
				wantText: "reverse-imports root shell",
			},
			{
				name:     "sibling_pluginops_import",
				relPath:  "pluginops/ssh/sibling.go",
				code:     "package ssh\n\nimport _ \"plume/internal/app/shell/pluginops/web\"\n",
				wantText: "sibling/parent pluginops",
			},
			{
				name:     "disallowed_vertical_domain_import",
				relPath:  "pluginops/collab/bad_domain.go",
				code:     "package collab\n\nimport _ \"plume/internal/app/panel/frame\"\n",
				wantText: "disallowed cross-domain import",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				writeValidShellBoundaryFixture(t, dir)
				writeBoundaryFile(t, dir, tc.relPath, tc.code)
				violations := checkShellCompositionBoundary(dir, spec)
				joined := strings.Join(violations, "\n")
				if len(violations) == 0 || !strings.Contains(joined, tc.wantText) {
					t.Fatalf("反例 %s 必须检出 %q，got=%v", tc.name, tc.wantText, violations)
				}
			})
		}
	})

	t.Run("negative_retired_exported_aliases", func(t *testing.T) {
		dirRoot := t.TempDir()
		writeValidShellBoundaryFixture(t, dirRoot)
		writeBoundaryFile(t, dirRoot, "retired_alias.go", `package shell

import "plume/internal/app/shell/turnhost"

type BrowserPanelTabSnapshot = turnhost.BrowserPanelTabSnapshot
`)
		if violations := checkShellCompositionBoundary(dirRoot, spec); len(violations) == 0 || !strings.Contains(strings.Join(violations, "\n"), "BrowserPanelTabSnapshot") {
			t.Fatalf("根包残留导出别名必须检出失败，got=%v", violations)
		}

		dirTurnhost := t.TempDir()
		writeValidShellBoundaryFixture(t, dirTurnhost)
		writeBoundaryFile(t, dirTurnhost, "turnhost/retired.go", `package turnhost

type BrowserPanelController = struct{}
`)
		if violations := checkShellCompositionBoundary(dirTurnhost, spec); len(violations) == 0 || !strings.Contains(strings.Join(violations, "\n"), "BrowserPanelController") {
			t.Fatalf("turnhost 残留已退役导出别名必须检出失败，got=%v", violations)
		}

		dirTurnctl := t.TempDir()
		writeValidShellBoundaryFixture(t, dirTurnctl)
		writeBoundaryFile(t, dirTurnctl, "turnctl/dup.go", `package turnctl

import "plume/internal/app/shell/turnhost"

type BrowserPanelTabSnapshot = turnhost.BrowserPanelTabSnapshot
`)
		if violations := checkShellCompositionBoundary(dirTurnctl, spec); len(violations) == 0 || !strings.Contains(strings.Join(violations, "\n"), "BrowserPanelTabSnapshot") {
			t.Fatalf("turnctl 重复别名 BrowserPanelTabSnapshot 必须检出失败，got=%v", violations)
		}
	})

	t.Run("negative_backend_signature_app_or_window_leak", func(t *testing.T) {
		dirApp := t.TempDir()
		writeValidShellBoundaryFixture(t, dirApp)
		writeBoundaryFile(t, dirApp, "pluginops/capabilities/backend.go", `package capabilities

import st "plume/internal/app/state"

type BackendDeps struct {
	App *st.App
}

type Backend struct{}

func NewBackend(deps BackendDeps) *Backend { return &Backend{} }
`)
		if violations := checkShellCompositionBoundary(dirApp, spec); len(violations) == 0 || !strings.Contains(strings.Join(violations, "\n"), "state.App") {
			t.Fatalf("BackendDeps 通过别名引用 *state.App 必须检出失败，got=%v", violations)
		}

		dirWin := t.TempDir()
		writeValidShellBoundaryFixture(t, dirWin)
		writeBoundaryFile(t, dirWin, "pluginops/capabilities/backend.go", `package capabilities

import mg "github.com/egoist/mygo"

type BackendDeps struct{}
type Backend struct{}

func NewBackend(deps BackendDeps, win *mg.Window) *Backend { return &Backend{} }
`)
		if violations := checkShellCompositionBoundary(dirWin, spec); len(violations) == 0 || !strings.Contains(strings.Join(violations, "\n"), "github.com/egoist/mygo") {
			t.Fatalf("NewBackend 参数引用窗口类型 *mygo.Window 必须检出失败，got=%v", violations)
		}
	})

	t.Run("negative_checklist_omission", func(t *testing.T) {
		dir := t.TempDir()
		writeValidShellBoundaryFixture(t, dir)

		missingField := defaultShellBoundarySpec()
		missingField.ForbiddenAppFields = missingField.ForbiddenAppFields[:len(missingField.ForbiddenAppFields)-1]
		if violations := checkShellCompositionBoundary(dir, missingField); len(violations) == 0 || !strings.Contains(violations[0], "D001-D014") {
			t.Fatalf("D001-D014 清单漏项必须报错失败，got=%v", violations)
		}

		missingImport := defaultShellBoundarySpec()
		missingImport.ForbiddenRootImports = missingImport.ForbiddenRootImports[:len(missingImport.ForbiddenRootImports)-1]
		if violations := checkShellCompositionBoundary(dir, missingImport); len(violations) == 0 || !strings.Contains(violations[0], "I001-I004") {
			t.Fatalf("I001-I004 清单漏项必须报错失败，got=%v", violations)
		}

		missingLeaf := defaultShellBoundarySpec()
		delete(missingLeaf.PluginOpsSameDomain, "pluginops/web")
		if violations := checkShellCompositionBoundary(dir, missingLeaf); len(violations) == 0 || !strings.Contains(violations[0], "pluginops leaves") {
			t.Fatalf("pluginops 五叶子清单漏项必须报错失败，got=%v", violations)
		}
	})

	t.Run("negative_collab_controller_callback_write", func(t *testing.T) {
		dir := t.TempDir()
		writeValidShellBoundaryFixture(t, dir)
		writeBoundaryFile(t, dir, "pluginops/collab/bad_wire.go", `package collab

type fakeTurns struct{ WakeCollabSession func(string) }
type fakeSessions struct{ OnSessionLoaded func(string) }

func badWire(t *fakeTurns, s *fakeSessions) {
	t.WakeCollabSession = func(string) {}
	s.OnSessionLoaded = func(string) {}
}
`)
		violations := checkShellCompositionBoundary(dir, spec)
		joined := strings.Join(violations, "\n")
		if !strings.Contains(joined, "WakeCollabSession") || !strings.Contains(joined, "OnSessionLoaded") {
			t.Fatalf("pluginops/collab 直接赋值兄弟控制器回调必须检出失败，got=%v", violations)
		}
	})
}

type boundaryDispatcher struct {
	mu     sync.Mutex
	queue  []func()
	notify chan struct{}
}

func newBoundaryDispatcher() *boundaryDispatcher {
	return &boundaryDispatcher{notify: make(chan struct{}, 1)}
}

func (d *boundaryDispatcher) dispatch(fn func()) {
	if fn == nil {
		return
	}
	d.mu.Lock()
	d.queue = append(d.queue, fn)
	d.mu.Unlock()
	select {
	case d.notify <- struct{}{}:
	default:
	}
}

func (d *boundaryDispatcher) drain() int {
	ran := 0
	for {
		d.mu.Lock()
		if len(d.queue) == 0 {
			d.mu.Unlock()
			return ran
		}
		batch := d.queue
		d.queue = nil
		d.mu.Unlock()
		for _, fn := range batch {
			fn()
			ran++
		}
	}
}

func (d *boundaryDispatcher) clearNotify() {
	select {
	case <-d.notify:
	default:
	}
}

func (d *boundaryDispatcher) waitAndDrain(timeout time.Duration) bool {
	if d.drain() > 0 {
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case <-d.notify:
			if d.drain() > 0 {
				return true
			}
		case <-timer.C:
			return d.drain() > 0
		}
	}
}

func newBoundaryCompositionApp(t *testing.T) (*app, *session.Store, *pluginruntime.Runtime, string, *boundaryDispatcher) {
	t.Helper()
	ctx := context.Background()
	dataDir := t.TempDir()
	store, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatalf("open session store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	disp := newBoundaryDispatcher()
	a := newApp(dataDir, store, state.DefaultPreferences(), disp.dispatch)
	a.RT.Ext.MarketClient = nil
	t.Cleanup(func() {
		disp.drain()
		a.close()
		disp.drain()
	})

	pluginRT := pluginruntime.New(dataDir, a.RT.Dispatch)
	a.pluginRT.Store(pluginRT)
	t.Cleanup(func() { _ = pluginRT.Close(ctx) })
	return a, store, pluginRT, dataDir, disp
}

func writePluginSessionKV(t *testing.T, dataDir, sid string) string {
	t.Helper()
	kvPath := filepath.Join(dataDir, "plugin-data", "com.example.boundary", "session-store", sid+".json")
	if err := os.MkdirAll(filepath.Dir(kvPath), 0o700); err != nil {
		t.Fatalf("mkdir kv dir: %v", err)
	}
	if err := os.WriteFile(kvPath, []byte(`{"k":"v"}`), 0o600); err != nil {
		t.Fatalf("write kv file: %v", err)
	}
	return kvPath
}

func seedAndWarmBackdropImage(t *testing.T, a *app, disp *boundaryDispatcher, fileName string) {
	t.Helper()
	bgDir := background.Dir(a.DataDir)
	if err := os.MkdirAll(bgDir, 0o755); err != nil {
		t.Fatalf("mkdir backdrop dir: %v", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := range 16 {
		for x := range 16 {
			img.SetRGBA(x, y, color.RGBA{R: 255, G: 0, B: 220, A: 255})
		}
	}
	f, err := os.Create(filepath.Join(bgDir, fileName))
	if err != nil {
		t.Fatalf("create backdrop png: %v", err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatalf("encode backdrop png: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close backdrop png: %v", err)
	}
	disp.drain()
	disp.clearNotify()
	if bmp, _ := appearancehost.ThumbnailBitmap(&a.App, &a.appearanceHost, fileName); bmp != nil {
		return
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-disp.notify:
			disp.drain()
			if bmp, _ := appearancehost.ThumbnailBitmap(&a.App, &a.appearanceHost, fileName); bmp != nil {
				return
			}
		case <-timer.C:
			disp.drain()
			if bmp, _ := appearancehost.ThumbnailBitmap(&a.App, &a.appearanceHost, fileName); bmp != nil {
				return
			}
			t.Fatalf("等待壁纸缩略图 %q 预热超时", fileName)
		}
	}
}

func probePluginSurfaceMedia(t *testing.T, a *app, disp *boundaryDispatcher, imgFile string, expectDialog bool) (hasImage, firedDialog bool) {
	t.Helper()
	disp.drain()
	disp.clearNotify()
	prevOpen := a.Host.OpenFileDialog
	dialogCh := make(chan struct{}, 1)
	a.Host.OpenFileDialog = func(mygo.OpenDialogOptions) ([]string, error) {
		select {
		case dialogCh <- struct{}{}:
		default:
		}
		return nil, nil
	}
	defer func() { a.Host.OpenFileDialog = prevOpen }()

	surf := pluginsurface.Surface{
		Owner:     "com.example.boundary",
		SurfaceID: "media-probe",
		Document: uischema.Document{
			Nodes: []uischema.Node{
				{
					Kind: uischema.NodeImage,
					Image: &uischema.ImageSpec{
						ImageRef:     imgFile,
						Width:        32,
						Height:       32,
						Fit:          "cover",
						FallbackIcon: "file-image",
					},
				},
				{
					Kind: uischema.NodeFileDrop,
					FileDrop: &uischema.FileDropSpec{
						ID:          "probe-drop",
						Accept:      "image",
						UploadLabel: "PickBackdrop",
						ActionID:    "probe-upload",
					},
				},
			},
		},
	}
	tt := ui.NewTester(func() {
		a.PluginSurfaces.BuildSurfaceCard(surf)
	}, 480, 320)
	defer tt.Close()
	tt.Frame()
	shot := tt.Image()
	b := shot.Bounds()
	for y := b.Min.Y; y < b.Max.Y && !hasImage; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := shot.RGBAAt(x, y)
			if c.R >= 220 && c.G <= 40 && c.B >= 180 {
				hasImage = true
				break
			}
		}
	}
	if err := tt.Click("PickBackdrop"); err != nil {
		t.Fatalf("点击媒体探针 PickBackdrop 失败: %v", err)
	}
	waitDur := 25 * time.Millisecond
	if expectDialog {
		waitDur = 2 * time.Second
	}
	select {
	case <-dialogCh:
		firedDialog = true
		if !disp.waitAndDrain(2 * time.Second) {
			t.Fatalf("等待媒体探针 PickBackdrop 异步导入收口回调超时")
		}
	case <-time.After(waitDur):
		disp.drain()
	}
	return hasImage, firedDialog
}

// TestCompositionRootDoubleWireAndCloseIdempotent 验证 A019：
// 重复调用 wirePluginRuntimeV2 后，同一会话删除事件只能保留一个处理者（旧接线被自动摘除、不泄漏也不误伤新接线），
// 重复调用 unreg 与 a.close() 均幂等无 panic，且每份资源只释放一次。
func TestCompositionRootDoubleWireAndCloseIdempotent(t *testing.T) {
	ctx := context.Background()
	a, store, pluginRT, dataDir, disp := newBoundaryCompositionApp(t)
	const probeImg = "chat-19.png"
	seedAndWarmBackdropImage(t, a, disp, probeImg)

	var onCloseHits atomic.Int32
	a.RT.OnClose(func() {
		onCloseHits.Add(1)
	})

	unreg1, err := a.wirePluginRuntimeV2(pluginRT, store)
	if err != nil {
		t.Fatalf("first wirePluginRuntimeV2 failed: %v", err)
	}
	src1 := a.settings.providers.ExternalEngines
	if src1 == nil {
		t.Fatal("A019: 首次 wirePluginRuntimeV2 后应绑定 ExternalEngines")
	}
	if hasImg, fired := probePluginSurfaceMedia(t, a, disp, probeImg, true); !hasImg || !fired {
		t.Fatalf("A019: 首次装配后 PluginSurfaces 媒体回调应生效: hasImg=%v fired=%v", hasImg, fired)
	}
	unreg2, err := a.wirePluginRuntimeV2(pluginRT, store)
	if err != nil {
		t.Fatalf("second wirePluginRuntimeV2 failed: %v", err)
	}
	src2 := a.settings.providers.ExternalEngines
	if src2 == nil || src2 == src1 {
		t.Fatalf("A019: 二次装配应绑定新的 ExternalEngines 实例: src1=%p src2=%p", src1, src2)
	}

	// 必须从已经装配完成的内核取过滤器，单测策略表无法发现后续接线将其覆盖。
	const sid = "role-policy-after-wire"
	tool := &m2ScopeProbeTool{}
	policy := capext.RoleToolPolicy{SessionID: sid, Role: "reviewer", ToolDenylist: []string{tool.Definition().Name}}
	if err := a.collab.RolePolicies().Apply(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if a.RT.Agent.SessionToolFilter()(sid, tool) {
		t.Fatal("A008：重装后内核必须执行角色策略")
	}

	// 旧接线 unreg1 的幂等重复调用不得误伤第二次生效的运行时接线。
	unreg1()
	unreg1()
	if a.RT.Ext.DynamicMCPServers == nil || a.RT.Ext.PluginMCPDirs == nil {
		t.Fatal("A019: 调用旧接线 unreg1 不得清空第二次 wirePluginRuntimeV2 的活跃 MCP 钩子")
	}
	if a.settings.providers.ExternalEngines != src2 {
		t.Fatal("A019: 调用旧接线 unreg1 不得清空第二次装配的 ExternalEngines")
	}
	if hasImg, fired := probePluginSurfaceMedia(t, a, disp, probeImg, true); !hasImg || !fired {
		t.Fatalf("A019: 调用旧接线 unreg1 不得清空第二次装配的媒体回调: hasImg=%v fired=%v", hasImg, fired)
	}

	// 活跃期验证单个删除事件能正确触发会话 KV 清理。
	sActive, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "a019-active"})
	if err != nil {
		t.Fatalf("create sActive: %v", err)
	}
	kvActive := writePluginSessionKV(t, dataDir, sActive.ID)
	if err := store.Delete(ctx, sActive.ID); err != nil {
		t.Fatalf("delete sActive: %v", err)
	}
	if _, err := os.Stat(kvActive); !os.IsNotExist(err) {
		t.Fatalf("活跃接线期间 store.Delete 应清理插件会话 KV，stat err=%v", err)
	}

	// 摘除当前唯一活跃接线 unreg2（并重复调用验证幂等）：
	// 若第一次 wirePluginRuntimeV2 残留了未释放的 store.OnDeleted 订阅，此处删除新会话会误删 KV 文件。
	unreg2()
	unreg2()
	disp.drain()
	if !a.RT.Agent.SessionToolFilter()(sid, tool) {
		t.Fatal("A019：解绑后应恢复基础过滤器")
	}
	if a.RT.Ext.DynamicMCPServers != nil || a.RT.Ext.PluginMCPDirs != nil {
		t.Fatal("A019: unreg2 摘除后仍残留未释放的 rt.Ext MCP 钩子")
	}
	if a.settings.providers.ExternalEngines != nil {
		t.Fatal("A019: unreg2 摘除后必须清空 ExternalEngines")
	}
	if hasImg, fired := probePluginSurfaceMedia(t, a, disp, probeImg, false); hasImg || fired {
		t.Fatalf("A019: unreg2 摘除后 PluginSurfaces 媒体回调必须复位为 nil: hasImg=%v fired=%v", hasImg, fired)
	}
	sAfterUnreg, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "a019-after-unreg"})
	if err != nil {
		t.Fatalf("create sAfterUnreg: %v", err)
	}
	kvAfterUnreg := writePluginSessionKV(t, dataDir, sAfterUnreg.ID)
	if err := store.Delete(ctx, sAfterUnreg.ID); err != nil {
		t.Fatalf("delete sAfterUnreg: %v", err)
	}
	if _, err := os.Stat(kvAfterUnreg); err != nil {
		t.Fatalf("A019: 重复 wirePluginRuntimeV2 后存在未撤销的重复 store.OnDeleted 处理者，unreg2 后仍删掉了 KV 文件: %v", err)
	}

	// 若 ExternalEngines 已被外部重绑为新实例，旧解绑句柄按指针比对绝不误清重绑实例。
	unreg3, err := a.wirePluginRuntimeV2(pluginRT, store)
	if err != nil {
		t.Fatalf("third wirePluginRuntimeV2 failed: %v", err)
	}
	rebound := &setproviders.ExternalEngineSource{}
	a.settings.providers.ExternalEngines = rebound
	unreg3()
	disp.drain()
	if a.settings.providers.ExternalEngines != rebound {
		t.Fatal("A019: 旧解绑句柄按实例指针比对时绝不得误清已重绑的新 ExternalEngines 实例")
	}

	// 校验组合根独占 collab 控制器回调装配、双次 wireCollabHub 旧代 detach 防误清、
	// 已失效旧代回调与 Close 后迟到 OnWake Dispatch 静默屏蔽。
	if a.turns.WakeCollabSession == nil || a.sessions.OnSessionLoaded == nil {
		t.Fatalf("R7: newApp 后组合根应绑定 WakeCollabSession 与 OnSessionLoaded: wake=%v loaded=%v",
			a.turns.WakeCollabSession != nil, a.sessions.OnSessionLoaded != nil)
	}
	gen0Wake := a.turns.WakeCollabSession
	gen0Loaded := a.sessions.OnSessionLoaded
	detachHub1 := a.wireCollabHub()
	detachHub2 := a.wireCollabHub()
	if a.turns.WakeCollabSession == nil || a.sessions.OnSessionLoaded == nil {
		t.Fatalf("R7: 重复 wireCollabHub 后新代控制器回调必须保持绑定: wake=%v loaded=%v",
			a.turns.WakeCollabSession != nil, a.sessions.OnSessionLoaded != nil)
	}
	// 旧代 detachHub1 重复调用绝不可误清 gen2 控制器绑定。
	detachHub1()
	detachHub1()
	if a.turns.WakeCollabSession == nil || a.sessions.OnSessionLoaded == nil {
		t.Fatal("R7: 旧代 detachHub1 不得清空新代 wireCollabHub 的控制器回调")
	}
	// 注入可立即触发的 ready 批次验证：旧代捕获的 gen0Wake/gen0Loaded 是 no-op，
	// 而活跃代 OnSessionLoaded 仅在 hub.ReadyCount(sid) > 0 时尝试唤醒。
	a.Models = []state.ComposerModel{{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"}}
	sWake, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "r7-wake-target"})
	if err != nil {
		t.Fatalf("create sWake: %v", err)
	}
	a.InsertSessionSummary(sWake, 0)
	hub := a.RT.Collab.Hub()
	// 0 ready 时调用活跃 OnSessionLoaded 绝不触发加载/视图创建。
	a.sessions.OnSessionLoaded(sWake.ID)
	if a.Views[sWake.ID] != nil {
		t.Fatal("R7: ReadyCount == 0 时 OnSessionLoaded 不得触发唤醒")
	}
	hub.RestoreReady(sWake.ID, delivery.Batch{
		Items: []delivery.ReadyItem{{
			Kind: delivery.ReadyOther,
			Report: &delivery.ReportItem{
				ID: "r7-rep-1", SessionID: sWake.ID, ChildID: "c1", Title: "W", Status: "done", Summary: "done",
			},
		}},
	})
	gen0Wake(sWake.ID)
	gen0Loaded(sWake.ID)
	if hub.ReadyCount(sWake.ID) == 0 || a.Views[sWake.ID] != nil {
		t.Fatalf("R7: 已失效旧代捕获的 WakeCollabSession/OnSessionLoaded 必须是 no-op: ready=%d view=%v",
			hub.ReadyCount(sWake.ID), a.Views[sWake.ID])
	}
	// 直接调用 a.collab.Close() 也必须对称清空控制器回调，且捕获的旧代回调不再消费 hub.Ready；随后可再次重连并由 a.close() 统一释放。
	gen2Wake := a.turns.WakeCollabSession
	gen2Loaded := a.sessions.OnSessionLoaded
	a.collab.Close()
	if a.turns.WakeCollabSession != nil || a.sessions.OnSessionLoaded != nil {
		t.Fatalf("R7: a.collab.Close() 后必须清空控制器协作回调: wake=%v loaded=%v",
			a.turns.WakeCollabSession != nil, a.sessions.OnSessionLoaded != nil)
	}
	gen2Wake(sWake.ID)
	gen2Loaded(sWake.ID)
	if a.Views[sWake.ID] != nil || hub.ReadyCount(sWake.ID) == 0 {
		t.Fatalf("R7: a.collab.Close() 后旧回调必须是 no-op 且不得消费 ready 批次: view=%v ready=%d",
			a.Views[sWake.ID], hub.ReadyCount(sWake.ID))
	}
	detachHub3 := a.wireCollabHub()
	if a.turns.WakeCollabSession == nil || a.sessions.OnSessionLoaded == nil {
		t.Fatal("R7: a.collab.Close() 后重新 wireCollabHub 应恢复控制器回调绑定")
	}

	// 入队一条待派发 OnLetterHeld 回调，再调用 a.close()（重复幂等），随后排空 disp，确认关闭后完全清空且延迟回调/旧回调被屏蔽。
	capturedActiveWake := a.turns.WakeCollabSession
	capturedActiveLoaded := a.sessions.OnSessionLoaded
	hub.SetStopped(sWake.ID, true)
	hub.EnqueueLetter(delivery.PeerLetter{ID: "r7-let-held", FromSessionID: "peer", ToSessionID: sWake.ID, Text: "hold"})
	hub.SetStopped(sWake.ID, false)

	// 重复调用 a.close() 必须幂等无 panic，且每份已注册关闭资源只释放一次。
	a.close()
	a.close()
	detachHub2()
	detachHub3()
	if got := onCloseHits.Load(); got != 1 {
		t.Fatalf("A019: a.close() 重复调用后 OnClose 资源释放次数应为 1，实际=%d", got)
	}
	if a.turns.WakeCollabSession != nil || a.sessions.OnSessionLoaded != nil {
		t.Fatalf("R7: a.close() 后必须清空控制器协作回调: wake=%v loaded=%v",
			a.turns.WakeCollabSession != nil, a.sessions.OnSessionLoaded != nil)
	}
	disp.drain()
	capturedActiveWake(sWake.ID)
	capturedActiveLoaded(sWake.ID)
	if a.Views[sWake.ID] != nil {
		t.Fatalf("R7: a.close() 后旧回调与迟到 Dispatch 不得再唤醒会话: view=%v", a.Views[sWake.ID])
	}
}

// TestCompositionRootMidInitFailureLIFORollback 验证 A020：
// 在能力绑定、内置插件启动及插件运行时接线中途发生失败时，已启动/已绑定的模块按 LIFO 逆序清理，
// 且明确错误返回给启动入口而不留悬挂状态。
func TestCompositionRootMidInitFailureLIFORollback(t *testing.T) {
	t.Run("capabilities_bind_lifo_rollback", func(t *testing.T) {
		ctx := context.Background()
		a, store, pluginRT, dataDir, disp := newBoundaryCompositionApp(t)

		var engineChangedCalls atomic.Int32
		if _, err := pluginRT.AgentRegistry().SyncPlugin("com.example.a020", extproviders.EnginePluginMeta{Version: "1.0.0"}, []pluginapi.EngineDecl{{
			ID:          "a020-eng",
			DisplayName: "A020 Engine",
			ModelMode:   pluginapi.EngineModelModeOwnModels,
		}}); err != nil {
			t.Fatalf("SyncPlugin: %v", err)
		}

		backend := capabilities.NewBackend(capabilities.BackendDeps{
			RT:          a.RT,
			PluginRT:    pluginRT,
			Store:       store,
			DataDir:     dataDir,
			ProviderReg: a.ProviderRegistry,
		})
		desktop := capabilities.NewDesktop(backend, capabilities.DesktopDeps{
			App:     &a.App,
			Steward: a.steward,
		})

		sentinelErr := errors.New("a020 engine binding failed")
		var events []string
		_, bindErr := capabilities.Bind(capabilities.BindOptions{
			Backend: backend,
			Desktop: desktop,
			Steward: a.steward,
			ExtraDeps: func(deps *capext.Deps) error {
				events = append(events, "extra_deps")
				deps.TrashFn = func(context.Context, string) error { return nil }
				return nil
			},
			OnExternalEnginesBound: func(capabilities.ExternalEngineBridge) error {
				events = append(events, "engines_bind_failed")
				return sentinelErr
			},
			OnExternalEnginesChanged: func() {
				engineChangedCalls.Add(1)
			},
		})
		disp.drain()
		if !errors.Is(bindErr, sentinelErr) {
			t.Fatalf("A020: capabilities.Bind 必须原样返回注入错误，got=%v", bindErr)
		}
		wantEvents := []string{"extra_deps", "engines_bind_failed"}
		if !slices.Equal(events, wantEvents) {
			t.Fatalf("A020: 绑定执行序列不符，got=%v want=%v", events, wantEvents)
		}
		if a.RT.Ext.DynamicMCPServers != nil || a.RT.Ext.PluginMCPDirs != nil {
			t.Fatal("A020: Bind 失败回滚后 rt.Ext MCP 钩子必须恢复为空")
		}
		if err := a.steward.Claim("com.example.a020"); err == nil {
			t.Fatal("A020: Bind 失败回滚后 Steward 必须解除插件运行时绑定")
		}
		pluginRT.AgentRegistry().OnProviderChanged("com.example.a020")
		disp.drain()
		if engineChangedCalls.Load() != 0 {
			t.Fatalf("A020: Bind 失败回滚后外部引擎变更回调不得触发，got=%d", engineChangedCalls.Load())
		}
		s, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "a020-cap-rollback"})
		if err != nil {
			t.Fatalf("create session: %v", err)
		}
		kvPath := writePluginSessionKV(t, dataDir, s.ID)
		if err := store.Delete(ctx, s.ID); err != nil {
			t.Fatalf("delete session: %v", err)
		}
		if _, err := os.Stat(kvPath); err != nil {
			t.Fatalf("A020: Bind 失败回滚后 store.OnDeleted 不得残留，stat err=%v", err)
		}
	})

	t.Run("bootstrap_builtin_mid_init_failure_rolls_back", func(t *testing.T) {
		a, _, pluginRT, dataDir, _ := newBoundaryCompositionApp(t)

		// 预注册冲突的内置插件 ID，使 initPluginUIManager 成功后在 RegisterBuiltinContractPlugins 阶段中途失败。
		dupManifest, dupRun := opsessioncards.ContractSpec(pluginapi.Identity{ID: opsessioncards.PluginID, Version: "1.0.0"}, nil)
		if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
			Manifest:  dupManifest,
			RunStream: dupRun,
		}); err != nil {
			t.Fatalf("pre-register conflicting builtin plugin: %v", err)
		}

		before := pluginRT.CatalogSnapshot()
		err := a.bootstrapBuiltinPlugins(pluginRT, dataDir)
		after := pluginRT.CatalogSnapshot()
		if len(after) != len(before) || len(after) != 1 || after[0].ID != dupManifest.ID {
			t.Fatalf("A020：失败后应仅保留原插件，目录数量 %d → %d", len(before), len(after))
		}
		if a.screenHost != nil || a.ssh.Service() != nil || a.web.Service() != nil {
			t.Fatal("A020：失败后不应残留设备服务")
		}
		if err == nil {
			t.Fatal("A020: bootstrapBuiltinPlugins 中途注册冲突必须向启动入口返回明确错误")
		}
		if a.pluginUIMgr != nil {
			t.Fatal("A020: bootstrapBuiltinPlugins 中途失败后必须逆序回滚并清空已初始化的 pluginUIMgr")
		}
	})

	t.Run("wire_plugin_runtime_v2_closed_runtime_fails_and_rolls_back", func(t *testing.T) {
		ctx := context.Background()
		a, store, pluginRT, dataDir, disp := newBoundaryCompositionApp(t)
		const probeImg = "chat-20.png"
		seedAndWarmBackdropImage(t, a, disp, probeImg)
		prevEngines := a.settings.providers.ExternalEngines
		if err := pluginRT.Close(ctx); err != nil {
			t.Fatalf("close pluginRT: %v", err)
		}

		unreg, err := a.wirePluginRuntimeV2(pluginRT, store)
		defer unreg()
		disp.drain()
		if err == nil {
			t.Fatal("A020: 对已关闭/损坏的 pluginRT 调用 wirePluginRuntimeV2 必须返回明确错误并回滚")
		}
		if a.extUI != nil {
			t.Fatal("A020: wirePluginRuntimeV2 失败回滚后 a.extUI 必须恢复为空")
		}
		if a.settings.providers.ExternalEngines != prevEngines {
			t.Fatal("A020: wirePluginRuntimeV2 在 Bind 前失败回滚不得残留或篡改 ExternalEngines")
		}
		if hasImg, fired := probePluginSurfaceMedia(t, a, disp, probeImg, false); hasImg || fired {
			t.Fatalf("A020: wirePluginRuntimeV2 失败回滚后 PluginSurfaces 媒体回调必须复位为 nil: hasImg=%v fired=%v", hasImg, fired)
		}
		if a.RT.Ext.DynamicMCPServers != nil || a.RT.Ext.PluginMCPDirs != nil {
			t.Fatal("A020: wirePluginRuntimeV2 失败回滚后 rt.Ext MCP 钩子必须恢复为空")
		}
		s, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "a020-closed-rt"})
		if err != nil {
			t.Fatalf("create session: %v", err)
		}
		kvPath := writePluginSessionKV(t, dataDir, s.ID)
		if err := store.Delete(ctx, s.ID); err != nil {
			t.Fatalf("delete session: %v", err)
		}
		if _, err := os.Stat(kvPath); err != nil {
			t.Fatalf("A020: wirePluginRuntimeV2 失败回滚后 store.OnDeleted 不得残留，stat err=%v", err)
		}
	})

	t.Run("collab_hub_wire_mid_init_failure_lifo_rollback", func(t *testing.T) {
		ctx := context.Background()
		a, store, pluginRT, _, disp := newBoundaryCompositionApp(t)

		// 1. 模拟组合根启动期 LIFO 清理栈：先装配 wireCollabHub，随后 wirePluginRuntimeV2 在已关闭 runtime 失败，
		// 按 LIFO 逆序回滚后控制器回调与 Agent CollabHub 必须全部归零，旧捕获回调与迟到 Dispatch 全部静默。
		var pendingTimers []func()
		type boundaryManualTimer struct{ stopped bool }
		coord := delivery.NewCoordinator(delivery.CoordinatorOptions{
			Hub: delivery.CollabHubOptions{
				Window: time.Millisecond,
				AfterFunc: func(_ time.Duration, fn func()) delivery.Timer {
					mt := &boundaryManualTimer{}
					pendingTimers = append(pendingTimers, func() {
						if !mt.stopped {
							fn()
						}
					})
					return &boundaryTimerAdapter{stop: func() bool {
						if mt.stopped {
							return false
						}
						mt.stopped = true
						return true
					}}
				},
			},
		})
		a.RT.Collab.Coordinator = coord
		a.RT.Collab.Waiters = coord
		a.Models = []state.ComposerModel{{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5"}}
		sRoll, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "r7-lifo-rollback"})
		if err != nil {
			t.Fatalf("create sRoll: %v", err)
		}
		a.InsertSessionSummary(sRoll, 0)

		var cleanups []func()
		var order []string
		detachHub := a.wireCollabHub()
		cleanups = append(cleanups, func() {
			order = append(order, "collab_hub")
			detachHub()
		})
		capturedWake := a.turns.WakeCollabSession
		capturedLoaded := a.sessions.OnSessionLoaded

		// 在回滚前制造一条已入队的 OnWake UI Dispatch，验证 LIFO 回滚后迟到排空绝不唤醒会话。
		a.RT.Collab.Hub().EnqueueReport(delivery.ReportItem{
			ID: "r7-lifo-rep", SessionID: sRoll.ID, ChildID: "c-lifo", Title: "W", Status: "done", Summary: "rollback",
		})
		for _, fire := range pendingTimers {
			fire()
		}
		pendingTimers = nil

		if err := pluginRT.Close(ctx); err != nil {
			t.Fatalf("close pluginRT: %v", err)
		}
		unregV2, wireErr := a.wirePluginRuntimeV2(pluginRT, store)
		cleanups = append(cleanups, func() {
			order = append(order, "plugin_v2")
			unregV2()
		})
		if wireErr == nil {
			t.Fatal("A020/R7: 已关闭 pluginRT 的 wirePluginRuntimeV2 必须返回错误触发 LIFO 回滚")
		}
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
		if !slices.Equal(order, []string{"plugin_v2", "collab_hub"}) {
			t.Fatalf("A020/R7: LIFO 回滚顺序不符: got=%v", order)
		}
		if a.turns.WakeCollabSession != nil || a.sessions.OnSessionLoaded != nil {
			t.Fatalf("A020/R7: LIFO 回滚后必须清空控制器协作回调: wake=%v loaded=%v",
				a.turns.WakeCollabSession != nil, a.sessions.OnSessionLoaded != nil)
		}
		if a.RT.Agent.CollabHub() != nil {
			t.Fatal("A020/R7: LIFO 回滚后 Agent.CollabHub 必须复位为 nil")
		}
		disp.drain()
		capturedWake(sRoll.ID)
		capturedLoaded(sRoll.ID)
		if a.Views[sRoll.ID] != nil || a.RT.Collab.Hub().ReadyCount(sRoll.ID) == 0 {
			t.Fatalf("A020/R7: LIFO 回滚后迟到 Dispatch 与旧回调不得再唤醒会话: view=%v ready=%d",
				a.Views[sRoll.ID], a.RT.Collab.Hub().ReadyCount(sRoll.ID))
		}

		// 2. Runtime 已关闭后再调用 wireCollabHub 必须经 rt.OnClose 同步自回滚，不留残留回调。
		a.close()
		a.wireCollabHub()
		if a.turns.WakeCollabSession != nil || a.sessions.OnSessionLoaded != nil {
			t.Fatalf("A020/R7: 对已关闭 Runtime 调用 wireCollabHub 必须立即自回滚清空回调: wake=%v loaded=%v",
				a.turns.WakeCollabSession != nil, a.sessions.OnSessionLoaded != nil)
		}
	})
}

type boundaryTimerAdapter struct{ stop func() bool }

func (b *boundaryTimerAdapter) Stop() bool { return b.stop() }
