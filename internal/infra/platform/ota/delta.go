// delta.go 实现纯 Go 高压缩二进制差分生成（CreatePatch）与低内存流式合成（ApplyPatch），
// 结合锚点哈希索引、BSDiff 双向模糊扩展与字节减法流，配合 zstd 三流独立压缩实现 80%–98% 增量缩减。
package ota

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/klauspost/compress/zstd"

	"plume/internal/infra/storage/atomicfile"
)

const (
	patchMagic      = "PLMDLT01"
	patchHeaderSize = 8 + 8 + 8 + 32 + 32 + 8 + 8 + 8 + 8 // 120 bytes
	patchStreamBuf  = 64 << 10
	zstdDecMaxMem   = 32 << 20
)

var (
	// ErrCorruptPatch 表示差分补丁头魔数无效、流长度越界、解压损坏或还原校验不通过。
	ErrCorruptPatch = errors.New("ota: corrupt or invalid delta patch")
	// ErrBaselineMismatch 表示本地旧基线大小或 SHA-256 与补丁声明的源基线不匹配。
	ErrBaselineMismatch = errors.New("ota: baseline does not match patch source")
)

// PatchMeta 汇总一次二进制差分生成后的关键摘要与体积统计。
type PatchMeta struct {
	OldSize     int64
	NewSize     int64
	OldSHA256   string
	NewSHA256   string
	PatchSize   int64
	PatchSHA256 string
	BlockCount  uint64
}

type patchHeader struct {
	OldSize      uint64
	NewSize      uint64
	OldSHA256    [sha256.Size]byte
	NewSHA256    [sha256.Size]byte
	BlockCount   uint64
	CtrlZstdLen  uint64
	DiffZstdLen  uint64
	ExtraZstdLen uint64
}

type deltaBlock struct {
	diffLen  int
	extraLen int
	seek     int
}

// CreatePatch 对旧基线字节切片与目标新版本字节切片执行二进制差分，并将带自校验头的 zstd 补丁写入 dst。
func CreatePatch(oldData, newData []byte, dst io.Writer) (PatchMeta, error) {
	oldSum := sha256.Sum256(oldData)
	newSum := sha256.Sum256(newData)

	blocks, diffStream, extraStream := computeDeltaStreams(oldData, newData)

	ctrlRaw := make([]byte, 0, len(blocks)*6)
	for _, b := range blocks {
		ctrlRaw = binary.AppendUvarint(ctrlRaw, uint64(b.diffLen))
		ctrlRaw = binary.AppendUvarint(ctrlRaw, uint64(b.extraLen))
		ctrlRaw = binary.AppendVarint(ctrlRaw, int64(b.seek))
	}

	ctrlZstd, err := compressZstdBytes(ctrlRaw)
	if err != nil {
		return PatchMeta{}, fmt.Errorf("ota: compress ctrl stream: %w", err)
	}
	diffZstd, err := compressZstdBytes(diffStream)
	if err != nil {
		return PatchMeta{}, fmt.Errorf("ota: compress diff stream: %w", err)
	}
	extraZstd, err := compressZstdBytes(extraStream)
	if err != nil {
		return PatchMeta{}, fmt.Errorf("ota: compress extra stream: %w", err)
	}

	hdr := patchHeader{
		OldSize:      uint64(len(oldData)),
		NewSize:      uint64(len(newData)),
		OldSHA256:    oldSum,
		NewSHA256:    newSum,
		BlockCount:   uint64(len(blocks)),
		CtrlZstdLen:  uint64(len(ctrlZstd)),
		DiffZstdLen:  uint64(len(diffZstd)),
		ExtraZstdLen: uint64(len(extraZstd)),
	}
	hdrBytes := encodePatchHeader(hdr)

	h := sha256.New()
	counter := &countingWriter{}
	out := io.MultiWriter(dst, h, counter)
	for _, chunk := range [][]byte{hdrBytes[:], ctrlZstd, diffZstd, extraZstd} {
		if _, err := out.Write(chunk); err != nil {
			return PatchMeta{}, fmt.Errorf("ota: write patch output: %w", err)
		}
	}

	return PatchMeta{
		OldSize:     int64(len(oldData)),
		NewSize:     int64(len(newData)),
		OldSHA256:   hex.EncodeToString(oldSum[:]),
		NewSHA256:   hex.EncodeToString(newSum[:]),
		PatchSize:   counter.n,
		PatchSHA256: hex.EncodeToString(h.Sum(nil)),
		BlockCount:  uint64(len(blocks)),
	}, nil
}

