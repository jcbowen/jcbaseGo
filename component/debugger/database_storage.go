package debugger

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DatabaseStorage 数据库存储器实现
// 使用GORM将调试日志保存到数据库中
//
// 写入路径：默认同步 upsert（NewDatabaseStorage 直连场景，行为与旧版一致）；
// 经 Debugger.New 构造时默认开启异步批量写入（EnableAsync）——
// 请求线程只入队，后台协程按 100 条或 500ms 批量 upsert，
// 显著降低高频请求下的单条 INSERT 压力；批量窗口内的条目对 FindByID 可见（pending 兜底），
// Close 时冲刷完队列才返回。
type DatabaseStorage struct {
	db        *gorm.DB // 数据库连接
	tableName string   // 数据表名
	maxSize   int      // 最大存储条目数

	// writesSinceCheck 距上次上限检查的写入条数（原子计数）。
	// maxSize 的裁剪按 sizeCheckEveryWrites 均摊，避免每个请求都 COUNT(*) 全表
	writesSinceCheck int64

	// logger 裁剪等内部操作的日志记录器（可选）。
	// 经 Debugger.New 创建时自动注入实例 logger；独立创建时可通过 SetLogger 设置，
	// 未设置时退回标准输出。应在并发写入开始前设置完毕
	logger LoggerInterface

	// 异步批量写入状态（EnableAsync 后启用；应在并发写入开始前配置完毕）
	async      bool
	queue      chan *LogEntry
	pending    map[string]*LogEntry // 批量窗口内已接收未落库的条目副本（ID -> 条目，FindByID 直查兜底）
	pendingMu  sync.Mutex
	flushReq   chan chan struct{} // 冲刷请求：读路径需要读己之写时等待队列清空
	flushMu    sync.Mutex         // 串行化并发 Flush 调用
	stopCh     chan struct{}
	stopOnce   sync.Once
	workerDone chan struct{}
}

// dbWriteQueueSize 异步写入队列容量：队列满时退回同步落库，保证不丢日志
const dbWriteQueueSize = 4096

// dbWriteBatchSize 批量 upsert 的单批条数
const dbWriteBatchSize = 100

// dbWriteFlushInterval 批量冲刷的时间间隔
const dbWriteFlushInterval = 500 * time.Millisecond

// listColumns 列表/搜索查询的列投影：排除请求/响应正文、会话数据、Logger日志等大字段。
// 列表页只展示元数据（列表模板不使用正文），排除大字段后单页查询不再搬运 MB 级 LONGTEXT
var listColumns = []string{
	"id", "timestamp", "method", "url", "status_code", "duration",
	"client_ip", "user_agent", "host", "request_id", "service_name",
	"record_type", "process_id", "process_name", "process_type", "end_time", "status",
	"error", "is_streaming_response", "streaming_chunks", "streaming_chunk_size",
	"max_streaming_chunks", "streaming_data", "has_error", "error_count", "warn_count",
	"storage_size", "url_hash",
}

// sizeCheckEveryWrites 上限裁剪的检查频率：每写入这么多条才做一次总数统计并裁剪超额记录。
// 因此 maxSize 是近似上限（最多晚一个检查周期收敛），换取写入路径上 COUNT(*) 的均摊成本
const sizeCheckEveryWrites = 256

