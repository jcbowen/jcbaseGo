// Package captcha 轻量级拖拽拼图验证码（含服务端绘图、行为校验与内嵌前端脚本）
// 核心逻辑仅依赖 Go 标准库：底图由程序化绘制生成，无第三方代码与图片素材，许可证风险为零，可安全商用。
// 安全设计：
//   - 缺口正确位置（答案）仅存于服务端，前端只获得图片与验证码 ID
//   - 校验通过后签发一次性 ticket（绑定客户端 IP、限时有效），登录接口消费后立即失效
//   - 按 IP 对「取图」与「校验」分别做固定窗口限频，校验失败立即作废验证码
//   - 行为校验：前端随校验上送拖拽轨迹，服务端校验时长/加减速/非匀速特征，拦截纯 API 脚本提交
//   - 时间熵：取图到校验存在最小时间间隔，拦截取图后瞬间提交
//   - 失败封禁：按 IP 统计校验失败次数，累计超限临时封禁
//   - 图像对抗：拼图形状与缺口阴影参数逐次随机化，抬升截图识别成本
//
// 存储说明：验证码与票据状态通过 Store 接口存取，默认使用进程内存实现（单实例部署）；
// 多实例部署可实现基于 Redis 等共享存储的 Store 注入。限频、失败计数与封禁为进程内状态，
// 多实例部署时限频阈值按实例数倍增（可按实例数等比调小）。
package captcha

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	mrand "math/rand/v2"
	"sync"
	"time"

	"github.com/jcbowen/jcbaseGo/component/helper"
)

// 策略默认值常量（可经 Config / Option 覆盖）
const (
	// CaptchaTTL 验证码有效期，超时未校验自动作废
	CaptchaTTL = 2 * time.Minute
	// TicketTTL 校验通过后签发的一次性登录票据有效期
	TicketTTL = 2 * time.Minute
	// Tolerance 拖拽位置校验容差（像素）
	Tolerance = 3
	// MaxStoreSize 待校验验证码的最大存量，防止内存被恶意刷爆
	MaxStoreSize = 1000
	// GenerateLimitPerMin 单 IP 每分钟最大取图次数
	GenerateLimitPerMin = 30
	// VerifyLimitPerMin 单 IP 每分钟最大校验次数
	VerifyLimitPerMin = 60
	// MinVerifyInterval 取图到校验的最小时间间隔：人类观察缺口再完成拖拽不可能快于此值，
	// 快速提交直接判定为脚本行为
	MinVerifyInterval = 500 * time.Millisecond
	// MinTrajectoryPoints 合法拖拽轨迹的最少采样点数
	MinTrajectoryPoints = 6
	// MinDragDuration 合法拖拽轨迹的最短时长
	MinDragDuration = 250 * time.Millisecond
	// MaxDragDuration 合法拖拽轨迹的最长时长（超长视为异常会话）
	MaxDragDuration = 15 * time.Second
	// BanFailureLimit 触发临时封禁的失败次数阈值（统计窗口内）
	BanFailureLimit = 10
	// BanWindow 校验失败次数的统计窗口
	BanWindow = 10 * time.Minute
	// BanDuration 触发阈值后的临时封禁时长
	BanDuration = 5 * time.Minute
)

// 语义化错误，调用方可据此映射为不同的 HTTP 提示
var (
	// ErrTooManyRequests 触发 IP 限频或存量上限
	ErrTooManyRequests = errors.New("请求过于频繁，请稍后再试")
	// ErrStoreFull 验证码存量达到上限
	ErrStoreFull = errors.New("验证码服务繁忙，请稍后再试")
	// ErrCaptchaNotFound 验证码不存在或已使用
	ErrCaptchaNotFound = errors.New("验证码无效，请刷新后重试")
	// ErrCaptchaExpired 验证码已过期
	ErrCaptchaExpired = errors.New("验证码已过期，请刷新后重试")
	// ErrMismatch 拖拽位置不正确
	ErrMismatch = errors.New("拼图位置不正确，请重试")
	// ErrInvalidTicket 票据无效、已使用或已过期
	ErrInvalidTicket = errors.New("请先完成拼图验证")
	// ErrIPBanned 校验失败次数过多被临时封禁
	ErrIPBanned = errors.New("验证失败次数过多，请稍后再试")
)

// TrajectoryPoint 拖拽轨迹采样点
// t 为相对拖拽起点的毫秒数，x 为拼图块水平偏移（像素），y 为指针纵向偏移（像素）
type TrajectoryPoint struct {
	T int64 `json:"t"`
	X int   `json:"x"`
	Y int   `json:"y"`
}

