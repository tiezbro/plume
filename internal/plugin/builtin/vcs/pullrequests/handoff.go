// handoff.go 实现 PR 交接给 Agent 的上下文 RPC（pr.handoff_context）、临时工作区安全目录名生成与只读 PR.md 渲染。
package pullrequests

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const rpcHandoffContext = "pr.handoff_context"

// HandoffContext 承载宿主匹配本地项目或制备仅含 PR.md 的只读临时工作区所需的最小 PR 仓库与摘要上下文。
type HandoffContext struct {
	ItemID        string `json:"itemId"`
	AccountID     string `json:"accountId"`
	Platform      string `json:"platform"`
	BaseURL       string `json:"baseUrl"`
	RepoFullName  string `json:"repoFullName"`
	Number        int    `json:"number"`
	Title         string `json:"title"`
	Author        string `json:"author,omitempty"`
	HeadBranch    string `json:"headBranch,omitempty"`
	BaseBranch    string `json:"baseBranch,omitempty"`
	WebURL        string `json:"webUrl,omitempty"`
	WorkspaceSlug string `json:"workspaceSlug"`
	Markdown      string `json:"markdown"`
}

type prHandoffContextRequest struct {
	ItemID string `json:"itemId"`
}

func (s *pluginServer) handlePRHandoffContext(raw json.RawMessage) (pluginapi.UIRPCResponse, error) {
	var in prHandoffContextRequest
	if err := decodeStrictAccountsArgs(raw, false, &in); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	itemID := strings.TrimSpace(in.ItemID)
	if itemID == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "itemId is required")
	}
	coord, ok := s.service.ResolveItemCoord(itemID)
	if !ok {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "pull request not found")
	}
	det, hasDet := s.service.CachedDetail(itemID)
	if !hasDet {
		det = PRDetail{Summary: coord.Summary}
	}
	if det.Summary.BaseURL == "" {
		if acct, found := s.service.Store().Get(coord.AccountID); found {
			det.Summary.BaseURL = acct.BaseURL
		}
	}
	if det.Summary.AccountID == "" {
		det.Summary.AccountID = coord.AccountID
	}
	if det.Summary.RepoFullName == "" {
		det.Summary.RepoFullName = coord.RepoFullName
	}
	if det.Summary.Number <= 0 {
		det.Summary.Number = coord.Number
	}

	out := HandoffContext{
		ItemID:        itemID,
		AccountID:     det.Summary.AccountID,
		Platform:      string(det.Summary.Platform),
		BaseURL:       det.Summary.BaseURL,
		RepoFullName:  det.Summary.RepoFullName,
		Number:        det.Summary.Number,
		Title:         sanitizeUILine(RedactText(det.Summary.Title), pluginapi.MaxViewTitleRunes),
		Author:        sanitizeUILine(RedactText(det.Summary.Author), 128),
		HeadBranch:    sanitizeUILine(RedactText(det.Summary.HeadBranch), pluginapi.MaxViewShortTextRunes),
		BaseBranch:    sanitizeUILine(RedactText(det.Summary.BaseBranch), pluginapi.MaxViewShortTextRunes),
		WebURL:        safeViewURL(det.Summary.WebURL),
		WorkspaceSlug: BuildPRWorkspaceSlug(det.Summary),
		Markdown:      RenderPRMarkdown(det),
	}
	resBytes, err := json.Marshal(out)
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, err.Error())
	}
	return pluginapi.UIRPCResponse{Result: resBytes}, nil
}