// LogEntryModel 数据库模型结构
// 对应数据库中的日志条目表，支持HTTP记录和进程记录
type LogEntryModel struct {
	ID          string    `gorm:"column:id;type:VARCHAR(64);primaryKey" json:"id"`
	// Timestamp 时间列：单独索引支撑列表倒序与时间窗过滤，并作为 (record_type, timestamp)
	// 复合索引的第二列，让「按类型 + 时间」的列表查询直接走复合索引
	Timestamp   time.Time `gorm:"column:timestamp;type:DATETIME;index;index:idx_debug_logs_record_ts,priority:2" json:"timestamp"`
	// Method 方法列：单列区分度极低（基本只有 GET/POST 几个值），索引已移除以降低每次插入的索引维护成本
	Method      string    `gorm:"column:method;type:VARCHAR(10)" json:"method"`
	URL         string    `gorm:"column:url;type:TEXT" json:"url"`
	StatusCode  int       `gorm:"column:status_code;type:INT;index" json:"status_code"`
	Duration    int64     `gorm:"column:duration;type:BIGINT" json:"duration"` // 存储纳秒数
	ClientIP    string    `gorm:"column:client_ip;type:VARCHAR(45)" json:"client_ip"`
	UserAgent   string    `gorm:"column:user_agent;type:TEXT" json:"user_agent"`
	Host        string    `gorm:"column:host;type:VARCHAR(255);index" json:"host"`
	RequestID   string    `gorm:"column:request_id;type:VARCHAR(64);index" json:"request_id"`
	ServiceName string    `gorm:"column:service_name;type:VARCHAR(100);index" json:"service_name"` // 服务标识（多服务共享表时区分日志来源）

	// 记录类型和进程相关字段
	// RecordType 记录类型：http/process，与 Timestamp 组成复合索引（列表按类型 + 时间倒序的主力查询路径）
	RecordType  string `gorm:"column:record_type;type:VARCHAR(20);index:idx_debug_logs_record_ts,priority:1" json:"record_type"`
	ProcessID   string `gorm:"column:process_id;type:VARCHAR(64);index" json:"process_id"`   // 进程唯一标识
	ProcessName string `gorm:"column:process_name;type:VARCHAR(255)" json:"process_name"`    // 进程名称
	ProcessType string `gorm:"column:process_type;type:VARCHAR(50)" json:"process_type"`     // 进程类型
	// EndTime 进程结束时间：指针语义（nil 落库 NULL）——HTTP 条目无结束时间，进程进行中同样为 NULL；
	// 非指针 time.Time 的 Go 零值会写出 '0000-00-00'，被 MySQL 8 严格模式（NO_ZERO_DATE）拒绝（Error 1292）
	EndTime *time.Time `gorm:"column:end_time;type:DATETIME" json:"end_time,omitempty"`
	Status  string     `gorm:"column:status;type:VARCHAR(20);index" json:"status"` // 进程状态

	// JSON格式存储的字段
	RequestHeaders  string `gorm:"column:request_headers;type:JSON" json:"request_headers"`
	QueryParams     string `gorm:"column:query_params;type:JSON" json:"query_params"`
	RequestBody     string `gorm:"column:request_body;type:LONGTEXT" json:"request_body"`
	ResponseHeaders string `gorm:"column:response_headers;type:JSON" json:"response_headers"`
	ResponseBody    string `gorm:"column:response_body;type:LONGTEXT" json:"response_body"`
	SessionData     string `gorm:"column:session_data;type:JSON" json:"session_data"`
	Error           string `gorm:"column:error;type:TEXT" json:"error"`

	// 索引字段
	// URLHash URL的哈希列：保留列以兼容历史数据，但没有任何查询使用它，索引已移除
	URLHash string `gorm:"column:url_hash;type:VARCHAR(32)" json:"url_hash"`

	// 流式响应相关字段
	// IsStreamingResponse 是否流式响应：布尔列区分度极低，索引已移除
	IsStreamingResponse bool   `gorm:"column:is_streaming_response;type:BOOLEAN" json:"is_streaming_response"` // 是否为流式响应
	StreamingChunks     int    `gorm:"column:streaming_chunks;type:INT" json:"streaming_chunks"`               // 流式响应分块数量
	StreamingChunkSize  int    `gorm:"column:streaming_chunk_size;type:INT" json:"streaming_chunk_size"`       // 流式响应分块大小限制（字节）
	MaxStreamingChunks  int    `gorm:"column:max_streaming_chunks;type:INT" json:"max_streaming_chunks"`       // 流式响应最大分块数量限制
	StreamingData       string `gorm:"column:streaming_data;type:TEXT" json:"streaming_data"`                  // 流式响应数据摘要（格式化显示）

	// Logger日志字段（JSON格式存储）
	LoggerLogs string `gorm:"column:logger_logs;type:JSON" json:"logger_logs"` // 通过logger记录的日志（JSON格式）

	// 派生严重度字段（由 UpdateSeverity 统计，用于列表直观展示与过滤）
	HasError   bool `gorm:"column:has_error;type:BOOLEAN;index" json:"has_error"` // 是否存在错误
	ErrorCount int  `gorm:"column:error_count;type:INT" json:"error_count"`       // error级别日志数量
	WarnCount  int  `gorm:"column:warn_count;type:INT" json:"warn_count"`         // warn级别日志数量

	// StorageSize 条目字节数：保存时统计，列表页据此展示存储大小而无需读取正文大字段
	StorageBytes int64 `gorm:"column:storage_size;type:BIGINT;default:0" json:"storage_bytes,omitempty"`
}

// TableName 实现自定义表名
func (LogEntryModel) TableName() string {
	return "debug_logs" // 默认表名
}

// NewDatabaseStorage 创建新的数据库存储器
// db: GORM数据库连接
// maxSize: 最大存储条目数（0表示无限制）
// tableName: 数据表名（可选，默认为"debug_logs"）
func NewDatabaseStorage(db *gorm.DB, maxSize int, tableName ...string) (*DatabaseStorage, error) {
	if db == nil {
		return nil, fmt.Errorf("数据库连接不能为空")
	}

	tName := "debug_logs"
	if len(tableName) > 0 && tableName[0] != "" {
		tName = tableName[0]
	}

	ds := &DatabaseStorage{
		db:        db,
		tableName: tName,
		maxSize:   maxSize,
	}

	// 自动迁移表结构
	if err := ds.autoMigrate(); err != nil {
		return nil, fmt.Errorf("自动迁移表结构失败: %v", err)
	}

	return ds, nil
}

// SetLogger 设置内部操作（上限裁剪等）的日志记录器
// 经 Debugger.New 创建时会自动注入实例 logger，无需手动调用；
// 独立创建存储器时可显式设置，未设置时错误退回标准输出。
// 应在并发写入开始前调用（Save 路径会并发读取该字段）
//
// 参数：
//   - logger: 日志记录器实例，传 nil 恢复标准输出兜底
//
// 返回值：
//   - *DatabaseStorage: 支持链式调用
//
// 异常：不触发 panic
// 使用示例：
//
//	store, _ := NewDatabaseStorage(db, 1000)
//	store.SetLogger(myLogger)
func (ds *DatabaseStorage) SetLogger(logger LoggerInterface) *DatabaseStorage {
	ds.logger = logger
	return ds
}

// logError 记录内部操作错误：优先走实例 logger，未配置时退回标准输出，保证错误可见
// 参数：
//   - msg: 错误描述
//
// 返回值：无
// 异常：不触发 panic
func (ds *DatabaseStorage) logError(msg string) {
	if ds.logger != nil {
		ds.logger.Error(msg)
		return
	}
	fmt.Println(msg)
}

