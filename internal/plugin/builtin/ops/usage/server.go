// server.go 实现 plume.usage 纯契约插件的 v2 服务端装配（NewServer / ContractSpec）、
// 自动分页 CapUsageScan/CapSessionsRead 查询（usage.query）及 CapFilesExport 落盘与 Toast 通知（usage.exportCsv）。
package usage

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const (
	rpcMethodQuery     = "usage.query"
	rpcMethodExportCSV = "usage.exportCsv"

	usageScanPageLimit = 500
	usageScanMaxPages  = 1000
	sessionListLimit   = 500
	sessionMaxPages    = 100
)

type mountedUsageSurface struct {
	surfaceID string
	slotID    string
	kind      pluginapi.UISlotKind
	sessionID string
	mountSeq  uint64
	mountedAt time.Time
	ctx       context.Context
	cancel    context.CancelFunc
}

type usageService struct {
	nowFn func() time.Time
	loc   *time.Location

	mu           sync.Mutex
	host         *pluginsdk.Host
	surfaces     map[string]*mountedUsageSurface
	unmountedSeq map[string]uint64
	mountCount   int
	unmountCount int
}

// NewServer 构造发行身份参数化的使用统计纯契约服务端与完整 v2 清单。
func NewServer(id pluginapi.Identity) (*pluginsdk.Server, pluginapi.Manifest) {
	return newServerWithClock(id, time.Now, time.Local)
}

// ContractSpec 返回便于应用壳层零 pluginsdk 依赖注册内置契约插件的清单与流入口。
// 每次流启动构造独立 Server，避免极端热重启重叠触发 CodeBusy。
func ContractSpec(id pluginapi.Identity) (pluginapi.Manifest, func(context.Context, io.Reader, io.Writer) error) {
	_, manifest := NewServer(id)
	run := func(ctx context.Context, in io.Reader, out io.Writer) error {
		srv, _ := NewServer(id)
		return srv.RunStream(ctx, in, out)
	}
	return manifest, run
}

func newServerWithClock(id pluginapi.Identity, nowFn func() time.Time, loc *time.Location) (*pluginsdk.Server, pluginapi.Manifest) {
	srv, manifest, _ := newServerAndServiceWithClock(id, nowFn, loc)
	return srv, manifest
}

