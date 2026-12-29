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

// TestMarshalDuration 测试紧凑分解式格式的各形态边界：
// 混合单位跳零（"12h32m"）、整除省零尾（"168h"）、亚秒组合（"1s500ms"）、负值与零值
// 函数名：TestMarshalDuration
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/debugger/ -run TestMarshalDuration
func TestMarshalDuration(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{0, "0s"},
		{12*time.Hour + 32*time.Minute, "12h32m"}, // 混合单位、零秒项省略
		{168 * time.Hour, "168h"},                 // 整除省零尾（官方格式为 "168h0m0s"）
		{90 * time.Minute, "1h30m"},               // 非整小时分解
		{time.Hour + 2*time.Second, "1h2s"},       // 跳跃中间单位
		{5 * time.Second, "5s"},
		{500 * time.Millisecond, "500ms"},
		{time.Second + 500*time.Millisecond, "1s500ms"},
		{1500 * time.Microsecond, "1ms500us"},
		{250 * time.Nanosecond, "250ns"},
		{-90 * time.Minute, "-1h30m"}, // 负值
	}
	for _, c := range cases {
		got := marshalDuration(c.in)
		if got != c.want {
			t.Errorf("marshalDuration(%v) = %q, want %q", c.in, got, c.want)
			continue
		}
		// 每个输出必须能被 ParseDuration 无损还原（互逆性保证 round-trip）
		if back, err := time.ParseDuration(got); err != nil || back != c.in {
			t.Errorf("marshalDuration(%v) = %q 不可逆: ParseDuration = %v, err = %v", c.in, got, back, err)
		}
	}
}

// TestConfigMarshalJSON_DurationString 测试 Marshal 侧的对称输出：
// 4 个时长字段序列化为 "168h" 等人类可读字符串，而非纳秒整数
// 函数名：TestConfigMarshalJSON_DurationString
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/debugger/ -run TestConfigMarshalJSON_DurationString
func TestConfigMarshalJSON_DurationString(t *testing.T) {
	cfg := Config{
		Enabled:             true,
		RetentionPeriod:     168 * time.Hour,
		CleanupInterval:     24 * time.Hour,
		StatsCacheTTL:       5 * time.Second,
		SearchDefaultWindow: 12 * time.Hour,
	}
	b, err := json.Marshal(cfg)
	assert.NoError(t, err)

	var raw map[string]interface{}
	assert.NoError(t, json.Unmarshal(b, &raw))
	assert.Equal(t, "168h", raw["retention_period"], "Marshal 应输出人类可读字符串")
	assert.Equal(t, "24h", raw["cleanup_interval"])
	assert.Equal(t, "5s", raw["stats_cache_ttl"])
	assert.Equal(t, "12h", raw["search_default_window"])
	assert.Equal(t, true, raw["enabled"], "其余字段应走标准序列化")
}

// TestConfigMarshalUnmarshalRoundTrip 测试完整往返无损：
// Config → Marshal(字符串) → Unmarshal(解析字符串) → 字段值一致
// 函数名：TestConfigMarshalUnmarshalRoundTrip
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/debugger/ -run TestConfigMarshalUnmarshalRoundTrip
func TestConfigMarshalUnmarshalRoundTrip(t *testing.T) {
	cfg := Config{
		Enabled:             true,
		MaxRecords:          100,
		ServiceName:         "iMe",
		RetentionPeriod:     168 * time.Hour,
		CleanupInterval:     24 * time.Hour,
		StatsCacheTTL:       5 * time.Second,
		SearchDefaultWindow: -1 * time.Hour, // 负值语义（不限定）必须可逆
	}
	b, err := json.Marshal(cfg)
	assert.NoError(t, err)

	var back Config
	assert.NoError(t, json.Unmarshal(b, &back))
	assert.Equal(t, cfg.RetentionPeriod, back.RetentionPeriod)
	assert.Equal(t, cfg.CleanupInterval, back.CleanupInterval)
	assert.Equal(t, cfg.StatsCacheTTL, back.StatsCacheTTL)
	assert.Equal(t, cfg.SearchDefaultWindow, back.SearchDefaultWindow)
	assert.Equal(t, cfg.Enabled, back.Enabled)
	assert.Equal(t, cfg.MaxRecords, back.MaxRecords)
	assert.Equal(t, cfg.ServiceName, back.ServiceName)
}

// TestConfigMarshalJSON_ZeroDurationRoundTrip 测试零值的可逆性：
// 未配置的时长字段 Marshal 输出 "0s"，Unmarshal 后保持零值，
// 交由 CheckAndSetDefault 归一化为默认值（不影响默认值机制）
// 函数名：TestConfigMarshalJSON_ZeroDurationRoundTrip
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/debugger/ -run TestConfigMarshalJSON_ZeroDurationRoundTrip
func TestConfigMarshalJSON_ZeroDurationRoundTrip(t *testing.T) {
	cfg := Config{Enabled: true}
	b, err := json.Marshal(cfg)
	assert.NoError(t, err)

	var raw map[string]interface{}
	assert.NoError(t, json.Unmarshal(b, &raw))
	assert.Equal(t, "0s", raw["retention_period"])

	var back Config
	assert.NoError(t, json.Unmarshal(b, &back))
	assert.Equal(t, time.Duration(0), back.RetentionPeriod, "零值往返后应保持零值")

	cfg = back
	assert.NoError(t, helper.CheckAndSetDefault(&cfg))
	assert.Equal(t, 168*time.Hour, cfg.RetentionPeriod, "零值经默认值机制归一化")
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
