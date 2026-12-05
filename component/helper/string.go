package helper

import (
	"encoding/base64"
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Str struct {
	String  string
	Float64 float64
	Float32 float32
	Int64   int64
	Int32   int32
	Int16   int16
	Int8    int8
	Int     int
	Uint64  uint64
	Uint32  uint32
	Uint16  uint16
	Uint8   uint8
	Uint    uint
}

func NewStr(str string) *Str {
	return &Str{
		String: str,
	}
}

// ByteLength 返回给定字符串的字节数
func (s *Str) ByteLength() int {
	return utf8.RuneCountInString(s.String)
}

// ByteSubstr 返回从 start 开始、长度为 length 的子字符串
func (s *Str) ByteSubstr(start int, length int) string {
	runes := []rune(s.String)
	if start >= len(runes) {
		return ""
	}
	end := start + length
	if length == -1 || end > len(runes) {
		end = len(runes)
	}
	return string(runes[start:end])
}

// Truncate 将字符串截断为指定的字符数
func (s *Str) Truncate(length int, suffix string) string {
	if utf8.RuneCountInString(s.String) > length {
		return string([]rune(s.String)[:length]) + suffix
	}
	return s.String
}

// TruncateWords 将字符串截断为指定的单词数
func (s *Str) TruncateWords(count int, suffix string) string {
	words := regexp.MustCompile(`\s+`).Split(strings.TrimSpace(s.String), -1)
	if len(words) > count {
		return strings.Join(words[:count], " ") + suffix
	}
	return s.String
}

// StartsWith 检查字符串是否以指定的子字符串开头
func (s *Str) StartsWith(prefix string, caseSensitive bool) bool {
	str := s.String
	if !caseSensitive {
		str = strings.ToLower(s.String)
		prefix = strings.ToLower(prefix)
	}
	return strings.HasPrefix(str, prefix)
}

// EndsWith 检查字符串是否以指定的子字符串结尾
func (s *Str) EndsWith(suffix string, caseSensitive bool) bool {
	str := s.String
	if !caseSensitive {
		str = strings.ToLower(str)
		suffix = strings.ToLower(suffix)
	}
	return strings.HasSuffix(str, suffix)
}

// Explode 按分隔符分割字符串，选项修剪值并跳过空值
func (s *Str) Explode(delimiter string, trim bool, skipEmpty bool) []string {
	parts := strings.Split(s.String, delimiter)
	if trim {
		for i, part := range parts {
			parts[i] = strings.TrimSpace(part)
		}
	}
	if skipEmpty {
		var nonEmptyParts []string
		for _, part := range parts {
			if part != "" {
				nonEmptyParts = append(nonEmptyParts, part)
			}
		}
		return nonEmptyParts
	}
	return parts
}

// CountWords 计算字符串中的单词数
func (s *Str) CountWords() int {
	return len(regexp.MustCompile(`\s+`).Split(strings.TrimSpace(s.String), -1))
}

// Base64UrlEncode 对字符串进行 URL 和文件名安全的 Base64 编码
func (s *Str) Base64UrlEncode() string {
	return base64.URLEncoding.EncodeToString([]byte(s.String))
}

// Base64UrlDecode 解码 URL 和文件名安全的 Base64 编码字符串
func (s *Str) Base64UrlDecode() (string, error) {
	decoded, err := base64.URLEncoding.DecodeString(s.String)
	return string(decoded), err
}

// MatchWildcard 检查字符串是否匹配给定的通配符模式
func MatchWildcard(pattern, s string, caseSensitive bool) bool {
	replacements := map[string]string{
		"\\*": ".*",
		"\\?": ".",
	}
	for old, newValue := range replacements {
		pattern = strings.ReplaceAll(pattern, old, newValue)
	}
	pattern = "^" + pattern + "$"
	if !caseSensitive {
		pattern = "(?i)" + pattern
	}
	matched, _ := regexp.MatchString(pattern, s)
	return matched
}

// MbUcFirst 将字符串的第一个字符大写（支持多字节）
func (s *Str) MbUcFirst() string {
	if len(s.String) == 0 {
		return s.String
	}
	runes := []rune(s.String)
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

// MbUcWords 将字符串中的每个单词的第一个字符大写（支持多字节）
func (s *Str) MbUcWords() string {
	if len(s.String) == 0 {
		return s.String
	}
	words := strings.Fields(s.String)
	for i, word := range words {
		words[i] = NewStr(word).MbUcFirst()
	}
	return strings.Join(words, " ")
}

// ToLower converts the value to a lower case string
func (s *Str) ToLower() string {
	return strings.ToLower(s.String)
}

// ToUpper converts the value to an upper case string
func (s *Str) ToUpper() string {
	return strings.ToUpper(s.String)
}

// TrimSpace removes leading and trailing white spaces from the value
func (s *Str) TrimSpace() string {
	return strings.TrimSpace(s.String)
}

// Trim returns a slice of the string s with all leading and
// trailing Unicode code points contained in cutSet removed.
func (s *Str) Trim(cutSet string) string {
	return strings.Trim(s.String, cutSet)
}

// EscapeHTML escapes HTML characters in the value to prevent XSS
func (s *Str) EscapeHTML() string {
	return html.EscapeString(s.String)
}

// commonInitialisms 常见缩写词表，与 GORM schema.NamingStrategy 保持一致
var commonInitialisms = []string{"API", "ASCII", "CPU", "CSS", "DNS", "EOF", "GUID", "HTML", "HTTP", "HTTPS", "ID", "IP", "JSON", "LHS", "QPS", "RAM", "RHS", "RPC", "SLA", "SMTP", "SSH", "TLS", "TTL", "UID", "UI", "UUID", "URI", "URL", "UTF8", "VM", "XML", "XSRF", "XSS"}

// initialismsTitleReplacer 将缩写规整为 Title 形式（如 ID -> Id），
// 供 ConvertCamelToSnake 在逐段转换前使用，保证与 GORM AutoMigrate 生成的列名一致
// （否则 ProjectID 会被转成 project_i_d，而 GORM 实际建列名为 project_id）
var initialismsTitleReplacer *strings.Replacer

func init() {
	pairs := make([]string, 0, len(commonInitialisms)*2)
	for _, initialism := range commonInitialisms {
		pairs = append(pairs, initialism, initialism[:1]+strings.ToLower(initialism[1:]))
	}
	initialismsTitleReplacer = strings.NewReplacer(pairs...)
}

// ConvertCamelToSnake 转换驼峰字符串为下划线字符串
// 算法与 GORM schema.NamingStrategy.toDBName 对齐：先规整常见缩写词
// （ProjectID -> ProjectId），再按下划线分隔逐段转换（ProjectId -> project_id）。
// 连续大写缩写不会被逐字母拆开，如 UserID -> user_id、UserIDs -> user_ids、
// HTTPServer -> http_server。
func (s *Str) ConvertCamelToSnake() string {
	value := initialismsTitleReplacer.Replace(s.String)
	if value == "" {
		return ""
	}

	var buf strings.Builder
	// lastCase/nextCase/nextNumber/curCase：当前/相邻字符是否为大写或数字
	var lastCase, nextCase, nextNumber bool
	curCase := value[0] <= 'Z' && value[0] >= 'A'

	for i, v := range value[:len(value)-1] {
		nextCase = value[i+1] <= 'Z' && value[i+1] >= 'A'
		nextNumber = value[i+1] >= '0' && value[i+1] <= '9'

		if curCase {
			if lastCase && (nextCase || nextNumber) {
				// 连续大写中间的字母（如 ProjectId 中的 j..t 段之后无此场景，
				// 主要覆盖 HTTPServer 中的 TTP 部分）不加下划线直接小写
				buf.WriteRune(v + 32)
			} else {
				if i > 0 && value[i-1] != '_' && value[i+1] != '_' {
					buf.WriteByte('_')
				}
				buf.WriteRune(v + 32)
			}
		} else {
			buf.WriteRune(v)
		}

		lastCase = curCase
		curCase = nextCase
	}

	// 处理最后一个字符：结尾为缩写大写段时补前导下划线并小写
	if curCase {
		if !lastCase && len(value) > 1 {
			buf.WriteByte('_')
		}
		buf.WriteByte(value[len(value)-1] + 32)
	} else {
		buf.WriteByte(value[len(value)-1])
	}

	return buf.String()
}

// 数值转换

// SetFloat64 设置float64值
func (s *Str) SetFloat64(number float64) *Str {
	s.Float64 = number
	return s
}

// FloatToString 安全地将浮点数转换为字符串
func (s *Str) FloatToString() *Str {
	s.String = strconv.FormatFloat(s.Float64, 'f', -1, 64)
	return s
}

// ParseUnit 解析字符串中的单位信息
// ParseUnit parses unit information from string
//
// 参数:
//   - unitType: 单位类型
//
// 返回值:
//   - float64: 解析出的数值（以基础单位表示）
//   - *Unit: 单位信息
//   - error: 解析过程中的错误
//
// 示例:
//   - s := NewStr("10MB"); s.ParseUnit(UnitTypeStorage) -> 10485760, &Unit{...}, nil
//   - s := NewStr("1h"); s.ParseUnit(UnitTypeTime) -> 3600000000000, &Unit{...}, nil
//   - s := NewStr("8b"); s.ParseUnit(UnitTypeData) -> 1, &Unit{...}, nil
func (s *Str) ParseUnit(unitType UnitType) (float64, *Unit, error) {
	value, unitInfo, err := ParseUnitString(s.String, unitType)
	return value, unitInfo, err
}

// ToUnitValue 将字符串转换为基础单位的数值
//
// 参数:
//   - unitType: 单位类型
//
// 返回值:
//   - float64: 转换后的数值（以基础单位表示）
//   - error: 转换过程中的错误
//
// 示例:
//   - s := NewStr("10MB"); s.ToUnitValue(UnitTypeStorage) -> 10485760, nil
func (s *Str) ToUnitValue(unitType UnitType) (float64, error) {
	value, _, err := ParseUnitString(s.String, unitType)
	return value, err
}

// IsUnitString 检查字符串是否为有效的单位字符串
//
// 参数:
//   - unitType: 单位类型
//
// 返回值:
//   - bool: 是否为有效的单位字符串
//
// 示例:
//   - s := NewStr("MB"); s.IsUnitString(UnitTypeStorage) -> true
//   - s := NewStr("invalid"); s.IsUnitString(UnitTypeStorage) -> false
func (s *Str) IsUnitString(unitType UnitType) bool {
	return IsValidUnit(s.String, unitType)
}

// GetUnitTypeFromString 获取字符串中单位的类型
//
// 参数:
//   - unitType: 单位类型
//
// 返回值:
//   - UnitType: 单位类型
//   - error: 解析错误
//
// 示例:
//   - s := NewStr("10MB"); s.GetUnitTypeFromString(UnitTypeStorage) -> UnitTypeStorage, nil
func (s *Str) GetUnitTypeFromString(unitType UnitType) (UnitType, error) {
	return GetUnitType(s.String, unitType)
}

// FormatAsUnit 将数值格式化为带单位的字符串
//
// 参数:
//   - value: 数值（以基础单位表示）
//   - unitType: 单位类型
//   - precision: 小数位数精度
//   - toUnit: 输出格式（"auto"自动选择单位或具体单位符号）
//
// 返回值:
//   - *Str: 新的Str实例，包含格式化后的字符串
//
// 示例:
//   - s := NewStr(""); s.FormatAsUnit(10485760, UnitTypeStorage, 2, "auto") -> "10.00MB"
//   - s := NewStr(""); s.FormatAsUnit(10485760, UnitTypeStorage, 0, "KB") -> "10240KB"
func (s *Str) FormatAsUnit(value float64, unitType UnitType, precision int, toUnit ...string) *Str {
	result, err := FormatUnit(value, unitType, precision, toUnit...)
	if err != nil {
		s.String = ""
	} else {
		s.String = result
	}
	return s
}

// ConvertBetweenUnits 在不同单位之间转换数值并返回新的Str对象
//
// 参数:
//   - value: 原始数值
//   - fromUnit: 原始单位符号
//   - toUnit: 目标单位符号
//   - unitType: 单位类型
//
// 返回值:
//   - *Str: 包含转换后数值的Str对象
//   - error: 转换过程中的错误
//
// 示例:
//   - s := NewStr(""); s.ConvertBetweenUnits(10, "MB", "KB", UnitTypeStorage) -> NewStr("10240"), nil
func (s *Str) ConvertBetweenUnits(value float64, fromUnit, toUnit string, unitType UnitType) (*Str, error) {
	result, err := ConvertUnit(value, fromUnit, toUnit, unitType)
	if err != nil {
		return nil, err
	}
	return NewStr(strconv.FormatFloat(result, 'f', -1, 64)), nil
}

// IsNumeric 检查字符串是否为有效的数字
//
// 参数:
//   - strict: 是否启用严格模式。严格模式下只接受整数，宽松模式下接受整数和浮点数（可选，默认为false）
//
// 返回值:
//   - bool: 如果是有效的数字返回true，否则返回false
//
// 示例:
//   - s := NewStr("123"); s.IsNumeric() -> true
//   - s := NewStr("123.45"); s.IsNumeric() -> true
//   - s := NewStr("123.45"); s.IsNumeric(true) -> false（严格模式不接受浮点数）
//   - s := NewStr("abc"); s.IsNumeric() -> false
func (s *Str) IsNumeric(strict ...bool) bool {
	strictMode := false
	if len(strict) > 0 {
		strictMode = strict[0]
	}

	if strictMode {
		// 严格模式：只接受整数
		_, err := strconv.ParseInt(s.String, 10, 64)
		return err == nil
	} else {
		// 宽松模式：接受整数和浮点数
		_, err := strconv.ParseFloat(s.String, 64)
		return err == nil
	}
}