func newServerAndServiceWithClock(id pluginapi.Identity, nowFn func() time.Time, loc *time.Location) (*pluginsdk.Server, pluginapi.Manifest, *usageService) {
	norm := normalizeIdentity(id)
	manifest, err := BuildManifest(norm)
	if err != nil {
		panic("usage: build manifest failed: " + err.Error())
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	if loc == nil {
		loc = time.Local
	}

	svc := &usageService{
		nowFn:        nowFn,
		loc:          loc,
		surfaces:     map[string]*mountedUsageSurface{},
		unmountedSeq: map[string]uint64{},
	}
	srv := pluginsdk.New(norm)
	if err := srv.OnUIMount(svc.handleUIMount); err != nil {
		panic("usage: register ui.mount handler failed: " + err.Error())
	}
	if err := srv.OnUIUnmount(svc.handleUIUnmount); err != nil {
		panic("usage: register ui.unmount handler failed: " + err.Error())
	}
	if err := srv.OnUIRPC(svc.handleUIRPC); err != nil {
		panic("usage: register ui.rpc handler failed: " + err.Error())
	}
	return srv, manifest, svc
}

type queryRPCRequest struct {
	Filter      *Filter     `json:"filter,omitempty"`
	Range       RangePreset `json:"range,omitempty"`
	CustomStart string      `json:"customStart,omitempty"`
	CustomEnd   string      `json:"customEnd,omitempty"`
	Provider    string      `json:"provider,omitempty"`
	Query       string      `json:"query,omitempty"`
	Metric      ChartMetric `json:"metric,omitempty"`
	GroupBy     GroupBy     `json:"groupBy,omitempty"`
}

func (r queryRPCRequest) toFilter(now time.Time, loc *time.Location) Filter {
	var f Filter
	if r.Filter != nil {
		f = *r.Filter
	} else {
		f = Filter{
			Range:       r.Range,
			CustomStart: r.CustomStart,
			CustomEnd:   r.CustomEnd,
			Provider:    r.Provider,
			Query:       r.Query,
			Metric:      r.Metric,
			GroupBy:     r.GroupBy,
		}
	}
	f.Now = now
	f.Location = loc
	return f
}

type queryRPCResponse struct {
	Locale    string   `json:"locale"`
	Providers []string `json:"providers"`
	Report    Report   `json:"report"`
}

type exportCSVRPCRequest struct {
	Dir       string  `json:"dir"`
	Filename  string  `json:"filename,omitempty"`
	Cancelled bool    `json:"cancelled,omitempty"`
	Filter    *Filter `json:"filter,omitempty"`
}

type exportCSVRPCResponse struct {
	Path     string `json:"path"`
	Filename string `json:"filename"`
	Rows     int    `json:"rows"`
	Size     int64  `json:"size"`
}

// handleUIMount 校验使用统计设置槽位并按 (surfaceID, mountSeq) 登记活跃挂载状态。
// 重挂同表面时会释放旧挂载上下文以取消陈旧在途查询；落后于当前或已卸载序号的迟到挂载会被幂等忽略。
func (s *usageService) handleUIMount(_ context.Context, req pluginapi.UIMountRequest, host *pluginsdk.Host) error {
	surfaceID := strings.TrimSpace(req.SurfaceID)
	if surfaceID == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "surfaceId is required")
	}
	if req.Kind != pluginapi.UISlotSettings {
		return pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("unsupported ui slot kind %q", req.Kind))
	}
	slotID := strings.TrimSpace(req.SlotID)
	if slotID != "" && slotID != SettingsSlotID {
		return pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("unknown ui slot %q", slotID))
	}
	if slotID == "" {
		slotID = SettingsSlotID
	}

	var prevCancel context.CancelFunc
	s.mu.Lock()
	if s.surfaces == nil {
		s.surfaces = map[string]*mountedUsageSurface{}
	}
	if s.unmountedSeq == nil {
		s.unmountedSeq = map[string]uint64{}
	}
	if req.MountSeq > 0 {
		if cur := s.surfaces[surfaceID]; cur != nil && req.MountSeq < cur.mountSeq {
			s.mu.Unlock()
			return nil
		}
		if last := s.unmountedSeq[surfaceID]; req.MountSeq <= last {
			s.mu.Unlock()
			return nil
		}
	}
	if prev := s.surfaces[surfaceID]; prev != nil {
		prevCancel = prev.cancel
	}
	surfCtx, surfCancel := context.WithCancel(context.Background())
	s.surfaces[surfaceID] = &mountedUsageSurface{
		surfaceID: surfaceID,
		slotID:    slotID,
		kind:      req.Kind,
		sessionID: strings.TrimSpace(req.SessionID),
		mountSeq:  req.MountSeq,
		mountedAt: s.nowFn(),
		ctx:       surfCtx,
		cancel:    surfCancel,
	}
	s.mountCount++
	if host != nil {
		s.host = host
	}
	s.mu.Unlock()

	// 因为取消上下文可能触发依赖回调，所以统一在释放锁后执行旧挂载清理。
	if prevCancel != nil {
		prevCancel()
	}
	return nil
}

// handleUIUnmount 按 (surfaceID, mountSeq) 精确注销已挂载表面并取消该挂载名下的在途查询。
// 序号落后于当前活跃挂载的过期卸载通知会被安全忽略，防止旧卸载误杀新重挂实例。
func (s *usageService) handleUIUnmount(_ context.Context, body pluginapi.UIUnmountBody, _ *pluginsdk.Host) error {
	surfaceID := strings.TrimSpace(body.SurfaceID)
	if surfaceID == "" {
		return nil
	}

	var cancel context.CancelFunc
	s.mu.Lock()
	if s.unmountedSeq == nil {
		s.unmountedSeq = map[string]uint64{}
	}
	cur := s.surfaces[surfaceID]
	if body.MountSeq > 0 {
		if body.MountSeq > s.unmountedSeq[surfaceID] {
			s.unmountedSeq[surfaceID] = body.MountSeq
		}
		if cur == nil || (cur.mountSeq > 0 && body.MountSeq < cur.mountSeq) {
			s.mu.Unlock()
			return nil
		}
	} else {
		if cur != nil && cur.mountSeq > s.unmountedSeq[surfaceID] {
			s.unmountedSeq[surfaceID] = cur.mountSeq
		}
		if cur == nil {
			s.mu.Unlock()
			return nil
		}
	}
	delete(s.surfaces, surfaceID)
	cancel = cur.cancel
	s.unmountCount++
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	return nil
}

