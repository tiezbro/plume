// ui_docs.go 构造 page_sidebar（分页脱敏主机树，防 1,000 台主机超 64 KiB）与 native_settings 原生轻槽位声明式文档。
package ssh

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	// sidebarPageSize 控制单页最多渲染主机条数，确保总节点/控件数远低于 uischema 上限且文档恒小于 64 KiB。
	sidebarPageSize = 12

	secKeyPinned    = "__pinned__"
	secKeyUngrouped = "__ungrouped__"

	ctrlSidebarSearch        = "sidebar_search"
	ctrlSidebarGroup         = "sidebar_group"
	actionSidebarSearchGo    = "sidebar_search_go"
	actionSidebarSearchClear = "sidebar_search_clear"
	actionSidebarRefresh     = "sidebar_refresh"
	actionSidebarPrev        = "sidebar_prev"
	actionSidebarNext        = "sidebar_next"
	optGroupAll              = "grp_all"

	prefixGroupToggle  = "grp_tog_"
	prefixHostConnect  = "host_conn_"
	prefixHostFavorite = "host_fav_"

	ctrlDefaultTimeoutSec = "ssh_default_timeout_sec"
	ctrlAutoPauseMetrics  = "ssh_auto_pause_metrics"
	ctrlTerminalFontSize  = "ssh_terminal_font_size"
	actionSaveSettings    = "ssh_save_settings"
	actionResetSettings   = "ssh_reset_settings"
)

var terminalFontSizes = []int{11, 12, 13, 14, 15, 16, 18, 20}

type sidebarDocInput struct {
	Locale          string
	HostsResp       pluginapi.SSHHostListResponse
	Sessions        []pluginapi.SSHConnectionRef
	ActiveConnID    string
	Query           string
	SelectedGroup   string
	Offset          int
	CollapsedGroups map[string]bool
	StatusMsg       string
	StatusTone      uischema.Tone
}

type sidebarDocResult struct {
	doc        uischema.Document
	hostByKey  map[string]string
	secByKey   map[string]string
	groupByOpt map[string]string
}

type hostGroupSection struct {
	key   string
	title string
	hosts []pluginapi.SSHHostView
}

type hostRowState struct {
	Connected bool
	IsCurrent bool
}

func buildBoundedSidebarDocument(in sidebarDocInput) sidebarDocResult {
	maxItems := sidebarPageSize
	for {
		res := buildPageSidebarDocument(in, maxItems)
		raw, err := json.Marshal(res.doc)
		if err == nil && len(raw) <= uischema.MaxDocumentBytes {
			return res
		}
		if maxItems <= 1 {
			return res
		}
		maxItems /= 2
	}
}

