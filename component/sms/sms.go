// Package sms 短信发送组件：多运营商适配、多配置发送链、模板映射与故障转移。
// 直接调用运营商接口并自行签名，不引入官方 SDK，避免把依赖带给所有使用 jcbaseGo 的项目；
// 将来需要换 SDK 时只改对应运营商的驱动文件。
//
// 职责边界：本组件只提供通用发送能力（多运营商、发送链、模板映射、故障转移、熔断），
// 不含任何业务逻辑。验证码的生成、有效期、错误次数、发送频率与校验由使用方实现。
//
// 配置标签约定（详见使用方文档）：
//   - INI 不支持 map，一律用"带 name 的列表"代替；列表在 INI 中以 JSON 字符串保存
//   - 布尔字段不写 default:"true"（默认值填充发生在读文件之后，会覆盖显式 false）
//   - 多单词字段必须同时写 yaml 标签（yaml 库不读取 json 标签）
package sms

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jcbowen/jcbaseGo/component/helper"
)

// Request 单次发送请求
// SignName 与 TemplateCode 由 Manager 按模板别名映射填充，业务代码通常只传 Phone 与经 Manager 传递
type Request struct {
	Phone          string            // 接收号码
	SignName       string            // 签名名称
	TemplateCode   string            // 运营商侧模板 ID
	TemplateParams map[string]string // 模板变量
}

// Result 发送结果
type Result struct {
	ProviderName string // 实际发送成功的运营商账号名称
	Driver       string // 运营商驱动名（aliyun / tencent）
	MessageID    string // 运营商侧消息 ID（阿里云 BizId / 腾讯云 SerialNo）
	RequestID    string // 运营商请求 ID，用于向运营商排查
}

// Driver 运营商驱动接口
// 实现需并发安全；Send 在网络错误、超时、运营商限流或服务端错误时返回普通 error（可切换下一个账号），
// 参数错误（手机号非法、签名或模板未通过审核）返回 ParamError（立即失败，不切换）
type Driver interface {
	Name() string
	Send(ctx context.Context, req Request) (*Result, error)
}

// ParamError 参数类错误：手机号非法、签名或模板未通过审核等重试也不会成功的错误
// Manager 收到该错误立即失败，不切换下一个运营商账号
type ParamError struct {
	Reason string // 具体原因
}

// Error 返回错误信息
//
// 返回值：
//   - string: 错误信息
func (e *ParamError) Error() string {
	return e.Reason
}

// 语义化错误
var (
	// ErrChainNotConfigured 发送链未配置或没有可用节点
	ErrChainNotConfigured = errors.New("短信发送链未配置")
	// ErrTemplateNotFound 模板别名没有配置任何映射
	ErrTemplateNotFound = errors.New("短信模板未配置")
)

// breakState 熔断状态：连续失败计数与暂停截止时间
type breakState struct {
	consecutive int       // 连续失败次数
	openUntil   time.Time // 熔断截止时间；零值表示未熔断
}

// buildDriver 按账号配置构建对应的运营商驱动
//
// 参数：
//   - p: 运营商账号配置
//
// 返回值：
//   - Driver: 驱动实例
//   - error: 驱动名不支持或必填凭证缺失时返回
func buildDriver(p ProviderConfig) (Driver, error) {
	switch p.Driver {
	case "aliyun":
		if p.AccessKeyId == "" || p.AccessKeySecret == "" {
			return nil, errors.New("阿里云账号缺少 access_key_id / access_key_secret")
		}
		return &AliyunDriver{AccessKeyId: p.AccessKeyId, AccessKeySecret: p.AccessKeySecret}, nil
	case "tencent":
		if p.SecretId == "" || p.SecretKey == "" || p.SdkAppId == "" {
			return nil, errors.New("腾讯云账号缺少 secret_id / secret_key / sdk_app_id")
		}
		return &TencentDriver{SecretId: p.SecretId, SecretKey: p.SecretKey, SdkAppId: p.SdkAppId, Region: p.Region}, nil
	default:
		return nil, fmt.Errorf("不支持的短信驱动: %s", p.Driver)
	}
}

// Manager 短信发送管理器：按发送链顺序尝试运营商账号，带模板映射与熔断
//
// 使用示例：
//
//	mgr := sms.NewManager(cfg.Sms)
//	res, err := mgr.Send(ctx, "13800138000", "medcare_login_code",
//	    map[string]string{"code": "123456"})
func NewManager(cfg Config) *Manager {
	_ = helper.CheckAndSetDefault(&cfg)
	_ = helper.CheckAndSetDefault(&cfg.Failover)

	m := &Manager{
		cfg:       cfg,
		providers: make(map[string]Driver),
		templates: make(map[string]map[string]TemplateConfig),
		chains:    make(map[string]Chain),
		breaker:   make(map[string]*breakState),
		now:       time.Now,
	}

	for _, p := range cfg.Providers {
		d, err := buildDriver(p)
		if err != nil {
			// 配置不完整的账号跳过，发送时按"节点不存在"切换到下一个账号
			continue
		}
		m.providers[p.Name] = d
	}

	for _, t := range cfg.Templates {
		if m.templates[t.Alias] == nil {
			m.templates[t.Alias] = make(map[string]TemplateConfig)
		}
		m.templates[t.Alias][t.Driver] = t
	}

	for _, c := range cfg.Chains {
		m.chains[c.Name] = c
	}

	return m
}

// Manager 短信发送管理器
type Manager struct {
	cfg       Config
	providers map[string]Driver                    // 账号名称 -> 驱动实例
	templates map[string]map[string]TemplateConfig // 模板别名 -> 驱动名 -> 映射
	chains    map[string]Chain                     // 链名称 -> 发送链

	mu      sync.Mutex
	breaker map[string]*breakState // 账号名称 -> 熔断状态
	now     func() time.Time       // 便于测试注入
}

