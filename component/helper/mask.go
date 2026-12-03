package helper

import (
	"sort"
	"strings"
)

// MaskString 通用字符串脱敏。
// 基础用法：保留头部 head 与尾部 tail 个 Unicode 字符，中间用 maskChar 替换。
// 区段用法：通过可变参数 keepRanges 传入成对的 [start, end) 半开区间（按 rune 下标），
// 区段内的字符原样保留，区段外全部打码，此时 head/tail 传 0 即可。
// 若字符串长度不足 3 位或区间非法则原样返回。
//
// 示例:
//
//	MaskString("13812341234", 3, 4, '*')                        -> 138****1234
//	MaskString("110101199001011237", 0, 0, '*', 0, 3, 6, 12)    -> 110***199001******
//
// 参数:
//   - s: 原始字符串
//   - head: 头部保留字符数（区段模式传 0）
//   - tail: 尾部保留字符数（区段模式传 0）
//   - maskChar: 替换字符
//   - keepRanges: 可选保留区段，成对的 [start, end) 半开区间，非法区间自动忽略
//
// 返回值:
//   - string: 脱敏后的字符串
func MaskString(s string, head, tail int, maskChar rune, keepRanges ...int) string {
	runes := []rune(s)
	length := len(runes)
	if length <= 2 || head < 0 || tail < 0 {
		return s
	}

	// 无区段参数时按首尾保留的原始规则处理
	if len(keepRanges) == 0 {
		if head+tail >= length {
			head = 1
			tail = 1
		}
		maskLen := length - head - tail
		if maskLen <= 0 {
			return s
		}
		var b strings.Builder
		b.Grow(length)
		b.WriteString(string(runes[:head]))
		b.WriteString(strings.Repeat(string(maskChar), maskLen))
		b.WriteString(string(runes[length-tail:]))
		return b.String()
	}

	// 区段模式：keepRanges 成对解析为 [start, end)，非法区间忽略，重叠区间合并
	keep := make([][2]int, 0, len(keepRanges)/2)
	for i := 0; i+1 < len(keepRanges); i += 2 {
		start, end := keepRanges[i], keepRanges[i+1]
		if start < 0 {
			start = 0
		}
		if end > length {
			end = length
		}
		if start < end {
			keep = append(keep, [2]int{start, end})
		}
	}
	if len(keep) == 0 {
		return s
	}
	sort.Slice(keep, func(i, j int) bool { return keep[i][0] < keep[j][0] })

	var b strings.Builder
	b.Grow(length)
	prev := 0
	for _, r := range keep {
		start, end := r[0], r[1]
		// 重叠区间合并：起点跳过已保留部分
		if start < prev {
			start = prev
		}
		if end > prev {
			if start > prev {
				b.WriteString(strings.Repeat(string(maskChar), start-prev))
			}
			b.WriteString(string(runes[start:end]))
			prev = end
		}
	}
	if prev < length {
		b.WriteString(strings.Repeat(string(maskChar), length-prev))
	}
	return b.String()
}

// MaskPhone 对手机号进行脱敏处理。
// 规则：保留前 3 位和后 4 位，中间 4 位用 * 替代，例如 138****1234。
// 若手机号长度不足 7 位，则保留首尾各一位，中间替换。
//
// 参数:
//   - phone: 原始手机号
//
// 返回值:
//   - string: 脱敏后的手机号
func MaskPhone(phone string) string {
	return MaskString(phone, 3, 4, '*')
}

// MaskIdCard 对身份证号进行脱敏处理。
// 规则：仅保留前 3 位地区码与出生年月段，其余全部用 * 替代（保持原始位置）。
// 区段规则由 MaskString 的区段模式承载，本函数仅做身份证位数语义封装：
//   - 18 位：110101199001011237 -> 110***199001******（保留地区码前 3 位与第 7-12 位出生年月）
//   - 15 位：110101990101123 -> 110***9901*****（出生年月为 YYMM，即第 7-10 位）
//   - 其他长度：保留前 3 位，其余全部打码；长度不足 3 位时原样返回
//
// 参数:
//   - idCard: 原始身份证号
//
// 返回值:
//   - string: 脱敏后的身份证号
func MaskIdCard(idCard string) string {
	runes := []rune(idCard)
	switch len(runes) {
	case 18:
		return MaskString(idCard, 0, 0, '*', 0, 3, 6, 12)
	case 15:
		return MaskString(idCard, 0, 0, '*', 0, 3, 6, 10)
	default:
		if len(runes) < 3 {
			return idCard
		}
		return MaskString(idCard, 0, 0, '*', 0, 3)
	}
}
