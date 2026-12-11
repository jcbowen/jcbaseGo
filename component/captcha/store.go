package captcha

import (
	"sync"
	"time"
)

// CaptchaEntry 待校验验证码记录
type CaptchaEntry struct {
	AnswerX  int       // 正确拖拽偏移量
	IssuedAt time.Time // 签发时间，用于取图→校验最小间隔校验
	ExpireAt time.Time // 过期时间
}

// TicketEntry 校验通过后签发的一次性登录票据记录
type TicketEntry struct {
	IP       string    // 签发时绑定的客户端 IP
	ExpireAt time.Time // 过期时间
}

// Store 验证码与票据的存储抽象
// 默认实现为进程内存（memoryStore），单实例部署适用；多实例部署可实现
// 基于 Redis 等共享存储的 Store 注入。所有取数操作需具备并发安全性，
// SaveXxx 的 ttl 参数供支持自动过期的存储使用（如 Redis SETEX）
type Store interface {
	// SaveCaptcha 保存一个待校验验证码，ttl 到期后应自动失效
	//
	// 参数：
	//   - id: 验证码 ID
	//   - entry: 验证码记录
	//   - ttl: 有效期
	//
	// 返回值：
	//   - error: 写入失败时返回
	SaveCaptcha(id string, entry CaptchaEntry, ttl time.Duration) error

	// TakeCaptcha 原子取出并删除验证码（消费语义，同一验证码只能取出一次）
	//
	// 参数：
	//   - id: 验证码 ID
	//
	// 返回值：
	//   - CaptchaEntry: 验证码记录（ok=false 时无意义）
	//   - bool: 是否存在
	//   - error: 读取失败时返回
	TakeCaptcha(id string) (CaptchaEntry, bool, error)

	// SaveTicket 保存一次性登录票据，ttl 到期后应自动失效
	//
	// 参数：
	//   - ticket: 票据
	//   - entry: 票据记录
	//   - ttl: 有效期
	//
	// 返回值：
	//   - error: 写入失败时返回
	SaveTicket(ticket string, entry TicketEntry, ttl time.Duration) error

	// TakeTicket 原子消费票据：仅当票据存在、绑定 IP 与 ip 一致且未过期时删除并返回 true；
	// 无效尝试（IP 不匹配等）不销毁票据
	//
	// 参数：
	//   - ticket: 票据
	//   - ip: 消费方客户端 IP
	//
	// 返回值：
	//   - bool: 票据有效并成功消费时为 true
	//   - error: 读取失败时返回
	TakeTicket(ticket, ip string) (bool, error)
}

// Counter 可选实现的存量查询能力，用于待校验验证码的存量上限保护
type Counter interface {
	// Size 返回当前存储的待校验验证码数量
	//
	// 返回值：
	//   - int: 验证码存量
	Size() int
}

// Cleaner 可选实现的过期数据清理能力，由管理器的后台清理协程周期性调用；
// 具备自动过期机制的存储（如 Redis）可实现为空操作
type Cleaner interface {
	// Cleanup 清理已过期的验证码与票据
	Cleanup()
}

// memoryStore 进程内存存储实现（Store + Counter + Cleaner）
type memoryStore struct {
	mu       sync.Mutex
	captchas map[string]CaptchaEntry
	tickets  map[string]TicketEntry
}

// newMemoryStore 创建进程内存存储
//
// 返回值：
//   - *memoryStore: 存储实例
func newMemoryStore() *memoryStore {
	return &memoryStore{
		captchas: make(map[string]CaptchaEntry),
		tickets:  make(map[string]TicketEntry),
	}
}

// SaveCaptcha 保存待校验验证码
//
// 参数：
//   - id: 验证码 ID
//   - entry: 验证码记录
//   - ttl: 有效期（内存实现依赖 ExpireAt 判断过期，ttl 仅用于语义完整性）
//
// 返回值：
//   - error: 恒为 nil
func (s *memoryStore) SaveCaptcha(id string, entry CaptchaEntry, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.captchas[id] = entry
	return nil
}

// TakeCaptcha 原子取出并删除验证码
//
// 参数：
//   - id: 验证码 ID
//
// 返回值：
//   - CaptchaEntry: 验证码记录（ok=false 时无意义）
//   - bool: 是否存在
//   - error: 恒为 nil
func (s *memoryStore) TakeCaptcha(id string) (CaptchaEntry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.captchas[id]
	if ok {
		delete(s.captchas, id)
	}
	return entry, ok, nil
}

// SaveTicket 保存一次性登录票据
//
// 参数：
//   - ticket: 票据
//   - entry: 票据记录
//   - ttl: 有效期（内存实现依赖 ExpireAt 判断过期）
//
// 返回值：
//   - error: 恒为 nil
func (s *memoryStore) SaveTicket(ticket string, entry TicketEntry, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tickets[ticket] = entry
	return nil
}

// TakeTicket 原子消费票据：仅当存在、IP 一致且未过期时删除并返回 true
//
// 参数：
//   - ticket: 票据
//   - ip: 消费方客户端 IP
//
// 返回值：
//   - bool: 票据有效并成功消费时为 true
//   - error: 恒为 nil
func (s *memoryStore) TakeTicket(ticket, ip string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.tickets[ticket]
	if !ok {
		return false, nil
	}
	if entry.IP == ip && time.Now().Before(entry.ExpireAt) {
		delete(s.tickets, ticket)
		return true, nil
	}
	// 已过期的票据顺手清理；IP 不匹配的有效票据保留（无效尝试不销毁票据）
	if time.Now().After(entry.ExpireAt) {
		delete(s.tickets, ticket)
	}
	return false, nil
}

// Size 返回当前待校验验证码存量
//
// 返回值：
//   - int: 验证码数量
func (s *memoryStore) Size() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.captchas)
}

// Cleanup 清理已过期的验证码与票据
func (s *memoryStore) Cleanup() {
	now := time.Now()

	s.mu.Lock()
	defer s.mu.Unlock()

	for id, entry := range s.captchas {
		if now.After(entry.ExpireAt) {
			delete(s.captchas, id)
		}
	}
	for ticket, entry := range s.tickets {
		if now.After(entry.ExpireAt) {
			delete(s.tickets, ticket)
		}
	}
}
