package debugger

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MemoryStorage 内存存储器实现
// 将调试日志保存在内存中，适合开发环境使用
//
// 存储结构为动态扩容的环形缓冲区：
//   - maxSize > 0：容量上限为 maxSize，写满后按时间覆盖最旧条目（FIFO）；
//   - maxSize == 0：不限制条数，缓冲区按需倍增，仅在 Cleanup 或内存预算超限时淘汰；
//   - memoryBudget > 0：占用字节数超过预算时淘汰最旧条目（与 maxSize 条数上限取并集）。
//
// 统计口径（总数、字节量、错误数、耗时、流式指标）在 Save 路径增量维护，
// GetStats 为 O(1)，不再每次遍历全部条目做 json.Marshal
type MemoryStorage struct {
	buf          []*LogEntry    // 环形缓冲区（动态扩容）
	index        map[string]int // ID到缓冲区下标的映射
	mutex        sync.RWMutex   // 读写锁
	maxSize      int            // 最大存储条目数（0表示无限制）
	head         int            // 最旧条目在缓冲区中的位置
	count        int            // 当前存储的条目数量
	memoryBudget int64          // 内存预算（字节），0表示无限制
	sorted       bool           // 缓冲区是否按时间升序（保存乱序时置 false，查询时物理重排自愈）

	// 增量统计：Save 路径维护，GetStats 直接读取
	usedBytes       int64
	errCount        int64
	totalDuration   time.Duration
	streamingCount  int64
	streamingChunks int64
	maxChunkCount   int
}

// NewMemoryStorage 创建新的内存存储器
// maxSize: 最大存储条目数（0表示无限制，按需扩容）
func NewMemoryStorage(maxSize ...int) (*MemoryStorage, error) {
	size := 0
	if len(maxSize) > 0 && maxSize[0] > 0 {
		size = maxSize[0]
	}

	initialCap := size
	if initialCap == 0 {
		initialCap = 64 // 无限制模式从 64 条起按倍扩容
	}

	return &MemoryStorage{
		buf:     make([]*LogEntry, initialCap),
		index:   make(map[string]int),
		maxSize: size,
		head:    0,
		count:   0,
		sorted:  true,
	}, nil
}

// SetMemoryBudget 设置内存预算（字节）
// 占用超过预算时按时间淘汰最旧条目；0 表示无限制（默认）
//
// 参数：
//   - budget: 预算字节数，<=0 视为无限制
//
// 返回值：
//   - *MemoryStorage: 支持链式调用
//
// 异常：不触发 panic
// 使用示例：
//
//	store, _ := NewMemoryStorage(0)
//	store.SetMemoryBudget(64 * 1024 * 1024) // 最多占用约64MB
func (ms *MemoryStorage) SetMemoryBudget(budget int64) *MemoryStorage {
	if budget < 0 {
		budget = 0
	}
	ms.mutex.Lock()
	ms.memoryBudget = budget
	ms.mutex.Unlock()
	return ms
}

// addStatsLocked 累加条目的增量统计（持锁调用）
func (ms *MemoryStorage) addStatsLocked(entry *LogEntry) {
	ms.usedBytes += entry.StorageBytes
	if entry.Error != "" {
		ms.errCount++
	}
	ms.totalDuration += entry.Duration
	if entry.IsStreamingResponse {
		ms.streamingCount++
		ms.streamingChunks += int64(entry.StreamingChunks)
		if entry.StreamingChunks > ms.maxChunkCount {
			ms.maxChunkCount = entry.StreamingChunks
		}
	}
}

// removeStatsLocked 扣减条目的增量统计（持锁调用，用于替换/淘汰）
func (ms *MemoryStorage) removeStatsLocked(entry *LogEntry) {
	ms.usedBytes -= entry.StorageBytes
	if entry.Error != "" {
		ms.errCount--
	}
	ms.totalDuration -= entry.Duration
	if entry.IsStreamingResponse {
		ms.streamingCount--
		ms.streamingChunks -= int64(entry.StreamingChunks)
	}
}

