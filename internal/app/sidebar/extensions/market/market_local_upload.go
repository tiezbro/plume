// market_local_upload.go 实现本地 v2 插件上传审阅弹窗与防 TOCTOU 确认载荷（LocalUploadApproval）：
// 优先经宿主注入的异步回调 OnInspectLocalDir 在后台统一复用 pluginruntime 唯一真源解析并计算 SHA-256，
// 绝不在 UI 线程扫描 256MiB 产物或 32MiB UI 资产；未注入回调时仅保留 ≤128KiB manifest.json 轻量兜底。
package market

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const maxLocalManifestBytes int64 = 128 * 1024

// LocalUploadApproval 携带用户审阅并确认信任时锁定的本地插件目录与预期摘要快照，
// 供宿主在落盘拷贝后严格比对一致再写入信任表，消除审阅-安装窗口的 TOCTOU 风险。
type LocalUploadApproval struct {
	Dir            string
	PluginID       string
	ManifestSHA256 string
	ArtifactSHA256 string
	UIAssetsDigest string
	DevMode        bool
	AllowDirect    bool
}

// StartLocalPluginReview 启动本地插件审阅流程：
// 当宿主注入了异步检查回调 onInspect 时，立即以「校验中」状态打开弹窗并交由后台唯一真源解析（零 UI 线程磁盘阻塞）；
// 当 onInspect 为 nil（如轻量无头单测）时，退回 OpenLocalPluginDirForReview 仅读取 ≤128KiB manifest.json 兜底。
func StartLocalPluginReview(st *stateext.HubState, dir string, onInspect func(dir string)) {
	if st == nil {
		return
	}
	cleanDir := strings.TrimSpace(dir)
	if onInspect != nil {
		st.LocalUpload = stateext.LocalPluginUploadState{
			Open:    true,
			Preview: stateext.LocalPluginPreview{SrcDir: cleanDir},
		}
		SyncHubState(st)
		onInspect(cleanDir)
		return
	}
	OpenLocalPluginDirForReview(st, cleanDir)
}

// OpenLocalPluginDirForReview 仅在未注入异步后台检查器时作为轻量兜底，
// 安全读取 ≤128KiB manifest.json 并打开审阅弹窗（不在 UI 线程扫描产物或 UI 资源文件）。
func OpenLocalPluginDirForReview(st *stateext.HubState, dir string) {
	if st == nil {
		return
	}
	preview, err := readLightweightLocalPreview(dir)
	if err != nil {
		st.OpenLocalUploadError(dir, err.Error())
		SyncHubState(st)
		return
	}
	st.OpenLocalUploadReview(preview)
	SyncHubState(st)
}