// autoMigrate 自动迁移表结构
// 迁移完成后做一次旧索引清理（AutoMigrate 只增不删，已移除索引 tag 的旧索引需显式删除）
func (ds *DatabaseStorage) autoMigrate() error {
	// 创建临时模型用于迁移
	model := &LogEntryModel{}

	// 使用Set设置表名
	if err := ds.db.Table(ds.tableName).AutoMigrate(model); err != nil {
		return err
	}

	ds.dropLegacyIndexes()
	return nil
}

// dropLegacyIndexes 清理已无查询使用的旧单列索引（一次性，失败仅记录不阻断）
// method / is_streaming_response 区分度极低、url_hash 无任何查询使用，
// 每次插入都要维护这三个索引纯属浪费；按字段名解析索引（与创建时的默认命名一致），
// 因此对「存在与否」兼容新旧表
func (ds *DatabaseStorage) dropLegacyIndexes() {
	for _, field := range []string{"method", "is_streaming_response", "url_hash"} {
		if !ds.db.Migrator().HasIndex(&LogEntryModel{}, field) {
			continue
		}
		if err := ds.db.Migrator().DropIndex(&LogEntryModel{}, field); err != nil {
			ds.logError(fmt.Sprintf("debugger 数据库存储：清理旧索引 %s 失败: %v", field, err))
		}
	}
}

// EnableAsync 开启异步批量写入
// 后台协程按 dbWriteBatchSize 条或 dbWriteFlushInterval 时间批量 upsert；
// 经 Debugger.New 构造且未设置 SyncWrite 时自动调用，独立创建的存储器保持同步写入
// 应在并发写入开始前调用（幂等，重复调用直接返回）
//
// 返回值：
//   - *DatabaseStorage: 支持链式调用
//
// 异常：不触发 panic
// 使用示例：
//
//	store, _ := NewDatabaseStorage(db, 1000)
//	store.EnableAsync()
func (ds *DatabaseStorage) EnableAsync() *DatabaseStorage {
	if ds.async {
		return ds
	}
	ds.async = true
	ds.queue = make(chan *LogEntry, dbWriteQueueSize)
	ds.pending = make(map[string]*LogEntry)
	ds.flushReq = make(chan chan struct{})
	ds.stopCh = make(chan struct{})
	ds.workerDone = make(chan struct{})
	go ds.writeWorker()
	return ds
}

// Flush 冲刷异步写入队列
// 阻塞直到队列内全部条目落库（或超时兜底返回）；同步模式为空操作。
// 读路径（FindAll/Search/统计/清理）在返回前调用，保证刚保存的记录立即可查
//
// 参数：无
// 返回值：无
// 异常：不触发 panic；worker 已退出或超时时直接返回
// 使用示例：
//
//	storage.Flush()
//	entries, total, _ := storage.FindAll(1, 20, nil)
func (ds *DatabaseStorage) Flush() {
	if !ds.async {
		return
	}

	// worker 已退出（Close 之后）无需冲刷
	select {
	case <-ds.workerDone:
		return
	default:
	}

	ds.flushMu.Lock()
	defer ds.flushMu.Unlock()

	done := make(chan struct{})
	select {
	case ds.flushReq <- done:
	case <-ds.workerDone:
		return
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		// 超时兜底：数据库长时间无响应时不阻塞读路径
	}
}

// writeWorker 异步写入协程：攒批落库，Close 后冲刷剩余队列再退出
func (ds *DatabaseStorage) writeWorker() {
	defer close(ds.workerDone)

	ticker := time.NewTicker(dbWriteFlushInterval)
	defer ticker.Stop()

	batch := make([]*LogEntry, 0, dbWriteBatchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		ds.flushBatch(batch)
		batch = batch[:0]
	}

	// drainAndFlush 清空当前队列并落库；随后若 pending 仍有残留（Save 刚登记、
	// 尚未入队的条目），短暂让出后重试，保证冲刷请求返回时 pending 必然清空
	drainAndFlush := func() {
		for i := 0; i < 1000; i++ {
			for {
				select {
				case entry := <-ds.queue:
					batch = append(batch, entry)
					if len(batch) >= dbWriteBatchSize {
						flush()
					}
					continue
				default:
				}
				break
			}
			flush()

			ds.pendingMu.Lock()
			n := len(ds.pending)
			ds.pendingMu.Unlock()
			if n == 0 {
				return
			}
			runtime.Gosched()
		}
	}

	for {
		select {
		case entry := <-ds.queue:
			batch = append(batch, entry)
			if len(batch) >= dbWriteBatchSize {
				flush()
			}
		case done := <-ds.flushReq:
			drainAndFlush()
			close(done)
		case <-ticker.C:
			flush()
		case <-ds.stopCh:
			// 冲刷剩余队列后退出
			drainAndFlush()
			return
		}
	}
}

// flushBatch 批量 upsert 一批日志条目（writeWorker 内调用）
// 同批内按 ID 去重保留最后一条（SQLite 的 DO UPDATE 不允许同批重复键）
func (ds *DatabaseStorage) flushBatch(entries []*LogEntry) {
	models := make([]LogEntryModel, 0, len(entries))
	ids := make([]string, 0, len(entries))
	byID := make(map[string]int, len(entries))

	for _, entry := range entries {
		model, err := ds.entryToModel(entry)
		if err != nil {
			ds.logError(fmt.Sprintf("debugger 数据库存储：转换日志条目失败: %v", err))
			continue
		}
		if pos, exists := byID[model.ID]; exists {
			models[pos] = *model
			continue
		}
		byID[model.ID] = len(models)
		models = append(models, *model)
		ids = append(ids, model.ID)
	}
	if len(models) == 0 {
		return
	}

	if err := ds.db.Table(ds.tableName).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			UpdateAll: true,
		}).Create(&models).Error; err != nil {
		ds.logError(fmt.Sprintf("debugger 数据库存储：批量保存日志失败: %v", err))
	}

	// 无论成败都移出 pending：成功后已落库，失败时该批已丢失，不应滞留内存
	ds.pendingMu.Lock()
	for _, id := range ids {
		delete(ds.pending, id)
	}
	ds.pendingMu.Unlock()

	ds.trimIfNeeded()
}