// growLocked 缓冲区写满且未达条数上限时倍增容量（持锁调用）。
// 按时间顺序把环形内容平铺到新缓冲区头部，并重建 ID 下标映射
func (ms *MemoryStorage) growLocked() {
	newCap := len(ms.buf) * 2
	if newCap == 0 {
		newCap = 64
	}
	if ms.maxSize > 0 && newCap > ms.maxSize {
		newCap = ms.maxSize
	}

	newBuf := make([]*LogEntry, newCap)
	for k := 0; k < ms.count; k++ {
		newBuf[k] = ms.buf[(ms.head+k)%len(ms.buf)]
	}
	ms.buf = newBuf
	ms.head = 0
	for k := 0; k < ms.count; k++ {
		ms.index[ms.buf[k].ID] = k
	}
}

// evictOldestLocked 淘汰最旧条目（持锁调用），由内存预算超限触发
func (ms *MemoryStorage) evictOldestLocked() {
	if ms.count == 0 {
		return
	}
	pos := ms.head
	old := ms.buf[pos]
	if old != nil {
		delete(ms.index, old.ID)
		ms.removeStatsLocked(old)
	}
	ms.buf[pos] = nil
	ms.head = (ms.head + 1) % len(ms.buf)
	ms.count--
}

// newestLocked 返回最新的条目（持锁调用），缓冲区为空时返回 nil
func (ms *MemoryStorage) newestLocked() *LogEntry {
	if ms.count == 0 || len(ms.buf) == 0 {
		return nil
	}
	return ms.buf[(ms.head+ms.count-1)%len(ms.buf)]
}

// trackOrderLocked 维护缓冲区有序性标记（持锁调用）
// prevNewest 为插入前缓冲区最新条目；新条目时间早于它即视为乱序
func (ms *MemoryStorage) trackOrderLocked(prevNewest, entry *LogEntry) {
	if prevNewest != nil && prevNewest.ID != entry.ID && entry.Timestamp.Before(prevNewest.Timestamp) {
		ms.sorted = false
	}
}

// ensureSortedLocked 保证缓冲区按时间升序排列（持锁调用）
// 有序时直接返回（零成本）；乱序时物理重排：收集全部条目升序排序后
// 依次写回环形位置（head 起 oldest→newest），重建 ID 下标并复位有序标记
func (ms *MemoryStorage) ensureSortedLocked() {
	if ms.sorted || ms.count <= 1 {
		ms.sorted = true
		return
	}

	entries := make([]*LogEntry, 0, ms.count)
	ms.eachReverseLocked(func(entry *LogEntry) bool {
		entries = append(entries, entry) // 倒序收集 = 近似降序
		return true
	})
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Timestamp.Before(entries[j].Timestamp)
	})

	for k, entry := range entries {
		pos := (ms.head + k) % len(ms.buf)
		ms.buf[pos] = entry
		ms.index[entry.ID] = pos
	}
	ms.sorted = true
}

// Save 保存日志条目到内存
// 条目ID已存在时原位更新（进程记录的动态更新），否则按环形缓冲区插入；
// 达到 maxSize 后覆盖最旧条目（FIFO），达到内存预算后同样淘汰最旧条目。
// 增量统计与 ID 下标映射随插入/替换同步维护，时间复杂度 O(1)（扩容均摊）
//
// 参数：
//
//	entry: 要保存的日志条目，包含HTTP记录或进程记录的完整信息
//
// 返回值：
//
//	error: 如果保存过程中发生错误返回错误信息，否则返回nil
func (ms *MemoryStorage) Save(entry *LogEntry) error {
	ms.mutex.Lock()
	defer ms.mutex.Unlock()

	if entry.StorageBytes == 0 {
		entry.StorageBytes = entry.storageBytes()
	}

	// 记录插入前的有序性：新条目时间早于当前最新条目即视为乱序
	prevNewest := ms.newestLocked()
	ms.trackOrderLocked(prevNewest, entry)

	// 已存在相同ID的条目：原位更新并同步增量统计
	if idx, exists := ms.index[entry.ID]; exists {
		if old := ms.buf[idx]; old != nil {
			ms.removeStatsLocked(old)
		}
		ms.buf[idx] = entry
		ms.addStatsLocked(entry)
		// 原位替换的条目可能变大而超预算，与其他写入路径同口径兜底
		ms.enforceMemoryBudgetLocked()
		return nil
	}

	// 条数上限已满：覆盖 head 位置的最旧条目
	if ms.maxSize > 0 && ms.count >= ms.maxSize {
		if old := ms.buf[ms.head]; old != nil {
			delete(ms.index, old.ID)
			ms.removeStatsLocked(old)
		}
		ms.buf[ms.head] = entry
		ms.index[entry.ID] = ms.head
		ms.head = (ms.head + 1) % len(ms.buf)
		ms.addStatsLocked(entry)

		// 内存预算兜底（大条目可能在远小于条数上限时就超预算）
		ms.enforceMemoryBudgetLocked()
		return nil
	}

	// 容量维度写满：先扩容再插入
	if ms.count == len(ms.buf) {
		ms.growLocked()
	}
	pos := (ms.head + ms.count) % len(ms.buf)
	ms.buf[pos] = entry
	ms.index[entry.ID] = pos
	ms.count++
	ms.addStatsLocked(entry)

	ms.enforceMemoryBudgetLocked()
	return nil
}

