// local_upload.go 实现本地 v2 插件目录异步校验、防 TOCTOU 复验安装、回滚与本地卸载回收流水线。
package marketops

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"

	"plume/internal/app/state"
	stateext "plume/internal/app/state/extensions"
	coremarket "plume/internal/core/commands/market"
	pluginruntime "plume/internal/plugin/runtime"
)

// LocalTrustApproveOptions 转发 pluginruntime.LocalTrustApproveOptions，保持跨壳层单一防 TOCTOU 审批参数类型。
type LocalTrustApproveOptions = pluginruntime.LocalTrustApproveOptions

// LocalInspectInfo 承载后台唯一真源 pluginruntime.InspectLocalDir 返回的本地插件摘要与指纹。
type LocalInspectInfo struct {
	Dir             string
	ID              string
	DisplayName     string
	Version         string
	Description     string
	Runtime         string
	Execution       string
	ProtocolVersion int
	Observe         string
	Manage          string
	Capabilities    []string
	Domains         []string
	Engines         []string
	ProcessBinaries []string
	ManifestSHA256  string
	ArtifactPath    string
	ArtifactSHA256  string
	UIAssetsDigest  string
	HasSettings     bool
}

// LocalUploadApproval 携带用户审阅并确认信任时锁定的目录与 SHA-256 指纹快照，用于落盘后防 TOCTOU 复验。
type LocalUploadApproval struct {
	Dir            string
	PluginID       string
	ManifestSHA256 string
	ArtifactSHA256 string
	UIAssetsDigest string
	DevMode        bool
	AllowDirect    bool
}

// PickLocalPluginDirAsync 通过宿主原生目录选择器异步选取本地 v2 插件目录并回主线程回调。
func PickLocalPluginDirAsync(s *state.App, onPicked func(dir string)) {
	if s == nil || onPicked == nil {
		return
	}
	dlg := s.Host.OpenDirDialog
	if dlg == nil {
		s.AgentRuntime.ExtensionsHub.ActionError = "当前环境不支持目录选择对话框"
		notifyAppSignals(s)
		return
	}
	spawnBG(s, func() {
		paths, err := dlg(mygo.OpenDialogOptions{Title: "选择本地插件目录", Directory: true})
		if err != nil || len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			return
		}
		dir := paths[0]
		postUI(s, func() { onPicked(dir) })
	})
}

// InspectLocalDirAsync 在后台协程调用宿主唯一真源 InspectLocalDir，校验完毕后回主线程填充审阅弹窗或错误提示。
func InspectLocalDirAsync(s *state.App, deps Deps, dir string) {
	if s == nil {
		return
	}
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		s.AgentRuntime.ExtensionsHub.OpenLocalUploadError(dir, "未选择有效的本地插件目录")
		notifyMarketUI(s, deps)
		return
	}
	if deps.InspectLocalDir == nil {
		s.AgentRuntime.ExtensionsHub.OpenLocalUploadError(cleanDir, "当前宿主尚未接入本地插件校验器")
		notifyMarketUI(s, deps)
		return
	}
	inspect := deps.InspectLocalDir
	spawnBG(s, func() {
		info, err := inspect(cleanDir)
		postUI(s, func() {
			hub := &s.AgentRuntime.ExtensionsHub
			if !hub.LocalUpload.Open || filepath.Clean(strings.TrimSpace(hub.LocalUpload.Preview.SrcDir)) != filepath.Clean(cleanDir) {
				return
			}
			if err != nil {
				hub.OpenLocalUploadError(cleanDir, err.Error())
				notifyMarketUI(s, deps)
				return
			}
			caps := make([]stateext.LocalPluginCapPreview, 0, len(info.Capabilities))
			for _, name := range info.Capabilities {
				if trimmed := strings.TrimSpace(name); trimmed != "" {
					caps = append(caps, stateext.LocalPluginCapPreview{Name: trimmed})
				}
			}
			srcDir := strings.TrimSpace(info.Dir)
			if srcDir == "" {
				srcDir = cleanDir
			}
			hub.OpenLocalUploadReview(stateext.LocalPluginPreview{
				SrcDir:          srcDir,
				ID:              info.ID,
				Version:         info.Version,
				DisplayName:     info.DisplayName,
				Description:     info.Description,
				Runtime:         info.Runtime,
				Execution:       info.Execution,
				ProtocolVersion: info.ProtocolVersion,
				Capabilities:    caps,
				NetworkDomains:  append([]string(nil), info.Domains...),
				Engines:         append([]string(nil), info.Engines...),
				ProcessBinaries: append([]string(nil), info.ProcessBinaries...),
				Observe:         info.Observe,
				Manage:          info.Manage,
				ManifestSHA256:  info.ManifestSHA256,
				ArtifactPath:    info.ArtifactPath,
				ArtifactSHA256:  info.ArtifactSHA256,
				UIAssetsDigest:  info.UIAssetsDigest,
			})
			notifyMarketUI(s, deps)
		})
	})
}