func buildPageSidebarDocument(in sidebarDocInput, maxItems int) sidebarDocResult {
	txt := textsForLocale(in.Locale)
	hostByKey := make(map[string]string)
	secByKey := make(map[string]string)
	groupByOpt := make(map[string]string)

	if maxItems <= 0 || maxItems > sidebarPageSize {
		maxItems = sidebarPageSize
	}

	activeByHost := make(map[string]pluginapi.SSHConnectionRef, len(in.Sessions))
	liveCount := 0
	for _, sess := range in.Sessions {
		if sess.Connected {
			liveCount++
			if _, exists := activeByHost[sess.HostID]; !exists || sess.ConnectionID == in.ActiveConnID {
				activeByHost[sess.HostID] = sess
			}
		}
	}

	nodes := make([]uischema.Node, 0, 24)
	if msg := sanitizeSingleLine(in.StatusMsg, uischema.MaxTextRunes); msg != "" {
		tone := in.StatusTone
		if !tone.Valid() {
			tone = uischema.ToneInfo
		}
		nodes = append(nodes, uischema.Node{
			Kind: uischema.NodeCallout,
			Text: msg,
			Tone: tone,
		})
	}

	nodes = append(nodes, uischema.Node{
		Kind:        uischema.NodeInput,
		ID:          ctrlSidebarSearch,
		Label:       txt.searchLabel,
		Value:       sanitizeSingleLine(in.Query, uischema.MaxLabelRunes),
		Placeholder: txt.searchPlaceholder,
	})

	searchActions := []uischema.Node{
		{
			Kind:  uischema.NodeButton,
			ID:    actionSidebarSearchGo,
			Label: txt.searchBtn,
			Style: uischema.StyleSecondary,
		},
		{
			Kind:  uischema.NodeButton,
			ID:    actionSidebarRefresh,
			Label: txt.refreshBtn,
			Style: uischema.StyleGhost,
		},
	}
	if strings.TrimSpace(in.Query) != "" {
		searchActions = append(searchActions, uischema.Node{
			Kind:  uischema.NodeButton,
			ID:    actionSidebarSearchClear,
			Label: txt.clearBtn,
			Style: uischema.StyleGhost,
		})
	}
	nodes = append(nodes, uischema.Node{
		Kind:     uischema.NodeRow,
		Gap:      6,
		Align:    "center",
		Children: searchActions,
	})

	if len(in.HostsResp.Groups) > 0 || strings.TrimSpace(in.SelectedGroup) != "" {
		nodes = append(nodes, buildGroupSelectNode(txt, in.HostsResp.Groups, in.SelectedGroup, groupByOpt))
	}

	totalHosts := in.HostsResp.Total
	if totalHosts < len(in.HostsResp.Items) {
		totalHosts = len(in.HostsResp.Items)
	}
	nodes = append(nodes, uischema.Node{
		Kind:  uischema.NodeRow,
		Gap:   6,
		Align: "center",
		Wrap:  true,
		Children: []uischema.Node{
			{
				Kind: uischema.NodeBadge,
				Text: formatLiveSessionsBadge(txt, liveCount),
				Tone: liveBadgeTone(liveCount),
			},
			{
				Kind: uischema.NodeBadge,
				Text: formatHostsCountBadge(txt, totalHosts),
				Tone: uischema.ToneNeutral,
			},
		},
	})

	window := selectHostWindow(in.HostsResp.Items, in.Offset, maxItems)
	if len(window) == 0 {
		emptyText := txt.emptyHostsHint
		if strings.TrimSpace(in.Query) != "" || strings.TrimSpace(in.SelectedGroup) != "" {
			emptyText = txt.emptySearchHint
		}
		nodes = append(nodes, uischema.Node{
			Kind:  uischema.NodeText,
			Text:  emptyText,
			Muted: true,
		})
	} else {
		sections := groupSidebarHosts(window, strings.TrimSpace(in.SelectedGroup) != "", txt)
		for _, sec := range sections {
			secHash := shortControlHash(sec.key)
			secByKey[secHash] = sec.key
			collapsed := in.CollapsedGroups[sec.key]
			prefix := "▾ "
			if collapsed {
				prefix = "▸ "
			}
			secLabel := sanitizeSingleLine(fmt.Sprintf("%s%s (%d)", prefix, sec.title, len(sec.hosts)), uischema.MaxLabelRunes)
			nodes = append(nodes, uischema.Node{
				Kind:  uischema.NodeButton,
				ID:    prefixGroupToggle + secHash,
				Label: secLabel,
				Style: uischema.StyleGhost,
			})
			if collapsed {
				continue
			}
			for _, h := range sec.hosts {
				hHash := shortControlHash(h.ID)
				if _, dup := hostByKey[hHash]; dup {
					continue
				}
				hostByKey[hHash] = h.ID
				sess, connected := activeByHost[h.ID]
				rowState := hostRowState{
					Connected: connected,
					IsCurrent: connected && in.ActiveConnID != "" && sess.ConnectionID == in.ActiveConnID,
				}
				nodes = append(nodes, buildHostRowNode(h, hHash, rowState))
			}
		}
	}

	if totalHosts > maxItems || in.Offset > 0 || in.HostsResp.HasMore {
		nodes = append(nodes, buildPaginationRow(txt, in.Offset, maxItems, totalHosts, in.HostsResp.HasMore))
	}

	badge := formatHostsCountBadge(txt, totalHosts)
	if liveCount > 0 {
		badge = fmt.Sprintf("%d/%d", liveCount, totalHosts)
	}
	doc := uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotPageSidebar,
		ID:            sidebarSlotID,
		Title:         txt.sidebarTitle,
		Subtitle:      txt.sidebarSubtitle,
		Badge:         sanitizeSingleLine(badge, uischema.MaxLabelRunes),
		Icon:          sshIconName,
		Nodes:         nodes,
	}
	return sidebarDocResult{
		doc:        doc,
		hostByKey:  hostByKey,
		secByKey:   secByKey,
		groupByOpt: groupByOpt,
	}
}