// Save 保存日志条目到数据库
// 同步模式：以主键 upsert 一次落库（HTTP 条目用新生成的 ID 插入，
// 进程条目以同一 ID 二次保存补全结束时间与结果），省去「COUNT(*) + 存在性 SELECT」往返；
// 异步模式（EnableAsync）：条目值拷贝后入队即返回，由后台协程批量落库，
// 队列满时退回同步兜底
func (ds *DatabaseStorage) Save(entry *LogEntry) error {
	if ds.async {
		// 值拷贝后入队：调用方（如 ProcessLogger.EndProcess）拿到 FindByID 返回的
		// 条目后会原地改字段再 Save，若与 worker 协程共享同一对象会构成数据竞争。
		// 浅拷贝共享的 map/slice 字段调用方不会修改（EndProcess 只整体替换 LoggerLogs 切片）
		e := *entry
		ds.pendingMu.Lock()
		ds.pending[e.ID] = &e
		ds.pendingMu.Unlock()

		select {
		case ds.queue <- &e:
			return nil
		default:
			// 队列满：移出 pending 后同步落库兜底
			ds.pendingMu.Lock()
			delete(ds.pending, e.ID)
			ds.pendingMu.Unlock()
		}
	}
	return ds.saveSync(entry)
}

// saveSync 同步保存：转换模型并主键 upsert 一次落库
func (ds *DatabaseStorage) saveSync(entry *LogEntry) error {
	// 转换为数据库模型
	model, err := ds.entryToModel(entry)
	if err != nil {
		return fmt.Errorf("转换日志条目失败: %v", err)
	}

	// 显式指定冲突列为 id：MySQL 方言会译成 ON DUPLICATE KEY UPDATE，
	// SQLite 等方言要求 DO UPDATE 必须带冲突目标，写上保证跨方言可用
	if err := ds.db.Table(ds.tableName).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			UpdateAll: true,
		}).Create(model).Error; err != nil {
		return fmt.Errorf("保存日志条目失败: %v", err)
	}

	ds.trimIfNeeded()

	return nil
}

// trimIfNeeded 按写入计数均摊触发上限裁剪，避免每条记录都 COUNT(*) 全表
// 参数：无
// 返回值：无（未配置 maxSize 或未达检查频率时直接返回）
// 异常：不触发 panic
func (ds *DatabaseStorage) trimIfNeeded() {
	if ds.maxSize <= 0 {
		return
	}
	if atomic.AddInt64(&ds.writesSinceCheck, 1) < sizeCheckEveryWrites {
		return
	}
	atomic.StoreInt64(&ds.writesSinceCheck, 0)

	ds.trimToMaxSize()
}

// trimToMaxSize 把表内记录数裁剪到 maxSize：统计总数后按时间正序删除超额的最旧记录
// 参数：无
// 返回值：无（失败经 logError 记录，不阻断写日志主流程）
// 异常：不触发 panic
func (ds *DatabaseStorage) trimToMaxSize() {
	var count int64
	if err := ds.db.Table(ds.tableName).Count(&count).Error; err != nil {
		ds.logError(fmt.Sprintf("debugger 数据库存储：获取记录总数失败: %v", err))
		return
	}

	excess := int(count) - ds.maxSize
	if excess <= 0 {
		return
	}

	var oldestIDs []string
	if err := ds.db.Table(ds.tableName).Order("timestamp ASC").Limit(excess).Pluck("id", &oldestIDs).Error; err != nil {
		ds.logError(fmt.Sprintf("debugger 数据库存储：查找最旧记录失败: %v", err))
		return
	}

	if len(oldestIDs) == 0 {
		return
	}

	if err := ds.db.Table(ds.tableName).Where("id IN ?", oldestIDs).Delete(&LogEntryModel{}).Error; err != nil {
		ds.logError(fmt.Sprintf("debugger 数据库存储：删除最旧记录失败: %v", err))
	}
}

// FindByID 根据ID查找日志条目
// 异步模式下批量窗口内的条目尚未落库：pending 命中返回副本，
// 保证「StartProcess 后立刻 GetProcessLogger/EndProcess」等读己之写语义不受影响，
// 且调用方原地修改（EndProcess 补全字段）不会波及 worker 协程正在序列化的对象
func (ds *DatabaseStorage) FindByID(id string) (*LogEntry, error) {
	if ds.async {
		ds.pendingMu.Lock()
		entry, ok := ds.pending[id]
		if ok {
			cp := *entry
			ds.pendingMu.Unlock()
			return &cp, nil
		}
		ds.pendingMu.Unlock()
	}

	var model LogEntryModel

	result := ds.db.Table(ds.tableName).Where("id = ?", id).First(&model)
	if result.Error != nil {
		if result.Error == gorm.ErrRecordNotFound {
			return nil, fmt.Errorf("未找到ID为 %s 的日志条目", id)
		}
		return nil, fmt.Errorf("查询日志条目失败: %v", result.Error)
	}

	// 转换为LogEntry
	entry, err := ds.modelToEntry(&model)
	if err != nil {
		return nil, fmt.Errorf("转换数据库模型失败: %v", err)
	}

	return entry, nil
}

