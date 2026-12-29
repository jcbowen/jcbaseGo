package helper

import (
	"encoding/json"
	"testing"
	"time"
)

// DurationCfg 供时长字段转换测试使用的结构体
type DurationCfg struct {
	Timeout time.Duration `json:"timeout"`
}

// TestMapToStruct_DurationString 测试 MapToStruct 对时长字段接收字符串值的支持：
// "300ms"/"168h" 等人类可读写法应正确解析为 time.Duration
// 函数名：TestMapToStruct_DurationString
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/helper/ -run TestMapToStruct_DurationString
func TestMapToStruct_DurationString(t *testing.T) {
	cfg := &DurationCfg{}
	data := map[string]interface{}{"timeout": "300ms"}
	if err := MapToStruct(data, cfg); err != nil {
		t.Fatalf("MapToStruct error: %v", err)
	}
	if cfg.Timeout != 300*time.Millisecond {
		t.Fatalf("期望 300ms，实际 %v", cfg.Timeout)
	}
}

// TestMapToStruct_DurationNumber 测试 MapToStruct 对时长字段接收数字值的兼容：
// 数字按纳秒解释（与 time.Duration 的 JSON 序列化口径一致），旧配置行为不变
// 函数名：TestMapToStruct_DurationNumber
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/helper/ -run TestMapToStruct_DurationNumber
func TestMapToStruct_DurationNumber(t *testing.T) {
	cfg := &DurationCfg{}
	// JSON 经 Unmarshal 到 map 后数字为 float64，模拟真实链路
	var data map[string]interface{}
	if err := json.Unmarshal([]byte(`{"timeout": 300000000000}`), &data); err != nil {
		t.Fatalf("json.Unmarshal error: %v", err)
	}
	if err := MapToStruct(data, cfg); err != nil {
		t.Fatalf("MapToStruct error: %v", err)
	}
	if cfg.Timeout != 300*time.Second {
		t.Fatalf("期望 300s（纳秒口径），实际 %v", cfg.Timeout)
	}
}

// TestMapToStruct_DurationInvalidString 测试时长字段收到非法字符串时的容错：
// 解析失败静默跳过、保持零值，与既有容错风格一致
// 函数名：TestMapToStruct_DurationInvalidString
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/helper/ -run TestMapToStruct_DurationInvalidString
func TestMapToStruct_DurationInvalidString(t *testing.T) {
	cfg := &DurationCfg{}
	data := map[string]interface{}{"timeout": "not-a-duration"}
	_ = MapToStruct(data, cfg)
	if cfg.Timeout != 0 {
		t.Fatalf("非法字符串应保持零值，实际 %v", cfg.Timeout)
	}
}

// TestParseDurationRaw_String 测试 ParseDurationRaw 对字符串写法的解析
// 函数名：TestParseDurationRaw_String
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/helper/ -run TestParseDurationRaw
func TestParseDurationRaw_String(t *testing.T) {
	d, ok, err := ParseDurationRaw(json.RawMessage(`"168h"`))
	if err != nil || !ok {
		t.Fatalf("期望解析成功，ok=%v err=%v", ok, err)
	}
	if d != 168*time.Hour {
		t.Fatalf("期望 168h，实际 %v", d)
	}
}

// TestParseDurationRaw_Number 测试 ParseDurationRaw 对数字写法的解析：按纳秒解释
// 函数名：TestParseDurationRaw_Number
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/helper/ -run TestParseDurationRaw
func TestParseDurationRaw_Number(t *testing.T) {
	d, ok, err := ParseDurationRaw(json.RawMessage(`604800000000000`))
	if err != nil || !ok {
		t.Fatalf("期望解析成功，ok=%v err=%v", ok, err)
	}
	if d != 7*24*time.Hour {
		t.Fatalf("期望 7 天（纳秒口径），实际 %v", d)
	}
}

// TestParseDurationRaw_Null 测试 ParseDurationRaw 对 null 的处理：视为未配置
// 函数名：TestParseDurationRaw_Null
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/helper/ -run TestParseDurationRaw
func TestParseDurationRaw_Null(t *testing.T) {
	for _, raw := range []json.RawMessage{nil, json.RawMessage(`null`)} {
		d, ok, err := ParseDurationRaw(raw)
		if err != nil || ok || d != 0 {
			t.Fatalf("null/缺失应返回 (0,false,nil)，实际 (%v,%v,%v)", d, ok, err)
		}
	}
}

// TestParseDurationRaw_Invalid 测试 ParseDurationRaw 对非法值的报错路径
// 函数名：TestParseDurationRaw_Invalid
// 参数：t *testing.T — 测试框架上下文
// 返回值：无
// 异常：无（断言失败由 testing 框架处理）
// 使用示例：go test ./component/helper/ -run TestParseDurationRaw
func TestParseDurationRaw_Invalid(t *testing.T) {
	if _, _, err := ParseDurationRaw(json.RawMessage(`"abc"`)); err == nil {
		t.Fatal("非法时长字符串应返回错误")
	}
	if _, _, err := ParseDurationRaw(json.RawMessage(`true`)); err == nil {
		t.Fatal("布尔值应返回错误")
	}
}
