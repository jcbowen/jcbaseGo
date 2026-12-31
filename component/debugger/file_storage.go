package debugger

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// FileStorage 文件存储器实现（分段追加写 + 内存索引）
//
// 存储布局：
//   - 日志正文：logs-<时间戳>.ndjson，一条日志一行（JSON），按天与大小（segment_max_size_mb）切分；
//   - 索引：logs-<时间戳>.idx，与正文一行对一行，记录每条日志的元数据与正文偏移量；
//   - 旧格式（一条日志一个 .json 文件）在创建时一次性迁入 _legacy 子目录并导入索引。
//
// 写入路径：Save 在请求线程内完成——条目追加进 bufio 缓冲（微秒级，无每请求列目录/排序），
// 内存索引同步更新，保证保存后立即可查；缓冲按 64KB 阈值与「每 32 次保存」双条件冲刷，
// 进程被强杀时最多丢失缓冲内未冲刷的少量日志。
//
// 读取路径：列表/统计只读内存索引（不碰磁盘）；详情按偏移量 seek 读一行；
// 关键词搜索先按 idx 做元数据与时间窗过滤，再对候选行做正文扫描。
//
// 保留策略：Cleanup 按条目时间过期；过期后整段无引用的文件直接删除，
// 部分过期的段重写 idx（正文中的废弃行随段过期一并消失）。
//
// 更新语义：同 ID 更新总是追加新行（同段更靠后 / 更晚的段），旧段 idx 即时重写剔除旧行
// （当前段 idx 在缓冲中除外）；恢复阶段按 ID 去重、后写胜兜底——即使崩溃在任何中间态，
// 重启后同 ID 条目也只保留最新状态。
type FileStorage struct {
	baseDir         string // 存储目录
	maxSize         int    // 最大存储条目数（0表示无限制）
	maxDiskBytes    int64  // 磁盘总量上限（0表示无限制）
	segmentMaxBytes int64  // 单段文件大小上限（0表示不按大小切分）
	logger          LoggerInterface

	// mu 保护以下全部运行时状态；写操作（Save/Cleanup）加写锁，
	// 纯索引读操作（FindAll/统计）加读锁，需要读磁盘的操作加写锁（先冲刷再读）
	mu      sync.RWMutex
	cur     *segmentWriter    // 当前写入段（nil 表示下次保存时再打开）
	entries []*fileIndexEntry // 内存索引，追加序 ≈ 时间序（Timestamp 不变，原位更新保持有序）
	byID    map[string]int    // ID -> entries 下标
	refs    map[string]int    // 段文件名 -> 引用条目数
	// sessionSegments 本次实例创建过的段：启动迁移阶段写入的段已在内存索引中，
	// 启动恢复阶段跳过，避免「内存已有 + idx 重读」造成条目重复
	sessionSegments map[string]bool
	errCount        int64         // error 字段非空的条目数
	totalDuration   time.Duration // 耗时总和
	streamingCount  int64         // 流式请求条数
	streamingChunks int64         // 流式分块总数
	maxChunkCount   int           // 单条最大流式分块数
	savesSinceFlush int           // 距上次强制冲刷的保存次数
}

// fileIndexEntry 索引行：日志的元数据与正文定位信息
// 列表页、统计、过滤所需字段全部在索引内，读取这些信息无需访问正文文件
type fileIndexEntry struct {
	ID        string    `json:"id"`
	Timestamp time.Time `json:"timestamp"`
	Segment   string    `json:"segment"` // 所属段文件名（不含扩展名）
	Offset    int64     `json:"offset"`  // 正文行在段文件中的起始偏移
	Length    int32     `json:"length"`  // 正文行字节数（不含换行）

	RecordType  string `json:"record_type,omitempty"`
	Method      string `json:"method,omitempty"`
	URL         string `json:"url,omitempty"`
	Host        string `json:"host,omitempty"`
	ClientIP    string `json:"client_ip,omitempty"`
	UserAgent   string `json:"user_agent,omitempty"`
	RequestID   string `json:"request_id,omitempty"`
	ServiceName string `json:"service_name,omitempty"`
	ProcessID   string `json:"process_id,omitempty"`
	ProcessName string `json:"process_name,omitempty"`
	Status      string `json:"status,omitempty"`
	Error       string `json:"error,omitempty"`

	StatusCode   int   `json:"status_code,omitempty"`
	Duration     int64 `json:"duration,omitempty"` // 纳秒
	StorageBytes int64 `json:"storage_bytes,omitempty"`

	HasError        bool `json:"has_error,omitempty"`
	ErrorCount      int  `json:"error_count,omitempty"` // error级别日志数量（列表徽标展示）
	WarnCount       int  `json:"warn_count,omitempty"`  // warn级别日志数量（列表徽标展示）
	IsStreaming     bool `json:"is_streaming,omitempty"`
	StreamingChunks int  `json:"streaming_chunks,omitempty"`
}

// segmentWriter 当前写入段的句柄与缓冲
type segmentWriter struct {
	name  string        // 段名（不含扩展名）
	day   string        // 段所属日期（YYYY-MM-DD，跨天切分）
	data  *os.File      // 正文文件句柄
	dataW *bufio.Writer // 正文缓冲写
	idx   *os.File      // 索引文件句柄
	idxW  *bufio.Writer // 索引缓冲写
	size  int64         // 正文当前字节数
}

// fileFlushEveryWrites 强制冲刷的保存次数间隔：限制进程被强杀时的丢失窗口
const fileFlushEveryWrites = 32

// fileMaxLineBytes 正文单行解析上限：body 已按 MaxBodySize 截断（默认1MB），
// JSON 转义后略有放大，4MB 余量足够；超长行视为损坏数据跳过
const fileMaxLineBytes = 4 * 1024 * 1024

// NewFileStorage 创建新的文件存储器
// basePath: 存储目录（自动创建）
// maxSize: 最大存储条目数（0表示无限制，推荐；>0 时按时间淘汰最旧条目，裁剪有 O(n) 成本）
// 磁盘总量与分段大小上限经 Debugger.New 统一下发（SetLimits），构造时取默认值
func NewFileStorage(basePath string, maxSize int) (*FileStorage, error) {
	if err := os.MkdirAll(basePath, 0755); err != nil {
		return nil, fmt.Errorf("创建存储目录失败: %v", err)
	}

	fs := &FileStorage{
		baseDir:         basePath,
		maxSize:         maxSize,
		segmentMaxBytes: 64 * 1024 * 1024,
		byID:            make(map[string]int),
		refs:            make(map[string]int),
		sessionSegments: make(map[string]bool),
	}

	// 旧格式迁移：一条日志一个 .json 文件的存量数据一次性导入新格式
	if err := fs.migrateLegacyFiles(); err != nil {
		return nil, err
	}

	// 启动恢复：从 .idx 重建内存索引，正文中有而索引缺失的孤儿行补录
	if err := fs.recoverSegments(); err != nil {
		return nil, err
	}

	return fs, nil
}