// FindAll 查找所有日志条目，支持分页和过滤
// 异步模式下返回前先冲刷写入队列，保证刚保存的记录立即可查（读己之写）
func (ds *DatabaseStorage) FindAll(page, pageSize int, filters map[string]interface{}) ([]*LogEntry, int, error) {
	// 异步写入尚未落库的部分先冲刷
	ds.Flush()

	// 构建查询
	db := ds.db.Table(ds.tableName)

	// 应用过滤器
	db = ds.applyFilters(db, filters)

	// 计算总数
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("计算总数失败: %v", err)
	}

	// 分页查询（列表投影：排除正文大字段，单页查询不再搬运 MB 级 LONGTEXT）
	var models []LogEntryModel
	offset := (page - 1) * pageSize

	result := db.Select(listColumns).Order("timestamp DESC").Offset(offset).Limit(pageSize).Find(&models)
	if result.Error != nil {
		return nil, 0, fmt.Errorf("查询日志条目失败: %v", result.Error)
	}

	// 转换为LogEntry列表
	entries := make([]*LogEntry, len(models))
	for i, model := range models {
		entry, err := ds.modelToEntry(&model)
		if err != nil {
			return nil, 0, fmt.Errorf("转换数据库模型失败: %v", err)
		}
		entries[i] = entry
	}

	return entries, int(total), nil
}

// Search 搜索日志内容，支持分页和过滤
// 在日志条目的多个字段中进行全文搜索，同时支持额外的筛选条件
// 该方法提供不区分大小写的搜索功能，适用于快速查找特定内容的日志记录
//
// 参数:
//
//	keyword: 搜索关键词，支持在URL、请求体、响应体、错误信息、用户代理等字段中搜索
//	page: 页码（从1开始）
//	pageSize: 每页显示数量
//	filters: 过滤条件映射，支持record_type、method、status_code、url、process_name、process_id等字段
//
// 返回值:
//
//	[]*LogEntry: 包含关键词且符合过滤条件的日志条目列表（按时间倒序排列）
//	int: 包含关键词且符合过滤条件的总条目数
//	error: 如果搜索过程中发生错误返回错误信息，否则返回nil
//
// 说明:
//   - 不再用 LOWER() 包裹列：MySQL 默认排序规则（utf8mb4_*_ci）本身不区分大小写，
//     LOWER() 只会迫使数据库为每行正文生成小写副本，拖慢全表扫描
//   - 列表投影排除正文大字段；调用方可经 start_time/end_time 限定时间窗缩小扫描范围
func (ds *DatabaseStorage) Search(keyword string, page, pageSize int, filters map[string]interface{}) ([]*LogEntry, int, error) {
	// 异步写入尚未落库的部分先冲刷
	ds.Flush()

	// 构建搜索查询
	db := ds.db.Table(ds.tableName)

	// 使用LIKE进行模糊搜索
	// 搜索字段与内存/文件存储保持一致，额外包含 process_name 与 host
	searchKeyword := "%" + keyword + "%"
	db = db.Where("url LIKE ? OR request_body LIKE ? OR response_body LIKE ? OR error LIKE ? OR user_agent LIKE ? OR process_name LIKE ? OR host LIKE ?",
		searchKeyword, searchKeyword, searchKeyword, searchKeyword, searchKeyword, searchKeyword, searchKeyword)

	// 应用额外的过滤条件
	db = ds.applyFilters(db, filters)

	// 计算总数
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("计算总数失败: %v", err)
	}

	// 分页查询（列表投影：排除正文大字段）
	var models []LogEntryModel
	offset := (page - 1) * pageSize

	result := db.Select(listColumns).Order("timestamp DESC").Offset(offset).Limit(pageSize).Find(&models)
	if result.Error != nil {
		return nil, 0, fmt.Errorf("查询日志条目失败: %v", result.Error)
	}

	// 转换为LogEntry列表
	entries := make([]*LogEntry, len(models))
	for i, model := range models {
		entry, err := ds.modelToEntry(&model)
		if err != nil {
			return nil, 0, fmt.Errorf("转换数据库模型失败: %v", err)
		}
		entries[i] = entry
	}

	return entries, int(total), nil
}

// Cleanup 清理过期日志
func (ds *DatabaseStorage) Cleanup(before time.Time) error {
	// 保留期配置出错时应拒绝执行，而不是按「timestamp < now」静默清空整表
	if !isCleanupBoundaryValid(before) {
		return fmt.Errorf("非法的清理时间点 %v：before 必须早于当前时间", before)
	}

	// 异步写入尚未落库的部分先冲刷，避免队列内条目被随后的条件删除漏掉或错删
	ds.Flush()

	result := ds.db.Table(ds.tableName).Where("timestamp < ?", before).Delete(&LogEntryModel{})
	if result.Error != nil {
		return fmt.Errorf("清理过期日志失败: %v", result.Error)
	}

	return nil
}