// Send 按发送链发送短信
// 网络错误、超时、运营商限流或服务端错误时切换到链上的下一个账号；
// 参数错误（手机号非法、模板未审核）立即失败不切换；最多尝试 max_attempts 个账号
//
// 参数：
//   - ctx: 上下文；无截止时间时单次调用使用 failover.timeout_ms 超时
//   - phone: 接收号码
//   - templateAlias: 模板别名，经配置映射到各运营商的签名与模板 ID
//   - params: 模板变量
//   - chain: 发送链名称；允许多值取第一个，缺省时用 default_chain 指向的链
//
// 返回值：
//   - *Result: 发送成功时返回实际发送的账号与运营商侧 ID
//   - error: 全部尝试失败或配置错误时返回
//
// 使用示例：
//
//	res, err := mgr.Send(ctx, "13800138000", "login_code", map[string]string{"code": "888888"})
func (m *Manager) Send(ctx context.Context, phone, templateAlias string, params map[string]string, chain ...string) (*Result, error) {
	// 模板别名整体未配置时立即失败：这不是单个账号的问题，切换没有意义
	if len(m.templates[templateAlias]) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrTemplateNotFound, templateAlias)
	}

	chainName := ""
	if len(chain) > 0 {
		chainName = chain[0]
	}
	if chainName == "" {
		chainName = m.cfg.DefaultChain
	}
	if chainName == "" {
		chainName = "default"
	}
	ch, ok := m.chains[chainName]
	if !ok || len(ch.Nodes) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrChainNotConfigured, chainName)
	}

	maxAttempts := m.cfg.Failover.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 2
	}
	if maxAttempts > len(ch.Nodes) {
		maxAttempts = len(ch.Nodes)
	}

	var lastErr error
	attempted := 0
	for _, nodeName := range ch.Nodes {
		if attempted >= maxAttempts {
			break
		}
		driver, ok := m.providers[nodeName]
		if !ok {
			// 账号不存在或配置不完整，跳过换下一个账号
			lastErr = fmt.Errorf("账号 %s 未配置", nodeName)
			continue
		}
		if m.isBreaked(nodeName) {
			lastErr = fmt.Errorf("账号 %s 暂停发送中", nodeName)
			continue
		}

		tmpl, ok := m.templates[templateAlias][driver.Name()]
		if !ok {
			// 该别名缺少当前驱动的映射，换下一个账号
			lastErr = fmt.Errorf("账号 %s 缺少模板 %s 的映射", nodeName, templateAlias)
			continue
		}

		attempted++
		callCtx := ctx
		cancel := context.CancelFunc(nil)
		if m.cfg.Failover.TimeoutMs > 0 && contextDeadlineMissing(ctx) {
			callCtx, cancel = context.WithTimeout(ctx, time.Duration(m.cfg.Failover.TimeoutMs)*time.Millisecond)
		}

		res, err := driver.Send(callCtx, Request{
			Phone:          phone,
			SignName:       tmpl.SignName,
			TemplateCode:   tmpl.TemplateCode,
			TemplateParams: params,
		})
		if cancel != nil {
			cancel()
		}

		if err == nil {
			m.recordSuccess(nodeName)
			res.ProviderName = nodeName
			res.Driver = driver.Name()
			return res, nil
		}

		// 参数错误重试也不会成功，立即失败
		var perr *ParamError
		if errors.As(err, &perr) {
			return nil, fmt.Errorf("账号 %s 参数错误: %w", nodeName, err)
		}

		m.recordFailure(nodeName)
		lastErr = fmt.Errorf("账号 %s 发送失败: %w", nodeName, err)
	}

	if lastErr == nil {
		lastErr = fmt.Errorf("%w: %s", ErrChainNotConfigured, chainName)
	}
	return nil, fmt.Errorf("短信发送失败（已尝试 %d 个账号）: %w", attempted, lastErr)
}

// isBreaked 判断账号是否处于熔断暂停期
//
// 参数：
//   - nodeName: 账号名称
//
// 返回值：
//   - bool: 是否暂停中
func (m *Manager) isBreaked(nodeName string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	st, ok := m.breaker[nodeName]
	if !ok {
		return false
	}
	if !st.openUntil.IsZero() && m.now().Before(st.openUntil) {
		return true
	}
	// 暂停期已过，恢复计数
	st.openUntil = time.Time{}
	return false
}

// recordSuccess 记录一次发送成功：清零连续失败计数，解除熔断
//
// 参数：
//   - nodeName: 账号名称
func (m *Manager) recordSuccess(nodeName string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.breaker, nodeName)
}

// recordFailure 记录一次发送失败：连续失败达到阈值后暂停该账号一段时间
//
// 参数：
//   - nodeName: 账号名称
func (m *Manager) recordFailure(nodeName string) {
	threshold := m.cfg.Failover.OpenThreshold
	openSeconds := m.cfg.Failover.OpenSeconds
	if threshold <= 0 {
		threshold = 10
	}
	if openSeconds <= 0 {
		openSeconds = 60
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	st, ok := m.breaker[nodeName]
	if !ok {
		st = &breakState{}
		m.breaker[nodeName] = st
	}
	st.consecutive++
	if st.consecutive >= threshold {
		st.openUntil = m.now().Add(time.Duration(openSeconds) * time.Second)
		st.consecutive = 0
	}
}

// contextDeadlineMissing 判断上下文是否没有截止时间
//
// 参数：
//   - ctx: 上下文
//
// 返回值：
//   - bool: 是否缺少截止时间
func contextDeadlineMissing(ctx context.Context) bool {
	_, ok := ctx.Deadline()
	return !ok
}
