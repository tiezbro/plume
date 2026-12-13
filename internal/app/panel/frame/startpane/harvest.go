// harvest.go 从当前会话消息流与工具调用中零 I/O 采集计划、文档、产物、改动文件、链接、上传附件与使用过的技能，
// 并借助轻量签名缓存避免同一会话在无变更帧重复扫描。
package startpane

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"plume/internal/app/state"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
)

// HarvestCache 在 UI 主线程缓存右侧面板「开始」页最近一次会话消息流摘要采集结果，
// 配合 state.StartPaneState 的 CacheGen 世代号与会话签名实现增量命中与切会话失效重建。
type HarvestCache struct {
	sessionID string
	signature string
	gen       uint64
	data      *sessionMessageHarvest
}

type harvestPlan struct {
	title    string
	filePath string
	markdown string
}

type sessionMessageHarvest struct {
	plans         []harvestPlan
	docPaths      []string
	artifactPaths []string
	modifiedPaths []string
	links         []string
	uploadImages  []llm.Content
	uploadFiles   []string
	skillNames    []string
}

func sessionScratchRoot(a *state.App, sid string) string {
	sid = strings.TrimSpace(sid)
	if sid == "" || strings.ContainsAny(sid, `/\`) || sid == "." || sid == ".." {
		return ""
	}
	if a.RT != nil && a.RT.Data != nil && a.RT.Data.ScratchMgr != nil {
		if root := strings.TrimSpace(a.RT.Data.ScratchMgr.Root()); root != "" {
			return filepath.Clean(filepath.Join(root, sid))
		}
	}
	dataDir := strings.TrimSpace(a.DataDir)
	if dataDir == "" && a.RT != nil && a.RT.Data != nil {
		dataDir = strings.TrimSpace(a.RT.Data.DataDir)
	}
	if dataDir == "" {
		return ""
	}
	return filepath.Clean(filepath.Join(dataDir, "scratch", sid))
}

func harvestSessionCached(
	st *state.StartPaneState,
	cache *HarvestCache,
	sv *state.SessionView,
	sid, cwd, scratchRoot string,
) *sessionMessageHarvest {
	if sid == "" || sv == nil || len(sv.Messages) == 0 {
		return &sessionMessageHarvest{}
	}
	last := sv.Messages[len(sv.Messages)-1]
	lastSig := 0
	if last != nil {
		lastSig = last.Seq*31 + len(last.Text) + len(last.ToolCalls)*7 + len(last.Images)*3 + len(last.FileRefs)*5
	}
	sig := fmt.Sprintf("m:%d:l:%d:t:%d:c:%s:s:%s", len(sv.Messages), lastSig, len(sv.TouchedFiles), cwd, scratchRoot)
	var wantGen uint64
	if st != nil {
		wantGen = st.CacheGen
	}
	if cache != nil && cache.data != nil &&
		cache.gen == wantGen && cache.sessionID == sid && cache.signature == sig &&
		(st == nil || (st.CacheSessionID == sid && st.CacheSignature == sig)) {
		return cache.data
	}

	out := harvestSessionMessages(sv, cwd, scratchRoot)
	if st != nil {
		st.CacheSessionID = sid
		st.CacheSignature = sig
	}
	if cache != nil {
		cache.sessionID = sid
		cache.signature = sig
		cache.gen = wantGen
		cache.data = out
	}
	return out
}

func harvestSessionMessages(sv *state.SessionView, cwd, scratchRoot string) *sessionMessageHarvest {
	h := &sessionMessageHarvest{}
	seenDoc := map[string]struct{}{}
	seenArt := map[string]struct{}{}
	seenMod := map[string]struct{}{}
	seenLink := map[string]struct{}{}
	seenImg := map[string]struct{}{}
	seenUpFile := map[string]struct{}{}
	seenSkill := map[string]struct{}{}

	addUnique := func(dst *[]string, seen map[string]struct{}, val string) {
		val = strings.TrimSpace(val)
		if val == "" {
			return
		}
		if _, dup := seen[val]; dup {
			return
		}
		seen[val] = struct{}{}
		*dst = append(*dst, val)
	}
	addPath := func(raw string, edited bool) {
		abs := ResolveSessionPath(raw, cwd, scratchRoot)
		if abs == "" {
			return
		}
		if skill := SkillNameFromSkillMDPath(abs); skill != "" {
			addUnique(&h.skillNames, seenSkill, skill)
		}
		if IsDocumentPath(abs) {
			addUnique(&h.docPaths, seenDoc, abs)
		}
		if edited {
			addUnique(&h.modifiedPaths, seenMod, abs)
			if IsImagePath(abs) || strings.HasSuffix(strings.ToLower(abs), ".html") {
				addUnique(&h.artifactPaths, seenArt, abs)
			}
		}
	}

	for _, msg := range sv.Messages {
		if msg == nil {
			continue
		}
		for _, u := range ExtractURLs(msg.Text) {
			addUnique(&h.links, seenLink, u)
		}
		if msg.Mine {
			for _, sk := range ExtractDollarSkills(msg.Text) {
				addUnique(&h.skillNames, seenSkill, sk)
			}
			for _, f := range msg.FileRefs {
				abs := ResolveSessionPath(f.Path, cwd, scratchRoot)
				addUnique(&h.uploadFiles, seenUpFile, abs)
				addPath(abs, false)
			}
			for _, img := range msg.Images {
				key := strings.TrimSpace(img.Path)
				if key == "" {
					key = strings.TrimSpace(img.Data)
				}
				if key != "" {
					if _, dup := seenImg[key]; !dup {
						seenImg[key] = struct{}{}
						h.uploadImages = append(h.uploadImages, img)
					}
				}
			}
		}
		for _, tc := range msg.ToolCalls {
			if tc == nil {
				continue
			}
			harvestToolCall(tc, h, seenLink, seenSkill, addUnique, addPath)
		}
	}
	if len(sv.TouchedFiles) > 0 {
		keys := make([]string, 0, len(sv.TouchedFiles))
		for k := range sv.TouchedFiles {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			addPath(k, false)
		}
	}
	return h
}

func harvestToolCall(
	tc *state.ToolCallEntry,
	h *sessionMessageHarvest,
	seenLink, seenSkill map[string]struct{},
	addUnique func(*[]string, map[string]struct{}, string),
	addPath func(string, bool),
) {
	name := strings.ToLower(strings.TrimSpace(tc.Name))
	if name == "submit_plan" && !tc.IsError && len(tc.Details) > 0 {
		var det workflow.PlanDetails
		if json.Unmarshal(tc.Details, &det) == nil && (strings.TrimSpace(det.Title) != "" || strings.TrimSpace(det.File) != "") {
			title := strings.TrimSpace(det.Title)
			if title == "" {
				title = filepath.Base(det.File)
			}
			h.plans = append(h.plans, harvestPlan{title: title, filePath: det.File, markdown: det.Plan})
		}
	}
	if name == "skill" || name == "load_skill" || name == "use_skill" {
		for _, s := range ExtractJSONStringFields(tc.Input, "name", "skill", "skill_name") {
			addUnique(&h.skillNames, seenSkill, s)
		}
	}
	for _, u := range ExtractJSONStringFields(tc.Input, "url", "uri", "href") {
		for _, clean := range ExtractURLs(u) {
			addUnique(&h.links, seenLink, clean)
		}
	}
	edited := IsFileEditTool(name)
	if edited || IsFileReadTool(name) {
		if tc.DiffPath != "" {
			addPath(tc.DiffPath, true)
		}
		for _, fp := range ExtractJSONStringFields(tc.Input, "path", "file_path", "filePath", "target_file", "TargetFile") {
			addPath(fp, edited)
		}
	}
}
