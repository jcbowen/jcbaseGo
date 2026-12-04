// Package sign 提供自托管附件网关使用的 HMAC 签名原语。
//
// 本包只负责「签发 / 校验」token，不做重放拦截：无状态 HMAC 无法记录已消费的
// token，因此在过期前同一个 URL 可重复使用。nonce 字段仅作为协议预留位参与签名，
// 当前版本不用于去重，调用方不应依赖它实现防重放语义。
//
// 依赖方向：本包不导入 attachment 的其他包，可被 remote 与 gateway 共同引用。
package sign

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 签名错误哨兵。调用方可用 errors.Is 细分处理。
var (
	// ErrInvalidToken 表示 token 格式错误、签名不匹配或载荷无法解析。
	ErrInvalidToken = errors.New("invalid signature token")
	// ErrExpired 表示 token 已过期。
	ErrExpired = errors.New("signature token expired")
	// ErrEmptySecret 表示构造签名器时未提供密钥。
	ErrEmptySecret = errors.New("signing secret must not be empty")
	// ErrInvalidMaxTTL 表示构造签名器时传入的 maxTTL 非正数，属于配置错误而非 token 错误。
	ErrInvalidMaxTTL = errors.New("maxTTL must be positive")
)

// Payload 是签名的载荷内容。所有字段均参与 HMAC 计算，篡改任意字段都会导致校验失败。
type Payload struct {
	Op       string `json:"op"`              // 操作类型，如 upload / download / delete
	Key      string `json:"key"`             // 对象键（相对路径），由调用方与请求路径比对
	Expires  int64  `json:"exp"`             // 过期时间，Unix 秒
	MaxBytes int64  `json:"max,omitempty"`   // 允许上传的最大字节数，0 表示不限制
	Nonce    string `json:"nonce,omitempty"` // 协议预留字段，参与签名但不用于重放拦截

	// 下载响应头覆盖（参与签名，网关按此设置响应头）
	Disposition  string `json:"cd,omitempty"` // Content-Disposition
	ContentType  string `json:"ct,omitempty"` // Content-Type
	CacheControl string `json:"cc,omitempty"` // Cache-Control
}

// Signer 是 HMAC-SHA256 签名器，构造后并发安全。
type Signer struct {
	secret []byte
	maxTTL time.Duration
}

// Option 是 New 的可选配置函数。
type Option func(*Signer)

// WithMaxTTL 限制签发 token 的最大有效期，防止调用方传入过长的 Expires。
//
// 参数：
//   - ttl time.Duration: 最大有效期，必须为正数；非正数在 New 中返回错误
//
// 返回值：
//   - Option: 可传给 New 的配置函数
//
// 使用示例：
//
//	s, err := sign.New([]byte("secret"), sign.WithMaxTTL(time.Hour))
func WithMaxTTL(ttl time.Duration) Option {
	return func(s *Signer) {
		s.maxTTL = ttl
	}
}

// New 创建一个签名器。
//
// 参数：
//   - secret []byte: HMAC 密钥，非空；建议使用至少 32 字节的随机值
//   - opts ...Option: 可选配置，如 WithMaxTTL
//
// 返回值：
//   - *Signer: 签名器，出错时为 nil
//   - error: 密钥为空或 maxTTL 非正数时返回 ErrEmptySecret 或参数错误
//
// 使用示例：
//
//	s, err := sign.New([]byte("my-32-byte-secret"), sign.WithMaxTTL(time.Hour))
//	if err != nil { return err }
func New(secret []byte, opts ...Option) (*Signer, error) {
	if len(secret) == 0 {
		return nil, ErrEmptySecret
	}
	s := &Signer{secret: append([]byte(nil), secret...), maxTTL: 24 * time.Hour}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	if s.maxTTL <= 0 {
		return nil, ErrInvalidMaxTTL
	}
	return s, nil
}