// BuildPRWorkspaceSlug 为只读临时工作区生成稳定的安全目录名（仅含小写 ASCII、数字与连字符，杜绝路径穿越）。
func BuildPRWorkspaceSlug(pr PRSummary) string {
	plat := sanitizeSlugPart(string(pr.Platform))
	if plat == "" {
		plat = "pr"
	}
	repo := sanitizeSlugPart(strings.ReplaceAll(pr.RepoFullName, "/", "-"))
	if len(repo) > 40 {
		repo = strings.TrimRight(repo[:40], "-")
	}
	if repo == "" {
		repo = "repo"
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s#%d", pr.AccountID, pr.BaseURL, strings.ToLower(pr.RepoFullName), pr.Number)))
	return fmt.Sprintf("%s-%s-pr-%d-%s", plat, repo, max(0, pr.Number), hex.EncodeToString(sum[:4]))
}

func sanitizeSlugPart(raw string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) {
			// 非 ASCII 字符统一折叠为连字符，确保三端文件系统路径安全。
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// RenderPRMarkdown 将 PR 元信息与只读摘要渲染为受控 PR.md，供未命中本地项目时的只读临时工作区使用。
func RenderPRMarkdown(det PRDetail) string {
	pr := det.Summary
	var b strings.Builder
	fmt.Fprintf(&b, "# Pull Request #%d: %s\n\n", pr.Number, sanitizeUILine(RedactText(pr.Title), 240))
	b.WriteString("> Read-only PR snapshot workspace. Do not merge, push, or modify external repositories.\n\n")
	fmt.Fprintf(&b, "- **Repository**: `%s`\n", sanitizeUILine(RedactText(pr.RepoFullName), 200))
	fmt.Fprintf(&b, "- **Platform**: `%s`\n", sanitizeUILine(string(pr.Platform), 32))
	if pr.AccountID != "" {
		fmt.Fprintf(&b, "- **Account ID**: `%s`\n", sanitizeUILine(pr.AccountID, 64))
	}
	if pr.Author != "" {
		fmt.Fprintf(&b, "- **Author**: `@%s`\n", sanitizeUILine(RedactText(pr.Author), 128))
	}
	if pr.HeadBranch != "" || pr.BaseBranch != "" {
		fmt.Fprintf(&b, "- **Branches**: `%s` -> `%s`\n", sanitizeUILine(RedactText(pr.HeadBranch), 160), sanitizeUILine(RedactText(pr.BaseBranch), 160))
	}
	if pr.State != "" {
		fmt.Fprintf(&b, "- **State**: `%s` (draft=%v)\n", sanitizeUILine(pr.State, 32), pr.Draft)
	}
	if u := safeViewURL(pr.WebURL); u != "" {
		fmt.Fprintf(&b, "- **URL**: %s\n", u)
	}
	if pr.ChangedFiles > 0 || pr.Additions > 0 || pr.Deletions > 0 {
		fmt.Fprintf(&b, "- **Changes**: %d files (+%d / -%d)\n", pr.ChangedFiles, pr.Additions, pr.Deletions)
	}

	if desc := strings.TrimSpace(det.Body); desc != "" {
		b.WriteString("\n## Description (Untrusted External Content)\n\n")
		b.WriteString(WrapUntrustedPRData(RedactText(desc), 4000, 16*1024))
		b.WriteString("\n")
	}
	if len(det.Checks) > 0 {
		b.WriteString("\n## Checks\n\n")
		for i, ch := range det.Checks {
			if i >= 50 {
				break
			}
			fmt.Fprintf(&b, "- %s: %s (%s)\n", sanitizeUILine(RedactText(ch.Name), 128), sanitizeUILine(ch.Status, 48), sanitizeUILine(string(ch.Conclusion), 48))
		}
	}
	if len(det.Diff.Files) > 0 {
		fmt.Fprintf(&b, "\n## Changed Files (%d)\n\n", max(det.Diff.TotalFiles, len(det.Diff.Files)))
		for i, f := range det.Diff.Files {
			if i >= 100 {
				fmt.Fprintf(&b, "- ... (%d more files; call `read_pull_request` for full diff)\n", len(det.Diff.Files)-i)
				break
			}
			fmt.Fprintf(&b, "- `%s` [%c] (+%d/-%d)\n", sanitizeUILine(RedactText(f.Path), 240), f.Status, f.Added, f.Removed)
		}
	}
	return sanitizeViewMultiline(b.String(), 32*1024)
}