// SetLimits 设置磁盘总量与单段大小上限
// 经 Debugger.New 统一调用；独立创建时可显式设置，<=0 表示对应上限关闭
// 应在并发写入开始前调用
//
// 参数：
//   - maxDiskBytes: 磁盘总量上限（字节），超出时按段删除最旧日志
//   - segmentMaxBytes: 单段文件大小上限（字节）
//
// 返回值：
//   - *FileStorage: 支持链式调用
//
// 异常：不触发 panic
// 使用示例：
//
//	store, _ := NewFileStorage("./runtime/debug_logs", 0)
//	store.SetLimits(512*1024*1024, 64*1024*1024)
func (fs *FileStorage) SetLimits(maxDiskBytes, segmentMaxBytes int64) *FileStorage {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.maxDiskBytes = maxDiskBytes
	if segmentMaxBytes > 0 {
		fs.segmentMaxBytes = segmentMaxBytes
	}
	return fs
}

// SetLogger 设置内部操作的日志记录器（迁移/恢复/裁剪失败时可见）
// 应在并发写入开始前调用
//
// 参数：
//   - logger: 日志记录器实例，nil 恢复标准输出兜底
//
// 返回值：
//   - *FileStorage: 支持链式调用
//
// 异常：不触发 panic
func (fs *FileStorage) SetLogger(logger LoggerInterface) *FileStorage {
	fs.mu.Lock()
	fs.logger = logger
	fs.mu.Unlock()
	return fs
}

// logError 记录内部操作错误：优先实例 logger，未配置时退回标准输出
func (fs *FileStorage) logError(msg string) {
	if fs.logger != nil {
		fs.logger.Error(msg)
		return
	}
	fmt.Println(msg)
}

// ==================== 写入路径 ====================

// Save 保存日志条目到文件
// 正文以一行 JSON 追加进当前分段，索引同步更新（保存后立即可查）；
// 跨天或超过分段大小时自动切分新段
//
// 参数：
//
//	entry: 要保存的日志条目
//
// 返回值：
//
//	error: 保存失败原因
func (fs *FileStorage) Save(entry *LogEntry) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()

	if entry.StorageBytes == 0 {
		entry.StorageBytes = entry.storageBytes()
	}

	line, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("序列化日志条目失败: %v", err)
	}
	line = append(line, '\n')

	// 打开或切分当前段
	if err := fs.ensureSegmentLocked(entry.Timestamp, int64(len(line))); err != nil {
		return err
	}

	// 正文与索引成对追加
	offset := fs.cur.size
	if _, err := fs.cur.dataW.Write(line); err != nil {
		return fmt.Errorf("写入日志文件失败: %v", err)
	}
	fs.cur.size += int64(len(line))

	// 内存索引：同 ID 原位更新（进程记录补全，新行落在当前段），否则追加
	ie := fs.newIndexEntry(entry, offset, int32(len(line)-1))

	// 索引行与正文行成对写入
	idxLine, err := json.Marshal(ie)
	if err != nil {
		return fmt.Errorf("序列化索引行失败: %v", err)
	}
	idxLine = append(idxLine, '\n')
	if _, err := fs.cur.idxW.Write(idxLine); err != nil {
		return fmt.Errorf("写入索引文件失败: %v", err)
	}

	if pos, exists := fs.byID[entry.ID]; exists {
		old := fs.entries[pos]
		fs.removeStatsLocked(old)
		fs.entries[pos] = ie
		fs.refs[ie.Segment]++
		// 旧段引用递减：归零即回收文件，仍有引用则重写 idx 剔除旧行，
		// 避免重启恢复把旧段残留行再次导入（条目重复 + 过期状态复活）；
		// 当前段 idx 尚在缓冲中无法重写，同段残留行由恢复路径按 ID 去重兜底
		fs.releaseSegmentLocked(old.Segment)
	} else {
		fs.entries = append(fs.entries, ie)
		fs.byID[entry.ID] = len(fs.entries) - 1
		fs.refs[ie.Segment]++
	}
	fs.addStatsLocked(ie)

	// 条数上限裁剪与磁盘总量兜底
	fs.trimIfNeededLocked()
	fs.enforceDiskBudgetLocked()

	// 定期冲刷，限制强杀丢失窗口
	fs.savesSinceFlush++
	if fs.savesSinceFlush >= fileFlushEveryWrites {
		fs.flushLocked()
	}

	return nil
}

// newIndexEntry 由日志条目构建索引行
func (fs *FileStorage) newIndexEntry(entry *LogEntry, offset int64, length int32) *fileIndexEntry {
	return &fileIndexEntry{
		ID:        entry.ID,
		Timestamp: entry.Timestamp,
		Segment:   fs.cur.name,
		Offset:    offset,
		Length:    length,

		RecordType:  entry.RecordType,
		Method:      entry.Method,
		URL:         entry.URL,
		Host:        entry.Host,
		ClientIP:    entry.ClientIP,
		UserAgent:   entry.UserAgent,
		RequestID:   entry.RequestID,
		ServiceName: entry.ServiceName,
		ProcessID:   entry.ProcessID,
		ProcessName: entry.ProcessName,
		Status:      entry.Status,
		Error:       entry.Error,

		StatusCode:   entry.StatusCode,
		Duration:     entry.Duration.Nanoseconds(),
		StorageBytes: entry.StorageBytes,

		HasError:        entry.ComputeHasError(),
		ErrorCount:      entry.ErrorCount,
		WarnCount:       entry.WarnCount,
		IsStreaming:     entry.IsStreamingResponse,
		StreamingChunks: entry.StreamingChunks,
	}
}

