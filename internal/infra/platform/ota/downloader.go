// downloader.go 实现基于 .part + .meta 持久化与 HTTP Range / If-Range / ETag 的断点续传下载器。
package ota

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"plume/internal/infra/storage/atomicfile"
	"plume/internal/infra/storage/jsonstore"
)

const (
	defaultDownloadRetries  = 3
	defaultDownloadBufBytes = 64 << 10
	defaultProgressInterval = 80 * time.Millisecond
	downloadRetryBaseDelay  = 150 * time.Millisecond
	metaFlushStepBytes      = 1 << 20
	otaUserAgent            = "Plume-OTA-Updater/1.0"
)

// DownloadMeta 持久化单个下载任务的断点元数据（存储于 <dest>.meta，经 jsonstore 原子写入）。
type DownloadMeta struct {
	URL            string `json:"url"`
	ETag           string `json:"etag,omitempty"`
	LastModified   string `json:"last_modified,omitempty"`
	ExpectedSize   int64  `json:"expected_size,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
	Downloaded     int64  `json:"downloaded"`
	UpdatedAt      string `json:"updated_at"`
}

// DownloadProgress 描述下载过程中的实时字节偏移、总字节数与传输速率。
type DownloadProgress struct {
	Downloaded  int64
	Total       int64
	BytesPerSec float64
	Resumed     bool
}

// DownloadOptions 配置单次下载任务的 HTTP 客户端、期望校验、最大重试次数与进度回调。
type DownloadOptions struct {
	HTTPClient     *http.Client
	ExpectedSize   int64
	ExpectedSHA256 string
	MaxSize        int64
	MaxRetries     int
	RetryBaseDelay time.Duration
	OnProgress     func(DownloadProgress)
}

// DownloadResult 汇总下载并校验完成后的产物摘要、大小与是否命中续传。
type DownloadResult struct {
	Path    string
	Size    int64
	SHA256  string
	Resumed bool
}

// DownloadWithResume 执行支持 HTTP Range + If-Range/ETag 的断点续传下载，
// 暂停或取消时自动 Sync .part 并通过 jsonstore 落盘 .meta，完成后校验全文件 SHA-256 并原子重命名提交。
func DownloadWithResume(ctx context.Context, rawURL, destPath string, opts DownloadOptions) (DownloadResult, error) {
	if err := validateDownloadURL(rawURL); err != nil {
		return DownloadResult{}, err
	}
	if strings.TrimSpace(destPath) == "" {
		return DownloadResult{}, errors.New("ota: empty download destination path")
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return DownloadResult{}, fmt.Errorf("ota: create download dir: %w", err)
	}

	maxSize := opts.MaxSize
	if maxSize <= 0 {
		maxSize = MaxArtifactBytes
	}
	maxRetries := opts.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	} else if maxRetries == 0 {
		maxRetries = defaultDownloadRetries
	}
	retryDelay := opts.RetryBaseDelay
	if retryDelay <= 0 {
		retryDelay = downloadRetryBaseDelay
	}

	client := wrapSecureHTTPClient(opts.HTTPClient)
	directFallbackUsed := false
	partPath := destPath + ".part"
	metaStore := newDownloadMetaStore(destPath + ".meta")

	meta, err := loadCompatibleMeta(metaStore, partPath, rawURL, opts.ExpectedSHA256)
	if err != nil {
		return DownloadResult{}, err
	}

	resumed := false
	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if cerr := ctx.Err(); cerr != nil {
			return DownloadResult{}, cerr
		}
		if attempt > 0 {
			if err := sleepWithContext(ctx, time.Duration(attempt)*retryDelay); err != nil {
				return DownloadResult{}, err
			}
		}

		attemptResumed, done, reqErr := downloadAttempt(ctx, client, rawURL, partPath, metaStore, &meta, opts, maxSize)
		if attemptResumed {
			resumed = true
		}
		if done {
			return finalizeDownload(partPath, destPath, metaStore, opts.ExpectedSHA256, resumed)
		}
		lastErr = reqErr
		if errors.Is(reqErr, context.Canceled) {
			return DownloadResult{}, reqErr
		}
		if errors.Is(reqErr, context.DeadlineExceeded) && ctx.Err() != nil {
			return DownloadResult{}, reqErr
		}
		// 若使用默认系统代理传输层且命中失效代理连接错误，下一轮自动切安全直连回落尝试。
		if opts.HTTPClient == nil && !directFallbackUsed && isProxyFailureError(reqErr) {
			client = wrapSecureDirectHTTPClient()
			directFallbackUsed = true
		}
		if isPermanentHTTPFailure(reqErr) {
			return DownloadResult{}, reqErr
		}
	}
	return DownloadResult{}, fmt.Errorf("ota: download %s failed after retries: %w", rawURL, lastErr)
}

// CleanDownloadState 清理指定目标路径遗留的 .part 与 .meta 断点文件。
func CleanDownloadState(destPath string) error {
	var errs []error
	for _, p := range []string{destPath + ".part", destPath + ".meta"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func newDownloadMetaStore(metaPath string) *jsonstore.Store[DownloadMeta] {
	return jsonstore.New(jsonstore.Options[DownloadMeta]{
		Path:          metaPath,
		BackupCorrupt: false,
		Indent:        true,
	})
}

func loadCompatibleMeta(
	store *jsonstore.Store[DownloadMeta],
	partPath string,
	rawURL string,
	expectedSHA string,
) (DownloadMeta, error) {
	meta, loadErr := store.Load()
	if loadErr != nil && !errors.Is(loadErr, jsonstore.ErrCorruptData) {
		return DownloadMeta{}, fmt.Errorf("ota: read download meta: %w", loadErr)
	}
	wantSHA := strings.ToLower(strings.TrimSpace(expectedSHA))
	if meta.URL != rawURL || (wantSHA != "" && meta.ExpectedSHA256 != "" && meta.ExpectedSHA256 != wantSHA) {
		_ = os.Remove(partPath)
		return DownloadMeta{
			URL:            rawURL,
			ExpectedSHA256: wantSHA,
		}, nil
	}

	info, statErr := os.Stat(partPath)
	if statErr != nil || !info.Mode().IsRegular() {
		meta.Downloaded = 0
	} else {
		meta.Downloaded = info.Size()
	}
	meta.URL = rawURL
	if wantSHA != "" {
		meta.ExpectedSHA256 = wantSHA
	}
	return meta, nil
}

func downloadAttempt(
	ctx context.Context,
	client *http.Client,
	rawURL string,
	partPath string,
	metaStore *jsonstore.Store[DownloadMeta],
	meta *DownloadMeta,
	opts DownloadOptions,
	maxSize int64,
) (resumed bool, finished bool, err error) {
	offset := int64(0)
	if info, serr := os.Stat(partPath); serr == nil && info.Mode().IsRegular() {
		offset = info.Size()
	}
	meta.Downloaded = offset

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return false, false, fmt.Errorf("ota: build request: %w", err)
	}
	req.Header.Set("User-Agent", otaUserAgent)
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		if meta.ETag != "" {
			req.Header.Set("If-Range", meta.ETag)
		} else if meta.LastModified != "" {
			req.Header.Set("If-Range", meta.LastModified)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return false, false, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusPartialContent:
		total, parseErr := parseContentRangeTotal(resp.Header.Get("Content-Range"), offset)
		if parseErr != nil {
			// 服务端返回非法 Content-Range，重置 .part 并走重试。
			_ = os.Remove(partPath)
			meta.Downloaded = 0
			_ = saveDownloadMeta(metaStore, meta)
			return false, false, parseErr
		}
		if total > maxSize {
			return false, false, permanentError{err: fmt.Errorf("ota: artifact size %d exceeds limit %d", total, maxSize)}
		}
		resumed = offset > 0
		updateMetaHeaders(meta, resp, total, opts.ExpectedSize)
		done, serr := streamToPartFile(ctx, resp.Body, partPath, offset, total, true, metaStore, meta, opts, maxSize)
		return resumed, done, serr

	case http.StatusOK:
		total := resp.ContentLength
		if total <= 0 && opts.ExpectedSize > 0 {
			total = opts.ExpectedSize
		}
		if total > maxSize {
			return false, false, permanentError{err: fmt.Errorf("ota: artifact size %d exceeds limit %d", total, maxSize)}
		}
		offset = 0
		meta.Downloaded = 0
		updateMetaHeaders(meta, resp, total, opts.ExpectedSize)
		done, serr := streamToPartFile(ctx, resp.Body, partPath, 0, total, false, metaStore, meta, opts, maxSize)
		return false, done, serr

	case http.StatusRequestedRangeNotSatisfiable:
		if opts.ExpectedSize > 0 && offset == opts.ExpectedSize {
			return offset > 0, true, nil
		}
		_ = os.Remove(partPath)
		meta.Downloaded = 0
		_ = saveDownloadMeta(metaStore, meta)
		return false, false, errors.New("ota: range not satisfiable, resetting part file")

	default:
		httpErr := fmt.Errorf("ota: unexpected HTTP status %d", resp.StatusCode)
		if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode != http.StatusTooManyRequests {
			return false, false, permanentError{err: httpErr}
		}
		return false, false, httpErr
	}
}

func streamToPartFile(
	ctx context.Context,
	body io.Reader,
	partPath string,
	startOffset int64,
	total int64,
	appendMode bool,
	metaStore *jsonstore.Store[DownloadMeta],
	meta *DownloadMeta,
	opts DownloadOptions,
	maxSize int64,
) (bool, error) {
	flags := os.O_CREATE | os.O_WRONLY
	if appendMode {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(partPath, flags, 0o600)
	if err != nil {
		return false, fmt.Errorf("ota: open part file: %w", err)
	}
	defer func() {
		_ = f.Close()
	}()

	_ = saveDownloadMeta(metaStore, meta)

	buf := make([]byte, defaultDownloadBufBytes)
	downloaded := startOffset
	lastMetaBytes := downloaded
	startTime := time.Now()
	lastReportTime := startTime
	lastReportBytes := downloaded
	reportedOnce := false
	var smoothRate float64

	if opts.OnProgress != nil && startOffset > 0 {
		opts.OnProgress(DownloadProgress{
			Downloaded:  downloaded,
			Total:       total,
			BytesPerSec: 0,
			Resumed:     appendMode,
		})
	}

	for {
		if cerr := ctx.Err(); cerr != nil {
			flushPartAndMeta(f, metaStore, meta, downloaded)
			return false, cerr
		}
		nr, rerr := body.Read(buf)
		if nr > 0 {
			if downloaded+int64(nr) > maxSize {
				flushPartAndMeta(f, metaStore, meta, downloaded)
				return false, permanentError{err: errors.New("ota: download exceeded max artifact size")}
			}
			nw, werr := f.Write(buf[:nr])
			if werr != nil {
				flushPartAndMeta(f, metaStore, meta, downloaded+int64(nw))
				return false, fmt.Errorf("ota: write part file: %w", werr)
			}
			if nw != nr {
				flushPartAndMeta(f, metaStore, meta, downloaded+int64(nw))
				return false, io.ErrShortWrite
			}
			downloaded += int64(nw)
			if downloaded-lastMetaBytes >= metaFlushStepBytes {
				lastMetaBytes = downloaded
				meta.Downloaded = downloaded
				_ = saveDownloadMeta(metaStore, meta)
			}
			now := time.Now()
			if opts.OnProgress != nil && (!reportedOnce || now.Sub(lastReportTime) >= defaultProgressInterval) {
				reportedOnce = true
				dt := now.Sub(lastReportTime).Seconds()
				if dt > 0 {
					instRate := float64(downloaded-lastReportBytes) / dt
					if smoothRate == 0 {
						smoothRate = instRate
					} else {
						smoothRate = smoothRate*0.7 + instRate*0.3
					}
				}
				lastReportTime = now
				lastReportBytes = downloaded
				opts.OnProgress(DownloadProgress{
					Downloaded:  downloaded,
					Total:       total,
					BytesPerSec: smoothRate,
					Resumed:     appendMode,
				})
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			flushPartAndMeta(f, metaStore, meta, downloaded)
			if cerr := ctx.Err(); cerr != nil {
				return false, cerr
			}
			return false, rerr
		}
	}

	flushPartAndMeta(f, metaStore, meta, downloaded)
	if total > 0 && downloaded < total {
		return false, fmt.Errorf("ota: incomplete download (%d / %d bytes)", downloaded, total)
	}
	if opts.OnProgress != nil {
		elapsed := time.Since(startTime).Seconds()
		rate := smoothRate
		if elapsed > 0 && downloaded > startOffset {
			rate = float64(downloaded-startOffset) / elapsed
		}
		opts.OnProgress(DownloadProgress{
			Downloaded:  downloaded,
			Total:       max(total, downloaded),
			BytesPerSec: rate,
			Resumed:     appendMode,
		})
	}
	return true, nil
}

func finalizeDownload(
	partPath string,
	destPath string,
	metaStore *jsonstore.Store[DownloadMeta],
	expectedSHA string,
	resumed bool,
) (DownloadResult, error) {
	actualSHA, size, err := FileSHA256(partPath)
	if err != nil {
		return DownloadResult{}, fmt.Errorf("ota: hash downloaded part: %w", err)
	}
	wantSHA := strings.ToLower(strings.TrimSpace(expectedSHA))
	if wantSHA != "" && actualSHA != wantSHA {
		// 摘要不匹配说明缓存分片或远端数据损坏，清理断点残片避免下次死循环命中坏分片。
		_ = os.Remove(partPath)
		_ = os.Remove(metaStore.Path())
		return DownloadResult{}, permanentError{
			err: fmt.Errorf("%w: downloaded sha256 got %s want %s", ErrDigestMismatch, actualSHA, wantSHA),
		}
	}
	if err := atomicfile.RenameWithRetry(partPath, destPath); err != nil {
		return DownloadResult{}, fmt.Errorf("ota: commit downloaded file: %w", err)
	}
	_ = os.Remove(metaStore.Path())
	return DownloadResult{
		Path:    destPath,
		Size:    size,
		SHA256:  actualSHA,
		Resumed: resumed,
	}, nil
}

func flushPartAndMeta(f *os.File, store *jsonstore.Store[DownloadMeta], meta *DownloadMeta, downloaded int64) {
	_ = f.Sync()
	meta.Downloaded = downloaded
	_ = saveDownloadMeta(store, meta)
}

func saveDownloadMeta(store *jsonstore.Store[DownloadMeta], meta *DownloadMeta) error {
	meta.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	return store.Save(*meta)
}

func updateMetaHeaders(meta *DownloadMeta, resp *http.Response, total, fallbackSize int64) {
	if etag := strings.TrimSpace(resp.Header.Get("ETag")); etag != "" {
		meta.ETag = etag
	}
	if lm := strings.TrimSpace(resp.Header.Get("Last-Modified")); lm != "" {
		meta.LastModified = lm
	}
	if total > 0 {
		meta.ExpectedSize = total
	} else if fallbackSize > 0 {
		meta.ExpectedSize = fallbackSize
	}
}

func parseContentRangeTotal(header string, wantStart int64) (int64, error) {
	// 形如 "bytes 1024-2047/4096" 或 "bytes 1024-2047/*"
	trimmed := strings.TrimSpace(header)
	if !strings.HasPrefix(strings.ToLower(trimmed), "bytes ") {
		return 0, fmt.Errorf("ota: unsupported Content-Range %q", header)
	}
	rest := strings.TrimSpace(trimmed[6:])
	rangePart, totalPart, ok := strings.Cut(rest, "/")
	if !ok {
		return 0, fmt.Errorf("ota: malformed Content-Range %q", header)
	}
	startStr, _, ok := strings.Cut(rangePart, "-")
	if !ok {
		return 0, fmt.Errorf("ota: malformed Content-Range span %q", header)
	}
	start, err := strconv.ParseInt(strings.TrimSpace(startStr), 10, 64)
	if err != nil || start != wantStart {
		return 0, fmt.Errorf("ota: Content-Range start %q does not match offset %d", startStr, wantStart)
	}
	totalPart = strings.TrimSpace(totalPart)
	if totalPart == "*" {
		return 0, nil
	}
	total, err := strconv.ParseInt(totalPart, 10, 64)
	if err != nil || total <= 0 {
		return 0, fmt.Errorf("ota: invalid Content-Range total %q", totalPart)
	}
	return total, nil
}

func validateDownloadURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return fmt.Errorf("ota: invalid url %q", rawURL)
	}
	if strings.EqualFold(u.Scheme, "https") {
		return nil
	}
	if strings.EqualFold(u.Scheme, "http") && isLoopbackHost(u.Hostname()) {
		return nil
	}
	return fmt.Errorf("ota: insecure scheme %q in %q (https required)", u.Scheme, rawURL)
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func wrapSecureHTTPClient(base *http.Client) *http.Client {
	var cp http.Client
	if base != nil {
		cp = *base
	} else {
		cp = http.Client{
			Transport: defaultOTAProxyTransport,
		}
	}
	origCheck := cp.CheckRedirect
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("ota: stopped after 10 redirects")
		}
		if err := validateDownloadURL(req.URL.String()); err != nil {
			return err
		}
		if origCheck != nil {
			return origCheck(req, via)
		}
		return nil
	}
	return &cp
}

func wrapSecureDirectHTTPClient() *http.Client {
	return wrapSecureHTTPClient(&http.Client{
		Transport: defaultOTADirectTransport,
	})
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type permanentError struct {
	err error
}

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

func isPermanentHTTPFailure(err error) bool {
	var pe permanentError
	return errors.As(err, &pe)
}
