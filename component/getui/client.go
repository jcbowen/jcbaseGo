package getui

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/jcbowen/jcbaseGo/component/debugger"
)

const (
	authPath = "/%s/auth" // 鉴权路径，需填充 AppID

	defaultTokenCacheKey   = "getui:auth:token:" // 默认 token 缓存键前缀
	tokenCacheExpire       = 23 * time.Hour      // 默认 token 缓存时长（回落值；个推 token 有效期 24 小时）
	tokenCacheSafetyMargin = 5 * time.Minute     // token 缓存安全余量，缓存提前于 expire_time 过期
	tokenInvalidCode       = 10001               // 个推返回码：token 无效或过期
)

// Client 个推 V2 API 客户端
//
// 封装鉴权（sha256 签名）、token 缓存（注入 TokenCache 或进程内缓存）、
// 带 token 的 HTTP 请求与 token 失效自动重试。
type Client struct {
	Config   GetuiStruct              // 个推配置
	Logger   debugger.LoggerInterface // 日志记录器，nil 时静默
	Timeout  time.Duration            // 单次 HTTP 请求超时，默认 30 秒（构造期定死，构造后修改不生效）
	CacheKey string                   // token 缓存键，默认 getui:auth:token:{AppID}

	cache      TokenCache // 主缓存，由调用方注入（多实例建议 Redis）
	localCache TokenCache // 进程内兜底缓存，主缓存读失败时降级使用
	httpClient *http.Client
	mu         sync.Mutex // 串行化 token 刷新，避免并发重复请求
}

// NewClient 创建个推客户端
//
// 参数:
//   - cfg: 个推配置
//   - cache: token 缓存，可为 nil（使用进程内内存缓存）
//   - logger: 日志记录器，可为 nil（静默）
//
// 返回:
//   - *Client: 客户端实例
//
// 使用示例:
//
//	client := getui.NewClient(getui.GetuiStruct{AppID: "x", AppKey: "y", MasterSecret: "z"}, nil, nil)
func NewClient(cfg GetuiStruct, cache TokenCache, logger debugger.LoggerInterface) *Client {
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://restapi.getui.com/v2"
	}
	if cache == nil {
		cache = NewMemoryTokenCache()
	}
	return &Client{
		Config:     cfg,
		Logger:     logger,
		Timeout:    30 * time.Second,
		CacheKey:   defaultTokenCacheKey + cfg.AppID,
		cache:      cache,
		localCache: NewMemoryTokenCache(),
		httpClient: &http.Client{Timeout: 30 * time.Second},
	}
}

// log 内部日志辅助：Logger 为 nil 时返回空操作日志器
func (c *Client) log() debugger.LoggerInterface {
	if c.Logger == nil {
		return debugger.NoopLogger()
	}
	return c.Logger
}

// AuthResponse 个推鉴权响应
type AuthResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		ExpireTime string `json:"expire_time"` // token 过期时间
		Token      string `json:"token"`       // 鉴权 token
	} `json:"data"`
}

// cacheGetToken 读取 token 缓存
// 主缓存读失败（如 Redis 故障）时降级读进程内兜底缓存，避免缓存抖动期间反复请求鉴权接口
//
// 返回:
//   - string: 缓存中的 token，未命中时为空字符串
//   - error: 主缓存读失败且兜底缓存未命中时返回主缓存错误
func (c *Client) cacheGetToken() (string, error) {
	token, err := c.cache.GetToken(c.CacheKey)
	if err == nil && token != "" {
		return token, nil
	}
	if err != nil {
		if fallback, ferr := c.localCache.GetToken(c.CacheKey); ferr == nil && fallback != "" {
			return fallback, nil
		}
	}
	return "", err
}

// GetToken 获取鉴权 token
// 优先读缓存，未命中则请求个推 API 并缓存
//
// 返回:
//   - string: 鉴权 token
//   - error: 获取失败时的错误信息
func (c *Client) GetToken() (string, error) {
	if token, err := c.cacheGetToken(); err == nil && token != "" {
		return token, nil
	}
	return c.refreshToken()
}

// tokenCacheTTL 根据鉴权响应的 expire_time 计算缓存时长
// 官方文档注明 token 有效期"目前"为调用时间+1天，存在调整可能，故按返回值动态计算；
// 解析失败时回落固定 23 小时；已过期返回 0 表示不缓存
//
// 参数:
//   - expireTime: 鉴权响应中的过期毫秒时间戳字符串
//
// 返回:
//   - time.Duration: 缓存时长，0 表示不应缓存
func tokenCacheTTL(expireTime string) time.Duration {
	ms, err := strconv.ParseInt(expireTime, 10, 64)
	if err != nil || ms <= 0 {
		return tokenCacheExpire
	}
	remaining := time.UnixMilli(ms).Sub(time.Now())
	if remaining <= 0 {
		return 0 // 已过期或时钟偏差：本次直接使用，不缓存，下次请求重新鉴权
	}
	if ttl := remaining - tokenCacheSafetyMargin; ttl > 0 {
		return ttl
	}
	return remaining // 剩余不足安全余量：按真实剩余时长缓存，用完即重新鉴权
}