// ensureSegmentLocked 打开当前段，或在跨天/超限时切分新段（持锁调用）
func (fs *FileStorage) ensureSegmentLocked(ts time.Time, incoming int64) error {
	day := ts.Format("2006-01-02")

	if fs.cur != nil {
		needRotate := day != fs.cur.day
		if !needRotate && fs.segmentMaxBytes > 0 && fs.cur.size+incoming > fs.segmentMaxBytes {
			needRotate = true
		}
		if !needRotate {
			return nil
		}
		fs.rotateLocked()
	}

	// 新段命名：时间戳（毫秒）避免同秒冲突
	name := "logs-" + ts.Format("20060102-150405.000")
	dataPath := filepath.Join(fs.baseDir, name+".ndjson")
	if _, err := os.Stat(dataPath); err == nil {
		// 同毫秒重名：追加毫秒序号直到可用
		for i := 1; ; i++ {
			name = fmt.Sprintf("logs-%s.%03d", ts.Format("20060102-150405.000"), i)
			dataPath = filepath.Join(fs.baseDir, name+".ndjson")
			if _, err := os.Stat(dataPath); err != nil {
				break
			}
		}
	}

	dataFile, err := os.OpenFile(dataPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return fmt.Errorf("创建分段日志文件失败: %v", err)
	}
	idxFile, err := os.OpenFile(filepath.Join(fs.baseDir, name+".idx"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		dataFile.Close()
		return fmt.Errorf("创建分段索引文件失败: %v", err)
	}

	fs.cur = &segmentWriter{
		name:  name,
		day:   day,
		data:  dataFile,
		dataW: bufio.NewWriterSize(dataFile, 64*1024),
		idx:   idxFile,
		idxW:  bufio.NewWriterSize(idxFile, 64*1024),
	}
	fs.sessionSegments[name] = true
	return nil
}

// rotateLocked 冲刷并关闭当前段（持锁调用），下次保存再开新段
func (fs *FileStorage) rotateLocked() {
	if fs.cur == nil {
		return
	}
	fs.flushLocked()
	fs.cur.data.Close()
	fs.cur.idx.Close()
	fs.cur = nil
}

// flushLocked 把正文与索引缓冲冲刷到磁盘（持锁调用）
func (fs *FileStorage) flushLocked() {
	fs.savesSinceFlush = 0
	if fs.cur == nil {
		return
	}
	if err := fs.cur.dataW.Flush(); err != nil {
		fs.logError("debugger 文件存储：冲刷正文缓冲失败: " + err.Error())
	}
	if err := fs.cur.idxW.Flush(); err != nil {
		fs.logError("debugger 文件存储：冲刷索引缓冲失败: " + err.Error())
	}
}

// trimIfNeededLocked 条数超限时按时间淘汰最旧条目（持锁调用）。
// maxSize 是兼容旧语义的兜底项，>0 时裁剪有 O(n log n) 成本；生产推荐保持 0（只按时间过期）
func (fs *FileStorage) trimIfNeededLocked() {
	if fs.maxSize <= 0 || len(fs.entries) <= fs.maxSize {
		return
	}

	excess := len(fs.entries) - fs.maxSize
	drop := make([]*fileIndexEntry, 0, excess)
	positions := make([]int, 0, excess)

	// 找出时间最早的超额条目（近似有序，直接按时间排序定位）
	for i := range fs.entries {
		positions = append(positions, i)
	}
	sort.Slice(positions, func(a, b int) bool {
		return fs.entries[positions[a]].Timestamp.Before(fs.entries[positions[b]].Timestamp)
	})
	for _, pos := range positions[:excess] {
		drop = append(drop, fs.entries[pos])
	}

	fs.removeEntriesLocked(drop)
}

// enforceDiskBudgetLocked 磁盘总量超限时按段删除最旧日志文件（持锁调用）
func (fs *FileStorage) enforceDiskBudgetLocked() {
	if fs.maxDiskBytes <= 0 {
		return
	}

	total := fs.segmentSizesLocked()
	if total <= fs.maxDiskBytes {
		return
	}

	// 按段名排序即按时间排序，从最旧的段开始整段删除
	names := make([]string, 0, len(fs.refs))
	for name := range fs.refs {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		if total <= fs.maxDiskBytes {
			break
		}
		// 当前段正在写入：删除会留下「句柄仍写已删除文件」的静默丢日志，必须跳过，
		// 等待跨天/超限切段后再由后续预算检查回收
		if fs.cur != nil && name == fs.cur.name {
			continue
		}
		info, err := os.Stat(filepath.Join(fs.baseDir, name+".ndjson"))
		if err != nil {
			continue
		}
		size := info.Size()
		drop := fs.entriesOfSegmentLocked(name)
		if len(drop) == 0 {
			// 无引用的残留段（历史版本更新路径遗留）：直接回收，避免磁盘泄漏
			delete(fs.refs, name)
			fs.removeSegmentFiles(name)
			total -= size
			continue
		}
		fs.removeEntriesLocked(drop)
		total -= size
	}
}

// segmentSizesLocked 统计各段正文文件的磁盘占用（持锁调用）
// 当前段使用内存计数：未冲刷的缓冲尚未落盘，os.Stat 会低估占用导致超限判断滞后
func (fs *FileStorage) segmentSizesLocked() int64 {
	var total int64
	seen := make(map[string]bool)
	for name := range fs.refs {
		if seen[name] {
			continue
		}
		seen[name] = true
		if fs.cur != nil && name == fs.cur.name {
			total += fs.cur.size
			continue
		}
		if info, err := os.Stat(filepath.Join(fs.baseDir, name+".ndjson")); err == nil {
			total += info.Size()
		}
	}
	return total
}

// entriesOfSegmentLocked 取出引用某段的全部索引条目（持锁调用）
func (fs *FileStorage) entriesOfSegmentLocked(name string) []*fileIndexEntry {
	var result []*fileIndexEntry
	for _, e := range fs.entries {
		if e.Segment == name {
			result = append(result, e)
		}
	}
	return result
}

// removeEntriesLocked 从内存索引中移除条目，并同步文件与统计（持锁调用）
// 被移除条目按段分组：段内仍有保留条目时重写该段 idx；整段无引用时删除文件
func (fs *FileStorage) removeEntriesLocked(drop []*fileIndexEntry) {
	if len(drop) == 0 {
		return
	}

	dropIDs := make(map[string]bool, len(drop))
	dropSegments := make(map[string]bool, 1)
	for _, e := range drop {
		dropIDs[e.ID] = true
		dropSegments[e.Segment] = true
	}

	// 重建 entries/byID/统计
	kept := make([]*fileIndexEntry, 0, len(fs.entries)-len(drop))
	for _, e := range fs.entries {
		if dropIDs[e.ID] {
			continue
		}
		kept = append(kept, e)
	}
	fs.entries = kept
	fs.byID = make(map[string]int, len(kept))
	for i, e := range kept {
		fs.byID[e.ID] = i
	}

	// 统计按保留条目重算（裁剪/清理为低频操作）
	fs.errCount = 0
	fs.totalDuration = 0
	fs.streamingCount = 0
	fs.streamingChunks = 0
	fs.maxChunkCount = 0
	for _, e := range kept {
		fs.addStatsLocked(e)
	}

	// 引用计数与文件处理
	for _, e := range drop {
		fs.refs[e.Segment]--
	}
	for seg := range dropSegments {
		if fs.refs[seg] > 0 {
			// 段内仍有保留条目：重写 idx 剔除已删除行（正文废弃行随段过期一并消失）
			fs.rewriteSegmentIdxLocked(seg)
			continue
		}
		delete(fs.refs, seg)
		// 防御：当前段不可删除（正在写入，Windows 下也删不掉被打开的文件）；
		// 残留废弃行不进内存索引，段文件由后续 rotate / 重启恢复路径回收
		if fs.cur != nil && seg == fs.cur.name {
			continue
		}
		fs.removeSegmentFiles(seg)
	}
}

// releaseSegmentLocked 更新路径的旧段引用递减（持锁调用）
// 引用归零即删除文件并清理 refs 键（否则该段文件无任何回收路径，磁盘永久泄漏）；
// 仍有引用且不是当前段时重写 idx 剔除旧行——当前段 idx 尚在缓冲中无法重写，
// 同段内同 ID 多行由恢复路径按 ID 去重兜底
func (fs *FileStorage) releaseSegmentLocked(seg string) {
	fs.refs[seg]--
	if fs.refs[seg] > 0 {
		if fs.cur == nil || seg != fs.cur.name {
			fs.rewriteSegmentIdxLocked(seg)
		}
		return
	}
	delete(fs.refs, seg)
	// 防御：当前段不可删除（正在写入）；正常路径下新行总落在当前段，
	// 归零的旧段必然不是当前段
	if fs.cur != nil && seg == fs.cur.name {
		return
	}
	fs.removeSegmentFiles(seg)
}

// dedupIndexEntriesByID 按 ID 去重索引条目，保留最后一次出现的行（后写胜）
// 更新路径总是把新行追加在更晚的位置（同段更靠后 / 更晚的段），因此保留末次出现即保留最新状态；
// 这是重启恢复正确性的兜底不变量，覆盖崩溃在任何中间态（idx 残留、孤儿行复活等）
//
// 参数：
//   - entries: 按写入顺序排列的索引条目
//
// 返回值：
//   - []*fileIndexEntry: 去重后的条目（无重复时原样返回，避免无谓分配）
func dedupIndexEntriesByID(entries []*fileIndexEntry) []*fileIndexEntry {
	if len(entries) < 2 {
		return entries
	}
	lastPos := make(map[string]int, len(entries))
	for i, e := range entries {
		lastPos[e.ID] = i
	}
	if len(lastPos) == len(entries) {
		return entries
	}
	result := make([]*fileIndexEntry, 0, len(lastPos))
	for i, e := range entries {
		if lastPos[e.ID] == i {
			result = append(result, e)
		}
	}
	return result
}

// retryOnFileLock 重试 Windows 瞬时文件锁：文件刚写入后可能被实时扫描（Defender 等）
// 短暂锁定，立即 rename/remove 会报 "being used by another process"；
// Unix 上首次即成功，重试无副作用。最多 3 次，间隔 10ms
//
// 参数：
//   - fn: 待重试的文件操作
//
// 返回值：
//   - error: 最终仍失败的原因（重试耗尽后返回最后一次错误）
func retryOnFileLock(fn func() error) error {
	var err error
	for i := 0; i < 3; i++ {
		if err = fn(); err == nil {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return err
}

// rewriteSegmentIdxLocked 按内存索引重写某段的 idx 文件（持锁调用）
// 当前段跳过：idx 尚在写缓冲中，重写会丢缓冲数据；且 Windows 下当前段 idx 被
// O_APPEND 写句柄持有，rename 覆盖必失败。当前段残留行由恢复路径
// dedupIndexEntriesByID 按 ID 后写胜兜底
func (fs *FileStorage) rewriteSegmentIdxLocked(seg string) {
	if fs.cur != nil && seg == fs.cur.name {
		return
	}

	var lines [][]byte
	for _, e := range fs.entries {
		if e.Segment != seg {
			continue
		}
		line, err := json.Marshal(e)
		if err != nil {
			continue
		}
		lines = append(lines, line)
	}

	idxPath := filepath.Join(fs.baseDir, seg+".idx")
	tmpPath := idxPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		fs.logError("debugger 文件存储：重写索引失败: " + err.Error())
		return
	}
	w := bufio.NewWriter(f)
	for _, line := range lines {
		// 写入失败时 bufio 记录粘性错误，由下方 Flush 统一收口
		if _, err := w.Write(append(line, '\n')); err != nil {
			break
		}
	}
	if err := w.Flush(); err == nil {
		f.Close()
		// Windows 下目标文件可能被实时扫描瞬时锁定，rename 需重试
		if err := retryOnFileLock(func() error {
			return os.Rename(tmpPath, idxPath)
		}); err != nil {
			fs.logError("debugger 文件存储：替换索引文件失败: " + err.Error())
			return
		}
		return
	}
	f.Close()
	fs.logError("debugger 文件存储：写入索引临时文件失败")
}

// removeSegmentFiles 删除段的正文与索引文件
func (fs *FileStorage) removeSegmentFiles(seg string) {
	for _, suffix := range []string{".ndjson", ".idx"} {
		path := filepath.Join(fs.baseDir, seg+suffix)
		// Windows 下刚写入的文件可能被实时扫描瞬时锁定，remove 需重试
		if err := retryOnFileLock(func() error { return os.Remove(path) }); err != nil && !os.IsNotExist(err) {
			fs.logError(fmt.Sprintf("debugger 文件存储：删除段文件 %s 失败: %v", seg+suffix, err))
		}
	}
}

// ==================== 读取路径 ====================

// FindByID 根据ID查找日志条目
// 命中内存索引后按偏移量读取正文行；读取前先冲刷缓冲，保证刚保存的条目可查
//
// 参数：
//
//	id: 日志条目ID
//
// 返回值：
//
//	*LogEntry: 完整日志条目（含请求/响应正文）
//	error: 未找到或读取失败的原因
func (fs *FileStorage) FindByID(id string) (*LogEntry, error) {
	fs.mu.Lock()
	defer fs.mu.Unlock()

	pos, exists := fs.byID[id]
	if !exists {
		return nil, fmt.Errorf("未找到ID为 %s 的日志条目", id)
	}

	fs.flushLocked()
	entry, err := fs.readEntryLocked(fs.entries[pos])
	if err != nil {
		return nil, err
	}
	return entry, nil
}

// readEntryLocked 按索引行的偏移量读取完整日志条目（持锁调用）
func (fs *FileStorage) readEntryLocked(ie *fileIndexEntry) (*LogEntry, error) {
	f, err := os.Open(filepath.Join(fs.baseDir, ie.Segment+".ndjson"))
	if err != nil {
		return nil, fmt.Errorf("打开日志段文件失败: %v", err)
	}
	defer f.Close()

	buf := make([]byte, ie.Length)
	if _, err := f.ReadAt(buf, ie.Offset); err != nil && err != io.EOF {
		return nil, fmt.Errorf("读取日志正文失败: %v", err)
	}

	var entry LogEntry
	if err := json.Unmarshal(buf, &entry); err != nil {
		return nil, fmt.Errorf("解析日志正文失败: %v", err)
	}
	return &entry, nil
}

// FindAll 查找所有日志条目，支持分页和过滤
// 只读内存索引构建列表条目（不含请求/响应正文，正文仅存在于详情页），
// 全程零磁盘 I/O；索引近似按时间有序，有序时免排序直接倒序取页
//
// 参数：
//
//	page: 页码（从1开始）
//	pageSize: 每页显示数量
//	filters: 过滤条件映射，支持record_type、method、status_code、url、process_name、process_id等字段
//
// 返回值：
//
//	[]*LogEntry: 符合条件的日志条目列表（按时间倒序，不含正文）
//	int: 符合条件的总条目数
//	error: 查询失败原因
func (fs *FileStorage) FindAll(page, pageSize int, filters map[string]interface{}) ([]*LogEntry, int, error) {
	fs.mu.RLock()
	defer fs.mu.RUnlock()

	// 倒序收集匹配条目（追加序 ≈ 时间序，仅存在少量进程更新乱序）
	matched := make([]*fileIndexEntry, 0, 64)
	for i := len(fs.entries) - 1; i >= 0; i-- {
		e := fs.entries[i]
		if fs.filterIndexEntry(e, filters) {
			matched = append(matched, e)
		}
	}

	// 兜底排序：仅当出现时间乱序时才付出排序成本
	if !indexSortedDesc(matched) {
		sort.Slice(matched, func(a, b int) bool {
			return matched[a].Timestamp.After(matched[b].Timestamp)
		})
	}

	total := len(matched)
	start := (page - 1) * pageSize
	if start >= total {
		return []*LogEntry{}, total, nil
	}
	end := start + pageSize
	if end > total {
		end = total
	}

	result := make([]*LogEntry, 0, end-start)
	for _, e := range matched[start:end] {
		result = append(result, entryFromIndex(e))
	}
	return result, total, nil
}

// indexSortedDesc 检查索引条目列表是否已按时间倒序（O(n)，有序时免去排序）
func indexSortedDesc(entries []*fileIndexEntry) bool {
	for i := 1; i < len(entries); i++ {
		if entries[i].Timestamp.After(entries[i-1].Timestamp) {
			return false
		}
	}
	return true
}

// entryFromIndex 由索引元数据构建列表条目（不含正文）
// StorageSize 由保存时统计的 StorageBytes 格式化而来
func entryFromIndex(e *fileIndexEntry) *LogEntry {
	return &LogEntry{
		ID:           e.ID,
		Timestamp:    e.Timestamp,
		Method:       e.Method,
		URL:          e.URL,
		StatusCode:   e.StatusCode,
		Duration:     time.Duration(e.Duration),
		ClientIP:     e.ClientIP,
		UserAgent:    e.UserAgent,
		Host:         e.Host,
		RequestID:    e.RequestID,
		ServiceName:  e.ServiceName,
		RecordType:   e.RecordType,
		ProcessID:    e.ProcessID,
		ProcessName:  e.ProcessName,
		Status:       e.Status,
		Error:        e.Error,
		StorageBytes: e.StorageBytes,
		StorageSize:  formatStorageSize(e.StorageBytes),

		HasError:            e.HasError,
		ErrorCount:          e.ErrorCount,
		WarnCount:           e.WarnCount,
		IsStreamingResponse: e.IsStreaming,
		StreamingChunks:     e.StreamingChunks,
	}
}

// searchCandidate 搜索过程的候选行：索引条目 + 元数据字段是否已命中关键词
type searchCandidate struct {
	ie      *fileIndexEntry
	matched bool // 元数据字段已命中关键词，无需再读正文
}

// Search 搜索日志内容，支持分页和过滤
// 先按索引完成时间窗与元数据过滤，得到候选行偏移量，再流式扫描正文文件，
// 仅对候选行做完整解析与关键词匹配——避免全量读取正文
//
// 参数：
//
//	keyword: 搜索关键词（不区分 ASCII 大小写）
//	page: 页码（从1开始）
//	pageSize: 每页显示数量
//	filters: 过滤条件映射，与 FindAll 相同
//
// 返回值：
//
//	[]*LogEntry: 包含关键词且符合过滤条件的日志条目（按时间倒序）
//	int: 符合条件的总条目数
//	error: 搜索失败原因
func (fs *FileStorage) Search(keyword string, page, pageSize int, filters map[string]interface{}) ([]*LogEntry, int, error) {
	kw := strings.ToLower(keyword)

	fs.mu.Lock()
	defer fs.mu.Unlock()

	// 先冲刷，保证正文与索引一致
	fs.flushLocked()

	// 第一阶段：索引过滤（时间窗 + 元数据条件），得到候选行
	candidates := make([]*searchCandidate, 0, 64)
	for i := len(fs.entries) - 1; i >= 0; i-- {
		ie := fs.entries[i]
		if !fs.filterIndexEntry(ie, filters) {
			continue
		}
		c := &searchCandidate{ie: ie}
		// 元数据字段命中即可，无需读正文
		if indexContainsKeyword(ie, kw) {
			c.matched = true
		}
		candidates = append(candidates, c)
	}

	// 第二阶段：正文扫描，仅解析候选行
	needBody := make(map[string]map[int64]*searchCandidate) // segment -> offset -> candidate
	for _, c := range candidates {
		if c.matched {
			continue
		}
		seg := needBody[c.ie.Segment]
		if seg == nil {
			seg = make(map[int64]*searchCandidate)
			needBody[c.ie.Segment] = seg
		}
		seg[c.ie.Offset] = c
	}

	for seg, offsets := range needBody {
		if err := fs.scanSegmentForCandidates(seg, offsets, kw); err != nil {
			fs.logError(fmt.Sprintf("debugger 文件存储：扫描段 %s 失败: %v", seg, err))
		}
	}

	// 汇总匹配结果
	var matched []*LogEntry
	for _, c := range candidates {
		if !c.matched {
			continue
		}
		matched = append(matched, entryFromIndex(c.ie))
	}

	// 排序（倒序收集已近似有序，兜底校验）
	if !entriesSortedDesc(matched) {
		sort.Slice(matched, func(a, b int) bool {
			return matched[a].Timestamp.After(matched[b].Timestamp)
		})
	}

	total := len(matched)
	start := (page - 1) * pageSize
	if start >= total {
		return []*LogEntry{}, total, nil
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return matched[start:end], total, nil
}

// scanSegmentForCandidates 流式扫描段文件，对候选偏移量的行做正文关键词匹配（持锁调用）
// 匹配成功的候选行把完整条目信息回填进索引缓存与 candidate
func (fs *FileStorage) scanSegmentForCandidates(seg string, offsets map[int64]*searchCandidate, kw string) error {
	f, err := os.Open(filepath.Join(fs.baseDir, seg+".ndjson"))
	if err != nil {
		return err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), fileMaxLineBytes)

	var offset int64
	for scanner.Scan() {
		line := scanner.Bytes()
		lineLen := int64(len(line)) + 1 // 含换行
		if c, ok := offsets[offset]; ok {
			var entry LogEntry
			if err := json.Unmarshal(line, &entry); err == nil && containsKeywordOf(&entry, kw) {
				c.matched = true
				// 正文命中：把正文字节数回填索引（旧索引可能缺失该字段）
				if c.ie.StorageBytes == 0 {
					c.ie.StorageBytes = entry.StorageBytes
				}
			}
		}
		offset += lineLen
	}
	return scanner.Err()
}

// indexContainsKeyword 判断索引元数据字段是否命中关键词
func indexContainsKeyword(e *fileIndexEntry, kw string) bool {
	return containsFold(e.URL, kw) ||
		containsFold(e.Host, kw) ||
		containsFold(e.ClientIP, kw) ||
		containsFold(e.UserAgent, kw) ||
		containsFold(e.Error, kw) ||
		containsFold(e.ProcessName, kw) ||
		containsFold(e.ServiceName, kw) ||
		containsFold(e.Method, kw)
}

// containsKeywordOf 判断完整日志条目是否命中关键词（含正文与请求/响应头）
func containsKeywordOf(entry *LogEntry, kw string) bool {
	// 检查进程名称
	if containsFold(entry.ProcessName, kw) {
		return true
	}
	// 检查URL
	if containsFold(entry.URL, kw) {
		return true
	}
	// 检查请求体
	if containsFold(entry.RequestBody, kw) {
		return true
	}
	// 检查响应体
	if containsFold(entry.ResponseBody, kw) {
		return true
	}
	// 检查错误信息
	if containsFold(entry.Error, kw) {
		return true
	}
	// 检查请求头
	for _, value := range entry.RequestHeaders {
		if containsFold(value, kw) {
			return true
		}
	}
	// 检查响应头
	for _, value := range entry.ResponseHeaders {
		if containsFold(value, kw) {
			return true
		}
	}
	// 检查用户代理与域名
	if containsFold(entry.UserAgent, kw) || containsFold(entry.Host, kw) {
		return true
	}
	return false
}

// entriesSortedDesc 检查日志条目列表是否已按时间倒序
func entriesSortedDesc(entries []*LogEntry) bool {
	for i := 1; i < len(entries); i++ {
		if entries[i].Timestamp.After(entries[i-1].Timestamp) {
			return false
		}
	}
	return true
}

// filterIndexEntry 对索引条目应用过滤器（与 LogEntry 过滤口径一致）
// 参数：
//   - e: 索引条目
//   - filters: 过滤条件映射
//
// 返回值：
//   - bool: 匹配所有条件返回 true
func (fs *FileStorage) filterIndexEntry(e *fileIndexEntry, filters map[string]interface{}) bool {
	for key, value := range filters {
		switch key {
		case "record_type":
			if v, ok := value.(string); !ok || e.RecordType != v {
				return false
			}
		case "method":
			if v, ok := value.(string); !ok || e.Method != v {
				return false
			}
		case "status_code":
			var statusCodeValue int
			switch v := value.(type) {
			case int:
				statusCodeValue = v
			case string:
				if code, err := strconv.Atoi(v); err == nil {
					statusCodeValue = code
				} else {
					return false
				}
			default:
				return false
			}
			if e.StatusCode != statusCodeValue {
				return false
			}
		case "url":
			if v, ok := value.(string); !ok || !containsFold(e.URL, v) {
				return false
			}
		case "start_time":
			if v, ok := value.(time.Time); !ok || e.Timestamp.Before(v) {
				return false
			}
		case "end_time":
			if v, ok := value.(time.Time); !ok || e.Timestamp.After(v) {
				return false
			}
		case "client_ip":
			if v, ok := value.(string); !ok || (e.ClientIP != v && !containsFold(e.ClientIP, v)) {
				return false
			}
		case "host":
			if v, ok := value.(string); !ok || (e.Host != v && !containsFold(e.Host, v)) {
				return false
			}
		case "process_name":
			if v, ok := value.(string); !ok || !containsFold(e.ProcessName, v) {
				return false
			}
		case "process_id":
			if v, ok := value.(string); !ok || e.ProcessID != v {
				return false
			}
		case "process_status":
			if v, ok := value.(string); !ok || e.Status != v {
				return false
			}
		case "service_name":
			if v, ok := value.(string); !ok || e.ServiceName != v {
				return false
			}
		case "has_error":
			v, ok := value.(bool)
			if !ok {
				return false
			}
			if e.HasError != v {
				return false
			}
		case "min_duration":
			if v, ok := value.(time.Duration); !ok || e.Duration < v.Nanoseconds() {
				return false
			}
		case "max_duration":
			if v, ok := value.(time.Duration); !ok || e.Duration > v.Nanoseconds() {
				return false
			}
		case "is_streaming":
			v, ok := value.(string)
			if !ok {
				return false
			}
			if e.RecordType == "process" {
				return false
			}
			if e.IsStreaming != (strings.ToLower(v) == "true") {
				return false
			}
		case "streaming_status":
			v, ok := value.(string)
			if !ok {
				return false
			}
			if v == "active" && !e.IsStreaming {
				return false
			}
			if v == "inactive" && e.IsStreaming {
				return false
			}
		}
	}
	return true
}

// ==================== 清理与统计 ====================

// Cleanup 清理过期日志
// 过期条目从索引移除；整段无引用的段文件直接删除，部分过期的段重写 idx
//
// 参数：
//
//	before: 清理该时间点之前的日志
//
// 返回值：
//
//	error: 清理失败原因
func (fs *FileStorage) Cleanup(before time.Time) error {
	// 与 DatabaseStorage 同口径：非法时间点会让「timestamp < before」命中全部条目
	if !isCleanupBoundaryValid(before) {
		return fmt.Errorf("非法的清理时间点 %v：before 必须早于当前时间", before)
	}

	fs.mu.Lock()
	defer fs.mu.Unlock()

	fs.flushLocked()

	drop := make([]*fileIndexEntry, 0, 16)
	for _, e := range fs.entries {
		if e.Timestamp.Before(before) {
			drop = append(drop, e)
		}
	}
	fs.removeEntriesLocked(drop)

	// 顺带执行一次磁盘预算兜底
	fs.enforceDiskBudgetLocked()
	return nil
}

// GetStats 获取存储统计信息
// 统计在 Save 路径增量维护，直接读内存索引聚合，零磁盘 I/O
func (fs *FileStorage) GetStats() (map[string]interface{}, error) {
	fs.mu.RLock()
	defer fs.mu.RUnlock()

	var usedBytes int64
	for _, e := range fs.entries {
		usedBytes += e.StorageBytes
	}

	count := len(fs.entries)
	stats := map[string]interface{}{
		"total_requests": count,
		"max_size":       fs.maxSize,
		"storage_type":   "file",
		"storage_path":   fs.baseDir,
		"storage_size":   formatStorageSize(usedBytes),
		"segment_count":  len(fs.refs),
	}

	if count > 0 {
		avgDuration := fs.totalDuration / time.Duration(count)
		stats["avg_duration_ms"] = float64(avgDuration.Nanoseconds()) / 1000000.0
		stats["error_rate"] = float64(fs.errCount) / float64(count)
		stats["error_rate_percent"] = float64(fs.errCount) / float64(count) * 100
		stats["error_count"] = fs.errCount
	}

	stats["streaming_request_count"] = fs.streamingCount
	if count > 0 {
		stats["streaming_request_rate"] = float64(fs.streamingCount) / float64(count)
	}
	stats["total_streaming_chunks"] = fs.streamingChunks
	if fs.streamingCount > 0 {
		stats["avg_streaming_chunks"] = float64(fs.streamingChunks) / float64(fs.streamingCount)
		stats["max_streaming_chunks"] = fs.maxChunkCount
	} else {
		stats["avg_streaming_chunks"] = 0
		stats["max_streaming_chunks"] = 0
	}

	return stats, nil
}

// addStatsLocked 累加索引条目的增量统计（持锁调用）
func (fs *FileStorage) addStatsLocked(e *fileIndexEntry) {
	if e.Error != "" {
		fs.errCount++
	}
	fs.totalDuration += time.Duration(e.Duration)
	if e.IsStreaming {
		fs.streamingCount++
		fs.streamingChunks += int64(e.StreamingChunks)
		if e.StreamingChunks > fs.maxChunkCount {
			fs.maxChunkCount = e.StreamingChunks
		}
	}
}

// removeStatsLocked 扣减索引条目的增量统计（持锁调用）
func (fs *FileStorage) removeStatsLocked(e *fileIndexEntry) {
	if e.Error != "" {
		fs.errCount--
	}
	fs.totalDuration -= time.Duration(e.Duration)
	if e.IsStreaming {
		fs.streamingCount--
		fs.streamingChunks -= int64(e.StreamingChunks)
	}
}

// GetMethods 获取HTTP方法统计（内存索引聚合，零磁盘 I/O）
func (fs *FileStorage) GetMethods() (map[string]int, error) {
	fs.mu.RLock()
	defer fs.mu.RUnlock()

	methods := make(map[string]int)
	for _, e := range fs.entries {
		methods[e.Method]++
	}
	return methods, nil
}

// GetStatusCodes 获取状态码统计（内存索引聚合，零磁盘 I/O）
func (fs *FileStorage) GetStatusCodes() (map[int]int, error) {
	fs.mu.RLock()
	defer fs.mu.RUnlock()

	statusCodes := make(map[int]int)
	for _, e := range fs.entries {
		statusCodes[e.StatusCode]++
	}
	return statusCodes, nil
}

// GetServices 获取服务标识统计（含空标识的条目计数，调用方可自行过滤空值）
func (fs *FileStorage) GetServices() (map[string]int, error) {
	fs.mu.RLock()
	defer fs.mu.RUnlock()

	services := make(map[string]int)
	for _, e := range fs.entries {
		services[e.ServiceName]++
	}
	return services, nil
}

// ==================== 启动恢复与旧格式迁移 ====================

// migrateLegacyFiles 旧格式（一条日志一个 .json 文件）一次性迁入 _legacy 并导入索引
// 参数：无
// 返回值：
//   - error: 迁移过程中的致命错误
//
// 异常：单个文件解析失败不中断迁移，原样移入 _legacy
func (fs *FileStorage) migrateLegacyFiles() error {
	entries, err := os.ReadDir(fs.baseDir)
	if err != nil {
		return fmt.Errorf("读取存储目录失败: %v", err)
	}

	var legacy []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			legacy = append(legacy, e.Name())
		}
	}
	if len(legacy) == 0 {
		return nil
	}

	legacyDir := filepath.Join(fs.baseDir, "_legacy")
	if err := os.MkdirAll(legacyDir, 0755); err != nil {
		return fmt.Errorf("创建 _legacy 目录失败: %v", err)
	}

	moved := 0
	for _, name := range legacy {
		src := filepath.Join(fs.baseDir, name)
		data, err := os.ReadFile(src)
		if err == nil {
			var entry LogEntry
			if err := json.Unmarshal(data, &entry); err == nil {
				// 导入成功：走统一保存路径落到新格式
				if err := fs.Save(&entry); err != nil {
					fs.logError(fmt.Sprintf("debugger 文件存储：迁移旧日志 %s 失败: %v", name, err))
				}
			}
		}
		// 原文件移入 _legacy（不删除，保证可回溯）
		dst := filepath.Join(legacyDir, name)
		if _, err := os.Stat(dst); err == nil {
			dst = filepath.Join(legacyDir, fmt.Sprintf("%d_%s", time.Now().UnixNano(), name))
		}
		if err := os.Rename(src, dst); err != nil {
			fs.logError(fmt.Sprintf("debugger 文件存储：移动旧日志 %s 失败: %v", name, err))
			continue
		}
		moved++
	}

	fs.logError(fmt.Sprintf("debugger 文件存储：已迁移 %d 个旧格式日志文件到 _legacy（导入新格式索引）", moved))
	return nil
}

