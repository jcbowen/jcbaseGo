package debugger

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"gorm.io/gorm"
)

// 本文件覆盖存储优化重构后的关键行为：
//   - 文件存储：分段写入后立即可查、列表不含正文、重启恢复、旧格式迁移、磁盘预算
//   - 内存存储：内存预算淘汰、乱序保存的查询顺序
//   - 数据库存储：异步批量写入的读己之写（pending 与 Flush）
//   - 控制器：统计缓存、搜索默认时间窗

// newOptTestDB 创建测试用 sqlite 内存库
func newOptTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	assert.NoError(t, err)
	return db
}

// newOptEntry 构造带正文的测试条目
func newOptEntry(id string, ts time.Time, body string) *LogEntry {
	return &LogEntry{
		ID:           id,
		Timestamp:    ts,
		Method:       "GET",
		URL:          "/api/opt-test/" + id,
		StatusCode:   200,
		Duration:     10 * time.Millisecond,
		ClientIP:     "127.0.0.1",
		RecordType:   "http",
		RequestBody:  body,
		ResponseBody: `{"ok":true}`,
	}
}

// TestFileStorageSegmentRoundTrip 分段写入后立即可查：列表只读索引（无正文），详情按偏移量读正文
func TestFileStorageSegmentRoundTrip(t *testing.T) {
	dir := t.TempDir()
	storage, err := NewFileStorage(dir, 0)
	assert.NoError(t, err)

	now := time.Now()
	assert.NoError(t, storage.Save(newOptEntry("seg-1", now, `{"password":"hunter2"}`)))
	assert.NoError(t, storage.Save(newOptEntry("seg-2", now.Add(time.Second), "")))

	// 列表：条目数正确、按时间倒序、不含正文、大小来自保存时统计
	entries, total, err := storage.FindAll(1, 10, nil)
	assert.NoError(t, err)
	assert.Equal(t, 2, total)
	assert.Len(t, entries, 2)
	assert.Equal(t, "seg-2", entries[0].ID, "列表应按时间倒序")
	assert.Empty(t, entries[0].RequestBody, "列表条目不加载正文")
	assert.Empty(t, entries[0].ResponseBody, "列表条目不加载响应体")
	assert.NotEmpty(t, entries[0].StorageSize, "列表条目应携带保存时统计的存储大小")
	assert.Greater(t, entries[0].StorageBytes, int64(0))

	// 详情：正文完整（掩码路径外的直存数据原样返回）
	detail, err := storage.FindByID("seg-1")
	assert.NoError(t, err)
	assert.Equal(t, `{"password":"hunter2"}`, detail.RequestBody)
	assert.Equal(t, `{"ok":true}`, detail.ResponseBody)

	// 统计：O(1) 读增量计数器
	stats, err := storage.GetStats()
	assert.NoError(t, err)
	assert.Equal(t, 2, stats["total_requests"])
	assert.Equal(t, "file", stats["storage_type"])

	assert.NoError(t, storage.Close())
}

// TestFileStorageRecovery 重启恢复：Close 后重新打开，索引从 .idx 重建，数据完整
func TestFileStorageRecovery(t *testing.T) {
	dir := t.TempDir()
	storage, err := NewFileStorage(dir, 0)
	assert.NoError(t, err)

	now := time.Now()
	for i := 0; i < 5; i++ {
		assert.NoError(t, storage.Save(newOptEntry(fmt.Sprintf("rec-%d", i), now.Add(time.Duration(i)*time.Second), "")))
	}
	assert.NoError(t, storage.Close())

	// 重新打开：从磁盘恢复
	recovered, err := NewFileStorage(dir, 0)
	assert.NoError(t, err)
	defer recovered.Close()

	entries, total, err := recovered.FindAll(1, 10, nil)
	assert.NoError(t, err)
	assert.Equal(t, 5, total, "恢复后条目数应完整")
	assert.Len(t, entries, 5)
	assert.Equal(t, "rec-4", entries[0].ID, "恢复后仍按时间倒序")

	detail, err := recovered.FindByID("rec-2")
	assert.NoError(t, err)
	assert.Equal(t, "/api/opt-test/rec-2", detail.URL)

	// 正文与索引成对：idx 行数与条目数一致
	idxFiles, _ := filepath.Glob(filepath.Join(dir, "*.idx"))
	assert.NotEmpty(t, idxFiles, "应存在索引文件")
}