// refreshToken 请求个推 API 获取新 token 并缓存
// 加锁串行化，避免并发重复请求
//
// 返回:
//   - string: 新 token
//   - error: 请求或缓存失败时的错误信息
func (c *Client) refreshToken() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// 双重检查：并发场景下前一个请求可能已刷新 token
	if token, err := c.cacheGetToken(); err == nil && token != "" {
		return token, nil
	}

	timestamp := fmt.Sprintf("%d", time.Now().UnixMilli())
	reqBody := map[string]string{
		"sign":      c.generateSign(timestamp),
		"timestamp": timestamp,
		"appkey":    c.Config.AppKey,
	}

	url := fmt.Sprintf("%s%s", c.Config.BaseURL, fmt.Sprintf(authPath, c.Config.AppID))
	respBody, err := c.doRequest(http.MethodPost, url, reqBody, "")
	if err != nil {
		return "", fmt.Errorf("个推鉴权请求失败: %w", err)
	}

	var authResp AuthResponse
	if err := json.Unmarshal(respBody, &authResp); err != nil {
		return "", fmt.Errorf("解析个推鉴权响应失败: %w", err)
	}
	if authResp.Code != 0 {
		return "", fmt.Errorf("个推鉴权失败: code=%d, msg=%s", authResp.Code, authResp.Msg)
	}
	token := authResp.Data.Token
	ttl := tokenCacheTTL(authResp.Data.ExpireTime)

	// expire_time 已过期等异常场景 TTL 为 0：本次直接使用，不写入缓存
	if ttl > 0 {
		if err := c.cache.SetToken(c.CacheKey, token, ttl); err != nil {
			c.log().Warn("个推token缓存写入失败（不影响本次使用）", map[string]interface{}{
				"app_id": c.Config.AppID,
				"error":  err.Error(),
			})
		}
		// 同步写进程内兜底缓存：主缓存故障期间可降级使用
		_ = c.localCache.SetToken(c.CacheKey, token, ttl)
	}
	return token, nil
}

// generateSign 生成个推鉴权签名
// 签名规则: sha256(appkey + timestamp + masterSecret)
//
// 参数:
//   - timestamp: 时间戳（毫秒，字符串形式）
//
// 返回:
//   - string: 十六进制签名值
func (c *Client) generateSign(timestamp string) string {
	h := sha256.New()
	h.Write([]byte(c.Config.AppKey + timestamp + c.Config.MasterSecret))
	return hex.EncodeToString(h.Sum(nil))
}

// DoAuthRequest 执行需要鉴权的 HTTP 请求
// token 失效（返回码 10001）时自动清缓存刷新 token 并重试一次
//
// 参数:
//   - method: HTTP 方法
//   - path: API 路径（不含 baseURL，需含 %s 占位符填充 AppID，如 /%s/push/single/cid）
//   - body: 请求体（自动 JSON 序列化），可为 nil
//
// 返回:
//   - []byte: 响应体
//   - error: 请求失败时的错误信息
func (c *Client) DoAuthRequest(method, path string, body any) ([]byte, error) {
	token, err := c.GetToken()
	if err != nil {
		return nil, fmt.Errorf("获取个推token失败: %w", err)
	}

	url := fmt.Sprintf("%s%s", c.Config.BaseURL, fmt.Sprintf(path, c.Config.AppID))
	respBody, err := c.doRequest(method, url, body, token)
	if err != nil {
		return nil, err
	}

	var baseResp BaseResponse
	if jsonErr := json.Unmarshal(respBody, &baseResp); jsonErr == nil && baseResp.Code == tokenInvalidCode {
		if delErr := c.cache.DelToken(c.CacheKey); delErr != nil {
			c.log().Warn("个推token缓存删除失败", map[string]interface{}{
				"app_id": c.Config.AppID,
				"error":  delErr.Error(),
			})
		}
		_ = c.localCache.DelToken(c.CacheKey)
		if token, err = c.refreshToken(); err != nil {
			return nil, fmt.Errorf("个推token重试获取失败: %w", err)
		}
		return c.doRequest(method, url, body, token)
	}

	return respBody, nil
}

// doRequest 执行 HTTP 请求
//
// 参数:
//   - method: HTTP 方法
//   - url: 完整请求 URL
//   - body: 请求体（自动 JSON 序列化），可为 nil
//   - token: 鉴权 token，无需鉴权的请求传空字符串
//
// 返回:
//   - []byte: 响应体
//   - error: 序列化、网络或状态码异常时的错误信息
func (c *Client) doRequest(method, url string, body any, token string) ([]byte, error) {
	var bodyReader io.Reader
	if body != nil {
		bodyBytes, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("序列化请求体失败: %w", err)
		}
		bodyReader = bytes.NewReader(bodyBytes)
	}

	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("创建HTTP请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json;charset=utf-8")
	if token != "" {
		req.Header.Set("token", token)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("发送HTTP请求失败: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取响应体失败: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("个推API返回非200状态码: status=%d, body=%s", resp.StatusCode, string(respBody))
	}
	return respBody, nil
}

// BaseResponse 个推 API 基础响应结构
type BaseResponse struct {
	Code int    `json:"code"` // 响应码，0 表示成功
	Msg  string `json:"msg"`
	Data any    `json:"data"`
}

// IsSuccess 判断响应是否成功
func (r *BaseResponse) IsSuccess() bool {
	return r.Code == 0
}