// recoverSegments 从 .idx 文件重建内存索引，并补录正文中的孤儿行（持锁外调用）
// 参数：无
// 返回值：
//   - error: 恢复过程中的致命错误
//
// 异常：单个段恢复失败记录日志并继续
func (fs *FileStorage) recoverSegments() error {
	entries, err := os.ReadDir(fs.baseDir)
	if err != nil {
		return fmt.Errorf("读取存储目录失败: %v", err)
	}

	segNames := make(map[string]bool)
	var orphanData []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		switch {
		case strings.HasSuffix(name, ".idx"):
			segNames[strings.TrimSuffix(name, ".idx")] = true
		case strings.HasSuffix(name, ".ndjson"):
			orphanData = append(orphanData, strings.TrimSuffix(name, ".ndjson"))
		}
	}
	// 正文存在但索引缺失的段：整段重建索引
	for _, name := range orphanData {
		if !segNames[name] {
			segNames[name] = true
		}
	}

	names := make([]string, 0, len(segNames))
	for name := range segNames {
		names = append(names, name)
	}
	sort.Strings(names)

	// 统计与映射先复位再统一重建：迁移（Save）与恢复（idx/孤儿行）的条目在此统一入账，
	// 避免 Save 阶段已累计的统计被重复累加
	fs.byID = make(map[string]int)
	fs.refs = make(map[string]int)
	fs.errCount = 0
	fs.totalDuration = 0
	fs.streamingCount = 0
	fs.streamingChunks = 0
	fs.maxChunkCount = 0

	// 记录各段恢复出的条目数：跨段去重后据此回收残留行
	recoveredBySeg := make(map[string]int, len(names))
	for _, name := range names {
		// 本次实例写入的段已在内存索引中，跳过恢复避免重复导入
		if fs.sessionSegments[name] {
			continue
		}
		before := len(fs.entries)
		if err := fs.recoverSegment(name); err != nil {
			fs.logError(fmt.Sprintf("debugger 文件存储：恢复段 %s 失败: %v", name, err))
			continue
		}
		recoveredBySeg[name] = len(fs.entries) - before
	}

	// 跨段按 ID 去重：更新路径跨段追加后旧段可能残留旧行（含孤儿补录复活），
	// 段名升序处理 = 时间升序，保留最后出现的行即「后写胜」——
	// 这是重启正确性的兜底不变量，即使 idx 重写未发生（崩溃中间态）数据也必然一致
	fs.entries = dedupIndexEntriesByID(fs.entries)

	// 恢复后按时间排序，保证索引近似有序
	sort.SliceStable(fs.entries, func(a, b int) bool {
		return fs.entries[a].Timestamp.Before(fs.entries[b].Timestamp)
	})
	for i, e := range fs.entries {
		fs.byID[e.ID] = i
		fs.refs[e.Segment]++
		fs.addStatsLocked(e)
	}

	// 磁盘卫生：被跨段去重剔除的行若残留在 idx 中，重写剔除；整段无引用则删除文件
	// （不在恢复时清理的话，残留行会随每次重启反复导入再剔除）
	for seg, n := range recoveredBySeg {
		kept := fs.refs[seg]
		if kept >= n {
			continue
		}
		if kept == 0 {
			delete(fs.refs, seg)
			fs.removeSegmentFiles(seg)
			continue
		}
		fs.rewriteSegmentIdxLocked(seg)
	}

	return nil
}