// applyFilters 应用过滤器到查询
// 支持HTTP记录和进程记录的多种过滤条件，确保查询结果符合筛选要求
//
// 支持的过滤条件:
//   - record_type: 记录类型精确匹配（http/process）
//   - method: HTTP方法精确匹配（GET/POST/PUT/DELETE等）
//   - status_code: HTTP状态码精确匹配（200/404/500等）
//   - url: URL路径包含匹配（支持模糊匹配）
//   - start_time: 开始时间过滤（大于等于指定时间）
//   - end_time: 结束时间过滤（小于等于指定时间）
//   - client_ip: 客户端IP地址包含匹配（支持模糊匹配）
//   - process_name: 进程名称包含匹配（支持模糊匹配）
//   - process_id: 进程ID精确匹配
//   - process_status: 进程状态精确匹配（running/completed/failed/error）
//   - service_name: 服务标识精确匹配（多服务共享表时区分日志来源）
//   - has_error: 错误状态过滤（true表示有错误，含error级日志/error字段非空/状态码>=500；false表示无错误）
//   - min_duration: 最小持续时间过滤（大于等于指定时长）
//   - max_duration: 最大持续时间过滤（小于等于指定时长）
func (ds *DatabaseStorage) applyFilters(db *gorm.DB, filters map[string]interface{}) *gorm.DB {
	for key, value := range filters {
		switch key {
		case "record_type":
			db = db.Where("record_type = ?", value)
		case "method":
			db = db.Where("method = ?", value)
		case "status_code":
			// status_code 在数据库中是整型，但前端传入的是字符串，需要统一转换
			if v, ok := value.(string); ok {
				if code, err := strconv.Atoi(v); err == nil {
					db = db.Where("status_code = ?", code)
				}
			} else if v, ok := value.(int); ok {
				db = db.Where("status_code = ?", v)
			}
		case "url":
			if v, ok := value.(string); ok {
				db = db.Where("url LIKE ?", "%"+v+"%")
			}
		case "start_time":
			if v, ok := value.(time.Time); ok {
				db = db.Where("timestamp >= ?", v)
			}
		case "end_time":
			if v, ok := value.(time.Time); ok {
				db = db.Where("timestamp <= ?", v)
			}
		case "client_ip":
			if v, ok := value.(string); ok {
				db = db.Where("client_ip LIKE ?", "%"+v+"%")
			}
		case "host":
			// 域名过滤：与内存/文件存储保持一致，支持包含匹配
			if v, ok := value.(string); ok {
				db = db.Where("host LIKE ?", "%"+v+"%")
			}
		case "process_name":
			if v, ok := value.(string); ok {
				db = db.Where("process_name LIKE ?", "%"+v+"%")
			}
		case "process_id":
			if v, ok := value.(string); ok {
				db = db.Where("process_id = ?", v)
			}
		case "process_status":
			if v, ok := value.(string); ok {
				db = db.Where("status = ?", v)
			}
		case "service_name":
			// 服务标识过滤：精确匹配，与内存/文件存储保持一致
			if v, ok := value.(string); ok {
				db = db.Where("service_name = ?", v)
			}
		case "has_error":
			if v, ok := value.(bool); ok {
				if v {
					// 兼容历史数据：has_error列未回填时，回退到error列与状态码判断
					db = db.Where("has_error = ? OR error != '' OR status_code >= 500", true)
				} else {
					db = db.Where("has_error = ? AND (error = '' OR error IS NULL) AND status_code < 500", false)
				}
			}
		case "min_duration":
			if v, ok := value.(time.Duration); ok {
				db = db.Where("duration >= ?", v.Nanoseconds())
			}
		case "max_duration":
			if v, ok := value.(time.Duration); ok {
				db = db.Where("duration <= ?", v.Nanoseconds())
			}
		case "is_streaming":
			// 流式请求过滤：true/false 字符串转换为布尔值
			// 该字段仅针对 HTTP 记录，进程记录不应被流式状态匹配
			if v, ok := value.(string); ok {
				filterIsStreaming := strings.ToLower(v) == "true"
				db = db.Where("is_streaming_response = ? AND record_type != ?", filterIsStreaming, "process")
			}
		case "streaming_status":
			// 流式状态过滤：active/inactive 字符串匹配
			if v, ok := value.(string); ok {
				switch v {
				case "active":
					db = db.Where("is_streaming_response = ?", true)
				case "inactive":
					db = db.Where("is_streaming_response = ?", false)
				}
			}
		}
	}

	return db
}

// entryToModel 将LogEntry转换为数据库模型
// 纯函数：不修改入参——异步模式下条目在 worker 协程序列化的同时，
// 可能正被调用方（EndProcess 模式）持有并修改，回写 StorageBytes 会构成数据竞争
func (ds *DatabaseStorage) entryToModel(entry *LogEntry) (*LogEntryModel, error) {
	// 条目字节数缺失时补算（列表页与统计都依赖该列，避免读取正文估算）；
	// 只写入模型，不回写 entry
	storageBytes := entry.StorageBytes
	if storageBytes == 0 {
		storageBytes = entry.storageBytes()
	}

	model := &LogEntryModel{
		ID:           entry.ID,
		Timestamp:    entry.Timestamp,
		Method:       entry.Method,
		URL:          entry.URL,
		StatusCode:   entry.StatusCode,
		Duration:     entry.Duration.Nanoseconds(),
		ClientIP:     entry.ClientIP,
		UserAgent:    entry.UserAgent,
		Host:         entry.Host,
		RequestID:    entry.RequestID,
		ServiceName:  entry.ServiceName,
		RequestBody:  entry.RequestBody,
		ResponseBody: entry.ResponseBody,
		Error:        entry.Error,
		StorageBytes: storageBytes,

		// 进程相关字段
		RecordType:  entry.RecordType,
		ProcessID:   entry.ProcessID,
		ProcessName: entry.ProcessName,
		ProcessType: entry.ProcessType,
		Status:      entry.Status,

		// 流式响应相关字段
		IsStreamingResponse: entry.IsStreamingResponse,
		StreamingChunks:     entry.StreamingChunks,
		StreamingChunkSize:  entry.StreamingChunkSize,
		MaxStreamingChunks:  entry.MaxStreamingChunks,
		StreamingData:       entry.StreamingData,

		// 派生严重度字段
		HasError:   entry.HasError,
		ErrorCount: entry.ErrorCount,
		WarnCount:  entry.WarnCount,
	}

	// 转换JSON字段
	if headers, err := json.Marshal(entry.RequestHeaders); err == nil {
		model.RequestHeaders = string(headers)
	}

	if params, err := json.Marshal(entry.QueryParams); err == nil {
		model.QueryParams = string(params)
	}

	if headers, err := json.Marshal(entry.ResponseHeaders); err == nil {
		model.ResponseHeaders = string(headers)
	}

	if sessionData, err := json.Marshal(entry.SessionData); err == nil {
		model.SessionData = string(sessionData)
	}

	// 转换Logger日志字段
	// JSON 列不接受空串（Error 3140 "The document is empty"）：无日志时写 "null"，
	// 与 json.Marshal(nil) 的结果一致，读取时 Unmarshal("null") 得到 nil，语义不变
	if len(entry.LoggerLogs) > 0 {
		if loggerLogs, err := json.Marshal(entry.LoggerLogs); err == nil {
			model.LoggerLogs = string(loggerLogs)
		}
	} else {
		model.LoggerLogs = "null"
	}

	// 生成URL哈希（用于快速搜索）
	model.URLHash = ds.generateURLHash(entry.URL)

	// EndTime 零值落库 NULL：Go 零值 time.Time 会写出 '0000-00-00'，
	// MySQL 8 严格模式（NO_ZERO_DATE）下报 Error 1292 导致整条日志保存失败
	if !entry.EndTime.IsZero() {
		t := entry.EndTime
		model.EndTime = &t
	}

	return model, nil
}

