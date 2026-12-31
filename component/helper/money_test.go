package helper

import (
	"math"
	"testing"
)

// TestMoneySubtractSameAmount 验证元换算为厘后可以等额扣减。
func TestMoneySubtractSameAmount(t *testing.T) {
	for _, input := range []any{"2.01", 2.01} {
		m := Money(input).Subtract(Money(int64(2010)))
		if m.GetError() != nil || m.Amount != 0 {
			t.Errorf("Money(%T %v) 扣减 2010 厘后余额为 %d，错误为 %v", input, input, m.Amount, m.GetError())
		}
	}
}

// TestMoneySetAmount 覆盖不同输入单位、向零截断和厘的取值边界。
func TestMoneySetAmount(t *testing.T) {
	tests := []struct {
		input any
		want  int64
	}{
		{int64(2010), 2010},
		{"0", 0},
		{"1e-10000000", 0},
		{" 2.01e0 ", 2010},
		{"1.001", 1001},
		{-1.001, -1001},
		{"2.0109", 2010},
		{-2.0109, -2010},
		{"0.00099999999999999999", 0},
		{"9223372036854775.807", math.MaxInt64},
		{"-9223372036854775.808", math.MinInt64},
	}
	for _, tt := range tests {
		m := Money(int64(42)).SetAmount(tt.input)
		if m.GetError() != nil || m.Amount != tt.want {
			t.Errorf("Money(%v) = %d 厘，错误为 %v，期望 %d 厘", tt.input, m.Amount, m.GetError(), tt.want)
		}
	}
}

// TestMoneyInvalidAmount 验证无效输入不会覆盖原金额。
func TestMoneyInvalidAmount(t *testing.T) {
	for _, input := range []any{"1/2", "NaN", math.Inf(1), "9223372036854775.808", "-9223372036854775.809"} {
		m := Money(int64(42)).SetAmount(input)
		if m.GetError() == nil || m.Amount != 42 {
			t.Errorf("SetAmount(%v) 后金额为 %d，错误为 %v", input, m.Amount, m.GetError())
		}
	}
}

// TestMoneyMultiply 覆盖乘法的浮点表示误差修复与向零截断语义。
// 100x0.29、100x0.57、100x0.58 在纯 float64 乘法+截断下会少算 1 厘。
func TestMoneyMultiply(t *testing.T) {
	tests := []struct {
		amount int64
		factor float64
		want   int64
	}{
		{100, 0.29, 29},   // 浮点误差修复用例
		{100, 0.57, 57},   // 浮点误差修复用例
		{100, 0.58, 58},   // 浮点误差修复用例
		{2010, 0.1, 201},  // 常见折扣
		{-100, 0.29, -29}, // 负数向零截断
		{1000, 0.0015, 1}, // 真分数 1.5 厘，向零截断为 1
		{1000, 0, 0},      // 零因子
		{-1000, 0, 0},     // 负数乘零
	}
	for _, tt := range tests {
		m := Money(tt.amount).Multiply(tt.factor)
		if m.GetError() != nil || m.Amount != tt.want {
			t.Errorf("Money(%d).Multiply(%v) = %d 厘，错误为 %v，期望 %d 厘", tt.amount, tt.factor, m.Amount, m.GetError(), tt.want)
		}
	}
}

// TestMoneyMultiplyInvalidFactor 验证 Inf/NaN 因子不覆盖原金额。
func TestMoneyMultiplyInvalidFactor(t *testing.T) {
	for _, factor := range []float64{math.Inf(1), math.Inf(-1), math.NaN()} {
		m := Money(int64(42)).Multiply(factor)
		if m.GetError() == nil || m.Amount != 42 {
			t.Errorf("Multiply(%v) 后金额为 %d，错误为 %v", factor, m.Amount, m.GetError())
		}
	}
}

// TestMoneyDivide 覆盖除法的浮点表示误差修复与向零截断语义。
func TestMoneyDivide(t *testing.T) {
	tests := []struct {
		amount  int64
		divisor float64
		want    int64
	}{
		{2010, 0.1, 20100},
		{1000, 3, 333},    // 商 333.33... 向零截断
		{-1000, 3, -333},  // 负数向零截断
		{1000, 0.7, 1428}, // 商 1428.57... 向零截断
	}
	for _, tt := range tests {
		m := Money(tt.amount).Divide(tt.divisor)
		if m.GetError() != nil || m.Amount != tt.want {
			t.Errorf("Money(%d).Divide(%v) = %d 厘，错误为 %v，期望 %d 厘", tt.amount, tt.divisor, m.Amount, m.GetError(), tt.want)
		}
	}
}

// TestMoneyDivideByZero 验证除零报错且不覆盖原金额。
func TestMoneyDivideByZero(t *testing.T) {
	m := Money(int64(42)).Divide(0)
	if m.GetError() == nil || m.Amount != 42 {
		t.Errorf("Divide(0) 后金额为 %d，错误为 %v", m.Amount, m.GetError())
	}
}

// TestMoneyDivideInvalidDivisor 验证 Inf/NaN 除数不覆盖原金额（与 Multiply 侧对齐）。
func TestMoneyDivideInvalidDivisor(t *testing.T) {
	for _, divisor := range []float64{math.Inf(1), math.Inf(-1), math.NaN()} {
		m := Money(int64(42)).Divide(divisor)
		if m.GetError() == nil || m.Amount != 42 {
			t.Errorf("Divide(%v) 后金额为 %d，错误为 %v", divisor, m.Amount, m.GetError())
		}
	}
}

// TestMoneyDivideOutOfRange 验证除法结果超出 int64 范围时报错且不覆盖原金额。
// 微小除数（1e-320）会把分母放大 10^320 倍，同样触达溢出分支。
func TestMoneyDivideOutOfRange(t *testing.T) {
	tests := []struct {
		amount  int64
		divisor float64
	}{
		{math.MaxInt64, 0.5},
		{1000, 1e-320},
	}
	for _, tt := range tests {
		m := Money(tt.amount).Divide(tt.divisor)
		if m.GetError() == nil || m.Amount != tt.amount {
			t.Errorf("Money(%d).Divide(%v) 溢出后金额为 %d，错误为 %v", tt.amount, tt.divisor, m.Amount, m.GetError())
		}
	}
}

// TestMoneyMultiplyOutOfRange 验证乘法结果超出 int64 范围时报错且不覆盖原金额。
func TestMoneyMultiplyOutOfRange(t *testing.T) {
	m := Money(int64(math.MaxInt64)).Multiply(2)
	if m.GetError() == nil || m.Amount != math.MaxInt64 {
		t.Errorf("Multiply(2) 溢出后金额为 %d，错误为 %v", m.Amount, m.GetError())
	}
}
