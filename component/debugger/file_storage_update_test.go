package debugger

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"gorm.io/gorm"
)

// writeTestSegment 在指定目录手工构造一个段文件（正文 + 索引）
// 用于精确复现「idx 残留」「孤儿行」等崩溃中间态，验证恢复去重不变量
//
// 参数：
//   - t: 测试对象
//   - dir: 存储目录
//   - name: 段名（不含扩展名）
//   - entries: 依次写入的条目（全部写入正文，仅前 coveredCount 条写入索引）
//   - coveredCount: 索引覆盖的条目数，其余条目成为孤儿行
func writeTestSegment(t *testing.T, dir, name string, entries []LogEntry, coveredCount int) {
	t.Helper()

	dataFile, err := os.OpenFile(filepath.Join(dir, name+".ndjson"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	assert.NoError(t, err)
	defer dataFile.Close()

	var idxLines [][]byte
	var offset int64
	for i := range entries {
		line, err := json.Marshal(&entries[i])
		assert.NoError(t, err)
		line = append(line, '\n')
		_, err = dataFile.Write(line)
		assert.NoError(t, err)

		if i < coveredCount {
			ie := &fileIndexEntry{
				ID:         entries[i].ID,
				Timestamp:  entries[i].Timestamp,
				Segment:    name,
				Offset:     offset,
				Length:     int32(len(line) - 1),
				RecordType: entries[i].RecordType,
				Status:     entries[i].Status,
			}
			idxLine, err := json.Marshal(ie)
			assert.NoError(t, err)
			idxLines = append(idxLines, idxLine)
		}
		offset += int64(len(line))
	}

	idxFile, err := os.OpenFile(filepath.Join(dir, name+".idx"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	assert.NoError(t, err)
	defer idxFile.Close()
	for _, line := range idxLines {
		_, err := idxFile.Write(append(line, '\n'))
		assert.NoError(t, err)
	}
}

// TestFileStorageUpdateAcrossSegmentsRestart 问题1回归：
// 同 ID 更新跨段后（running 在段A、completed 在段B），重启恢复不得出现重复条目
// 或过期的 running 状态复活
func TestFileStorageUpdateAcrossSegmentsRestart(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "debugger_update_restart")
	assert.NoError(t, err)
	defer os.RemoveAll(tempDir)

	fs, err := NewFileStorage(tempDir, 0)
	assert.NoError(t, err)
	// 单段大小上限设为 1 字节：每次保存都切段，构造跨段更新
	fs.SetLimits(0, 1)

	now := time.Now()
	entry := &LogEntry{ID: "p1", Timestamp: now, RecordType: "process", ProcessID: "p1", ProcessName: "job", Status: "running"}
	assert.NoError(t, fs.Save(entry))

	update := &LogEntry{ID: "p1", Timestamp: now.Add(time.Second), RecordType: "process", ProcessID: "p1", ProcessName: "job", Status: "completed"}
	assert.NoError(t, fs.Save(update))
	assert.NoError(t, fs.Close())

	// 重启恢复
	reopened, err := NewFileStorage(tempDir, 0)
	assert.NoError(t, err)
	defer reopened.Close()

	_, total, err := reopened.FindAll(1, 10, nil)
	assert.NoError(t, err)
	assert.Equal(t, 1, total, "重启后同 ID 条目不应重复")

	got, err := reopened.FindByID("p1")
	assert.NoError(t, err)
	assert.Equal(t, "completed", got.Status, "重启后应保留最新状态")

	_, runningTotal, err := reopened.FindAll(1, 10, map[string]interface{}{"process_status": "running"})
	assert.NoError(t, err)
	assert.Equal(t, 0, runningTotal, "过期的 running 状态不应复活")
}

// TestFileStorageZeroRefSegmentReclaimed 问题2回归：
// 更新导致旧段引用归零后，段文件应立即回收，segment_count 不应虚高
func TestFileStorageZeroRefSegmentReclaimed(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "debugger_zero_ref")
	assert.NoError(t, err)
	defer os.RemoveAll(tempDir)

	fs, err := NewFileStorage(tempDir, 0)
	assert.NoError(t, err)
	fs.SetLimits(0, 1)

	now := time.Now()
	entry := &LogEntry{ID: "p1", Timestamp: now, RecordType: "process", ProcessID: "p1", Status: "running"}
	assert.NoError(t, fs.Save(entry))

	update := &LogEntry{ID: "p1", Timestamp: now.Add(time.Second), RecordType: "process", ProcessID: "p1", Status: "completed"}
	assert.NoError(t, fs.Save(update))

	dataFiles, err := filepath.Glob(filepath.Join(tempDir, "*.ndjson"))
	assert.NoError(t, err)
	assert.Len(t, dataFiles, 1, "引用归零的旧段文件应被回收")

	stats, err := fs.GetStats()
	assert.NoError(t, err)
	assert.Equal(t, 1, stats["segment_count"], "segment_count 不应包含已回收的段")

	assert.NoError(t, fs.Close())
}

// TestFileStorageDiskBudgetKeepsCurrentSegment 问题3回归：
// 磁盘预算超限且当前段是唯一可删目标时，不得删除正在写入的当前段（静默丢日志）
func TestFileStorageDiskBudgetKeepsCurrentSegment(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "debugger_budget_cur")
	assert.NoError(t, err)
	defer os.RemoveAll(tempDir)

	fs, err := NewFileStorage(tempDir, 0)
	assert.NoError(t, err)
	// 磁盘预算 1 字节：任何条目都超限，且预算循环会优先瞄准最旧段（即当前段）
	fs.SetLimits(1, 0)

	entry := &LogEntry{ID: "e1", Timestamp: time.Now(), RecordType: "http", URL: "/api/x"}
	assert.NoError(t, fs.Save(entry))

	got, err := fs.FindByID("e1")
	assert.NoError(t, err, "超预算时当前段的条目不能被静默删除")
	assert.NotNil(t, got)
	assert.NoError(t, fs.Close())

	// 关闭后数据必须仍然可读（文件确实落盘，未随预算被删）
	reopened, err := NewFileStorage(tempDir, 0)
	assert.NoError(t, err)
	defer reopened.Close()

	_, err = reopened.FindByID("e1")
	assert.NoError(t, err, "重启后当前段数据应完整保留")
}

// TestFileStorageRecoveryDedupByID 问题1的兜底不变量回归：
// 恢复阶段按 ID 去重（段名升序 = 时间升序，后写胜），覆盖崩溃在任意中间态
func TestFileStorageRecoveryDedupByID(t *testing.T) {
	now := time.Now()
	old := LogEntry{ID: "p1", Timestamp: now, RecordType: "process", ProcessID: "p1", Status: "running"}
	newer := LogEntry{ID: "p1", Timestamp: now.Add(time.Second), RecordType: "process", ProcessID: "p1", Status: "completed"}

	t.Run("跨段去重", func(t *testing.T) {
		tempDir, err := os.MkdirTemp("", "debugger_dedup_cross")
		assert.NoError(t, err)
		defer os.RemoveAll(tempDir)

		writeTestSegment(t, tempDir, "logs-a", []LogEntry{old}, 1)
		writeTestSegment(t, tempDir, "logs-b", []LogEntry{newer}, 1)

		fs, err := NewFileStorage(tempDir, 0)
		assert.NoError(t, err)
		defer fs.Close()

		_, total, err := fs.FindAll(1, 10, nil)
		assert.NoError(t, err)
		assert.Equal(t, 1, total, "跨段同 ID 残留行应被去重")

		got, err := fs.FindByID("p1")
		assert.NoError(t, err)
		assert.Equal(t, "completed", got.Status, "应保留更晚段中的最新状态")

		// 残留行所在段引用归零后，恢复阶段应回收其文件
		dataFiles, err := filepath.Glob(filepath.Join(tempDir, "*.ndjson"))
		assert.NoError(t, err)
		assert.Len(t, dataFiles, 1, "仅含被去重剔除行的段文件应被回收")
	})

	t.Run("段内去重", func(t *testing.T) {
		tempDir, err := os.MkdirTemp("", "debugger_dedup_inseg")
		assert.NoError(t, err)
		defer os.RemoveAll(tempDir)

		// 当前段 idx 无法即时重写时，同段内会存在同 ID 两行 idx，恢复时保留末行
		writeTestSegment(t, tempDir, "logs-a", []LogEntry{old, newer}, 2)

		fs, err := NewFileStorage(tempDir, 0)
		assert.NoError(t, err)
		defer fs.Close()

		_, total, err := fs.FindAll(1, 10, nil)
		assert.NoError(t, err)
		assert.Equal(t, 1, total, "段内同 ID 多行应被去重")

		got, err := fs.FindByID("p1")
		assert.NoError(t, err)
		assert.Equal(t, "completed", got.Status)
	})

	t.Run("孤儿行复活被去重兜底", func(t *testing.T) {
		tempDir, err := os.MkdirTemp("", "debugger_dedup_orphan")
		assert.NoError(t, err)
		defer os.RemoveAll(tempDir)

		// 段A：索引只覆盖旧行，末尾残留同 ID 的孤儿行（idx 重写后恰好缺失末行时的复活场景）；
		// 段B：含最新状态。恢复后应只保留段B的 completed
		writeTestSegment(t, tempDir, "logs-a", []LogEntry{old, newer}, 1)
		writeTestSegment(t, tempDir, "logs-b", []LogEntry{newer}, 1)

		fs, err := NewFileStorage(tempDir, 0)
		assert.NoError(t, err)
		defer fs.Close()

		_, total, err := fs.FindAll(1, 10, nil)
		assert.NoError(t, err)
		assert.Equal(t, 1, total, "孤儿行复活后应被跨段去重剔除")

		got, err := fs.FindByID("p1")
		assert.NoError(t, err)
		assert.Equal(t, "completed", got.Status)
	})
}

// TestDatabaseStorageAsyncSaveSnapshot 问题4回归：
// 异步模式下落库数据应为 Save 时刻的快照，调用方 Save 后继续修改原对象
// （EndProcess 模式）或修改 FindByID 返回的副本，都不应影响落库结果
func TestDatabaseStorageAsyncSaveSnapshot(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "debugger_db_snapshot")
	assert.NoError(t, err)
	defer os.RemoveAll(tempDir)

	// 异步协程的池化连接不共享 :memory: 库，必须用文件库
	db, err := gorm.Open(sqlite.Open(filepath.Join(tempDir, "test.db")), &gorm.Config{})
	assert.NoError(t, err)

	ds, err := NewDatabaseStorage(db, 0)
	assert.NoError(t, err)
	ds.EnableAsync()
	defer ds.Close()

	entry := &LogEntry{ID: "x1", Timestamp: time.Now(), RecordType: "http", URL: "/api/a", Status: "running"}
	assert.NoError(t, ds.Save(entry))

	// 读己之写：批量窗口内 pending 命中
	got, err := ds.FindByID("x1")
	assert.NoError(t, err)
	assert.Equal(t, "running", got.Status)

	// 模拟 EndProcess：Save 后调用方继续修改原对象与返回副本
	entry.Status = "completed"
	entry.URL = "/api/b"
	if got2, err := ds.FindByID("x1"); err == nil {
		got2.Status = "cancelled"
	}

	ds.Flush()

	row, err := ds.FindByID("x1")
	assert.NoError(t, err)
	assert.Equal(t, "running", row.Status, "落库应为 Save 时刻的快照")
	assert.Equal(t, "/api/a", row.URL, "落库应为 Save 时刻的快照")
}