// modelToEntry 将数据库模型转换为LogEntry
func (ds *DatabaseStorage) modelToEntry(model *LogEntryModel) (*LogEntry, error) {
	entry := &LogEntry{
		ID:           model.ID,
		Timestamp:    model.Timestamp,
		Method:       model.Method,
		URL:          model.URL,
		StatusCode:   model.StatusCode,
		Duration:     time.Duration(model.Duration),
		ClientIP:     model.ClientIP,
		UserAgent:    model.UserAgent,
		Host:         model.Host,
		RequestID:    model.RequestID,
		ServiceName:  model.ServiceName,
		RequestBody:  model.RequestBody,
		ResponseBody: model.ResponseBody,
		Error:        model.Error,

		// 进程相关字段
		RecordType:  model.RecordType,
		ProcessID:   model.ProcessID,
		ProcessName: model.ProcessName,
		ProcessType: model.ProcessType,
		Status:      model.Status,

		// 流式响应相关字段
		IsStreamingResponse: model.IsStreamingResponse,
		StreamingChunks:     model.StreamingChunks,
		StreamingChunkSize:  model.StreamingChunkSize,
		MaxStreamingChunks:  model.MaxStreamingChunks,
		StreamingData:       model.StreamingData,

		// 派生严重度字段
		HasError:   model.HasError,
		ErrorCount: model.ErrorCount,
		WarnCount:  model.WarnCount,

		// 保存时统计的条目字节数
		StorageBytes: model.StorageBytes,
	}

	// 解析JSON字段
	if model.RequestHeaders != "" {
		if err := json.Unmarshal([]byte(model.RequestHeaders), &entry.RequestHeaders); err != nil {
			return nil, fmt.Errorf("解析请求头失败: %v", err)
		}
	}

	if model.QueryParams != "" {
		if err := json.Unmarshal([]byte(model.QueryParams), &entry.QueryParams); err != nil {
			return nil, fmt.Errorf("解析查询参数失败: %v", err)
		}
	}

	if model.ResponseHeaders != "" {
		if err := json.Unmarshal([]byte(model.ResponseHeaders), &entry.ResponseHeaders); err != nil {
			return nil, fmt.Errorf("解析响应头失败: %v", err)
		}
	}

	if model.SessionData != "" {
		if err := json.Unmarshal([]byte(model.SessionData), &entry.SessionData); err != nil {
			return nil, fmt.Errorf("解析会话数据失败: %v", err)
		}
	}

	// 解析Logger日志字段
	if model.LoggerLogs != "" {
		if err := json.Unmarshal([]byte(model.LoggerLogs), &entry.LoggerLogs); err != nil {
			return nil, fmt.Errorf("解析Logger日志失败: %v", err)
		}
	}

	// 还原进程结束时间（落库时 NULL 语义，见 LogEntryModel.EndTime 注释）
	if model.EndTime != nil {
		entry.EndTime = *model.EndTime
	}

	return entry, nil
}

// generateURLHash 生成URL的哈希值（简化实现）
func (ds *DatabaseStorage) generateURLHash(url string) string {
	// 这里使用简单的哈希算法，实际项目中可以使用更复杂的哈希
	// 这里简化实现，使用URL的前32个字符
	if len(url) <= 32 {
		return url
	}
	return url[:32]
}