// CreatePatchFile 从本地旧基线文件与新目标文件生成二进制差分补丁，并经原子重命名写入 patchPath。
func CreatePatchFile(oldPath, newPath, patchPath string) (PatchMeta, error) {
	oldData, err := os.ReadFile(oldPath)
	if err != nil {
		return PatchMeta{}, fmt.Errorf("ota: read old baseline %s: %w", oldPath, err)
	}
	newData, err := os.ReadFile(newPath)
	if err != nil {
		return PatchMeta{}, fmt.Errorf("ota: read new target %s: %w", newPath, err)
	}
	if err := os.MkdirAll(filepath.Dir(patchPath), 0o755); err != nil {
		return PatchMeta{}, fmt.Errorf("ota: create patch dir: %w", err)
	}
	tmpPath := fmt.Sprintf("%s.%d.tmp", patchPath, time.Now().UnixNano())
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return PatchMeta{}, fmt.Errorf("ota: create temp patch: %w", err)
	}
	cleaned := false
	defer func() {
		if !cleaned {
			_ = os.Remove(tmpPath)
		}
	}()

	bw := bufio.NewWriterSize(f, patchStreamBuf)
	meta, err := CreatePatch(oldData, newData, bw)
	if err == nil {
		err = bw.Flush()
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return PatchMeta{}, err
	}
	if err := atomicfile.RenameWithRetry(tmpPath, patchPath); err != nil {
		return PatchMeta{}, fmt.Errorf("ota: commit patch file: %w", err)
	}
	cleaned = true
	return meta, nil
}

// ApplyPatch 流式读取补丁与旧基线并将合成后的新目标流写入 dst，期间保持低内存占用并在结束后强制核验 SHA-256。
func ApplyPatch(
	ctx context.Context,
	oldReader io.ReaderAt,
	oldSize int64,
	patchReader io.ReaderAt,
	patchSize int64,
	dst io.Writer,
) (targetSHA256 string, targetSize int64, err error) {
	hdr, err := readAndValidatePatchHeader(patchReader, patchSize, oldSize)
	if err != nil {
		return "", 0, err
	}

	ctrlOff := int64(patchHeaderSize)
	diffOff := ctrlOff + int64(hdr.CtrlZstdLen)
	extraOff := diffOff + int64(hdr.DiffZstdLen)

	ctrlZR, err := newBoundedZstdReader(patchReader, ctrlOff, int64(hdr.CtrlZstdLen))
	if err != nil {
		return "", 0, fmt.Errorf("%w: ctrl stream: %v", ErrCorruptPatch, err)
	}
	defer ctrlZR.Close()

	diffZR, err := newBoundedZstdReader(patchReader, diffOff, int64(hdr.DiffZstdLen))
	if err != nil {
		return "", 0, fmt.Errorf("%w: diff stream: %v", ErrCorruptPatch, err)
	}
	defer diffZR.Close()

	extraZR, err := newBoundedZstdReader(patchReader, extraOff, int64(hdr.ExtraZstdLen))
	if err != nil {
		return "", 0, fmt.Errorf("%w: extra stream: %v", ErrCorruptPatch, err)
	}
	defer extraZR.Close()

	ctrlBr := bufio.NewReaderSize(ctrlZR, patchStreamBuf)
	targetHash := sha256.New()
	out := io.MultiWriter(dst, targetHash)

	diffBuf := make([]byte, patchStreamBuf)
	oldBuf := make([]byte, patchStreamBuf)
	extraBuf := make([]byte, patchStreamBuf)

	var oldPos int64
	left := int64(hdr.NewSize)

	for i := uint64(0); i < hdr.BlockCount; i++ {
		if ctx != nil && i&63 == 0 {
			if cerr := ctx.Err(); cerr != nil {
				return "", 0, cerr
			}
		}
		dLen, err1 := binary.ReadUvarint(ctrlBr)
		eLen, err2 := binary.ReadUvarint(ctrlBr)
		seek, err3 := binary.ReadVarint(ctrlBr)
		if err1 != nil || err2 != nil || err3 != nil {
			return "", 0, fmt.Errorf("%w: truncated control stream", ErrCorruptPatch)
		}
		if dLen > uint64(left) || eLen > uint64(left)-dLen {
			return "", 0, fmt.Errorf("%w: block length overflows target size", ErrCorruptPatch)
		}
		left -= int64(dLen + eLen)

		for dLen > 0 {
			chunk := int(min(dLen, uint64(len(diffBuf))))
			if _, err := io.ReadFull(diffZR, diffBuf[:chunk]); err != nil {
				return "", 0, fmt.Errorf("%w: truncated diff stream: %v", ErrCorruptPatch, err)
			}
			clear(oldBuf[:chunk])
			from := max(oldPos, 0)
			to := min(oldPos+int64(chunk), oldSize)
			if from < to {
				if _, err := oldReader.ReadAt(oldBuf[from-oldPos:to-oldPos], from); err != nil && !errors.Is(err, io.EOF) {
					return "", 0, fmt.Errorf("ota: read baseline slice: %w", err)
				}
			}
			for j := 0; j < chunk; j++ {
				diffBuf[j] += oldBuf[j]
			}
			if _, err := out.Write(diffBuf[:chunk]); err != nil {
				return "", 0, fmt.Errorf("ota: write patched diff chunk: %w", err)
			}
			oldPos += int64(chunk)
			dLen -= uint64(chunk)
		}

		for eLen > 0 {
			chunk := int(min(eLen, uint64(len(extraBuf))))
			if _, err := io.ReadFull(extraZR, extraBuf[:chunk]); err != nil {
				return "", 0, fmt.Errorf("%w: truncated extra stream: %v", ErrCorruptPatch, err)
			}
			if _, err := out.Write(extraBuf[:chunk]); err != nil {
				return "", 0, fmt.Errorf("ota: write patched extra chunk: %w", err)
			}
			eLen -= uint64(chunk)
		}

		oldPos += seek
		if oldPos < -(1<<40) || oldPos > (1<<40) {
			return "", 0, fmt.Errorf("%w: seek position out of bounds", ErrCorruptPatch)
		}
	}

	if left != 0 {
		return "", 0, fmt.Errorf("%w: %d remaining bytes not produced", ErrCorruptPatch, left)
	}

	actualSum := targetHash.Sum(nil)
	if !bytes.Equal(actualSum, hdr.NewSHA256[:]) {
		return "", int64(hdr.NewSize), fmt.Errorf(
			"%w: patched output sha256 mismatch (got %s want %s)",
			ErrDigestMismatch,
			hex.EncodeToString(actualSum),
			hex.EncodeToString(hdr.NewSHA256[:]),
		)
	}
	return hex.EncodeToString(actualSum), int64(hdr.NewSize), nil
}