// TestDatabaseStorageAsyncConcurrentSaveFindByID 问题4的并发回归（配合 -race）：
// 多协程执行「Save → FindByID → 原地改字段 → 再 Save」的 EndProcess 模式，
// 共享指针实现会在数据竞争下被 -race 捕获
func TestDatabaseStorageAsyncConcurrentSaveFindByID(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "debugger_db_race")
	assert.NoError(t, err)
	defer os.RemoveAll(tempDir)

	db, err := gorm.Open(sqlite.Open(filepath.Join(tempDir, "test.db")), &gorm.Config{})
	assert.NoError(t, err)

	ds, err := NewDatabaseStorage(db, 0)
	assert.NoError(t, err)
	ds.EnableAsync()
	defer ds.Close()

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			id := fmt.Sprintf("p-%d", n)
			entry := &LogEntry{ID: id, Timestamp: time.Now(), RecordType: "process", ProcessID: id, Status: "running"}
			if err := ds.Save(entry); err != nil {
				t.Errorf("保存失败: %v", err)
				return
			}
			for k := 0; k < 5; k++ {
				got, err := ds.FindByID(id)
				if err != nil {
					continue
				}
				got.Status = "completed"
				if err := ds.Save(got); err != nil {
					t.Errorf("更新失败: %v", err)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	ds.Flush()

	for i := 0; i < 32; i++ {
		row, err := ds.FindByID(fmt.Sprintf("p-%d", i))
		assert.NoError(t, err)
		assert.Equal(t, "completed", row.Status)
	}
}