// bindSurfaceContext 将只读查询绑定到已挂载表面的生命周期上下文；未挂载直调兼容沿用原 ctx。
func (s *usageService) bindSurfaceContext(ctx context.Context, surfaceID string) (context.Context, func()) {
	sid := strings.TrimSpace(surfaceID)
	if sid == "" {
		return ctx, func() {}
	}
	s.mu.Lock()
	cur := s.surfaces[sid]
	var surfCtx context.Context
	if cur != nil {
		surfCtx = cur.ctx
	}
	s.mu.Unlock()
	if surfCtx == nil {
		return ctx, func() {}
	}
	merged, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(surfCtx, cancel)
	return merged, func() {
		stop()
		cancel()
	}
}

func (s *usageService) surfaceSnapshot(surfaceID string) (mountedUsageSurface, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.surfaces[strings.TrimSpace(surfaceID)]
	if cur == nil {
		return mountedUsageSurface{}, false
	}
	return *cur, true
}

func (s *usageService) lifecycleCounts() (mounted, mounts, unmounts int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.surfaces), s.mountCount, s.unmountCount
}

func (s *usageService) handleUIRPC(ctx context.Context, req pluginapi.UIRPCRequest, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	switch strings.TrimSpace(req.Method) {
	case rpcMethodQuery:
		qCtx, release := s.bindSurfaceContext(ctx, req.SurfaceID)
		defer release()
		return s.handleQuery(qCtx, req.Args, host)
	case rpcMethodExportCSV:
		// 已提交的 CSV 导出写盘沿用调用方 ctx，避免视图瞬时卸载截断正在提交的文件写入。
		return s.handleExportCSV(ctx, req.Args, host)
	default:
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("unknown ui rpc method %q", req.Method))
	}
}

func (s *usageService) handleQuery(ctx context.Context, rawArgs json.RawMessage, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	var in queryRPCRequest
	if trimmed := bytes.TrimSpace(rawArgs); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &in); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid usage.query args")
		}
	}
	records, err := fetchAllUsageRecords(ctx, host)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	sessions, err := fetchAllSessions(ctx, host)
	if err != nil {
		return pluginapi.UIRPCResponse{}, err
	}

	filter := in.toFilter(s.nowFn(), s.loc)
	rep := Aggregate(records, sessions, filter)
	ensureNonNilReportSlices(&rep)

	resp := queryRPCResponse{
		Locale:    pluginapi.NormalizeLocale(host.Locale()),
		Providers: rep.Providers,
		Report:    rep,
	}
	encoded, err := json.Marshal(resp)
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "encode usage.query response failed")
	}
	return pluginapi.UIRPCResponse{Result: encoded}, nil
}

func (s *usageService) notifyExportError(ctx context.Context, host *pluginsdk.Host, err error) {
	if host == nil || err == nil {
		return
	}
	title := "导出使用统计 CSV 失败。"
	if pluginapi.NormalizeLocale(host.Locale()) == pluginapi.LocaleEn {
		title = "Failed to export usage CSV."
	}
	// 错误提示通知为尽力投递，绝不覆盖原始导出失败错误。
	_ = host.HostAction(ctx, uischema.HostAction{
		Kind: uischema.HostActionNotify,
		Payload: map[string]any{
			"type":  "error",
			"title": title,
			"body":  err.Error(),
		},
	})
}