// ApplyPatchFileOptions 描述文件级补丁合成与双层验签所需参数。
type ApplyPatchFileOptions struct {
	OldPath        string
	PatchPath      string
	TargetPath     string
	ExpectedOldSHA string
	PatchSHA256    string
	PatchSignature string
	TargetSHA256   string
	TargetSig      string
	PublicKey      ed25519.PublicKey
}

// ApplyPatchFile 对本地补丁文件执行完整前置验签、基线哈希核验、流式合成、
// 合成后强校验目标 SHA-256 与 Ed25519 签名，并在全部通过后原子提交到 TargetPath。
func ApplyPatchFile(ctx context.Context, opts ApplyPatchFileOptions) (NormalizeResult, error) {
	if opts.PatchSHA256 != "" {
		if opts.PublicKey != nil && opts.PatchSignature != "" {
			if _, err := VerifyFileIntegrity(opts.PatchPath, opts.PatchSHA256, opts.PatchSignature, opts.PublicKey); err != nil {
				return NormalizeResult{}, fmt.Errorf("ota: verify patch integrity: %w", err)
			}
		} else {
			gotPatchSHA, _, err := FileSHA256(opts.PatchPath)
			if err != nil {
				return NormalizeResult{}, fmt.Errorf("ota: hash patch file: %w", err)
			}
			if gotPatchSHA != opts.PatchSHA256 {
				return NormalizeResult{}, fmt.Errorf("%w: patch sha256 mismatch", ErrDigestMismatch)
			}
		}
	}

	oldSHA, oldSize, err := FileSHA256(opts.OldPath)
	if err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: hash baseline file: %w", err)
	}
	if opts.ExpectedOldSHA != "" && oldSHA != opts.ExpectedOldSHA {
		return NormalizeResult{}, fmt.Errorf("%w: baseline sha256 got %s want %s", ErrBaselineMismatch, oldSHA, opts.ExpectedOldSHA)
	}

	oldFile, err := os.Open(opts.OldPath)
	if err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: open baseline file: %w", err)
	}
	defer oldFile.Close()

	patchFile, err := os.Open(opts.PatchPath)
	if err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: open patch file: %w", err)
	}
	defer patchFile.Close()
	patchInfo, err := patchFile.Stat()
	if err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: stat patch file: %w", err)
	}

	if err := verifyPatchOldHashHeader(patchFile, patchInfo.Size(), oldSHA); err != nil {
		return NormalizeResult{}, err
	}

	if err := os.MkdirAll(filepath.Dir(opts.TargetPath), 0o755); err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: create target dir: %w", err)
	}
	tmpPath := fmt.Sprintf("%s.%d.tmp", opts.TargetPath, time.Now().UnixNano())
	outFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: create temp target: %w", err)
	}
	cleaned := false
	defer func() {
		if !cleaned {
			_ = os.Remove(tmpPath)
		}
	}()

	bw := bufio.NewWriterSize(outFile, patchStreamBuf)
	gotSHA, gotSize, applyErr := ApplyPatch(ctx, oldFile, oldSize, patchFile, patchInfo.Size(), bw)
	if applyErr == nil {
		applyErr = bw.Flush()
	}
	if applyErr == nil {
		applyErr = outFile.Sync()
	}
	if cerr := outFile.Close(); applyErr == nil {
		applyErr = cerr
	}
	if applyErr != nil {
		return NormalizeResult{}, applyErr
	}

	if opts.TargetSHA256 != "" && gotSHA != opts.TargetSHA256 {
		return NormalizeResult{}, fmt.Errorf("%w: target sha256 got %s want %s", ErrDigestMismatch, gotSHA, opts.TargetSHA256)
	}
	if opts.PublicKey != nil && opts.TargetSig != "" {
		if err := VerifyDigest(opts.PublicKey, gotSHA, opts.TargetSig); err != nil {
			return NormalizeResult{}, fmt.Errorf("ota: verify synthesized target signature: %w", err)
		}
	}

	if err := atomicfile.RenameWithRetry(tmpPath, opts.TargetPath); err != nil {
		return NormalizeResult{}, fmt.Errorf("ota: commit synthesized target: %w", err)
	}
	cleaned = true
	return NormalizeResult{SHA256: gotSHA, Size: gotSize}, nil
}

