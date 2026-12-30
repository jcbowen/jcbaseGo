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
