// forge_http.go 提供基于 CapNetFetch 的标准库 RoundTripper 适配器、安全 HTTP 底座、URL 规范化、Unified Diff 解析与四平台工厂。
package pullrequests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	// DefaultAPITimeout 为常规平台 API 请求超时上限（30 秒）。
	DefaultAPITimeout = 30 * time.Second
	// DiffAPITimeout 为拉取大 Diff 的请求超时上限（60 秒）。
	DiffAPITimeout = 60 * time.Second

	// MaxJSONBytes 为单个 JSON 响应体读取硬上限（8 MiB）。
	MaxJSONBytes int64 = 8 * 1024 * 1024
	// MaxDiffBytes 为单个 Diff 响应体读取硬上限（24 MiB）。
	MaxDiffBytes int64 = 24 * 1024 * 1024

	// MaxDiffFiles 为单次 PR Diff 最多展示的变更文件数。
	MaxDiffFiles = 300
	// MaxDiffLinesPerFile 为单个变更文件 Diff 最多保留的行数。
	MaxDiffLinesPerFile = 4000

	netFetchMaxTimeoutMs = 30000
	maxFetchReqBodyBytes = 192 * 1024
)

// NewForgeClient 根据账号所属平台构造对应的安全网络客户端。
func NewForgeClient(opts ClientOptions) (ForgeClient, error) {
	base, err := NormalizeBaseURL(opts.Account.Platform, opts.Account.BaseURL)
	if err != nil {
		return nil, err
	}
	opts.Account.BaseURL = base
	switch opts.Account.Platform {
	case PlatformGitHub:
		return newGitHubClient(opts), nil
	case PlatformGitLab:
		return newGitLabClient(opts), nil
	case PlatformGitee:
		return newGiteeClient(opts), nil
	case PlatformGitea:
		return newGiteaClient(opts), nil
	default:
		return nil, fmt.Errorf("不支持的代码托管平台：%q", opts.Account.Platform)
	}
}

// netFetchRoundTripper 将标准 net/http 请求代理至宿主 CapNetFetch 能力，避免外置沙箱二进制直连外网 Socket。
type netFetchRoundTripper struct {
	host *pluginsdk.Host
}

func newNetFetchRoundTripper(host *pluginsdk.Host) http.RoundTripper {
	return &netFetchRoundTripper{host: host}
}

func (rt *netFetchRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if rt == nil || rt.host == nil {
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "net.fetch host transport is not initialized")
	}
	if req == nil || req.URL == nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "missing http request url")
	}
	var bodyStr string
	if req.Body != nil {
		rawBody, err := readAllLimited(req.Body, maxFetchReqBodyBytes)
		_ = req.Body.Close() // 请求体已读取完毕，忽略关闭错误。
		if err != nil {
			return nil, err
		}
		bodyStr = string(rawBody)
	}
	hdrs := make(map[string]string, len(req.Header))
	for k, vals := range req.Header {
		if len(vals) > 0 {
			hdrs[k] = strings.Join(vals, ", ")
		}
	}
	timeoutMs := netFetchMaxTimeoutMs
	if dl, ok := req.Context().Deadline(); ok {
		rem := int(time.Until(dl).Milliseconds())
		if rem <= 0 {
			return nil, context.DeadlineExceeded
		}
		if rem < timeoutMs {
			timeoutMs = rem
		}
	}
	fetchReq := pluginsdk.FetchRequest{
		Method:    req.Method,
		URL:       req.URL.String(),
		Headers:   hdrs,
		Body:      bodyStr,
		TimeoutMs: timeoutMs,
	}
	rawPayload, err := json.Marshal(fetchReq)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode net.fetch request")
	}
	capRes, err := rt.host.Capability(req.Context(), pluginapi.CapNetFetch, "fetch", "", "", rawPayload)
	if err != nil {
		return nil, err
	}
	var out pluginsdk.FetchResult
	if err := json.Unmarshal(capRes.Data, &out); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeProtocolError, "failed to decode net.fetch response")
	}
	respHdr := make(http.Header, len(out.Headers))
	for k, v := range out.Headers {
		respHdr.Set(k, v)
	}
	status := out.Status
	if status <= 0 {
		status = http.StatusBadGateway
	}
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     respHdr,
		Body:       io.NopCloser(strings.NewReader(out.Body)),
		Request:    req,
	}, nil
}