func computeDeltaStreams(oldData, newData []byte) (blocks []deltaBlock, diffStream, extraStream []byte) {
	if len(newData) == 0 {
		return nil, nil, nil
	}
	if len(oldData) < anchorWindow {
		return []deltaBlock{{diffLen: 0, extraLen: len(newData), seek: 0}}, nil, append([]byte(nil), newData...)
	}

	idx := buildAnchorIndex(oldData)
	diffStream = make([]byte, 0, len(newData)/4)
	extraStream = make([]byte, 0, len(newData)/16)

	var scan, pos, length int
	var lastScan, lastPos, lastOffset int

	for scan < len(newData) {
		oldScore := 0
		scan += length
		scsc := scan
		for scan < len(newData) {
			length, pos = idx.search(oldData, newData, scan, lastOffset)
			for ; scsc < scan+length; scsc++ {
				if scsc+lastOffset >= 0 && scsc+lastOffset < len(oldData) && oldData[scsc+lastOffset] == newData[scsc] {
					oldScore++
				}
			}
			if (length == oldScore && length != 0) || length > oldScore+8 {
				break
			}
			if scan+lastOffset >= 0 && scan+lastOffset < len(oldData) && oldData[scan+lastOffset] == newData[scan] {
				oldScore--
			}
			scan++
		}
		if length == oldScore && scan != len(newData) {
			continue
		}

		lenF := extendForward(oldData, newData, lastPos, lastScan, scan)
		lenB := 0
		if scan < len(newData) {
			lenB = extendBackward(oldData, newData, pos, scan, lastScan)
		}
		if overlap := lastScan + lenF - (scan - lenB); overlap > 0 {
			lenS := resolveOverlap(oldData, newData, lastPos+lenF-overlap, lastScan+lenF-overlap, pos-lenB, scan-lenB, overlap)
			lenF += lenS - overlap
			lenB -= lenS
		}

		for i := 0; i < lenF; i++ {
			diffStream = append(diffStream, newData[lastScan+i]-oldData[lastPos+i])
		}
		extraStream = append(extraStream, newData[lastScan+lenF:scan-lenB]...)

		b := deltaBlock{
			diffLen:  lenF,
			extraLen: (scan - lenB) - (lastScan + lenF),
			seek:     (pos - lenB) - (lastPos + lenF),
		}
		if b.diffLen == 0 && b.extraLen == 0 && len(blocks) > 0 {
			blocks[len(blocks)-1].seek += b.seek
		} else {
			blocks = append(blocks, b)
		}
		lastScan = scan - lenB
		lastPos = pos - lenB
		lastOffset = pos - scan
	}
	return blocks, diffStream, extraStream
}