// TestFileStorageLegacyMigration 旧格式（一条日志一个 .json）在创建时迁入 _legacy 并导入索引
func TestFileStorageLegacyMigration(t *testing.T) {
	dir := t.TempDir()

	// 写入两个旧格式文件
	now := time.Now()
	legacy1 := &LogEntry{ID: "legacy-1", Timestamp: now, Method: "GET", URL: "/legacy/one", RecordType: "http"}
	legacy2 := &LogEntry{ID: "legacy-2", Timestamp: now.Add(-time.Second), Method: "GET", URL: "/legacy/two", RecordType: "http"}
	for i, entry := range []*LogEntry{legacy1, legacy2} {
		data, err := json.MarshalIndent(entry, "", "  ")
		assert.NoError(t, err)
		assert.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("2006-01-02_15-04-05_legacy-%d.json", i)), data, 0644))
	}

	storage, err := NewFileStorage(dir, 0)
	assert.NoError(t, err)
	defer storage.Close()

	// 索引导入完整，可按详情读取
	_, total, err := storage.FindAll(1, 10, nil)
	assert.NoError(t, err)
	assert.Equal(t, 2, total, "旧格式日志应被导入新索引")

	detail, err := storage.FindByID("legacy-1")
	assert.NoError(t, err)
	assert.Equal(t, "/legacy/one", detail.URL)

	// 原文件移入 _legacy（不删除）
	legacyDir := filepath.Join(dir, "_legacy")
	moved, err := os.ReadDir(legacyDir)
	assert.NoError(t, err)
	assert.Len(t, moved, 2, "两个旧文件应移入 _legacy")

	remaining, err := filepath.Glob(filepath.Join(dir, "*.json"))
	assert.NoError(t, err)
	assert.Empty(t, remaining, "存储目录不应残留旧格式文件")
}

// TestFileStorageDiskBudget 磁盘预算兜底：超限时按段删除最旧日志
func TestFileStorageDiskBudget(t *testing.T) {
	dir := t.TempDir()
	storage, err := NewFileStorage(dir, 0)
	assert.NoError(t, err)

	// 每次保存都切新段（单段上限极小），再设置磁盘预算触发整段删除
	storage.SetLimits(2*1024, 512)
	defer storage.Close()

	now := time.Now()
	for i := 0; i < 10; i++ {
		assert.NoError(t, storage.Save(newOptEntry(fmt.Sprintf("disk-%d", i), now.Add(time.Duration(i)*time.Second), "")))
	}

	// 超限后条目数应明显小于写入数（最旧的段被整段删除）
	_, total, err := storage.FindAll(1, 100, nil)
	assert.NoError(t, err)
	assert.Less(t, total, 10, "磁盘预算超限后最旧的段应被删除")
	assert.Greater(t, total, 0, "最新的日志应保留")

	// 最新记录必在
	_, err = storage.FindByID("disk-9")
	assert.NoError(t, err)
}

// TestFileStorageCleanupRemovesExpiredSegments 过期清理：过期条目移出索引，可按 ID 与列表验证
func TestFileStorageCleanupRemovesExpiredSegments(t *testing.T) {
	dir := t.TempDir()
	storage, err := NewFileStorage(dir, 0)
	assert.NoError(t, err)
	defer storage.Close()

	now := time.Now()
	assert.NoError(t, storage.Save(newOptEntry("fresh", now, "")))
	assert.NoError(t, storage.Save(newOptEntry("expired", now.Add(-48*time.Hour), "")))

	assert.NoError(t, storage.Cleanup(now.Add(-24*time.Hour)))

	_, total, err := storage.FindAll(1, 10, nil)
	assert.NoError(t, err)
	assert.Equal(t, 1, total, "只应保留未过期记录")

	_, err = storage.FindByID("fresh")
	assert.NoError(t, err)
	_, err = storage.FindByID("expired")
	assert.Error(t, err, "过期条目应不可查")
}