func (s *usageService) handleExportCSV(ctx context.Context, rawArgs json.RawMessage, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
	var in exportCSVRPCRequest
	if trimmed := bytes.TrimSpace(rawArgs); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &in); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid usage.exportCsv args")
		}
	}
	if in.Cancelled {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeCancelled, "csv export cancelled by user")
	}
	dir := strings.TrimSpace(in.Dir)
	if dir == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "export directory is required")
	}

	records, err := fetchAllUsageRecords(ctx, host)
	if err != nil {
		s.notifyExportError(ctx, host, err)
		return pluginapi.UIRPCResponse{}, err
	}
	now := s.nowFn()
	var filter Filter
	if in.Filter != nil {
		filter = *in.Filter
	}
	filter.Now = now
	filter.Location = s.loc

	rep := Aggregate(records, nil, filter)
	if !rep.RangeValid {
		apiErr := pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid custom date range")
		s.notifyExportError(ctx, host, apiErr)
		return pluginapi.UIRPCResponse{}, apiErr
	}
	csvBytes, err := ExportCSV(rep.FilteredRows, s.loc)
	if err != nil {
		apiErr := pluginapi.NewError(pluginapi.CodeHandlerError, fmt.Sprintf("build csv failed: %v", err))
		s.notifyExportError(ctx, host, apiErr)
		return pluginapi.UIRPCResponse{}, apiErr
	}

	filename := resolveExportFilename(in.Filename, now.In(s.loc))
	exported, err := host.FilesExport().Save(ctx, pluginsdk.FileExportRequest{
		ContentBase64: base64.StdEncoding.EncodeToString(csvBytes),
		Dir:           dir,
		Filename:      filename,
	})
	if err != nil {
		s.notifyExportError(ctx, host, err)
		return pluginapi.UIRPCResponse{}, err
	}

	notifyTitle := "使用统计 CSV 已导出。"
	if pluginapi.NormalizeLocale(host.Locale()) == pluginapi.LocaleEn {
		notifyTitle = "Usage CSV exported."
	}
	notifyErr := host.HostAction(ctx, uischema.HostAction{
		Kind: uischema.HostActionNotify,
		Payload: map[string]any{
			"type":  "success",
			"title": notifyTitle,
			"body":  exported.Path,
		},
	})
	if notifyErr != nil {
		return pluginapi.UIRPCResponse{}, notifyErr
	}

	out := exportCSVRPCResponse{
		Path:     exported.Path,
		Filename: filename,
		Rows:     len(rep.FilteredRows),
		Size:     exported.Size,
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "encode usage.exportCsv response failed")
	}
	return pluginapi.UIRPCResponse{Result: encoded}, nil
}