// Challenge 一次取图生成的验证码挑战
// AnswerX 为正确拖拽偏移量（拼图块容器左上角的水平像素位置），是否下发由路由的调试开关决定
type Challenge struct {
	ID              string // 验证码 ID，客户端校验时原样回传
	BackgroundImage []byte // 底图 PNG（含缺口阴影）
	PuzzleImage     []byte // 拼图块 PNG（透明背景）
	PuzzleTop       int    // 拼图块在底图上的垂直位置（像素）
	AnswerX         int    // 正确拖拽偏移量，仅供服务端测试/调试使用
	Width           int    // 底图宽度
	Height          int    // 底图高度
	PuzzleWidth     int    // 拼图块画布宽度（含凸起/凹陷；随响应下发，客户端按此渲染免于硬编码）
	PuzzleHeight    int    // 拼图块画布高度（随响应下发，客户端按此渲染免于硬编码）
}

// Config 验证码策略配置
// 零值字段自动填充默认值（与上方常量一致），经 Option 覆盖后以覆盖值为准
type Config struct {
	CaptchaTTL          time.Duration `default:"2m"`    // 验证码有效期
	TicketTTL           time.Duration `default:"2m"`    // 一次性票据有效期
	Tolerance           int           `default:"3"`     // 位置校验容差（像素）
	MaxStoreSize        int           `default:"1000"`  // 待校验验证码存量上限
	GenerateLimitPerMin int           `default:"30"`    // 单 IP 每分钟取图上限
	VerifyLimitPerMin   int           `default:"60"`    // 单 IP 每分钟校验上限
	MinVerifyInterval   time.Duration `default:"500ms"` // 取图到校验最小间隔（时间熵）
	MinTrajectoryPoints int           `default:"6"`     // 轨迹最少采样点数
	MinDragDuration     time.Duration `default:"250ms"` // 轨迹最短时长
	MaxDragDuration     time.Duration `default:"15s"`   // 轨迹最长时长
	BanFailureLimit     int           `default:"10"`    // 触发封禁的失败次数阈值
	BanWindow           time.Duration `default:"10m"`   // 失败计数统计窗口
	BanDuration         time.Duration `default:"5m"`    // 封禁时长
	CleanupInterval     time.Duration `default:"30s"`   // 过期数据清理周期
}

// Option 管理器配置选项函数
type Option func(*Manager)

// WithStore 注入自定义存储实现（默认为进程内存实现，多实例部署时注入共享存储）
//
// 参数：
//   - s: 存储实现
//
// 返回值：
//   - Option: 选项函数
//
// 使用示例：
//
//	mgr := captcha.NewManager(captcha.WithStore(myRedisStore{}))
func WithStore(s Store) Option {
	return func(m *Manager) {
		if s != nil {
			m.store = s
		}
	}
}

// WithConfig 以整体配置覆盖策略参数
// 传入配置中的零值字段视为未设置，会先按 default tag 填充默认值，因此
// 无法通过本选项将参数显式置为零值（如需近似零值请传入 1ms/1 等极小值）
//
// 参数：
//   - c: 策略配置
//
// 返回值：
//   - Option: 选项函数
//
// 使用示例：
//
//	mgr := captcha.NewManager(captcha.WithConfig(captcha.Config{CaptchaTTL: time.Minute}))
func WithConfig(c Config) Option {
	return func(m *Manager) {
		_ = helper.CheckAndSetDefault(&c)
		m.cfg = c
	}
}

// WithCaptchaTTL 设置验证码有效期
//
// 参数：
//   - d: 有效时长
//
// 返回值：
//   - Option: 选项函数
func WithCaptchaTTL(d time.Duration) Option {
	return func(m *Manager) { m.cfg.CaptchaTTL = d }
}

// WithTicketTTL 设置一次性票据有效期
//
// 参数：
//   - d: 有效时长
//
// 返回值：
//   - Option: 选项函数
func WithTicketTTL(d time.Duration) Option {
	return func(m *Manager) { m.cfg.TicketTTL = d }
}

// WithTolerance 设置拖拽位置校验容差（像素）
//
// 参数：
//   - n: 容差
//
// 返回值：
//   - Option: 选项函数
func WithTolerance(n int) Option {
	return func(m *Manager) { m.cfg.Tolerance = n }
}

// WithRateLimit 设置单 IP 取图与校验的每分钟限频阈值
//
// 参数：
//   - generate: 每分钟取图上限
//   - verify: 每分钟校验上限
//
// 返回值：
//   - Option: 选项函数
func WithRateLimit(generate, verify int) Option {
	return func(m *Manager) {
		m.cfg.GenerateLimitPerMin = generate
		m.cfg.VerifyLimitPerMin = verify
	}
}

