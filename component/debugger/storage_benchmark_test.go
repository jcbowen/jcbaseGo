package debugger

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"gorm.io/gorm"
)

// 存储优化重构的基准测试：对比重构前后「保存、列表翻页、搜索」随日志总量增长的开销。
// 运行方式：go test ./component/debugger/ -bench=BenchmarkStorage -benchmem -run=^$

// benchEntry 构造带 512B 正文的基准条目
func benchEntry(i int) *LogEntry {
	return &LogEntry{
		ID:          GenerateID(),
		Timestamp:   time.Now().Add(time.Duration(i) * time.Millisecond),
		Method:      "GET",
		URL:         fmt.Sprintf("/api/bench/%d", i%100),
		StatusCode:  200,
		Duration:    10 * time.Millisecond,
		ClientIP:    "192.168.1.1",
		UserAgent:   "bench-agent/1.0",
		RecordType:  "http",
		RequestBody: fmt.Sprintf(`{"page":%d,"filter":"keyword-%d","padding":"%s"}`, i, i%100, string(make([]byte, 480))),
	}
}

// seedStorage 向存储写入 n 条基准条目
func seedStorage(b *testing.B, storage Storage, n int) {
	b.Helper()
	for i := 0; i < n; i++ {
		if err := storage.Save(benchEntry(i)); err != nil {
			b.Fatalf("seed save failed: %v", err)
		}
	}
}

// BenchmarkStorageSaveFile 文件存储单条保存（追加写 + 索引更新）
func BenchmarkStorageSaveFile(b *testing.B) {
	storage, err := NewFileStorage(b.TempDir(), 0)
	assert.NoError(b, err)
	defer storage.Close()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := storage.Save(benchEntry(i)); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkStorageSaveMemory 内存存储单条保存
func BenchmarkStorageSaveMemory(b *testing.B) {
	storage, err := NewMemoryStorage(0)
	assert.NoError(b, err)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := storage.Save(benchEntry(i)); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkStorageSaveDatabaseSync 数据库存储同步保存（sqlite 内存库，旧写入路径口径）
func BenchmarkStorageSaveDatabaseSync(b *testing.B) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	assert.NoError(b, err)
	storage, err := NewDatabaseStorage(db, 0)
	assert.NoError(b, err)
	defer storage.Close()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := storage.Save(benchEntry(i)); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkStorageSaveDatabaseAsync 数据库存储异步批量保存（100 条或 500ms 批量 upsert）
// 注意：sqlite 的 :memory: 库在连接池的不同连接上相互独立，后台协程拿到的连接里没有表，
// 故使用临时文件库
func BenchmarkStorageSaveDatabaseAsync(b *testing.B) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(b.TempDir(), "bench.db")), &gorm.Config{})
	assert.NoError(b, err)
	storage, err := NewDatabaseStorage(db, 0)
	assert.NoError(b, err)
	storage.EnableAsync()
	defer func() {
		storage.Close() // 冲刷队列计入总耗时
	}()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := storage.Save(benchEntry(i)); err != nil {
			b.Fatal(err)
		}
	}
}

// benchmarkList 按存储类型跑「总量 n 下的列表翻页」基准
func benchmarkList(b *testing.B, storage Storage, n int) {
	b.Helper()
	seedStorage(b, storage, n)
	if closer, ok := storage.(*FileStorage); ok {
		defer closer.Close()
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		entries, total, err := storage.FindAll(1, 20, nil)
		if err != nil {
			b.Fatal(err)
		}
		if total != n {
			b.Fatalf("total = %d, want %d", total, n)
		}
		if len(entries) != 20 {
			b.Fatalf("page size = %d, want 20", len(entries))
		}
	}
}

// BenchmarkStorageListFile_1000 文件存储列表翻页：1000 条总量
func BenchmarkStorageListFile_1000(b *testing.B) {
	storage, err := NewFileStorage(b.TempDir(), 0)
	assert.NoError(b, err)
	defer storage.Close()
	benchmarkList(b, storage, 1000)
}

// BenchmarkStorageListFile_10000 文件存储列表翻页：10000 条总量（索引路径，成本不随总量明显增长）
func BenchmarkStorageListFile_10000(b *testing.B) {
	storage, err := NewFileStorage(b.TempDir(), 0)
	assert.NoError(b, err)
	defer storage.Close()
	benchmarkList(b, storage, 10000)
}

// BenchmarkStorageListMemory_10000 内存存储列表翻页：10000 条总量
func BenchmarkStorageListMemory_10000(b *testing.B) {
	storage, err := NewMemoryStorage(0)
	assert.NoError(b, err)
	benchmarkList(b, storage, 10000)
}

// BenchmarkStorageListDatabase_10000 数据库存储列表翻页：10000 条总量（列表投影，不读正文）
func BenchmarkStorageListDatabase_10000(b *testing.B) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	assert.NoError(b, err)
	storage, err := NewDatabaseStorage(db, 0)
	assert.NoError(b, err)
	defer storage.Close()
	benchmarkList(b, storage, 10000)
}

// BenchmarkStorageSearchFile 文件存储关键词搜索（正文命中，需扫描候选行）
func BenchmarkStorageSearchFile(b *testing.B) {
	storage, err := NewFileStorage(b.TempDir(), 0)
	assert.NoError(b, err)
	defer storage.Close()
	seedStorage(b, storage, 5000)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, total, err := storage.Search("keyword-42", 1, 20, nil)
		if err != nil {
			b.Fatal(err)
		}
		if total != 50 { // keyword-N 每 100 条循环一次 → 5000/100
			b.Fatalf("total = %d, want 50", total)
		}
	}
}

// BenchmarkStorageStatsFile 文件存储统计（增量计数器 + 索引聚合，零磁盘 I/O）
func BenchmarkStorageStatsFile(b *testing.B) {
	storage, err := NewFileStorage(b.TempDir(), 0)
	assert.NoError(b, err)
	defer storage.Close()
	seedStorage(b, storage, 10000)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := storage.GetStats(); err != nil {
			b.Fatal(err)
		}
	}
}