func resolveExportFilename(raw string, now time.Time) string {
	clean := strings.TrimSpace(raw)
	if clean != "" {
		clean = strings.ReplaceAll(clean, `\`, "/")
		clean = path.Base(clean)
	}
	if clean == "" || clean == "." || clean == ".." || clean == "/" {
		return fmt.Sprintf("plume-usage-%s.csv", now.Format("20060102-150405"))
	}
	if !strings.HasSuffix(strings.ToLower(clean), ".csv") {
		clean += ".csv"
	}
	return clean
}

// fetchAllUsageRecords 通过 CapUsageScan 游标循环拉取全部账本记录，避免单页 256 KiB 上限截断热力图与报表。
func fetchAllUsageRecords(ctx context.Context, host *pluginsdk.Host) ([]pluginsdk.UsageSpendRecord, error) {
	if host == nil {
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "host client unavailable")
	}
	var (
		all         []pluginsdk.UsageSpendRecord
		cursor      string
		seenCursors = make(map[string]struct{})
	)
	for page := 0; page < usageScanMaxPages; page++ {
		res, err := host.Model().ScanUsage(ctx, pluginsdk.UsageScanRequest{
			Limit:  usageScanPageLimit,
			Cursor: cursor,
		})
		if err != nil {
			return nil, err
		}
		all = append(all, res.Records...)
		next := strings.TrimSpace(res.NextCursor)
		if next == "" {
			return all, nil
		}
		if _, dup := seenCursors[next]; dup || next == cursor {
			return nil, pluginapi.NewError(pluginapi.CodeProtocolError, "usage.scan returned duplicate pagination cursor")
		}
		seenCursors[next] = struct{}{}
		cursor = next
	}
	return nil, pluginapi.NewError(pluginapi.CodeQuotaExceeded, "usage.scan pagination exceeded safety limit")
}

// fetchAllSessions 经 CapSessionsRead 分页拉取包含已归档会话在内的全量摘要，兼容宿主原生与 SDK 两种时间戳/状态字段。
func fetchAllSessions(ctx context.Context, host *pluginsdk.Host) ([]pluginsdk.SessionSummary, error) {
	if host == nil {
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "host client unavailable")
	}
	var all []pluginsdk.SessionSummary
	offset := 0
	for page := 0; page < sessionMaxPages; page++ {
		payload, err := json.Marshal(struct {
			Limit           int  `json:"limit"`
			Offset          int  `json:"offset"`
			IncludeArchived bool `json:"includeArchived"`
		}{
			Limit:           sessionListLimit,
			Offset:          offset,
			IncludeArchived: true,
		})
		if err != nil {
			return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "encode sessions.read payload failed")
		}
		capRes, err := host.Capability(ctx, pluginapi.CapSessionsRead, "list", "", "", payload)
		if err != nil {
			var apiErr *pluginapi.Error
			// 因为部分轻量无会话测试桩未实现 sessions.read，所以仅对 CodeUnsupported 降级为空会话列表。
			if errors.As(err, &apiErr) && apiErr != nil && apiErr.Code == pluginapi.CodeUnsupported {
				return nil, nil
			}
			return nil, err
		}
		var wire struct {
			Sessions []struct {
				ID            string `json:"id"`
				Title         string `json:"title"`
				CWD           string `json:"cwd"`
				Status        string `json:"status"`
				Archived      bool   `json:"archived"`
				CreatedAt     int64  `json:"createdAt"`
				UpdatedAt     int64  `json:"updatedAt"`
				UpdatedAtUnix int64  `json:"updatedAtUnix"`
			} `json:"sessions"`
			HasMore bool `json:"hasMore"`
		}
		if err := json.Unmarshal(capRes.Data, &wire); err != nil {
			return nil, pluginapi.NewError(pluginapi.CodeProtocolError, "decode sessions.read response failed")
		}
		for _, item := range wire.Sessions {
			status := strings.TrimSpace(item.Status)
			if item.Archived && status == "" {
				status = "archived"
			}
			updated := item.UpdatedAt
			if updated <= 0 {
				updated = item.CreatedAt
			}
			if updated <= 0 {
				updated = item.UpdatedAtUnix
			}
			all = append(all, pluginsdk.SessionSummary{
				ID:      item.ID,
				Title:   item.Title,
				CWD:     item.CWD,
				Status:  status,
				Updated: updated,
			})
		}
		if !wire.HasMore || len(wire.Sessions) == 0 {
			return all, nil
		}
		offset += len(wire.Sessions)
	}
	return all, nil
}

func ensureNonNilReportSlices(rep *Report) {
	if rep.Providers == nil {
		rep.Providers = []string{}
	}
	if rep.Stacked.Series == nil {
		rep.Stacked.Series = []string{}
	}
	if rep.Stacked.Buckets == nil {
		rep.Stacked.Buckets = []StackedBucket{}
	}
	if rep.Stacked.Totals == nil {
		rep.Stacked.Totals = map[string]float64{}
	}
	if rep.TokenParts.Slices == nil {
		rep.TokenParts.Slices = []PartSlice{}
	}
	if rep.Timing.Slices == nil {
		rep.Timing.Slices = []PartSlice{}
	}
	if rep.CacheMiss.ByCause == nil {
		rep.CacheMiss.ByCause = []CacheMissCauseStat{}
	}
	if rep.Heatmap.Cells == nil {
		rep.Heatmap.Cells = []HeatmapCell{}
	}
	if rep.Heatmap.MonthLabels == nil {
		rep.Heatmap.MonthLabels = []HeatmapMonthLabel{}
	}
}