func buildGroupSelectNode(
	txt sshTexts,
	groups []string,
	selectedGroup string,
	groupByOpt map[string]string,
) uischema.Node {
	opts := []uischema.Option{{ID: optGroupAll, Label: txt.allGroupsOpt}}
	seen := map[string]struct{}{optGroupAll: {}}
	selectedID := optGroupAll

	addGroup := func(g string) {
		name := strings.TrimSpace(g)
		if name == "" || len(opts) >= uischema.MaxOptions {
			return
		}
		optID := "grp_" + shortControlHash(name)
		if _, dup := seen[optID]; dup {
			return
		}
		seen[optID] = struct{}{}
		groupByOpt[optID] = name
		opts = append(opts, uischema.Option{
			ID:    optID,
			Label: sanitizeSingleLine(name, uischema.MaxLabelRunes),
		})
		if name == strings.TrimSpace(selectedGroup) {
			selectedID = optID
		}
	}

	if strings.TrimSpace(selectedGroup) != "" {
		addGroup(selectedGroup)
	}
	sorted := append([]string(nil), groups...)
	sort.Strings(sorted)
	for _, g := range sorted {
		addGroup(g)
	}

	return uischema.Node{
		Kind:           uischema.NodeSelect,
		ID:             ctrlSidebarGroup,
		Label:          txt.groupLabel,
		Value:          selectedID,
		Options:        opts,
		SubmitOnChange: true,
	}
}

func selectHostWindow(items []pluginapi.SSHHostView, offset, maxItems int) []pluginapi.SSHHostView {
	if len(items) == 0 {
		return nil
	}
	// 当宿主已按 offset/limit 返回单页时直接截取上限；当调用方传入全量切片（如 1,000 台主机）时按偏移切片分页。
	start := 0
	if len(items) > maxItems && offset > 0 && offset < len(items) {
		start = offset
	}
	end := start + maxItems
	if end > len(items) {
		end = len(items)
	}
	return items[start:end]
}

func groupSidebarHosts(hosts []pluginapi.SSHHostView, groupFiltered bool, txt sshTexts) []hostGroupSection {
	var pinned []pluginapi.SSHHostView
	byGroup := make(map[string][]pluginapi.SSHHostView)
	var groupNames []string

	for _, h := range hosts {
		if h.Favorite && !groupFiltered {
			pinned = append(pinned, h)
			continue
		}
		g := strings.TrimSpace(h.Group)
		if _, exists := byGroup[g]; !exists {
			groupNames = append(groupNames, g)
		}
		byGroup[g] = append(byGroup[g], h)
	}
	sort.Strings(groupNames)

	sections := make([]hostGroupSection, 0, len(groupNames)+1)
	if len(pinned) > 0 {
		sections = append(sections, hostGroupSection{
			key:   secKeyPinned,
			title: txt.pinnedGroupTitle,
			hosts: pinned,
		})
	}
	for _, g := range groupNames {
		key := g
		title := g
		if g == "" {
			key = secKeyUngrouped
			title = txt.ungroupedTitle
		}
		sections = append(sections, hostGroupSection{
			key:   key,
			title: title,
			hosts: byGroup[g],
		})
	}
	return sections
}

func buildHostRowNode(h pluginapi.SSHHostView, hash string, st hostRowState) uischema.Node {
	prefix := ""
	if st.Connected {
		prefix = "● "
	}
	label := fmt.Sprintf("%s%s · %s@%s:%d", prefix, h.Name, h.User, h.Address, h.Port)
	btnStyle := uischema.StyleSecondary
	if st.IsCurrent {
		btnStyle = uischema.StylePrimary
	}
	favLabel := "☆"
	if h.Favorite {
		favLabel = "★"
	}
	return uischema.Node{
		Kind:  uischema.NodeRow,
		Gap:   4,
		Align: "center",
		Children: []uischema.Node{
			{
				Kind:    uischema.NodeButton,
				ID:      prefixHostConnect + hash,
				Label:   sanitizeSingleLine(label, uischema.MaxLabelRunes),
				Tooltip: sanitizeSingleLine(fmt.Sprintf("%s@%s:%d", h.User, h.Address, h.Port), uischema.MaxTooltipRunes),
				Style:   btnStyle,
			},
			{
				Kind:  uischema.NodeButton,
				ID:    prefixHostFavorite + hash,
				Label: favLabel,
				Style: uischema.StyleGhost,
			},
		},
	}
}