// rateEntry 固定窗口限频计数器
type rateEntry struct {
	windowStart time.Time // 窗口起始时间
	count       int       // 窗口内已计数
}

// Manager 拼图验证码管理器
// 验证码与票据经 Store 存取，限频、失败计数与封禁为进程内状态，并发安全
type Manager struct {
	cfg   Config // 策略配置
	store Store  // 验证码与票据存储

	mu       sync.Mutex
	rates    map[string]*rateEntry // 取图/校验限频计数（key: ip:action）
	failures map[string]*rateEntry // 校验失败计数（基于 BanWindow）
	bans     map[string]time.Time  // IP 临时封禁截止时间

	stopOnce sync.Once     // 保证 Close 幂等
	stopCh   chan struct{} // 后台清理协程退出信号
}

// NewManager 创建验证码管理器并启动后台过期清理协程
// 使用完毕后应调用 Close 停止清理协程；多实例部署时通过 WithStore 注入共享存储
//
// 参数：
//   - opts: 可选配置项
//
// 返回值：
//   - *Manager: 管理器指针
//
// 使用示例：
//
//	mgr := captcha.NewManager()
//	ch, err := mgr.Generate("1.2.3.4")
func NewManager(opts ...Option) *Manager {
	m := &Manager{
		rates:    make(map[string]*rateEntry),
		failures: make(map[string]*rateEntry),
		bans:     make(map[string]time.Time),
		stopCh:   make(chan struct{}),
	}
	// 先按 default tag 填充策略默认值，再应用显式覆盖项
	_ = helper.CheckAndSetDefault(&m.cfg)
	m.store = newMemoryStore()
	for _, opt := range opts {
		opt(m)
	}
	go m.janitor()
	return m
}

// Close 停止后台过期清理协程（幂等，可重复调用）
// 使用示例：
//
//	defer mgr.Close()
func (m *Manager) Close() {
	m.stopOnce.Do(func() { close(m.stopCh) })
}

// Generate 生成一次拼图验证码挑战（底图 + 拼图块 + 服务端答案）
//
// 参数：
//   - ip: 客户端 IP，用于限频
//
// 返回值：
//   - *Challenge: 挑战内容，含图片字节与验证码 ID
//   - error: 触发封禁、限频、存量上限或图片生成失败时返回
//
// 使用示例：
//
//	ch, err := mgr.Generate(c.ClientIP())
func (m *Manager) Generate(ip string) (*Challenge, error) {
	if m.isBanned(ip) {
		return nil, ErrIPBanned
	}
	if !m.allow(ip, "generate", m.cfg.GenerateLimitPerMin) {
		return nil, ErrTooManyRequests
	}

	// 存量上限保护：存储实现支持存量查询时生效
	if c, ok := m.store.(Counter); ok && c.Size() >= m.cfg.MaxStoreSize {
		return nil, ErrStoreFull
	}

	bg, gapX, gapY, err := drawChallenge()
	if err != nil {
		return nil, err
	}

	id, err := randomToken()
	if err != nil {
		return nil, err
	}

	now := time.Now()
	entry := CaptchaEntry{
		AnswerX:  gapX - knobRadius,
		IssuedAt: now,
		ExpireAt: now.Add(m.cfg.CaptchaTTL),
	}
	if err := m.store.SaveCaptcha(id, entry, m.cfg.CaptchaTTL); err != nil {
		return nil, err
	}

	return &Challenge{
		ID:              id,
		BackgroundImage: bg.background,
		PuzzleImage:     bg.puzzle,
		PuzzleTop:       gapY,
		AnswerX:         entry.AnswerX,
		Width:           bgWidth,
		Height:          bgHeight,
		PuzzleWidth:     puzzleWidth,
		PuzzleHeight:    pieceSize,
	}, nil
}