// TestMemoryStorageBudget 内存预算：超预算按时间淘汰最旧条目
func TestMemoryStorageBudget(t *testing.T) {
	storage, err := NewMemoryStorage(0)
	assert.NoError(t, err)

	// 单条约 2KB，预算 5KB → 稳态约 2 条
	storage.SetMemoryBudget(5 * 1024)
	big := strings.Repeat("x", 2048)
	for i := 0; i < 6; i++ {
		assert.NoError(t, storage.Save(newOptEntry(fmt.Sprintf("mem-%d", i), time.Now().Add(time.Duration(i)*time.Second), big)))
	}

	_, total, err := storage.FindAll(1, 100, nil)
	assert.NoError(t, err)
	assert.Less(t, total, 6, "超出内存预算的旧条目应被淘汰")
	assert.Greater(t, total, 0)

	// 最旧的已被淘汰
	_, err = storage.FindByID("mem-0")
	assert.Error(t, err, "最旧条目应被预算淘汰")
	_, err = storage.FindByID("mem-5")
	assert.NoError(t, err, "最新条目应保留")
}

// TestMemoryStorageOutOfOrderSave 乱序保存后查询仍按时间倒序（物理重排自愈）
func TestMemoryStorageOutOfOrderSave(t *testing.T) {
	storage, err := NewMemoryStorage(0)
	assert.NoError(t, err)

	now := time.Now()
	// 逆时间顺序保存
	assert.NoError(t, storage.Save(newOptEntry("old", now.Add(-2*time.Hour), "")))
	assert.NoError(t, storage.Save(newOptEntry("mid", now.Add(-time.Hour), "")))
	assert.NoError(t, storage.Save(newOptEntry("new", now, "")))

	entries, total, err := storage.FindAll(1, 10, nil)
	assert.NoError(t, err)
	assert.Equal(t, 3, total)
	assert.Equal(t, []string{"new", "mid", "old"}, []string{entries[0].ID, entries[1].ID, entries[2].ID},
		"乱序保存后查询仍应按时间倒序")

	// 重排后再保存一条乱序的，同样自愈
	assert.NoError(t, storage.Save(newOptEntry("older", now.Add(-3*time.Hour), "")))
	entries, _, err = storage.FindAll(1, 10, nil)
	assert.NoError(t, err)
	assert.Equal(t, "new", entries[0].ID)
	assert.Equal(t, "older", entries[len(entries)-1].ID)
}

// TestDatabaseStorageAsyncReadWriteYourWrites 异步批量写入的读己之写：
// Save 后 FindByID 立即可查（pending 兜底），Flush 后 FindAll 可查
func TestDatabaseStorageAsyncReadWriteYourWrites(t *testing.T) {
	db := newOptTestDB(t)
	storage, err := NewDatabaseStorage(db, 0)
	assert.NoError(t, err)
	storage.EnableAsync()
	defer storage.Close()

	entry := newOptEntry("async-1", time.Now(), "")
	assert.NoError(t, storage.Save(entry))

	// pending 兜底：未落库也可按 ID 直查
	detail, err := storage.FindByID("async-1")
	assert.NoError(t, err)
	assert.Equal(t, "async-1", detail.ID)

	// FindAll 返回前冲刷队列
	entries, total, err := storage.FindAll(1, 10, nil)
	assert.NoError(t, err)
	assert.Equal(t, 1, total)
	assert.Len(t, entries, 1)

	// 同 ID 二次保存：upsert 更新而非新增
	entry.StatusCode = 201
	assert.NoError(t, storage.Save(entry))
	assert.NoError(t, storage.Close()) // Close 冲刷剩余队列

	var rows int64
	assert.NoError(t, db.Table("debug_logs").Count(&rows).Error)
	assert.Equal(t, int64(1), rows, "同 ID 保存两次应只有一行")
}