func buildPaginationRow(txt sshTexts, offset, pageSize, total int, hasMore bool) uischema.Node {
	if pageSize <= 0 {
		pageSize = sidebarPageSize
	}
	curPage := (offset / pageSize) + 1
	totalPages := (total + pageSize - 1) / pageSize
	if totalPages < curPage {
		totalPages = curPage
	}
	canNext := hasMore || offset+pageSize < total
	return uischema.Node{
		Kind:  uischema.NodeRow,
		Gap:   6,
		Align: "center",
		Children: []uischema.Node{
			{
				Kind:     uischema.NodeButton,
				ID:       actionSidebarPrev,
				Label:    txt.prevPageBtn,
				Style:    uischema.StyleGhost,
				Disabled: offset <= 0,
			},
			{
				Kind:  uischema.NodeText,
				Text:  fmt.Sprintf("%d / %d", curPage, totalPages),
				Muted: true,
			},
			{
				Kind:     uischema.NodeButton,
				ID:       actionSidebarNext,
				Label:    txt.nextPageBtn,
				Style:    uischema.StyleGhost,
				Disabled: !canNext,
			},
		},
	}
}

func buildSettingsDocument(locale string, cfg Settings, statusMsg string, statusTone uischema.Tone) uischema.Document {
	txt := textsForLocale(locale)
	norm := cfg.Normalize()

	nodes := make([]uischema.Node, 0, 6)
	if msg := sanitizeSingleLine(statusMsg, uischema.MaxTextRunes); msg != "" {
		tone := statusTone
		if !tone.Valid() {
			tone = uischema.ToneInfo
		}
		nodes = append(nodes, uischema.Node{
			Kind: uischema.NodeCallout,
			Text: msg,
			Tone: tone,
		})
	}

	fontOpts := make([]uischema.Option, 0, len(terminalFontSizes)+1)
	selectedFontOpt := fontSizeOptionID(norm.TerminalFontSize)
	foundFont := false
	for _, sz := range terminalFontSizes {
		if sz == norm.TerminalFontSize {
			foundFont = true
		}
		fontOpts = append(fontOpts, uischema.Option{
			ID:    fontSizeOptionID(sz),
			Label: fmt.Sprintf("%d px", sz),
		})
	}
	if !foundFont {
		fontOpts = append(fontOpts, uischema.Option{
			ID:    selectedFontOpt,
			Label: fmt.Sprintf("%d px", norm.TerminalFontSize),
		})
	}

	nodes = append(nodes,
		uischema.Node{
			Kind:        uischema.NodeInput,
			ID:          ctrlDefaultTimeoutSec,
			Label:       txt.timeoutLabel,
			Value:       strconv.Itoa(norm.DefaultTimeoutSec),
			Placeholder: txt.timeoutPlaceholder,
		},
		uischema.Node{
			Kind:           uischema.NodeToggle,
			ID:             ctrlAutoPauseMetrics,
			Label:          txt.autoPauseLabel,
			Value:          norm.AutoPauseMetricsOnBlur,
			SubmitOnChange: true,
		},
		uischema.Node{
			Kind:           uischema.NodeSelect,
			ID:             ctrlTerminalFontSize,
			Label:          txt.fontSizeLabel,
			Value:          selectedFontOpt,
			Options:        fontOpts,
			SubmitOnChange: true,
		},
		uischema.Node{
			Kind:  uischema.NodeRow,
			Gap:   8,
			Align: "center",
			Children: []uischema.Node{
				{
					Kind:  uischema.NodeButton,
					ID:    actionSaveSettings,
					Label: txt.saveBtn,
					Style: uischema.StylePrimary,
				},
				{
					Kind:  uischema.NodeButton,
					ID:    actionResetSettings,
					Label: txt.resetBtn,
					Style: uischema.StyleGhost,
				},
			},
		},
	)

	return uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotNativeSettings,
		ID:            settingsSlotID,
		Title:         txt.settingsTitle,
		Subtitle:      txt.settingsSubtitle,
		Priority:      sshSlotOrder,
		Icon:          sshIconName,
		Nodes:         nodes,
	}
}