// Verify 校验用户拖拽位置，通过后签发绑定 IP 的一次性登录票据
// 校验分三层：行为轨迹（时长/加减速/非匀速）→ 取图间隔（时间熵）→ 拖拽位置；
// 无论成功与否都会消费该验证码：失败需重新取图，防止对同一缺口反复猜测。
// 失败（位置/轨迹/间隔不符）会计入 IP 失败统计，累计超限触发临时封禁
//
// 参数：
//   - ip: 客户端 IP，用于限频、封禁与票据绑定
//   - id: 验证码 ID
//   - moveX: 用户拖拽偏移量（拼图块容器的水平像素位置）
//   - traj: 前端采集的拖拽轨迹采样点，用于行为校验
//
// 返回值：
//   - string: 校验成功时返回一次性登录票据
//   - error: 封禁、限频、验证码无效/过期、轨迹或位置不正确时返回对应语义化错误
//
// 使用示例：
//
//	ticket, err := mgr.Verify(c.ClientIP(), req.CaptchaID, int(math.Round(req.MoveX)), req.Trajectory)
func (m *Manager) Verify(ip, id string, moveX int, traj []TrajectoryPoint) (string, error) {
	if m.isBanned(ip) {
		return "", ErrIPBanned
	}
	if !m.allow(ip, "verify", m.cfg.VerifyLimitPerMin) {
		return "", ErrTooManyRequests
	}

	// 原子取出即消费，保证同一验证码不可重复校验
	entry, ok, err := m.store.TakeCaptcha(id)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrCaptchaNotFound
	}
	if time.Now().After(entry.ExpireAt) {
		return "", ErrCaptchaExpired
	}

	// 时间熵：取图后瞬间提交视为脚本行为。
	// elapsed <= 0 表示单调时钟读数未前进——Windows 上 Go 的单调时钟为内核
	// InterruptTime（约 0.5~15.6ms 才更新一个 tick），快速提交可能与取图落在同一
	// tick 使 Since 为 0；虚拟机时钟回退则使 Since 为负。此时无法测量真实间隔，
	// 宁纵勿枉放行（放行窗口最多一个 tick，对默认 500ms 阈值无实际安全意义）
	if elapsed := time.Since(entry.IssuedAt); elapsed > 0 && elapsed < m.cfg.MinVerifyInterval {
		m.countFailure(ip)
		return "", ErrMismatch
	}
	// 行为轨迹：匀速、瞬时、点数不足的轨迹判定为自动化拖拽
	if !m.validateTrajectory(traj, moveX) {
		m.countFailure(ip)
		return "", ErrMismatch
	}
	// 拖拽位置
	offset := moveX - entry.AnswerX
	if offset < -m.cfg.Tolerance || offset > m.cfg.Tolerance {
		m.countFailure(ip)
		return "", ErrMismatch
	}

	m.mu.Lock()
	delete(m.failures, ip)
	m.mu.Unlock()

	ticket, err := randomToken()
	if err != nil {
		return "", err
	}

	if err := m.store.SaveTicket(ticket, TicketEntry{
		IP:       ip,
		ExpireAt: time.Now().Add(m.cfg.TicketTTL),
	}, m.cfg.TicketTTL); err != nil {
		return "", err
	}
	return ticket, nil
}

// ConsumeTicket 消费一次性登录票据
// 票据必须与签发时的客户端 IP 一致且未过期，仅有效消费时删除；无效尝试不销毁票据
//
// 参数：
//   - ip: 客户端 IP
//   - ticket: 待消费的票据
//
// 返回值：
//   - bool: 票据有效并成功消费时为 true
//
// 使用示例：
//
//	if !mgr.ConsumeTicket(c.ClientIP(), req.CaptchaTicket) { ... }
func (m *Manager) ConsumeTicket(ip, ticket string) bool {
	if ticket == "" {
		return false
	}
	ok, err := m.store.TakeTicket(ticket, ip)
	return err == nil && ok
}