// enforceMemoryBudgetLocked 内存预算超限时按时间淘汰最旧条目（持锁调用）
func (ms *MemoryStorage) enforceMemoryBudgetLocked() {
	if ms.memoryBudget <= 0 {
		return
	}
	for ms.usedBytes > ms.memoryBudget && ms.count > 0 {
		ms.evictOldestLocked()
	}
}

// eachReverseLocked 按时间倒序遍历缓冲区（持锁调用）。
// 环形缓冲区按插入顺序即时间顺序排列，倒序读取无需拷贝与排序
// 参数：
//   - fn: 回调，返回 false 时提前终止遍历
func (ms *MemoryStorage) eachReverseLocked(fn func(entry *LogEntry) bool) {
	n := len(ms.buf)
	if n == 0 || ms.count == 0 {
		return
	}
	for k := 0; k < ms.count; k++ {
		pos := ((ms.head+ms.count-1-k)%n + n) % n
		entry := ms.buf[pos]
		if entry == nil {
			continue
		}
		if !fn(entry) {
			return
		}
	}
}

// FindByID 根据ID查找日志条目
func (ms *MemoryStorage) FindByID(id string) (*LogEntry, error) {
	ms.mutex.RLock()
	defer ms.mutex.RUnlock()

	if idx, exists := ms.index[id]; exists {
		return ms.buf[idx], nil
	}

	return nil, fmt.Errorf("未找到ID为 %s 的日志条目", id)
}

// FindAll 查找所有日志条目，支持分页和过滤
// 环形缓冲区按时间升序维护（保存乱序时在查询路径物理重排自愈），
// 直接倒序扫描并即时过滤，凑够一页即停；全程无拷贝、无排序
//
// 参数：
//
//	page: 页码（从1开始）
//	pageSize: 每页显示数量
//	filters: 过滤条件映射，支持record_type、method、status_code、url、process_name、process_id等字段
//
// 返回值：
//
//	[]*LogEntry: 符合条件的日志条目列表（按时间倒序排列）
//	int: 符合条件的总条目数
//	error: 如果查询过程中发生错误返回错误信息，否则返回nil
func (ms *MemoryStorage) FindAll(page, pageSize int, filters map[string]interface{}) ([]*LogEntry, int, error) {
	// 写锁：乱序时需要物理重排缓冲区
	ms.mutex.Lock()
	defer ms.mutex.Unlock()
	ms.ensureSortedLocked()

	// 倒序扫描：先统计总数（指针级遍历），再收集当前页
	total := 0
	var result []*LogEntry
	start := (page - 1) * pageSize
	end := start + pageSize

	ms.eachReverseLocked(func(entry *LogEntry) bool {
		if !ms.filterEntry(entry, filters) {
			return true
		}
		if total >= start && total < end {
			result = append(result, entry)
		}
		total++
		return true
	})

	return result, total, nil
}

// Search 搜索日志内容，支持分页和过滤
// 与 FindAll 同样走倒序扫描，关键词只做一次小写归一化，
// 正文匹配全程不分配内存（ASCII 大小写折叠，多字节字符逐字节比较）
//
// 参数：
//
//	keyword: 搜索关键词，支持在进程名称、URL、请求体、响应体、错误信息等字段中搜索
//	page: 页码（从1开始）
//	pageSize: 每页显示数量
//	filters: 过滤条件映射，支持record_type、method、status_code、url、process_name、process_id等字段
//
// 返回值：
//
//	[]*LogEntry: 包含关键词且符合过滤条件的日志条目列表（按时间倒序排列）
//	int: 包含关键词且符合过滤条件的总条目数
//	error: 如果搜索过程中发生错误返回错误信息，否则返回nil
//
// 搜索范围:
//   - 进程名称（process_name）、URL路径（url）、请求体（request_body）
//   - 响应体（response_body）、错误信息（error）、用户代理、域名
//   - 请求头（request_headers）与响应头（response_headers）的所有值
func (ms *MemoryStorage) Search(keyword string, page, pageSize int, filters map[string]interface{}) ([]*LogEntry, int, error) {
	kw := strings.ToLower(keyword)

	// 写锁：乱序时需要物理重排缓冲区
	ms.mutex.Lock()
	defer ms.mutex.Unlock()
	ms.ensureSortedLocked()

	total := 0
	var result []*LogEntry
	start := (page - 1) * pageSize
	end := start + pageSize

	ms.eachReverseLocked(func(entry *LogEntry) bool {
		if !ms.containsKeyword(entry, kw) || !ms.filterEntry(entry, filters) {
			return true
		}
		if total >= start && total < end {
			result = append(result, entry)
		}
		total++
		return true
	})

	return result, total, nil
}

