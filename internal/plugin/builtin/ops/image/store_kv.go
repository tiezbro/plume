// store_kv.go 实现画廊谱系索引的插件 KV 序列化、透明超大库分片写入与向后兼容解码（零直接磁盘 IO）。
package image

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

const (
	// kvSingleValueSoftLimit 控制单次 KV 写入远低于 256 KiB capability 载荷上限，超限时自动透明分片。
	kvSingleValueSoftLimit = 180 * 1024
	kvChunkKeyPrefix       = StoreKVKey + "#chunk-"
	kvIndexVersionSingle   = 1
	kvIndexVersionChunked  = 2
)

type persistedIndex struct {
	Version    int      `json:"version"`
	PanelWidth float32  `json:"panelWidth,omitempty"`
	ChunkCount int      `json:"chunkCount,omitempty"`
	Records    []Record `json:"records,omitempty"`
}

type persistedChunk struct {
	Records []Record `json:"records"`
}

func (s *Store) saveSnapshotLocked(ctx context.Context, host *pluginsdk.Host, panelW float32, records []Record) error {
	if host == nil {
		return nil
	}
	single := persistedIndex{
		Version:    kvIndexVersionSingle,
		PanelWidth: panelW,
		Records:    records,
	}
	rawSingle, err := json.Marshal(single)
	if err != nil {
		return err
	}
	if len(rawSingle) <= kvSingleValueSoftLimit {
		if err := host.Store().Set(ctx, StoreKVKey, single); err != nil {
			return err
		}
		s.cleanupStaleChunksLocked(ctx, host, 0)
		return nil
	}

	// 当画廊记录总量逼近 256 KiB capability.request 上限时，透明拆分为有界分片写入 KV，
	// 先写完所有新分片再原子更新主键指针，保证读写一致性。
	chunks, err := splitRecordsIntoChunks(records, kvSingleValueSoftLimit)
	if err != nil {
		return err
	}
	for i, chunk := range chunks {
		if err := host.Store().Set(ctx, kvChunkKey(i), persistedChunk{Records: chunk}); err != nil {
			return err
		}
	}
	header := persistedIndex{
		Version:    kvIndexVersionChunked,
		PanelWidth: panelW,
		ChunkCount: len(chunks),
	}
	if err := host.Store().Set(ctx, StoreKVKey, header); err != nil {
		return err
	}
	s.cleanupStaleChunksLocked(ctx, host, len(chunks))
	return nil
}

func (s *Store) cleanupStaleChunksLocked(ctx context.Context, host *pluginsdk.Host, activeChunks int) {
	for i := activeChunks; i < s.persistedChunk; i++ {
		// 旧分片清理失败不影响新主键快照读取，此处尽力回收冗余键。
		_ = host.Store().Delete(ctx, kvChunkKey(i))
	}
	s.persistedChunk = activeChunks
}

func decodeKVIndex(ctx context.Context, host *pluginsdk.Host, raw json.RawMessage) (persistedIndex, int, error) {
	var idx persistedIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return persistedIndex{}, 0, err
	}
	if idx.ChunkCount <= 0 {
		return idx, 0, nil
	}
	var all []Record
	for i := 0; i < idx.ChunkCount; i++ {
		chunkRaw, found, err := host.Store().Get(ctx, kvChunkKey(i))
		if err != nil {
			return persistedIndex{}, 0, err
		}
		if !found || len(bytes.TrimSpace(chunkRaw)) == 0 {
			continue
		}
		var ch persistedChunk
		if err := json.Unmarshal(chunkRaw, &ch); err != nil {
			return persistedIndex{}, 0, err
		}
		all = append(all, ch.Records...)
	}
	idx.Records = all
	return idx, idx.ChunkCount, nil
}

func splitRecordsIntoChunks(records []Record, budgetBytes int) ([][]Record, error) {
	var chunks [][]Record
	var cur []Record
	used := 32 // 外层 {"records":[]} 包装预留字节
	for _, r := range records {
		b, err := json.Marshal(r)
		if err != nil {
			return nil, err
		}
		if len(cur) > 0 && used+len(b)+1 > budgetBytes {
			chunks = append(chunks, cur)
			cur = nil
			used = 32
		}
		cur = append(cur, r)
		used += len(b) + 1
	}
	if len(cur) > 0 {
		chunks = append(chunks, cur)
	}
	return chunks, nil
}

func kvChunkKey(index int) string {
	return fmt.Sprintf("%s%d", kvChunkKeyPrefix, index)
}