// InstallLocalPluginAsync 异步复制安装本地插件目录、对落盘目录执行防 TOCTOU SHA-256 复验（不一致立即回滚）、
// 再刷新宿主发现并执行 ApproveLocalTrust 指纹授权。
func InstallLocalPluginAsync(s *state.App, deps Deps, approval LocalUploadApproval) error {
	mktStore := resolveMarketStore(s)
	if mktStore == nil {
		return errors.New("插件市场存储未初始化")
	}
	srcDir := strings.TrimSpace(approval.Dir)
	if srcDir == "" {
		return errors.New("未指定本地插件目录")
	}
	hub := &s.AgentRuntime.ExtensionsHub
	hub.LocalUpload.Submitting = true
	hub.LocalUpload.Error = ""
	hub.ActionError = ""
	notifyMarketUI(s, deps)
	pctx := lifeCtxOrBg(s)
	spawnBG(s, func() {
		src, err := mktStore.InstallLocalPlugin(srcDir)
		if err == nil {
			if verifyErr := verifyInstalledLocalTOCTOU(deps.InspectLocalDir, src, approval); verifyErr != nil {
				rollbackLocalPluginInstall(mktStore, src)
				err = verifyErr
			}
		}
		if err == nil && deps.RefreshPlugins != nil {
			if rErr := deps.RefreshPlugins(pctx); rErr != nil {
				err = fmt.Errorf("刷新插件宿主失败：%w", rErr)
			}
		}
		if err == nil && deps.ApproveLocalTrust != nil {
			// ExpectedDir 须绑定落盘后的目标目录 src.Dir（而非用户原始选区 approval.Dir），连同审阅三摘要一起防 TOCTOU 替换。
			if aErr := deps.ApproveLocalTrust(pctx, src.ID, LocalTrustApproveOptions{
				DevMode:          approval.DevMode,
				AllowDirect:      approval.AllowDirect,
				ExpectedDir:      src.Dir,
				ExpectedManifest: approval.ManifestSHA256,
				ExpectedArtifact: approval.ArtifactSHA256,
				ExpectedUIAssets: approval.UIAssetsDigest,
			}); aErr != nil {
				err = fmt.Errorf("写入本地指纹信任表失败：%w", aErr)
			}
		}
		installed := mktStore.ListInstalled()
		postUI(s, func() {
			hub.LocalUpload.Submitting = false
			hub.Market.Catalog.Installed = installed
			if err != nil {
				hub.LocalUpload.Error = err.Error()
				hub.ActionError = err.Error()
				notifyMarketUI(s, deps)
				return
			}
			hub.CloseLocalUploadReview()
			msg := "已信任并安装本地插件：" + src.ID
			hub.ActionError = ""
			hub.ActionNotice = msg
			refreshAfterMutation(s, deps, msg)
		})
	})
	return nil
}