type safeHTTP struct {
	apiClient  *http.Client
	diffClient *http.Client
	token      string
	userAgent  string
}

func newSafeHTTP(token string, host *pluginsdk.Host, customRT http.RoundTripper) *safeHTTP {
	rt := customRT
	if rt == nil {
		// 生产路径一律经宿主 CapNetFetch 转发，严禁回退裸外网 Socket 直连。
		rt = newNetFetchRoundTripper(host)
	}
	noRedirect := func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &safeHTTP{
		apiClient: &http.Client{
			Transport:     rt,
			Timeout:       DefaultAPITimeout,
			CheckRedirect: noRedirect,
			Jar:           nil, // 严禁携带任何共享 Cookie。
		},
		diffClient: &http.Client{
			Transport:     rt,
			Timeout:       DiffAPITimeout,
			CheckRedirect: noRedirect,
			Jar:           nil,
		},
		token:     token,
		userAgent: "Plume-PullRequests/1.0",
	}
}

func (h *safeHTTP) doBytes(
	ctx context.Context,
	method, rawURL string,
	headers map[string]string,
	body any,
	isDiff bool,
) ([]byte, http.Header, int, error) {
	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, nil, 0, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	client := h.apiClient
	limit := MaxJSONBytes
	timeout := DefaultAPITimeout
	if isDiff {
		client = h.diffClient
		limit = MaxDiffBytes
		timeout = DiffAPITimeout
	}
	reqCtx, cancel := ensureTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, method, rawURL, bodyReader)
	if err != nil {
		return nil, nil, 0, h.sanitizeErr(err)
	}
	req.Header.Set("User-Agent", h.userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, 0, h.sanitizeErr(err)
	}
	defer func() {
		_ = resp.Body.Close() // 响应体消费完毕后关闭，无需向上传播关闭错。
	}()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, resp.Header, resp.StatusCode, fmt.Errorf("%w (HTTP %d)", ErrRedirectBlocked, resp.StatusCode)
	}

	data, err := readAllLimited(resp.Body, limit)
	if err != nil {
		return nil, resp.Header, resp.StatusCode, h.sanitizeErr(err)
	}

	if resp.StatusCode == http.StatusUnauthorized {
		return nil, resp.Header, resp.StatusCode, fmt.Errorf("%w: HTTP 401（请检查访问令牌是否有效）", ErrUnauthorized)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := extractAPIErrorMessage(data)
		if msg != "" {
			return nil, resp.Header, resp.StatusCode, fmt.Errorf("HTTP %d: %s", resp.StatusCode, h.sanitizeString(msg))
		}
		return nil, resp.Header, resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return data, resp.Header, resp.StatusCode, nil
}

func (h *safeHTTP) doJSON(
	ctx context.Context,
	method, rawURL string,
	headers map[string]string,
	body any,
	dst any,
) (http.Header, error) {
	data, hdr, _, err := h.doBytes(ctx, method, rawURL, headers, body, false)
	if err != nil {
		return hdr, err
	}
	if dst == nil || len(bytes.TrimSpace(data)) == 0 {
		return hdr, nil
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return hdr, fmt.Errorf("解析平台响应失败: %s", h.sanitizeString(err.Error()))
	}
	return hdr, nil
}

func readAllLimited(r io.Reader, maxBytes int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w (%d bytes)", ErrResponseTooLarge, maxBytes)
	}
	return data, nil
}

func (h *safeHTTP) sanitizeString(s string) string {
	return RedactText(s, h.token)
}

func (h *safeHTTP) sanitizeErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrRedirectBlocked) || errors.Is(err, ErrResponseTooLarge) || errors.Is(err, ErrUnauthorized) {
		return err
	}
	return errors.New(h.sanitizeString(err.Error()))
}

func extractAPIErrorMessage(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	var obj map[string]any
	if json.Unmarshal(data, &obj) == nil {
		for _, k := range []string{"message", "error_description", "error"} {
			if s, ok := obj[k].(string); ok && strings.TrimSpace(s) != "" {
				return clipStringRunes(strings.TrimSpace(s), 240)
			}
		}
	}
	return clipStringRunes(strings.TrimSpace(string(data)), 200)
}

func ensureTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) < d {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, d)
}

func clipStringRunes(s string, maxRunes int) string {
	cut, truncated := TruncateUTF8Runes(s, maxRunes)
	if !truncated {
		return s
	}
	return cut + "…"
}

// NormalizeBaseURL 校验并规范化平台实例基础地址（保留实例子路径、去除尾斜杠、仅允许 http/https）。
func NormalizeBaseURL(platform Platform, raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		s = MetaFor(platform).DefaultBaseURL
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("实例地址无效：%v", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", errors.New("实例地址仅支持 http:// 或 https://")
	}
	if strings.TrimSpace(u.Host) == "" {
		return "", errors.New("实例地址缺少主机名")
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	return strings.TrimRight(u.String(), "/"), nil
}

func parseTimeFlexible(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05-0700",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func splitTwoPartRepo(full string) (owner, repo string, ok bool) {
	parts := strings.Split(strings.Trim(strings.TrimSpace(full), "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func mapSimpleCheckState(state string) CheckState {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "success", "passed":
		return CheckSuccess
	case "failure", "failed", "error", "canceled", "cancelled":
		return CheckFailure
	case "pending", "running", "created", "waiting_for_resource", "preparing":
		return CheckPending
	default:
		return CheckNone
	}
}

func aggregateCheckState(items []CheckItem) CheckState {
	if len(items) == 0 {
		return CheckNone
	}
	hasPending := false
	for _, it := range items {
		if it.Conclusion == CheckFailure {
			return CheckFailure
		}
		if it.Conclusion == CheckPending {
			hasPending = true
		}
	}
	if hasPending {
		return CheckPending
	}
	return CheckSuccess
}

func statusByteFromWord(word string) byte {
	switch strings.ToLower(strings.TrimSpace(word)) {
	case "added", "new":
		return 'A'
	case "removed", "deleted":
		return 'D'
	case "renamed":
		return 'R'
	default:
		return 'M'
	}
}

func statusWordFromByte(b byte) string {
	switch b {
	case 'A':
		return "added"
	case 'D':
		return "deleted"
	case 'R':
		return "renamed"
	default:
		return "modified"
	}
}

// ParseUnifiedDiff 解析完整 unified diff 文本，并按 300 文件 × 4000 行/文件硬限截断。
func ParseUnifiedDiff(raw string) PRDiff {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(raw, "\n")

	var (
		allFiles []DiffFile
		cur      *DiffFile
		patchBuf []string
		lineCnt  int
	)
	flush := func() {
		if cur == nil {
			return
		}
		cur.Patch = strings.Join(patchBuf, "\n")
		allFiles = append(allFiles, *cur)
		cur = nil
		patchBuf = nil
		lineCnt = 0
	}

	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			flush()
			oldP, newP := parseDiffGitHeaderPaths(line)
			cur = &DiffFile{Path: newP, OldPath: oldP, Status: 'M'}
			continue
		}
		if cur == nil {
			continue
		}
		switch {
		case strings.HasPrefix(line, "new file mode "):
			cur.Status = 'A'
		case strings.HasPrefix(line, "deleted file mode "):
			cur.Status = 'D'
		case strings.HasPrefix(line, "rename from "):
			cur.Status = 'R'
			cur.OldPath = strings.TrimSpace(strings.TrimPrefix(line, "rename from "))
		case strings.HasPrefix(line, "rename to "):
			cur.Status = 'R'
			cur.Path = strings.TrimSpace(strings.TrimPrefix(line, "rename to "))
		case strings.HasPrefix(line, "Binary files ") || strings.HasPrefix(line, "GIT binary patch"):
			cur.Binary = true
		case strings.HasPrefix(line, "--- "):
			if cur.OldPath == "" {
				cur.OldPath = cleanPatchHeaderPath(strings.TrimPrefix(line, "--- "))
			}
		case strings.HasPrefix(line, "+++ "):
			if p := cleanPatchHeaderPath(strings.TrimPrefix(line, "+++ ")); p != "" && p != "/dev/null" {
				cur.Path = p
			}
		default:
			if strings.HasPrefix(line, "@@") || len(patchBuf) > 0 {
				if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
					cur.Added++
				} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
					cur.Removed++
				}
				if lineCnt < MaxDiffLinesPerFile {
					patchBuf = append(patchBuf, line)
					lineCnt++
				} else {
					cur.TruncatedLines = true
				}
			}
		}
	}
	flush()
	return CapPRDiff(allFiles)
}