// GetStats 获取存储统计信息
// 异步模式下返回前先冲刷写入队列，统计口径覆盖刚保存的记录
func (ds *DatabaseStorage) GetStats() (map[string]interface{}, error) {
	// 异步写入尚未落库的部分先冲刷
	ds.Flush()

	// 计算总数
	var total int64
	if err := ds.db.Table(ds.tableName).Count(&total).Error; err != nil {
		return nil, fmt.Errorf("计算总数失败: %v", err)
	}

	// 计算错误率
	var errorCount int64
	if err := ds.db.Table(ds.tableName).Where("error != ''").Count(&errorCount).Error; err != nil {
		return nil, fmt.Errorf("计算错误数失败: %v", err)
	}

	// 计算平均响应时间
	var avgDuration int64
	if err := ds.db.Table(ds.tableName).Select("AVG(duration)").Row().Scan(&avgDuration); err != nil {
		avgDuration = 0
	}

	// 计算流式请求统计
	var streamingRequestCount int64
	if err := ds.db.Table(ds.tableName).Where("is_streaming_response = ?", true).Count(&streamingRequestCount).Error; err != nil {
		return nil, fmt.Errorf("计算流式请求数失败: %v", err)
	}

	// 计算总流式分块数
	var totalStreamingChunks int64
	if err := ds.db.Table(ds.tableName).Select("SUM(streaming_chunks)").Where("is_streaming_response = ?", true).Row().Scan(&totalStreamingChunks); err != nil {
		totalStreamingChunks = 0
	}

	// 计算最大流式分块数
	var maxStreamingChunks int64
	if err := ds.db.Table(ds.tableName).Select("MAX(streaming_chunks)").Where("is_streaming_response = ?", true).Row().Scan(&maxStreamingChunks); err != nil {
		maxStreamingChunks = 0
	}

	// 统计存储大小：直接对保存时统计的 storage_size 列求和。
	// 不再用「读一条完整记录（含 LONGTEXT）估平均大小」的方式——那会为算个大小而搬运大字段
	var estimatedSize int64
	if total > 0 {
		if err := ds.db.Table(ds.tableName).Select("COALESCE(SUM(storage_size), 0)").Scan(&estimatedSize).Error; err != nil {
			estimatedSize = 0
		}
	}

	// 统一字段名，移除重复的total_entries字段
	stats := map[string]interface{}{
		"total_requests": total,                                  // 总请求数
		"storage_size":   formatStorageSize(estimatedSize),       // 存储大小（按列求和）
		"used_bytes":     estimatedSize,                          // 原始字节数
		"max_size":       ds.maxSize,                             // 最大存储条目数
		"storage_type":   "database",                             // 存储类型
		"table_name":     ds.tableName,                           // 数据表名
	}

	// 添加错误统计信息
	if total > 0 {
		stats["avg_duration_ms"] = float64(avgDuration) / 1000000.0
		stats["error_rate"] = float64(errorCount) / float64(total)
		stats["error_rate_percent"] = float64(errorCount) / float64(total) * 100
		stats["error_count"] = errorCount
	}

	// 添加流式请求统计信息
	stats["streaming_request_count"] = streamingRequestCount
	if total > 0 {
		stats["streaming_request_rate"] = float64(streamingRequestCount) / float64(total)
	}
	stats["total_streaming_chunks"] = totalStreamingChunks
	if streamingRequestCount > 0 {
		stats["avg_streaming_chunks"] = float64(totalStreamingChunks) / float64(streamingRequestCount)
		stats["max_streaming_chunks"] = maxStreamingChunks
	} else {
		stats["avg_streaming_chunks"] = 0
		stats["max_streaming_chunks"] = 0
	}

	return stats, nil
}

// GetMethods 获取所有HTTP方法统计
func (ds *DatabaseStorage) GetMethods() (map[string]int, error) {
	ds.Flush()

	type MethodCount struct {
		Method string
		Count  int
	}

	var results []MethodCount
	if err := ds.db.Table(ds.tableName).
		Select("method, COUNT(*) as count").
		Group("method").
		Find(&results).Error; err != nil {
		return nil, fmt.Errorf("获取方法统计失败: %v", err)
	}

	methods := make(map[string]int)
	for _, result := range results {
		methods[result.Method] = result.Count
	}

	return methods, nil
}

// GetStatusCodes 获取所有状态码统计
func (ds *DatabaseStorage) GetStatusCodes() (map[int]int, error) {
	ds.Flush()

	type StatusCount struct {
		StatusCode int
		Count      int
	}

	var results []StatusCount
	if err := ds.db.Table(ds.tableName).
		Select("status_code, COUNT(*) as count").
		Group("status_code").
		Find(&results).Error; err != nil {
		return nil, fmt.Errorf("获取状态码统计失败: %v", err)
	}

	statusCodes := make(map[int]int)
	for _, result := range results {
		statusCodes[result.StatusCode] = result.Count
	}

	return statusCodes, nil
}

// GetServices 获取服务标识统计（含空标识的条目计数，调用方可自行过滤空值）
func (ds *DatabaseStorage) GetServices() (map[string]int, error) {
	ds.Flush()

	type ServiceCount struct {
		ServiceName string
		Count       int
	}

	var results []ServiceCount
	if err := ds.db.Table(ds.tableName).
		Select("service_name, COUNT(*) as count").
		Group("service_name").
		Find(&results).Error; err != nil {
		return nil, fmt.Errorf("获取服务标识统计失败: %v", err)
	}

	services := make(map[string]int)
	for _, result := range results {
		services[result.ServiceName] = result.Count
	}

	return services, nil
}

// Close 关闭数据库存储器
// 异步模式下先冲刷剩余队列再返回，保证 Close 后所有已 Save 的条目都已落库；
// 同步模式无缓冲，直接返回
func (ds *DatabaseStorage) Close() error {
	if ds.async {
		ds.stopOnce.Do(func() { close(ds.stopCh) })
		<-ds.workerDone
	}
	return nil
}

// CreateIndexes 创建索引（优化查询性能）
func (ds *DatabaseStorage) CreateIndexes() error {
	// 这里可以添加创建额外索引的逻辑
	// 由于GORM的AutoMigrate已经创建了基本索引，这里主要创建复合索引

	// 示例：创建时间戳和方法的复合索引
	// 实际项目中可以根据查询模式创建合适的索引
	return nil
}