func compressZstdBytes(src []byte) ([]byte, error) {
	enc, err := zstd.NewWriter(nil,
		zstd.WithEncoderLevel(zstd.SpeedBestCompression),
		zstd.WithEncoderConcurrency(1),
	)
	if err != nil {
		return nil, err
	}
	defer enc.Close()
	return enc.EncodeAll(src, make([]byte, 0, len(src)/4+64)), nil
}

func newBoundedZstdReader(r io.ReaderAt, offset, length int64) (*zstd.Decoder, error) {
	sr := io.NewSectionReader(r, offset, length)
	return zstd.NewReader(sr,
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderMaxMemory(zstdDecMaxMem),
	)
}

func encodePatchHeader(h patchHeader) [patchHeaderSize]byte {
	var buf [patchHeaderSize]byte
	copy(buf[0:8], patchMagic)
	binary.LittleEndian.PutUint64(buf[8:16], h.OldSize)
	binary.LittleEndian.PutUint64(buf[16:24], h.NewSize)
	copy(buf[24:56], h.OldSHA256[:])
	copy(buf[56:88], h.NewSHA256[:])
	binary.LittleEndian.PutUint64(buf[88:96], h.BlockCount)
	binary.LittleEndian.PutUint64(buf[96:104], h.CtrlZstdLen)
	binary.LittleEndian.PutUint64(buf[104:112], h.DiffZstdLen)
	binary.LittleEndian.PutUint64(buf[112:120], h.ExtraZstdLen)
	return buf
}

func decodePatchHeader(buf []byte) (patchHeader, error) {
	if len(buf) < patchHeaderSize || string(buf[0:8]) != patchMagic {
		return patchHeader{}, fmt.Errorf("%w: invalid patch magic", ErrCorruptPatch)
	}
	var h patchHeader
	h.OldSize = binary.LittleEndian.Uint64(buf[8:16])
	h.NewSize = binary.LittleEndian.Uint64(buf[16:24])
	copy(h.OldSHA256[:], buf[24:56])
	copy(h.NewSHA256[:], buf[56:88])
	h.BlockCount = binary.LittleEndian.Uint64(buf[88:96])
	h.CtrlZstdLen = binary.LittleEndian.Uint64(buf[96:104])
	h.DiffZstdLen = binary.LittleEndian.Uint64(buf[104:112])
	h.ExtraZstdLen = binary.LittleEndian.Uint64(buf[112:120])
	return h, nil
}

func readAndValidatePatchHeader(r io.ReaderAt, patchSize, oldSize int64) (patchHeader, error) {
	if patchSize < patchHeaderSize {
		return patchHeader{}, fmt.Errorf("%w: patch file too small (%d bytes)", ErrCorruptPatch, patchSize)
	}
	var raw [patchHeaderSize]byte
	if _, err := r.ReadAt(raw[:], 0); err != nil {
		return patchHeader{}, fmt.Errorf("%w: read header: %v", ErrCorruptPatch, err)
	}
	hdr, err := decodePatchHeader(raw[:])
	if err != nil {
		return patchHeader{}, err
	}
	if oldSize >= 0 && hdr.OldSize != uint64(oldSize) {
		return patchHeader{}, fmt.Errorf("%w: baseline size got %d want %d", ErrBaselineMismatch, oldSize, hdr.OldSize)
	}
	if hdr.NewSize > uint64(MaxArtifactBytes) {
		return patchHeader{}, fmt.Errorf("%w: target size exceeds limit", ErrCorruptPatch)
	}
	if hdr.BlockCount > hdr.NewSize+1 {
		return patchHeader{}, fmt.Errorf("%w: block count out of bounds", ErrCorruptPatch)
	}
	bodyLen := uint64(patchSize - patchHeaderSize)
	if hdr.CtrlZstdLen > bodyLen ||
		hdr.DiffZstdLen > bodyLen-hdr.CtrlZstdLen ||
		hdr.ExtraZstdLen != bodyLen-hdr.CtrlZstdLen-hdr.DiffZstdLen {
		return patchHeader{}, fmt.Errorf("%w: stream lengths mismatch patch size", ErrCorruptPatch)
	}
	return hdr, nil
}

func verifyPatchOldHashHeader(r io.ReaderAt, patchSize int64, actualOldSHA string) error {
	hdr, err := readAndValidatePatchHeader(r, patchSize, -1)
	if err != nil {
		return err
	}
	wantOldSHA := hex.EncodeToString(hdr.OldSHA256[:])
	if wantOldSHA != actualOldSHA {
		return fmt.Errorf("%w: header old sha256 want %s got %s", ErrBaselineMismatch, wantOldSHA, actualOldSHA)
	}
	return nil
}