// isBanned 判断 IP 是否处于临时封禁期（封禁到期后自动解除）
//
// 参数：
//   - ip: 客户端 IP
//
// 返回值：
//   - bool: 是否被封禁
func (m *Manager) isBanned(ip string) bool {
	if ip == "" {
		ip = "unknown"
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	banUntil, ok := m.bans[ip]
	if !ok {
		return false
	}
	if time.Now().After(banUntil) {
		delete(m.bans, ip)
		return false
	}
	return true
}

// countFailure 记录一次校验失败：BanWindow 窗口内累计达到 BanFailureLimit 时
// 将该 IP 临时封禁 BanDuration，并重置计数
//
// 参数：
//   - ip: 客户端 IP
func (m *Manager) countFailure(ip string) {
	if ip == "" {
		ip = "unknown"
	}
	now := time.Now()

	m.mu.Lock()
	defer m.mu.Unlock()

	entry, ok := m.failures[ip]
	if !ok || now.Sub(entry.windowStart) >= m.cfg.BanWindow {
		m.failures[ip] = &rateEntry{windowStart: now, count: 1}
		return
	}
	entry.count++
	if entry.count >= m.cfg.BanFailureLimit {
		m.bans[ip] = now.Add(m.cfg.BanDuration)
		delete(m.failures, ip)
	}
}

// validateTrajectory 校验拖拽轨迹是否具备人类行为特征
// 规则（阈值宁可放宽，避免误杀真人）：
//  1. 采样点数不低于 MinTrajectoryPoints
//  2. 时间戳单调不减，总时长在 [MinDragDuration, MaxDragDuration] 区间
//  3. 末点水平位置与提交的 moveX 一致（允许 2px 舍入误差）
//  4. 速度剖面存在明显变化（峰值速度 ≥ 平均速度 2 倍），排除匀速脚本拖拽
//
// 参数：
//   - traj: 轨迹采样点
//   - moveX: 提交的拖拽偏移量
//
// 返回值：
//   - bool: 轨迹是否通过行为校验
func (m *Manager) validateTrajectory(traj []TrajectoryPoint, moveX int) bool {
	n := len(traj)
	if n < m.cfg.MinTrajectoryPoints {
		return false
	}

	for i := 1; i < n; i++ {
		if traj[i].T < traj[i-1].T {
			return false
		}
	}

	duration := traj[n-1].T - traj[0].T
	minMs := m.cfg.MinDragDuration.Milliseconds()
	maxMs := m.cfg.MaxDragDuration.Milliseconds()
	if duration < minMs || duration > maxMs {
		return false
	}

	// 末点与提交偏移一致性（前端上送前已取整，允许 2px 舍入误差）
	if absInt(traj[n-1].X-moveX) > 2 {
		return false
	}

	// 逐段速度（跳过 dt=0 的重复时间戳），峰值速度需显著高于平均速度
	var maxSpeed, totalSpeed float64
	segCount := 0
	for i := 1; i < n; i++ {
		dt := traj[i].T - traj[i-1].T
		if dt <= 0 {
			continue
		}
		dx := float64(absInt(traj[i].X - traj[i-1].X))
		s := dx / float64(dt)
		segCount++
		totalSpeed += s
		if s > maxSpeed {
			maxSpeed = s
		}
	}
	if segCount == 0 || maxSpeed < 2*(totalSpeed/float64(segCount)) {
		return false
	}
	return true
}

// absInt 返回整数的绝对值
//
// 参数：
//   - v: 整数
//
// 返回值：
//   - int: 绝对值
func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// allow 固定窗口限频判断：每分钟每 IP 每 action 最多 limit 次
//
// 参数：
//   - ip: 客户端 IP
//   - action: 动作标识（generate / verify）
//   - limit: 窗口内允许的最大次数
//
// 返回值：
//   - bool: 是否放行
func (m *Manager) allow(ip, action string, limit int) bool {
	if ip == "" {
		ip = "unknown"
	}
	key := ip + ":" + action
	now := time.Now()

	m.mu.Lock()
	defer m.mu.Unlock()

	entry, ok := m.rates[key]
	if !ok || now.Sub(entry.windowStart) >= time.Minute {
		m.rates[key] = &rateEntry{windowStart: now, count: 1}
		return true
	}
	if entry.count >= limit {
		return false
	}
	entry.count++
	return true
}

// janitor 后台清理协程：周期性移除过期的验证码、票据与限频窗口
func (m *Manager) janitor() {
	ticker := time.NewTicker(m.cfg.CleanupInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			m.cleanup()
		case <-m.stopCh:
			return
		}
	}
}

// cleanup 清理所有过期状态
func (m *Manager) cleanup() {
	now := time.Now()

	m.mu.Lock()
	for key, entry := range m.rates {
		if now.Sub(entry.windowStart) >= time.Minute {
			delete(m.rates, key)
		}
	}
	for key, entry := range m.failures {
		if now.Sub(entry.windowStart) >= m.cfg.BanWindow {
			delete(m.failures, key)
		}
	}
	for ip, banUntil := range m.bans {
		if now.After(banUntil) {
			delete(m.bans, ip)
		}
	}
	m.mu.Unlock()

	// 存储实现自带清理能力时交由其清理过期验证码与票据
	if c, ok := m.store.(Cleaner); ok {
		c.Cleanup()
	}
}

// randomToken 生成 256 位加密随机十六进制串，用作验证码 ID 与登录票据
//
// 返回值：
//   - string: 64 位十六进制字符串
//   - error: 系统随机源不可用时返回
func randomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// randInt 返回 [min, max] 范围内的随机整数（含两端）
//
// 参数：
//   - min: 下界
//   - max: 上界
//
// 返回值：
//   - int: 随机整数
func randInt(min, max int) int {
	return min + mrand.IntN(max-min+1)
}