// recoverSegment 恢复单个段：解析 idx 行，校验正文覆盖范围，补录孤儿行并重写规范 idx
// 参数：
//   - seg: 段名（不含扩展名）
//
// 返回值：
//   - error: 段文件缺失或读取失败
func (fs *FileStorage) recoverSegment(seg string) error {
	indexPath := filepath.Join(fs.baseDir, seg+".idx")
	dataPath := filepath.Join(fs.baseDir, seg+".ndjson")

	dataInfo, err := os.Stat(dataPath)
	if err != nil {
		// 正文缺失，索引无意义：删除残留索引
		os.Remove(indexPath)
		return nil //nolint:nilerr // 正文缺失属正常场景（从未写入或整段已被清理），该段无数据可恢复，不算恢复失败
	}

	// 读取索引行
	valid := make([]*fileIndexEntry, 0, 64)
	if data, err := os.ReadFile(indexPath); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var ie fileIndexEntry
			if err := json.Unmarshal([]byte(line), &ie); err != nil {
				continue
			}
			// 正文被截断的索引行视为损坏（强杀时部分写入）
			if ie.Offset+int64(ie.Length) <= dataInfo.Size() {
				ie.Segment = seg
				valid = append(valid, &ie)
			}
		}
	}

	// 孤儿行补录：正文中有而索引缺失的尾部行（强杀发生在成对写入之间）
	covered := int64(0)
	if len(valid) > 0 {
		last := valid[len(valid)-1]
		covered = last.Offset + int64(last.Length)
	}
	if orphans, err := fs.readOrphanLines(dataPath, covered, dataInfo.Size()); err == nil && len(orphans) > 0 {
		for _, entry := range orphans {
			offset := covered
			line, err := json.Marshal(entry)
			if err != nil {
				continue
			}
			ie := &fileIndexEntry{
				ID: entry.ID, Timestamp: entry.Timestamp, Segment: seg,
				Offset: offset, Length: int32(len(line)),
				RecordType: entry.RecordType, Method: entry.Method, URL: entry.URL,
				Host: entry.Host, ClientIP: entry.ClientIP, UserAgent: entry.UserAgent,
				RequestID: entry.RequestID, ServiceName: entry.ServiceName,
				ProcessID: entry.ProcessID, ProcessName: entry.ProcessName,
				Status: entry.Status, Error: entry.Error,
				StatusCode: entry.StatusCode, Duration: entry.Duration.Nanoseconds(),
				StorageBytes: entry.StorageBytes,
				HasError:     entry.ComputeHasError(),
				IsStreaming:  entry.IsStreamingResponse,
			}
			valid = append(valid, ie)
			covered += int64(len(line)) + 1
		}
	}

	// 段内按 ID 去重：更新路径同段追加会产生同 ID 多行（当前段 idx 无法即时重写），
	// 保留末行即最新状态
	valid = dedupIndexEntriesByID(valid)

	// 全部为空：删除残留文件
	if len(valid) == 0 {
		os.Remove(indexPath)
		return nil
	}

	// 重写规范 idx（覆盖孤儿行信息）
	if err := fs.writeIdxFile(indexPath, valid); err != nil {
		return err
	}

	fs.entries = append(fs.entries, valid...)
	return nil
}