// MaxTTL 返回签名器配置的最大有效期，供签发方在构造 plan.ExpiresAt 时复用同一上限，
// 避免「plan 声明的过期时间」与「token 内实际过期时间」出现偏差。
//
// 返回值：
//   - time.Duration: 最大有效期
//
// 使用示例：
//
//	expiresAt := time.Now().Add(opts.Expires)
//	if expiresAt.After(time.Now().Add(signer.MaxTTL())) {
//	    expiresAt = time.Now().Add(signer.MaxTTL())
//	}
func (s *Signer) MaxTTL() time.Duration {
	return s.maxTTL
}

// ClampExpires 将给定过期时间钳制到 [now, now+maxTTL] 区间，与 Sign 内部使用同一逻辑。
// 签发方应调用本方法计算 plan.ExpiresAt，保证对外声明的过期时间与 token 内 exp 一致。
// 过去时间（含零值）原样返回：token 立即过期，避免「忘传 Expires 反而获得最长有效期」。
//
// 参数：
//   - expires time.Time: 期望的过期时间
//
// 返回值：
//   - time.Time: 钳制后的过期时间
//
// 使用示例：
//
//	expiresAt := signer.ClampExpires(time.Now().Add(48 * time.Hour))
func (s *Signer) ClampExpires(expires time.Time) time.Time {
	now := time.Now()
	if expires.Unix() <= now.Unix() {
		return expires
	}
	if maxExpires := now.Add(s.maxTTL).Unix(); expires.Unix() > maxExpires {
		return time.Unix(maxExpires, 0)
	}
	return expires
}

// Sign 签发一个 token，格式为 base64url(JSON).base64url(HMAC-SHA256)。
// 有效期会被钳制到 New 配置的 maxTTL 以内；未设置或为过去时间时 token 立即过期，
// MaxBytes 为负数时按 0 处理。
//
// 参数：
//   - p Payload: 载荷，Op 与 Key 不应为空
//
// 返回值：
//   - string: token 字符串，可直接放入 URL 查询参数
//   - error: JSON 序列化失败等异常
//
// 使用示例：
//
//	token, err := s.Sign(sign.Payload{
//	    Op: "upload", Key: "images/a.png",
//	    Expires: time.Now().Add(10 * time.Minute).Unix(),
//	    MaxBytes: 5 << 20,
//	})
func (s *Signer) Sign(p Payload) (string, error) {
	p.Expires = s.ClampExpires(time.Unix(p.Expires, 0)).Unix()
	if p.MaxBytes < 0 {
		p.MaxBytes = 0
	}

	data, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("marshal payload: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(data)
	mac := hmac.New(sha256.New, s.secret)
	_, _ = mac.Write([]byte(encoded))
	return encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// Verify 校验 token 的签名与有效期，并返回载荷供调用方比对 Op / Key。
// 注意：本方法不校验 Op / Key 是否与当前请求匹配，该比对由调用方完成。
//
// 参数：
//   - token string: Sign 返回的 token 字符串
//
// 返回值：
//   - Payload: 校验通过时的载荷
//   - error: 格式错误或签名不匹配返回 ErrInvalidToken；过期返回 ErrExpired
//
// 使用示例：
//
//	p, err := s.Verify(token)
//	if errors.Is(err, sign.ErrExpired) { /* 提示链接过期 */ }
//	if err == nil && (p.Op != "upload" || p.Key != wantedKey) { /* 拒绝 */ }
func (s *Signer) Verify(token string) (Payload, error) {
	var zero Payload
	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return zero, fmt.Errorf("%w: malformed token", ErrInvalidToken)
	}

	mac, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return zero, fmt.Errorf("%w: invalid mac encoding", ErrInvalidToken)
	}
	expected := hmac.New(sha256.New, s.secret)
	_, _ = expected.Write([]byte(parts[0]))
	if !hmac.Equal(mac, expected.Sum(nil)) {
		return zero, fmt.Errorf("%w: signature mismatch", ErrInvalidToken)
	}

	data, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return zero, fmt.Errorf("%w: invalid payload encoding", ErrInvalidToken)
	}
	var p Payload
	if err := json.Unmarshal(data, &p); err != nil {
		return zero, fmt.Errorf("%w: invalid payload: %v", ErrInvalidToken, err)
	}
	if time.Now().Unix() > p.Expires {
		return zero, ErrExpired
	}
	return p, nil
}
