package getui

import (
	"fmt"
	"sync"
	"time"

	"github.com/jcbowen/jcbaseGo/component/redis"
)

// TokenCache 个推鉴权 token 缓存接口
//
// 个推 token 有效期 24 小时，客户端会先读缓存再请求新 token。
// 由调用方注入实现：多实例部署建议注入 Redis 实现共享 token；
// 未注入（nil）时客户端内部使用进程内内存缓存，单实例部署足够。
type TokenCache interface {
	// GetToken 读取缓存的 token
	//
	// 参数:
	//   - key: 缓存键
	//
	// 返回:
	//   - string: token 值，未命中时返回空字符串
	//   - error: 读取失败时的错误信息（未命中不算失败）
	GetToken(key string) (string, error)

	// SetToken 写入缓存的 token
	//
	// 参数:
	//   - key: 缓存键
	//   - token: token 值
	//   - ttl: 过期时间
	//
	// 返回:
	//   - error: 写入失败时的错误信息
	SetToken(key, token string, ttl time.Duration) error

	// DelToken 删除缓存的 token（token 失效重试前调用）
	//
	// 参数:
	//   - key: 缓存键
	//
	// 返回:
	//   - error: 删除失败时的错误信息
	DelToken(key string) error
}

// memoryTokenCache 进程内内存 token 缓存
// 并发安全；过期条目读取时惰性剔除。
type memoryTokenCache struct {
	mu    sync.RWMutex
	items map[string]memoryTokenCacheItem
}

// memoryTokenCacheItem 内存缓存条目（值为 token，deadline 为过期时间点）
type memoryTokenCacheItem struct {
	value    string
	deadline time.Time
}

// NewMemoryTokenCache 创建进程内内存 token 缓存
//
// 返回:
//   - TokenCache: 内存缓存实例
func NewMemoryTokenCache() TokenCache {
	return &memoryTokenCache{items: make(map[string]memoryTokenCacheItem)}
}

// GetToken 读取内存缓存
//
// 参数:
//   - key: 缓存键
//
// 返回:
//   - string: token 值，未命中或已过期时返回空字符串
//   - error: 恒为 nil
func (m *memoryTokenCache) GetToken(key string) (string, error) {
	m.mu.RLock()
	item, ok := m.items[key]
	m.mu.RUnlock()
	if !ok || time.Now().After(item.deadline) {
		return "", nil
	}
	return item.value, nil
}

// SetToken 写入内存缓存
//
// 参数:
//   - key: 缓存键
//   - token: token 值
//   - ttl: 过期时间
//
// 返回:
//   - error: 恒为 nil
func (m *memoryTokenCache) SetToken(key, token string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.items[key] = memoryTokenCacheItem{value: token, deadline: time.Now().Add(ttl)}
	return nil
}

// DelToken 删除内存缓存
//
// 参数:
//   - key: 缓存键
//
// 返回:
//   - error: 恒为 nil
func (m *memoryTokenCache) DelToken(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, key)
	return nil
}

// RedisTokenCache 基于 jcbaseGo redis.Cache 的 token 缓存适配器
type RedisTokenCache struct {
	cache *redis.Cache
}

// NewRedisTokenCache 基于 redis.Cache 创建 token 缓存适配器
//
// 参数:
//   - cache: jcbaseGo Redis 缓存实例，不能为空
//
// 返回:
//   - *RedisTokenCache: 适配器实例
//
// 使用示例:
//
//	inst := redis.New(conf)
//	cache, _ := redis.NewCache(inst, redis.WithPrefix("myapp"))
//	tc := getui.NewRedisTokenCache(cache)
func NewRedisTokenCache(cache *redis.Cache) *RedisTokenCache {
	return &RedisTokenCache{cache: cache}
}

// GetToken 从 Redis 读取 token
//
// 参数:
//   - key: 缓存键
//
// 返回:
//   - string: token 值，未命中时返回空字符串
//   - error: 读取失败时的错误信息
func (r *RedisTokenCache) GetToken(key string) (string, error) {
	if r.cache == nil {
		return "", fmt.Errorf("redis cache 未初始化")
	}
	return r.cache.GetString(key)
}

// SetToken 写入 Redis 缓存
//
// 参数:
//   - key: 缓存键
//   - token: token 值
//   - ttl: 过期时间
//
// 返回:
//   - error: 写入失败时的错误信息
func (r *RedisTokenCache) SetToken(key, token string, ttl time.Duration) error {
	if r.cache == nil {
		return fmt.Errorf("redis cache 未初始化")
	}
	return r.cache.Set(key, token, ttl)
}

// DelToken 删除 Redis 缓存
//
// 参数:
//   - key: 缓存键
//
// 返回:
//   - error: 删除失败时的错误信息
func (r *RedisTokenCache) DelToken(key string) error {
	if r.cache == nil {
		return fmt.Errorf("redis cache 未初始化")
	}
	return r.cache.Del(key)
}
