package debugger

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/jcbowen/jcbaseGo/component/helper"
)

// TestConfigUnmarshalJSON_DurationString 测试 Config 反序列化对人类可读时长字符串的支持：
// "168h"/"24h" 等写法应正确解析为 time.Duration
// 函数名：TestConfigUnmarshalJSON_DurationString
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/debugger/ -run TestConfigUnmarshalJSON_DurationString
func TestConfigUnmarshalJSON_DurationString(t *testing.T) {
	var cfg Config
	data := `{"retention_period":"168h","cleanup_interval":"24h","stats_cache_ttl":"5s","search_default_window":"12h"}`
	assert.NoError(t, json.Unmarshal([]byte(data), &cfg))

	assert.Equal(t, 168*time.Hour, cfg.RetentionPeriod)
	assert.Equal(t, 24*time.Hour, cfg.CleanupInterval)
	assert.Equal(t, 5*time.Second, cfg.StatsCacheTTL)
	assert.Equal(t, 12*time.Hour, cfg.SearchDefaultWindow)
}

// TestConfigUnmarshalJSON_DurationNumber 测试旧版纳秒数字写法的兼容性：
// 数字按纳秒解释，与标准 json.Unmarshal 行为一致，旧配置零迁移成本
// 函数名：TestConfigUnmarshalJSON_DurationNumber
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/debugger/ -run TestConfigUnmarshalJSON_DurationNumber
func TestConfigUnmarshalJSON_DurationNumber(t *testing.T) {
	var cfg Config
	data := `{"retention_period":604800000000000,"cleanup_interval":86400000000000}`
	assert.NoError(t, json.Unmarshal([]byte(data), &cfg))

	assert.Equal(t, 7*24*time.Hour, cfg.RetentionPeriod)
	assert.Equal(t, 24*time.Hour, cfg.CleanupInterval)
}

// TestConfigUnmarshalJSON_NullAndMissing 测试 null 与缺失字段的跳过语义：
// 不赋值、不报错，交由 default 标签与 CheckAndSetDefault 兜底
// 函数名：TestConfigUnmarshalJSON_NullAndMissing
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/debugger/ -run TestConfigUnmarshalJSON_NullAndMissing
func TestConfigUnmarshalJSON_NullAndMissing(t *testing.T) {
	var cfg Config
	data := `{"retention_period":null}`
	assert.NoError(t, json.Unmarshal([]byte(data), &cfg))
	assert.Equal(t, time.Duration(0), cfg.RetentionPeriod, "null 应跳过赋值保持零值")
	assert.Equal(t, time.Duration(0), cfg.CleanupInterval, "缺失字段应保持零值")
}

// TestConfigUnmarshalJSON_InvalidDuration 测试非法时长值的报错路径：
// 解析失败返回错误，不做静默降级，避免配置笔误被无声吞掉
// 函数名：TestConfigUnmarshalJSON_InvalidDuration
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/debugger/ -run TestConfigUnmarshalJSON_InvalidDuration
func TestConfigUnmarshalJSON_InvalidDuration(t *testing.T) {
	var cfg Config
	err := json.Unmarshal([]byte(`{"retention_period":"abc"}`), &cfg)
	assert.Error(t, err)
}

// TestConfigUnmarshalJSON_MixedFields 测试时长字段与普通字段混合解析：
// 确保自定义 UnmarshalJSON 不影响其余字段的标准解析行为
// 函数名：TestConfigUnmarshalJSON_MixedFields
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/debugger/ -run TestConfigUnmarshalJSON_MixedFields
func TestConfigUnmarshalJSON_MixedFields(t *testing.T) {
	var cfg Config
	data := `{"enabled":true,"max_records":0,"retention_period":"72h","service_name":"iMe"}`
	assert.NoError(t, json.Unmarshal([]byte(data), &cfg))

	assert.True(t, cfg.Enabled)
	assert.Equal(t, 0, cfg.MaxRecords)
	assert.Equal(t, 72*time.Hour, cfg.RetentionPeriod)
	assert.Equal(t, "iMe", cfg.ServiceName)
}

// TestConfigUnmarshalJSON_ThenNormalize 测试字符串写法与 New 默认值归一化的衔接：
// 仅配置 retention_period 时，其余零值时长字段应经 CheckAndSetDefault 补齐默认值
// 函数名：TestConfigUnmarshalJSON_ThenNormalize
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/debugger/ -run TestConfigUnmarshalJSON_ThenNormalize
func TestConfigUnmarshalJSON_ThenNormalize(t *testing.T) {
	var cfg Config
	assert.NoError(t, json.Unmarshal([]byte(`{"retention_period":"168h"}`), &cfg))
	assert.NoError(t, helper.CheckAndSetDefault(&cfg))

	assert.Equal(t, 168*time.Hour, cfg.RetentionPeriod)
	assert.Equal(t, 24*time.Hour, cfg.CleanupInterval, "零值应归一化为默认 24h")
	assert.Equal(t, 5*time.Second, cfg.StatsCacheTTL, "零值应归一化为默认 5s")
}