// readOrphanLines 读取正文文件 [start, end) 范围内的完整 JSON 行并解析
func (fs *FileStorage) readOrphanLines(dataPath string, start, end int64) ([]*LogEntry, error) {
	if start >= end {
		return nil, nil
	}
	f, err := os.Open(dataPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	reader := io.LimitReader(f, end-start)

	var result []*LogEntry
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), fileMaxLineBytes)
	for scanner.Scan() {
		var entry LogEntry
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil || entry.ID == "" {
			continue
		}
		result = append(result, &entry)
	}
	return result, scanner.Err()
}

// writeIdxFile 把索引条目写入 idx 文件（临时文件 + 原子替换）
func (fs *FileStorage) writeIdxFile(path string, entries []*fileIndexEntry) error {
	tmpPath := path + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	for _, e := range entries {
		line, err := json.Marshal(e)
		if err != nil {
			continue
		}
		// 写入失败时 bufio 记录粘性错误，由下方 Flush 统一返回
		if _, err := w.Write(append(line, '\n')); err != nil {
			break
		}
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	f.Close()
	return os.Rename(tmpPath, path)
}

// ==================== 导出导入 ====================

// ExportAll 导出所有日志到单个 JSON 数组文件（流式写出，不整批驻留内存）
// 参数：
//   - outputPath: 输出文件路径
//
// 返回值：
//   - error: 导出失败原因
func (fs *FileStorage) ExportAll(outputPath string) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.flushLocked()

	outputFile, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("创建导出文件失败: %v", err)
	}
	defer outputFile.Close()

	if _, err := outputFile.WriteString("[\n"); err != nil {
		return fmt.Errorf("写入文件失败: %v", err)
	}

	written := 0
	for _, ie := range fs.entries {
		entry, err := fs.readEntryLocked(ie)
		if err != nil {
			continue // 跳过读取失败的条目
		}
		data, err := json.Marshal(entry)
		if err != nil {
			continue
		}
		if written > 0 {
			if _, err := outputFile.WriteString(",\n"); err != nil {
				return fmt.Errorf("写入文件失败: %v", err)
			}
		}
		if _, err := outputFile.Write(data); err != nil {
			return fmt.Errorf("写入文件失败: %v", err)
		}
		written++
	}

	if _, err := outputFile.WriteString("\n]"); err != nil {
		return fmt.Errorf("写入文件失败: %v", err)
	}
	return nil
}

// ImportFromFile 从 JSON 数组文件导入日志
// 参数：
//   - filePath: 导入文件路径
//
// 返回值：
//   - error: 导入失败原因
func (fs *FileStorage) ImportFromFile(filePath string) error {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return fmt.Errorf("读取导入文件失败: %v", err)
	}

	var entries []LogEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return fmt.Errorf("解析导入文件失败: %v", err)
	}

	for i := range entries {
		if err := fs.Save(&entries[i]); err != nil {
			return fmt.Errorf("保存导入条目失败: %v", err)
		}
	}
	return nil
}

// Close 关闭文件存储器：冲刷缓冲并关闭当前段文件
func (fs *FileStorage) Close() error {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.flushLocked()
	if fs.cur != nil {
		fs.cur.data.Close()
		fs.cur.idx.Close()
		fs.cur = nil
	}
	return nil
}
