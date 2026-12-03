package helper

import "testing"

func TestMaskPhone(t *testing.T) {
	cases := map[string]string{
		"13812345678": "138****5678",
		"1381234":     "1*****4",
		"138":         "1*8",
		"12":          "12",
		"":            "",
	}
	for in, want := range cases {
		if got := MaskPhone(in); got != want {
			t.Errorf("MaskPhone(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMaskIdCard(t *testing.T) {
	cases := map[string]string{
		// 18 位：保留前 3 位地区码 + 出生年月（第 7-12 位）
		"110101199001011234": "110***199001******",
		// 15 位：保留前 3 位地区码 + 出生年月（第 7-10 位）
		"110101990101123": "110***9901*****",
		// 其他长度：保留前 3 位，其余打码
		"110101":  "110***",
		"1101011": "110****",
		// 长度不足 3 位原样返回
		"110": "110",
		"12":  "12",
		"":    "",
	}
	for in, want := range cases {
		if got := MaskIdCard(in); got != want {
			t.Errorf("MaskIdCard(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMaskString(t *testing.T) {
	if got := MaskString("abcdef", 1, 1, '*'); got != "a****f" {
		t.Errorf("MaskString = %q, want %q", got, "a****f")
	}
	// head+tail >= length 时保留首尾各一位
	if got := MaskString("abc", 2, 2, '*'); got != "a*c" {
		t.Errorf("MaskString = %q, want %q", got, "a*c")
	}
	// 长度 <= 2 原样返回
	if got := MaskString("ab", 3, 4, '*'); got != "ab" {
		t.Errorf("MaskString = %q, want %q", got, "ab")
	}
}

func TestMaskStringKeepRanges(t *testing.T) {
	cases := []struct {
		in   string
		args []int
		want string
	}{
		// 单区段：保留前 3 位，其余打码
		{"110101", []int{0, 3}, "110***"},
		// 双区段：18 位身份证 保留前 3 位 + 第 7-12 位出生年月
		{"110101199001011237", []int{0, 3, 6, 12}, "110***199001******"},
		// 区段越界自动截断
		{"abcdef", []int{0, 2, 4, 100}, "ab**ef"},
		// 非法区间（start >= end）忽略，其余区段生效
		{"abcdef", []int{2, 2, 0, 2}, "ab****"},
		// 非法区间完全无效时原样返回
		{"abcdef", []int{3, 3}, "abcdef"},
		// 重叠区间合并，不打重复码
		{"abcdef", []int{0, 3, 2, 5}, "abcde*"},
		// 全部保留等价于原样返回
		{"abcdef", []int{0, 6}, "abcdef"},
		// 中文按 rune 计数
		{"张三丰武当山", []int{0, 3}, "张三丰***"},
	}
	for _, c := range cases {
		if got := MaskString(c.in, 0, 0, '*', c.args...); got != c.want {
			t.Errorf("MaskString(%q, %v) = %q, want %q", c.in, c.args, got, c.want)
		}
	}
}