// Cleanup 清理过期日志
// 清理后把保留条目紧凑排列到缓冲区头部并重建下标，统计按保留条目重算
func (ms *MemoryStorage) Cleanup(before time.Time) error {
	// 与 DatabaseStorage 同口径：非法时间点会让「timestamp < before」命中全部条目
	if !isCleanupBoundaryValid(before) {
		return fmt.Errorf("非法的清理时间点 %v：before 必须早于当前时间", before)
	}

	ms.mutex.Lock()
	defer ms.mutex.Unlock()

	// 保留未过期条目，紧凑排列；其余槽位清空
	kept := make([]*LogEntry, 0, ms.count)
	for i := 0; i < len(ms.buf); i++ {
		entry := ms.buf[i]
		if entry == nil {
			continue
		}
		if entry.Timestamp.Before(before) {
			ms.buf[i] = nil
			continue
		}
		kept = append(kept, entry)
	}

	// 重置缓冲区与下标：保留条目平铺到 [0, len(kept))，head 归零
	ms.buf = make([]*LogEntry, max(len(kept), len(ms.buf)))
	ms.index = make(map[string]int, len(kept))
	for i, entry := range kept {
		ms.buf[i] = entry
		ms.index[entry.ID] = i
	}
	ms.head = 0
	ms.count = len(kept)

	// 有序性随保留条目的相对顺序重算（原缓冲区升序则保留后仍升序）
	ms.sorted = true
	var prevTs time.Time
	for _, entry := range kept {
		if entry.Timestamp.Before(prevTs) {
			ms.sorted = false
			break
		}
		prevTs = entry.Timestamp
	}

	// 统计按保留条目重算（清理是低频操作，全量重算成本可接受）
	ms.usedBytes = 0
	ms.errCount = 0
	ms.totalDuration = 0
	ms.streamingCount = 0
	ms.streamingChunks = 0
	ms.maxChunkCount = 0
	for _, entry := range kept {
		if entry.StorageBytes == 0 {
			entry.StorageBytes = entry.storageBytes()
		}
		ms.addStatsLocked(entry)
	}

	return nil
}