func verifyInstalledLocalTOCTOU(inspect func(dir string) (LocalInspectInfo, error), src coremarket.ResolvedPluginSource, approval LocalUploadApproval) error {
	hasExpected := strings.TrimSpace(approval.ManifestSHA256) != "" ||
		strings.TrimSpace(approval.ArtifactSHA256) != "" ||
		strings.TrimSpace(approval.UIAssetsDigest) != ""
	if inspect == nil {
		if hasExpected {
			return errors.New("缺少本地插件校验器，无法验证落盘指纹一致性，已中止安装并回滚")
		}
		return nil
	}
	insp, err := inspect(src.Dir)
	if err != nil {
		return fmt.Errorf("落盘后重新校验本地插件失败（已回滚）：%w", err)
	}
	if wantID := strings.TrimSpace(approval.PluginID); wantID != "" && insp.ID != wantID {
		return fmt.Errorf("插件 ID 在审阅后发生变化（预期 %s，实际 %s），已中止安装并回滚", wantID, insp.ID)
	}
	if wantManifest := strings.TrimSpace(approval.ManifestSHA256); wantManifest != "" {
		if insp.ManifestSHA256 != wantManifest ||
			insp.ArtifactSHA256 != strings.TrimSpace(approval.ArtifactSHA256) ||
			insp.UIAssetsDigest != strings.TrimSpace(approval.UIAssetsDigest) {
			return errors.New("本地插件文件在审阅后发生变更（SHA-256 指纹不一致），已中止安装并回滚")
		}
	} else {
		if wantArt := strings.TrimSpace(approval.ArtifactSHA256); wantArt != "" && insp.ArtifactSHA256 != wantArt {
			return errors.New("本地插件产物指纹不一致，已中止安装并回滚")
		}
		if wantUI := strings.TrimSpace(approval.UIAssetsDigest); wantUI != "" && insp.UIAssetsDigest != wantUI {
			return errors.New("本地插件界面资产指纹不一致，已中止安装并回滚")
		}
	}
	return nil
}

func rollbackLocalPluginInstall(mktStore *coremarket.Store, src coremarket.ResolvedPluginSource) {
	if mktStore != nil && strings.TrimSpace(src.ID) != "" {
		if _, err := mktStore.UninstallLocalPlugin(src.ID); err != nil {
			log.Printf("plume: rollback local plugin %q via store failed: %v", src.ID, err)
		}
	}
	if dir := strings.TrimSpace(src.Dir); dir != "" {
		if err := os.RemoveAll(dir); err != nil {
			log.Printf("plume: rollback local plugin dir %q failed: %v", dir, err)
		}
	}
}

// UninstallLocalPluginAsync 异步卸载本地上传插件并自动恢复同名市场版本，同时卸载已挂载 WebView 并触发宿主刷新。
func UninstallLocalPluginAsync(s *state.App, deps Deps, pluginID string) error {
	mktStore := resolveMarketStore(s)
	if mktStore == nil {
		return errors.New("插件市场存储未初始化")
	}
	pctx := lifeCtxOrBg(s)
	spawnBG(s, func() {
		restored, err := mktStore.UninstallLocalPlugin(pluginID)
		if err == nil && deps.RevokeLocalTrust != nil {
			if rErr := deps.RevokeLocalTrust(pctx, pluginID); rErr != nil {
				log.Printf("plume: revoke local trust after local uninstall %q failed: %v", pluginID, rErr)
			}
		}
		if err == nil && deps.OnPluginUninstalled != nil {
			deps.OnPluginUninstalled(pluginID)
		}
		if err == nil && deps.RefreshPlugins != nil {
			if rErr := deps.RefreshPlugins(pctx); rErr != nil {
				log.Printf("plume: refresh plugins after local uninstall %q failed: %v", pluginID, rErr)
			}
		}
		installed := mktStore.ListInstalled()
		postUI(s, func() {
			hub := &s.AgentRuntime.ExtensionsHub
			hub.Market.Catalog.Installed = installed
			if err != nil {
				hub.ActionError = err.Error()
				notifyMarketUI(s, deps)
				return
			}
			msg := "已卸载本地插件：" + pluginID
			if restored {
				msg = "已卸载本地版并恢复市场版：" + pluginID
			}
			hub.ActionError = ""
			hub.ActionNotice = msg
			refreshAfterMutation(s, deps, msg)
		})
	})
	return nil
}

func resolveMarketStore(s *state.App) *coremarket.Store {
	if s == nil {
		return nil
	}
	if s.RT != nil && s.RT.Ext != nil && s.RT.Ext.MarketStore != nil {
		return s.RT.Ext.MarketStore
	}
	if strings.TrimSpace(s.DataDir) != "" {
		return coremarket.NewStore(s.DataDir)
	}
	return nil
}