func readLightweightLocalPreview(srcDir string) (stateext.LocalPluginPreview, error) {
	msgs := locales.In(locales.ActiveLocale())
	cleanDir := filepath.Clean(strings.TrimSpace(srcDir))
	if cleanDir == "" || cleanDir == "." {
		return stateext.LocalPluginPreview{}, errors.New(msgs.ExtLocalUploadErrInvalidDir())
	}
	info, err := os.Lstat(cleanDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return stateext.LocalPluginPreview{}, errors.New(msgs.ExtLocalUploadErrNotRealDir())
	}
	rawManifest, err := readBoundedManifestNoSymlink(cleanDir, msgs)
	if err != nil {
		return stateext.LocalPluginPreview{}, locales.Wrap(msgs.ExtLocalUploadErrReadManifest(err.Error()), err)
	}
	var doc struct {
		ManifestVersion int    `json:"manifestVersion"`
		ID              string `json:"id"`
		Version         string `json:"version"`
		DisplayName     string `json:"displayName"`
		Description     string `json:"description"`
		Runtime         string `json:"runtime"`
		Execution       string `json:"execution"`
		Observe         string `json:"observe"`
		Manage          string `json:"manage"`
		Engines         []struct {
			ID          string `json:"id"`
			DisplayName string `json:"displayName"`
		} `json:"engines"`
		Capabilities []struct {
			Name     string   `json:"name"`
			Scope    string   `json:"scope"`
			Domains  []string `json:"domains"`
			Binaries []string `json:"binaries"`
			Reason   string   `json:"reason"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(rawManifest, &doc); err != nil {
		return stateext.LocalPluginPreview{}, locales.Wrap(msgs.ExtLocalUploadErrParseManifest(err.Error()), err)
	}
	if doc.ManifestVersion != coremarket.ProtocolVersionV2 {
		return stateext.LocalPluginPreview{}, errors.New(msgs.ExtLocalUploadErrUnsupportedVersion(doc.ManifestVersion))
	}
	id := strings.TrimSpace(doc.ID)
	if id == "" {
		return stateext.LocalPluginPreview{}, errors.New(msgs.ExtLocalUploadErrMissingID())
	}
	rt := strings.TrimSpace(doc.Runtime)
	if rt != coremarket.RuntimeNode && rt != coremarket.RuntimeNativeBin {
		return stateext.LocalPluginPreview{}, errors.New(msgs.ExtLocalUploadErrUnsupportedRuntime(rt))
	}

	domainSet := map[string]struct{}{}
	binarySet := map[string]struct{}{}
	caps := make([]stateext.LocalPluginCapPreview, 0, len(doc.Capabilities))
	for _, capItem := range doc.Capabilities {
		name := strings.TrimSpace(capItem.Name)
		if name == "" {
			continue
		}
		var domains []string
		for _, d := range capItem.Domains {
			if clean := strings.TrimSpace(d); clean != "" {
				domains = append(domains, clean)
				domainSet[clean] = struct{}{}
			}
		}
		if name == "process.stdio" {
			for _, b := range capItem.Binaries {
				if clean := strings.TrimSpace(b); clean != "" {
					binarySet[clean] = struct{}{}
				}
			}
		}
		caps = append(caps, stateext.LocalPluginCapPreview{
			Name: name, Scope: strings.TrimSpace(capItem.Scope),
			Domains: domains, Reason: strings.TrimSpace(capItem.Reason),
		})
	}
	var engines []string
	engineSet := map[string]bool{}
	for _, eng := range doc.Engines {
		engID, disp := strings.TrimSpace(eng.ID), strings.TrimSpace(eng.DisplayName)
		label := engID
		if disp != "" && disp != engID {
			label = disp
			if engID != "" {
				label = disp + " (" + engID + ")"
			}
		}
		if label != "" && !engineSet[label] {
			engineSet[label] = true
			engines = append(engines, label)
		}
	}

	name := strings.TrimSpace(doc.DisplayName)
	if name == "" {
		name = id
	}
	sumManifest := sha256.Sum256(rawManifest)
	return stateext.LocalPluginPreview{
		SrcDir:          cleanDir,
		ID:              id,
		Version:         strings.TrimSpace(doc.Version),
		DisplayName:     name,
		Description:     strings.TrimSpace(doc.Description),
		Runtime:         rt,
		Execution:       strings.ToLower(strings.TrimSpace(doc.Execution)),
		ProtocolVersion: doc.ManifestVersion,
		Capabilities:    caps,
		NetworkDomains:  sortedSetKeys(domainSet),
		Engines:         engines,
		ProcessBinaries: sortedSetKeys(binarySet),
		Observe:         strings.TrimSpace(doc.Observe),
		Manage:          strings.TrimSpace(doc.Manage),
		ManifestSHA256:  hex.EncodeToString(sumManifest[:]),
	}, nil
}

func sortedSetKeys(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func readBoundedManifestNoSymlink(baseDir string, msgs locales.Messages) ([]byte, error) {
	full := filepath.Join(baseDir, "manifest.json")
	info, err := os.Lstat(full)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New(msgs.ExtLocalUploadErrSymlinkForbidden())
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New(msgs.ExtLocalUploadErrManifestNotRegular())
	}
	f, err := os.Open(full)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxLocalManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maxLocalManifestBytes {
		return nil, errors.New(msgs.ExtLocalUploadErrManifestTooLarge(int(maxLocalManifestBytes)))
	}
	return raw, nil
}

// BuildLocalUploadReviewDialog 渲染本地插件上传前的权限审阅与 SHA-256 指纹确认模态弹窗（须在顶层 Overlay 调用）。
func BuildLocalUploadReviewDialog(
	st *stateext.HubState,
	onConfirm func(approval LocalUploadApproval) error,
) {
	if st == nil {
		return
	}
	lc := NewLiveColors()
	r := lc.R
	cardStyle := lc.CardBox()
	sig, _ := AcquireHubSignals(st)
	closeReview := WithSync(st.CloseLocalUploadReview, sig.SyncFromState)
	submittingFn := OnRev(sig.Rev, func() bool { return st.LocalUpload.Submitting })
	confirmDisabledFn := OnRev(sig.Rev, func() bool {
		return st.LocalUpload.Submitting || st.LocalUpload.Preview.ID == ""
	})
	type previewKey struct {
		id, dir, exec, manSHA, artSHA, uiDig, errText string
	}
	ui.Show(sig.LocalUploadOpen, func() {
		overlay.ModalDialog(overlay.ModalDialogSpec{
			BackdropKey: "market-local-upload-backdrop",
			DialogKey:   "market-local-upload-dialog",
			Label:       locales.ExtLocalUploadReviewTitle,
			Width:       540,
			BlockClose:  func() bool { return st.LocalUpload.Submitting },
			OnClose:     closeReview,
			Body: func() {
				ui.Column().Key("market-local-upload-body").Style(s.Width(s.Fill), s.Padding(theme.Space20), s.Gap(theme.Space12)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
						ui.Icon(icons.ShieldAlert).Style(s.Width(18), s.Height(18), s.TextColor(lc.Warning), s.NoShrink(true))
						ui.Text(locales.ExtLocalUploadReviewTitle).Style(
							s.FontSize(theme.FontH2), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(lc.Ink),
						)
					})
					ui.DynamicOn(func() previewKey {
						_ = sig.Rev.Get()
						pv := st.LocalUpload.Preview
						return previewKey{
							id:      pv.ID,
							dir:     pv.SrcDir,
							exec:    pv.Execution,
							manSHA:  pv.ManifestSHA256,
							artSHA:  pv.ArtifactSHA256,
							uiDig:   pv.UIAssetsDigest,
							errText: st.LocalUpload.Error,
						}
					}, func(_ previewKey) {
						up := &st.LocalUpload
						pv := up.Preview
						if pv.ID == "" && up.Error == "" {
							ui.Column().Key("market-local-inspecting").Style(
								s.Width(s.Fill), s.Padding(theme.Space10, theme.Space12),
								s.Gap(theme.Space6), s.BorderWidth(1), cardStyle,
							).Children(func() {
								ui.Text(locales.ExtLocalUploadInspecting).Style(s.FontSize(theme.FontControl), s.TextColor(lc.InkMuted))
								if pv.SrcDir != "" {
									ui.Text(pv.SrcDir).Style(s.Font("monospace"), s.FontSize(theme.FontLabel), s.TextColor(lc.InkFaint), s.SingleLine(true))
								}
							})
						} else if pv.ID != "" {
							buildLocalUploadMetaSummary(lc, pv)
							buildLocalUploadPermissions(lc, pv)
							buildLocalUploadFingerprints(r, pv)
							if strings.EqualFold(strings.TrimSpace(pv.Execution), "direct") {
								feedback.Banner(feedback.BannerSpec{
									Key:    "market-local-direct-warn",
									Tone:   feedback.BannerDanger,
									Icon:   icons.ShieldAlert,
									Detail: locales.SettingsPluginsDirectTrustWarn,
								})
							}
							feedback.Banner(feedback.BannerSpec{
								Key:    "market-local-upload-warn",
								Tone:   feedback.BannerWarning,
								Icon:   icons.TriangleAlert,
								Detail: locales.ExtLocalUploadUnsignedWarn,
							})
						}
						if up.Error != "" {
							ui.Text(up.Error).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(lc.Danger))
						}
					})
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(theme.Space8)).Children(func() {
						action.Button(action.ButtonSpec{
							Key:      "market-local-upload-cancel",
							Label:    locales.ExtCancel,
							Tone:     action.ToneSecondary,
							Size:     action.SizeXL,
							Disabled: submittingFn,
							OnClick:  closeReview,
						})
						action.Button(action.ButtonSpec{
							Key:  "market-local-upload-confirm",
							Tone: action.TonePrimary,
							Size: action.SizeXL,
							Label: func() string {
								_ = sig.Rev.Get()
								if st.LocalUpload.Submitting {
									return locales.ExtMarketInstalling()
								}
								if strings.EqualFold(strings.TrimSpace(st.LocalUpload.Preview.Execution), "direct") {
									return locales.SettingsPluginsDirectTrustApprove()
								}
								return locales.ExtLocalUploadConfirmInstall()
							},
							Disabled: confirmDisabledFn,
							OnClick: func() {
								up := &st.LocalUpload
								pv := up.Preview
								if onConfirm == nil {
									st.CloseLocalUploadReview()
									sig.SyncFromState()
									return
								}
								up.Error = ""
								err := onConfirm(LocalUploadApproval{
									Dir:            pv.SrcDir,
									PluginID:       pv.ID,
									ManifestSHA256: pv.ManifestSHA256,
									ArtifactSHA256: pv.ArtifactSHA256,
									UIAssetsDigest: pv.UIAssetsDigest,
									AllowDirect:    strings.EqualFold(strings.TrimSpace(pv.Execution), "direct"),
								})
								if err != nil {
									up.Error = err.Error()
									sig.SyncFromState()
									return
								}
								if !up.Submitting {
									st.CloseLocalUploadReview()
								}
								sig.SyncFromState()
							},
						})
					})
				})
			},
		})
	})
}

func buildLocalUploadMetaSummary(lc LiveColors, pv stateext.LocalPluginPreview) {
	ui.Column().Key("market-local-meta").Style(
		s.Width(s.Fill), s.Padding(theme.Space10, theme.Space12), s.Gap(theme.Space6), s.BorderWidth(1), lc.CardBox(),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			ui.Text(pv.DisplayName).Style(
				s.FontSize(theme.FontTitle), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(lc.Ink),
			)
			ui.Text(pv.ID).Style(s.Font("monospace"), s.FontSize(theme.FontCaption), s.TextColor(lc.InkMuted))
			if pv.Version != "" {
				ver := pv.Version
				display.Badge(display.BadgeSpec{
					Text:     func() string { return "v" + ver },
					Tone:     display.BadgeNeutral,
					Outlined: true,
				})
			}
			rt := pv.Runtime
			display.Badge(display.BadgeSpec{
				Text: func() string { return RuntimeDisplayLabel(rt) },
				Tone: display.BadgeInfo,
			})
			proto := pv.ProtocolVersion
			display.Badge(display.BadgeSpec{
				Text:     func() string { return fmt.Sprintf("Protocol v%d", proto) },
				Tone:     display.BadgeNeutral,
				Outlined: true,
			})
			if strings.EqualFold(strings.TrimSpace(pv.Execution), "direct") {
				display.Badge(display.BadgeSpec{
					Key:  "local-exec-direct",
					Text: locales.SettingsPluginsExecDirectPending,
					Tone: display.BadgeWarning,
					Dot:  true,
				})
			}
		})
		if pv.SrcDir != "" {
			ui.Text(pv.SrcDir).Style(
				s.Font("monospace"), s.FontSize(theme.FontLabel), s.TextColor(lc.InkFaint), s.SingleLine(true),
			)
		}
	})
}

func buildLocalUploadPermissions(lc LiveColors, pv stateext.LocalPluginPreview) {
	ui.Column().Key("market-local-perms").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
		ui.Text(locales.ExtLocalUploadPermsTitle).Style(
			s.FontSize(theme.FontSmall), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(lc.Ink),
		)
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6), s.Align(s.Center)).Children(func() {
			if len(pv.Capabilities) == 0 {
				display.Badge(display.BadgeSpec{
					Text: locales.ExtLocalUploadNoExtraCaps,
					Tone: display.BadgeNeutral,
				})
			} else {
				for idx, capItem := range pv.Capabilities {
					txt := capItem.Name
					if capItem.Scope != "" {
						txt += " (" + capItem.Scope + ")"
					}
					spec := display.BadgeSpec{
						Key:      fmt.Sprintf("local-cap-%d", idx),
						Text:     func() string { return txt },
						Tone:     display.BadgeNeutral,
						Outlined: true,
					}
					if capItem.Name == "process.stdio" {
						spec = display.BadgeSpec{
							Key:  spec.Key,
							Text: func() string { return txt },
							Tone: display.BadgeWarning,
							Dot:  true,
						}
					}
					display.Badge(spec)
				}
			}
			if strings.EqualFold(pv.Observe, "all") {
				display.Badge(display.BadgeSpec{
					Key:  "local-observe-all",
					Text: locales.ExtLocalUploadObserveAllBadge,
					Tone: display.BadgeWarning,
					Dot:  true,
				})
			}
			if strings.EqualFold(pv.Manage, "sessions") {
				display.Badge(display.BadgeSpec{
					Key:  "local-manage-sessions",
					Text: locales.ExtLocalUploadManageSessionsBadge,
					Tone: display.BadgeDanger,
					Dot:  true,
				})
			}
		})
		buildLocalBadgeRow(lc.R, locales.ExtLocalUploadDomainWhitelist, "local-dom", pv.NetworkDomains, display.BadgeInfo)
		buildLocalBadgeRow(lc.R, locales.ExtLocalUploadEnginesLabel, "local-engine", pv.Engines, display.BadgeWarning)
		buildLocalBadgeRow(lc.R, locales.ExtLocalUploadBinaryWhitelist, "local-bin", pv.ProcessBinaries, display.BadgeDanger)
		if len(pv.ProcessBinaries) > 0 {
			feedback.Banner(feedback.BannerSpec{
				Key:    "market-local-procstdio-warn",
				Tone:   feedback.BannerDanger,
				Icon:   icons.ShieldAlert,
				Detail: locales.ExtLocalUploadProcStdioWarn,
			})
		}
	})
}