// filterEntry 应用过滤器
// 根据过滤条件检查日志条目是否匹配，支持HTTP记录和进程记录的多种过滤条件
// 该方法用于内存存储的查询过滤，确保只有符合条件的记录被返回
//
// 参数:
//
//	entry: 要检查的日志条目
//	filters: 过滤条件映射，键为字段名，值为过滤值
//
// 返回值:
//
//	bool: 如果条目匹配所有过滤条件返回true，否则返回false
//
// 支持的过滤条件:
//   - record_type: 记录类型精确匹配（http/process）
//   - method: HTTP方法精确匹配（GET/POST/PUT/DELETE等）
//   - status_code: HTTP状态码精确匹配（200/404/500等）
//   - url: URL路径包含匹配（支持模糊匹配）
//   - start_time: 开始时间过滤（大于等于指定时间）
//   - end_time: 结束时间过滤（小于等于指定时间）
//   - client_ip: 客户端IP地址包含匹配（支持模糊匹配）
//   - host: 域名包含匹配（支持模糊匹配）
//   - process_name: 进程名称包含匹配（支持模糊匹配）
//   - process_id: 进程ID精确匹配
//   - process_status: 进程状态精确匹配（running/completed/failed/error）
//   - service_name: 服务标识精确匹配（与数据库存储保持一致）
//   - has_error: 错误状态过滤（true表示有错误，含error级日志/error字段非空/状态码>=500；false表示无错误）
//   - min_duration: 最小持续时间过滤（大于等于指定时长）
//   - max_duration: 最大持续时间过滤（小于等于指定时长）
//   - is_streaming: 流式请求过滤（true/false 字符串）
//   - streaming_status: 流式状态过滤（active/inactive 字符串）
func (ms *MemoryStorage) filterEntry(entry *LogEntry, filters map[string]interface{}) bool {
	for key, value := range filters {
		switch key {
		case "record_type":
			if entry.RecordType != value {
				return false
			}
		case "method":
			if entry.Method != value {
				return false
			}
		case "status_code":
			// 处理状态码类型转换，支持字符串和整数类型的比较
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
			if entry.StatusCode != statusCodeValue {
				return false
			}
		case "url":
			if v, ok := value.(string); !ok || !strings.Contains(entry.URL, v) {
				return false
			}
		case "start_time":
			if v, ok := value.(time.Time); !ok || entry.Timestamp.Before(v) {
				return false
			}
		case "end_time":
			if v, ok := value.(time.Time); !ok || entry.Timestamp.After(v) {
				return false
			}
		case "client_ip":
			if v, ok := value.(string); !ok || (entry.ClientIP != v && !strings.Contains(entry.ClientIP, v) && !strings.HasPrefix(entry.ClientIP, v)) {
				return false
			}
		case "host":
			if v, ok := value.(string); !ok || (entry.Host != v && !strings.Contains(entry.Host, v) && !strings.HasPrefix(entry.Host, v)) {
				return false
			}
		case "process_name":
			if v, ok := value.(string); !ok || !strings.Contains(entry.ProcessName, v) {
				return false
			}
		case "process_id":
			if v, ok := value.(string); !ok || entry.ProcessID != v {
				return false
			}
		case "process_status":
			if v, ok := value.(string); !ok || entry.Status != v {
				return false
			}
		case "service_name":
			// 服务标识过滤：精确匹配，与数据库存储保持一致
			if v, ok := value.(string); !ok || entry.ServiceName != v {
				return false
			}
		case "has_error":
			v, ok := value.(bool)
			if !ok {
				return false
			}
			// 基于派生严重度实时判断，兼容尚未统计的历史数据
			if entry.ComputeHasError() != v {
				return false
			}
		case "min_duration":
			if v, ok := value.(time.Duration); !ok || entry.Duration < v {
				return false
			}
		case "max_duration":
			if v, ok := value.(time.Duration); !ok || entry.Duration > v {
				return false
			}
		case "is_streaming":
			// 流式请求过滤：true/false 字符串转换为布尔值
			// 该字段仅针对 HTTP 记录，进程记录不应被流式状态匹配
			v, ok := value.(string)
			if !ok {
				return false
			}
			if entry.RecordType == "process" {
				return false
			}
			filterIsStreaming := strings.ToLower(v) == "true"
			if entry.IsStreamingResponse != filterIsStreaming {
				return false
			}
		case "streaming_status":
			// 流式状态过滤：active/inactive 字符串匹配
			v, ok := value.(string)
			if !ok {
				return false
			}
			if v == "active" && !entry.IsStreamingResponse {
				return false
			}
			if v == "inactive" && entry.IsStreamingResponse {
				return false
			}
		}
	}

	return true
}

// containsKeyword 检查日志条目是否包含关键词
// keyword 应为调用方小写归一化后的值；匹配采用 ASCII 大小写折叠，
// 全程不分配内存（此前实现会对每个字段做 ToLower 拷贝，1MB 正文即 1MB 分配）
func (ms *MemoryStorage) containsKeyword(entry *LogEntry, keyword string) bool {
	// 检查进程名称
	if containsFold(entry.ProcessName, keyword) {
		return true
	}

	// 检查URL
	if containsFold(entry.URL, keyword) {
		return true
	}

	// 检查请求体
	if containsFold(entry.RequestBody, keyword) {
		return true
	}

	// 检查响应体
	if containsFold(entry.ResponseBody, keyword) {
		return true
	}

	// 检查错误信息
	if containsFold(entry.Error, keyword) {
		return true
	}

	// 检查请求头
	for _, value := range entry.RequestHeaders {
		if containsFold(value, keyword) {
			return true
		}
	}

	// 检查响应头
	for _, value := range entry.ResponseHeaders {
		if containsFold(value, keyword) {
			return true
		}
	}

	// 检查用户代理
	if containsFold(entry.UserAgent, keyword) {
		return true
	}

	// 检查域名（与文件/数据库存储保持一致）
	if containsFold(entry.Host, keyword) {
		return true
	}

	return false
}