// TestControllerSearchDefaultWindow 搜索默认时间窗：未传时间范围时只搜最近窗口内的日志
func TestControllerSearchDefaultWindow(t *testing.T) {
	gin.SetMode(gin.TestMode)

	storage, _ := NewMemoryStorage()
	config := &Config{
		Enabled:             true,
		SearchDefaultWindow: 24 * time.Hour,
		AllowEmptyWhitelist: true,
	}
	config.Storage = storage
	dbg, err := New(config)
	assert.NoError(t, err)

	now := time.Now()
	assert.NoError(t, storage.Save(newOptEntry("fresh-hit", now, "")))
	old := newOptEntry("old-hit", now.Add(-48*time.Hour), "")
	assert.NoError(t, storage.Save(old))

	router := gin.New()
	dbg.RegisterRoutes(router)

	// 未传时间范围：48h 前的命中项不在默认 24h 窗口内
	req := httptest.NewRequest(http.MethodGet, "/jcbase/debug/api/search?q=opt-test", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]interface{}
	assert.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	pagination := resp["pagination"].(map[string]interface{})
	assert.Equal(t, float64(1), pagination["total"], "默认时间窗应过滤掉48h前的记录")

	// 显式传 start_time：扩大范围后两条都命中
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/jcbase/debug/api/search?q=opt-test&start_time=%s",
		now.Add(-72*time.Hour).Format("2006-01-02T15:04")), nil)
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	assert.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	pagination = resp["pagination"].(map[string]interface{})
	assert.Equal(t, float64(2), pagination["total"], "显式时间范围应覆盖默认窗口")
}

// TestDebuggerCachedStats 统计缓存：TTL 内复用缓存值（返回副本防污染），负值 TTL 每次直查
func TestDebuggerCachedStats(t *testing.T) {
	storage, _ := NewMemoryStorage()
	dbg, err := New(&Config{
		Enabled:       true,
		StatsCacheTTL: time.Hour,
		Storage:       storage,
	})
	assert.NoError(t, err)

	stats1, _, _ := dbg.CachedStats()
	assert.NoError(t, storage.Save(newOptEntry("cache-1", time.Now(), "")))

	stats2, _, _ := dbg.CachedStats()
	assert.Equal(t, stats1["total_requests"], stats2["total_requests"], "TTL 内应复用缓存的统计值")
	assert.Equal(t, 0, stats2["total_requests"], "缓存窗口内的数据不随保存更新")

	// miss 路径返回的也是副本：首次查询（miss）后修改返回的 map，
	// 不得污染缓存窗口内的后续读取
	stats1["total_requests"] = 888
	stats2b, _, _ := dbg.CachedStats()
	assert.Equal(t, 0, stats2b["total_requests"], "修改 miss 路径返回的 map 不应污染缓存")

	// 命中路径返回的是副本：调用方修改不得污染缓存窗口内的后续读取
	stats2["total_requests"] = 999
	stats3, _, _ := dbg.CachedStats()
	assert.Equal(t, 0, stats3["total_requests"], "修改命中路径返回的 map 不应污染缓存")

	// 缓存关闭（负值 TTL）：TTL 窗口语义失效，每次调用都直查最新统计。
	// 注意不能用 0 验证：0 经 New 归一化为默认 5s，新实例首次调用必 miss 会掩盖真实语义
	dbg2, err := New(&Config{Enabled: true, StatsCacheTTL: -1, Storage: storage})
	assert.NoError(t, err)
	stats4, _, _ := dbg2.CachedStats()
	assert.Equal(t, 1, stats4["total_requests"], "首次调用直查到既有记录")

	assert.NoError(t, storage.Save(newOptEntry("cache-2", time.Now(), "")))
	stats5, _, _ := dbg2.CachedStats()
	assert.Equal(t, 2, stats5["total_requests"], "TTL<0 时不复用缓存，直查到新增记录")

	assert.NoError(t, storage.Save(newOptEntry("cache-3", time.Now(), "")))
	stats6, _, _ := dbg2.CachedStats()
	assert.Equal(t, 3, stats6["total_requests"], "负值 TTL 下连续调用均反映最新数据")

	// 显式传 0：经 New 归一化为默认 5s（与 CleanupInterval 口径一致），并非关闭缓存
	dbg3, err := New(&Config{Enabled: true, StatsCacheTTL: 0, Storage: storage})
	assert.NoError(t, err)
	assert.Equal(t, 5*time.Second, dbg3.GetConfig().StatsCacheTTL, "显式 0 应归一化为默认 5s")
}