// CapPRDiff 对按文件列表返回的平台 Diff 强制施加 300 文件 × 4000 行/文件硬上限。
func CapPRDiff(files []DiffFile) PRDiff {
	total := len(files)
	truncatedFiles := false
	if len(files) > MaxDiffFiles {
		files = files[:MaxDiffFiles]
		truncatedFiles = true
	}
	out := make([]DiffFile, len(files))
	for i, f := range files {
		if f.Status == 0 {
			f.Status = 'M'
		}
		if f.Path == "" {
			f.Path = f.OldPath
		}
		f.Patch, f.TruncatedLines = capPatchLines(f.Patch, MaxDiffLinesPerFile, f.TruncatedLines)
		if f.Added == 0 && f.Removed == 0 && f.Patch != "" {
			f.Added, f.Removed = countPatchDelta(f.Patch)
		}
		out[i] = f
	}
	return PRDiff{
		Files:          out,
		TotalFiles:     total,
		TruncatedFiles: truncatedFiles,
	}
}

func capPatchLines(patch string, limit int, alreadyTrunc bool) (string, bool) {
	if patch == "" {
		return "", alreadyTrunc
	}
	norm := strings.ReplaceAll(patch, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	if len(lines) <= limit {
		return norm, alreadyTrunc
	}
	return strings.Join(lines[:limit], "\n"), true
}

func countPatchDelta(patch string) (added, removed int) {
	for _, line := range strings.Split(patch, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			added++
		} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			removed++
		}
	}
	return added, removed
}

func parseDiffGitHeaderPaths(line string) (oldP, newP string) {
	rest := strings.TrimPrefix(line, "diff --git ")
	parts := strings.SplitN(rest, " b/", 2)
	if len(parts) == 2 {
		return strings.TrimPrefix(strings.Trim(parts[0], `"`), "a/"), strings.Trim(parts[1], `"`)
	}
	fields := strings.Fields(rest)
	if len(fields) >= 2 {
		return cleanPatchHeaderPath(fields[0]), cleanPatchHeaderPath(fields[1])
	}
	return "", ""
}

func cleanPatchHeaderPath(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.IndexByte(s, '\t'); idx >= 0 {
		s = s[:idx]
	}
	s = strings.Trim(s, `"`)
	s = strings.TrimPrefix(s, "a/")
	s = strings.TrimPrefix(s, "b/")
	return s
}

// PatchToOldNewTexts 将单文件 unified patch 拆解为旧/新两段近似文本，供差异工作台双栏高亮展示。
func PatchToOldNewTexts(patch string) (oldText, newText string) {
	if strings.TrimSpace(patch) == "" {
		return "", ""
	}
	var oldLines, newLines []string
	hunkCount := 0
	for _, line := range strings.Split(strings.ReplaceAll(patch, "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "@@"):
			hunkCount++
			if hunkCount > 1 {
				oldLines = append(oldLines, line)
				newLines = append(newLines, line)
			}
		case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
			newLines = append(newLines, line[1:])
		case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
			oldLines = append(oldLines, line[1:])
		case strings.HasPrefix(line, " "):
			body := line[1:]
			oldLines = append(oldLines, body)
			newLines = append(newLines, body)
		case strings.HasPrefix(line, `\ No newline`):
			continue
		default:
			if line != "" {
				oldLines = append(oldLines, line)
				newLines = append(newLines, line)
			}
		}
	}
	if len(oldLines) > 0 {
		oldText = strings.Join(oldLines, "\n") + "\n"
	}
	if len(newLines) > 0 {
		newText = strings.Join(newLines, "\n") + "\n"
	}
	return oldText, newText
}

func findDiffFileByPath(files []DiffFile, targetPath string) (DiffFile, bool) {
	want := strings.TrimPrefix(strings.TrimSpace(targetPath), "./")
	for _, f := range files {
		if f.Path == want || f.OldPath == want {
			return f, true
		}
	}
	return DiffFile{}, false
}