// containsFold 不区分 ASCII 大小写的子串匹配，全程零内存分配。
// ASCII 字母按大小写折叠比较；多字节 UTF-8 序列（中文等）逐字节同值比较，
// 语义与 strings.Contains 一致（Go 的 ToLower 对这些字符本就是恒等变换）
//
// 参数：
//   - s: 待搜索文本
//   - sub: 子串（建议调用方先做一次 ToLower 归一化）
//
// 返回值：
//   - bool: 包含返回 true
//
// 异常：不触发 panic
// 使用示例：
//
//	if containsFold(entry.URL, strings.ToLower(keyword)) { ... }
func containsFold(s, sub string) bool {
	if sub == "" {
		return true
	}
	if len(sub) > len(s) {
		return false
	}

	// 快路径：区分大小写直接命中（绝大多数请求体本身已含目标形态）
	if strings.Contains(s, sub) {
		return true
	}

	n := len(s)
	m := len(sub)
	for i := 0; i+m <= n; i++ {
		if !asciiFoldEqual(s[i], sub[0]) {
			continue
		}
		match := true
		for j := 1; j < m; j++ {
			if !asciiFoldEqual(s[i+j], sub[j]) {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// asciiFoldEqual 比较两个 ASCII 字节是否大小写等价；非 ASCII 字节按原值比较
func asciiFoldEqual(a, b byte) bool {
	if a == b {
		return true
	}
	if 'A' <= a && a <= 'Z' {
		a += 'a' - 'A'
	}
	if 'A' <= b && b <= 'Z' {
		b += 'a' - 'A'
	}
	return a == b
}

// GetStats 获取存储统计信息
// 统计在 Save 路径增量维护，本方法 O(1) 返回，不再遍历条目做 json.Marshal
func (ms *MemoryStorage) GetStats() (map[string]interface{}, error) {
	ms.mutex.RLock()
	defer ms.mutex.RUnlock()

	count := ms.count
	stats := map[string]interface{}{
		"total_requests": count,
		"max_size":       ms.maxSize,
		"storage_type":   "memory",
		"storage_size":   formatStorageSize(ms.usedBytes),
		"used_bytes":     ms.usedBytes,
		"memory_budget":  ms.memoryBudget,
	}

	// 计算平均响应时间与错误率
	if count > 0 {
		avgDuration := ms.totalDuration / time.Duration(count)
		stats["avg_duration_ms"] = float64(avgDuration.Nanoseconds()) / 1000000.0
		stats["error_rate"] = float64(ms.errCount) / float64(count)
		stats["error_rate_percent"] = float64(ms.errCount) / float64(count) * 100
		stats["error_count"] = ms.errCount
	}

	// 添加流式请求统计信息
	stats["streaming_request_count"] = ms.streamingCount
	if count > 0 {
		stats["streaming_request_rate"] = float64(ms.streamingCount) / float64(count)
	} else {
		stats["streaming_request_rate"] = 0
	}
	stats["total_streaming_chunks"] = ms.streamingChunks
	if ms.streamingCount > 0 {
		stats["avg_streaming_chunks"] = float64(ms.streamingChunks) / float64(ms.streamingCount)
		stats["max_streaming_chunks"] = ms.maxChunkCount
	} else {
		stats["avg_streaming_chunks"] = 0
		stats["max_streaming_chunks"] = 0
	}

	return stats, nil
}

// Clear 清空所有日志条目
func (ms *MemoryStorage) Clear() error {
	ms.mutex.Lock()
	defer ms.mutex.Unlock()

	// 清空环形缓冲区与下标
	ms.buf = make([]*LogEntry, len(ms.buf))
	ms.index = make(map[string]int)
	ms.head = 0
	ms.count = 0
	ms.sorted = true

	// 重置增量统计
	ms.usedBytes = 0
	ms.errCount = 0
	ms.totalDuration = 0
	ms.streamingCount = 0
	ms.streamingChunks = 0
	ms.maxChunkCount = 0

	return nil
}

// GetRecent 获取最近的日志条目
func (ms *MemoryStorage) GetRecent(count int) ([]*LogEntry, error) {
	ms.mutex.RLock()
	defer ms.mutex.RUnlock()

	// 按时间倒序收集（缓冲区倒序即时间倒序）
	var allEntries []*LogEntry
	ms.eachReverseLocked(func(entry *LogEntry) bool {
		allEntries = append(allEntries, entry)
		return true
	})

	// 限制返回数量
	if count <= 0 || count > len(allEntries) {
		count = len(allEntries)
	}

	// 返回最近的count条记录
	return allEntries[:count], nil
}

// GetByTimeRange 根据时间范围获取日志条目
func (ms *MemoryStorage) GetByTimeRange(startTime, endTime time.Time) ([]*LogEntry, error) {
	ms.mutex.RLock()
	defer ms.mutex.RUnlock()

	var results []*LogEntry
	ms.eachReverseLocked(func(entry *LogEntry) bool {
		if (entry.Timestamp.Equal(startTime) || entry.Timestamp.After(startTime)) &&
			(entry.Timestamp.Equal(endTime) || entry.Timestamp.Before(endTime)) {
			results = append(results, entry)
		}
		return true
	})

	return results, nil
}

// GetMethods 获取所有HTTP方法统计
func (ms *MemoryStorage) GetMethods() (map[string]int, error) {
	ms.mutex.RLock()
	defer ms.mutex.RUnlock()

	methods := make(map[string]int)
	ms.eachReverseLocked(func(entry *LogEntry) bool {
		methods[entry.Method]++
		return true
	})

	return methods, nil
}

// GetStatusCodes 获取所有状态码统计
func (ms *MemoryStorage) GetStatusCodes() (map[int]int, error) {
	ms.mutex.RLock()
	defer ms.mutex.RUnlock()

	statusCodes := make(map[int]int)
	ms.eachReverseLocked(func(entry *LogEntry) bool {
		statusCodes[entry.StatusCode]++
		return true
	})

	return statusCodes, nil
}

// GetServices 获取服务标识统计（含空标识的条目计数，调用方可自行过滤空值）
func (ms *MemoryStorage) GetServices() (map[string]int, error) {
	ms.mutex.RLock()
	defer ms.mutex.RUnlock()

	services := make(map[string]int)
	ms.eachReverseLocked(func(entry *LogEntry) bool {
		services[entry.ServiceName]++
		return true
	})

	return services, nil
}

// ExportAll 导出所有日志到内存（返回副本）
func (ms *MemoryStorage) ExportAll() ([]*LogEntry, error) {
	ms.mutex.RLock()
	defer ms.mutex.RUnlock()

	// 创建副本（只含有效条目）
	entries := make([]*LogEntry, 0, ms.count)
	for i := 0; i < len(ms.buf); i++ {
		if entry := ms.buf[i]; entry != nil {
			entries = append(entries, entry)
		}
	}

	return entries, nil
}

// ImportEntries 导入日志条目
func (ms *MemoryStorage) ImportEntries(entries []*LogEntry) error {
	ms.mutex.Lock()
	defer ms.mutex.Unlock()

	for _, entry := range entries {
		if entry == nil {
			continue
		}
		if entry.StorageBytes == 0 {
			entry.StorageBytes = entry.storageBytes()
		}

		// 有序性追踪（与 Save 口径一致）
		prevNewest := ms.newestLocked()
		ms.trackOrderLocked(prevNewest, entry)

		// 已存在相同ID的条目：跳过
		if _, exists := ms.index[entry.ID]; exists {
			continue
		}

		// 条数上限已满：覆盖 head 位置的最旧条目
		if ms.maxSize > 0 && ms.count >= ms.maxSize {
			if old := ms.buf[ms.head]; old != nil {
				delete(ms.index, old.ID)
				ms.removeStatsLocked(old)
			}
			ms.buf[ms.head] = entry
			ms.index[entry.ID] = ms.head
			ms.head = (ms.head + 1) % len(ms.buf)
			ms.addStatsLocked(entry)
			continue
		}

		// 容量维度写满：先扩容再插入
		if ms.count == len(ms.buf) {
			ms.growLocked()
		}
		pos := (ms.head + ms.count) % len(ms.buf)
		ms.buf[pos] = entry
		ms.index[entry.ID] = pos
		ms.count++
		ms.addStatsLocked(entry)
	}

	ms.enforceMemoryBudgetLocked()
	return nil
}

// Close 关闭内存存储器
func (ms *MemoryStorage) Close() error {
	// 内存存储不需要特殊关闭操作
	return nil
}
