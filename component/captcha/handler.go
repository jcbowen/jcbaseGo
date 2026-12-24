package captcha

import (
	"embed"
	"encoding/base64"
	"errors"
	"io/fs"
	"math"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/jcbowen/jcbaseGo/errcode"
	"github.com/jcbowen/jcbaseGo/middleware"
)

//go:embed web/captcha.js
var scriptFS embed.FS

// Handlers 拼图验证码 HTTP 路由处理器
// 提供取图、校验与内嵌前端脚本三个接口，响应遵循 jcbaseGo 统一响应约定
// （code/message/data）。验证码管理器由调用方创建并与登录接口共享，
// 保证一次性票据全局有效
type Handlers struct {
	manager     *Manager                  // 与登录接口共享的验证码管理器
	debugAnswer bool                      // 是否在取图响应中附带正确偏移量（仅供联调测试，release 环境严禁开启）
	bindKeyFunc func(*gin.Context) string // 绑定键提取函数；为 nil 时使用客户端 IP
}

// HandlerOption 处理器配置选项函数
type HandlerOption func(*Handlers)

// WithDebugAnswer 设置是否在取图响应中附带正确拖拽偏移量（debug_move_x）
// 仅供本地/测试环境自动化联调使用，开启等于验证码对脚本不设防
//
// 参数：
//   - enabled: 是否开启
//
// 返回值：
//   - HandlerOption: 选项函数
//
// 使用示例：
//
//	if cfg.Server.Mode != "release" {
//	    opts = append(opts, captcha.WithDebugAnswer(true))
//	}
func WithDebugAnswer(enabled bool) HandlerOption {
	return func(h *Handlers) { h.debugAnswer = enabled }
}

// WithBindKeyFunc 设置绑定键提取函数，由调用方决定限频、封禁与票据绑定的键
// 默认绑定键为客户端 IP；移动网络下出口 IP 易变化，App 场景可传客户端设备标识（如 X-Device-Id）。
// 函数返回空字符串时回落为客户端 IP，与不设置本选项时的行为一致，对既有调用方无影响
//
// 参数：
//   - f: 从 gin 上下文提取绑定键的函数
//
// 返回值：
//   - HandlerOption: 选项函数
//
// 使用示例：
//
//	h := captcha.NewHandlers(mgr, captcha.WithBindKeyFunc(func(c *gin.Context) string {
//	    return c.GetHeader("X-Device-Id")
//	}))
func WithBindKeyFunc(f func(*gin.Context) string) HandlerOption {
	return func(h *Handlers) { h.bindKeyFunc = f }
}

// NewHandlers 创建验证码路由处理器
//
// 参数：
//   - manager: 验证码管理器（与登录接口共享同一实例）
//   - opts: 可选配置项
//
// 返回值：
//   - *Handlers: 处理器指针
//
// 使用示例：
//
//	mgr := captcha.NewManager()
//	h := captcha.NewHandlers(mgr)
//	h.RegisterRoutes(r.Group("/system/auth"))
func NewHandlers(manager *Manager, opts ...HandlerOption) *Handlers {
	h := &Handlers{manager: manager}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

// RegisterRoutes 注册验证码相关路由
// 注册内容：
//   - GET  {group}/captcha      获取拼图验证码挑战
//   - POST {group}/captcha/verify 校验拖拽位置并换取一次性票据
//   - GET  {group}/captcha.js   内嵌前端脚本（纯原生 JS，无需构建）
//
// 参数：
//   - rg: gin 路由组（路由前缀由调用方决定）
//
// 使用示例：
//
//	captcha.NewHandlers(mgr).RegisterRoutes(r.Group("/api/system/auth"))
func (h *Handlers) RegisterRoutes(rg *gin.RouterGroup) {
	rg.GET("/captcha", h.Get)
	rg.POST("/captcha/verify", h.Verify)
	rg.GET("/captcha.js", h.Script)
}

// captchaGetResponse 取图接口响应内容
type captchaGetResponse struct {
	CaptchaID       string `json:"captcha_id"`             // 验证码 ID，校验时原样回传
	BackgroundImage string `json:"background_image"`       // 底图 data URI
	PuzzleImage     string `json:"puzzle_image"`           // 拼图块 data URI（透明背景）
	PuzzleTop       int    `json:"puzzle_top"`             // 拼图块垂直位置
	PuzzleWidth     int    `json:"puzzle_width"`           // 拼图块画布宽度（含凸起/凹陷，客户端按此渲染）
	PuzzleHeight    int    `json:"puzzle_height"`          // 拼图块画布高度（客户端按此渲染）
	Width           int    `json:"width"`                  // 底图宽度
	Height          int    `json:"height"`                 // 底图高度
	DebugMoveX      *int   `json:"debug_move_x,omitempty"` // 正确偏移量，仅调试模式返回
}

// captchaVerifyRequest 拼图验证码校验请求参数
type captchaVerifyRequest struct {
	CaptchaID  string            `json:"captcha_id" binding:"required"` // 取图接口返回的验证码 ID
	MoveX      float64           `json:"move_x"`                        // 拖拽偏移量（移动端 DPR 换算会产生小数，服务端取整后校验）
	Trajectory []TrajectoryPoint `json:"trajectory"`                    // 拖拽轨迹采样点，用于服务端行为校验
}

// BindKey 返回本次请求的绑定键：优先使用 WithBindKeyFunc 设置的提取函数，
// 函数未设置或返回空串时使用客户端 IP。
// 票据消费方（如登录接口）必须调用本方法获取键后传给 Manager.ConsumeTicket，
// 与取图/校验接口共用同一提取与回落逻辑，否则票据无法消费
//
// 参数：
//   - c: gin 上下文
//
// 返回值：
//   - string: 绑定键
//
// 使用示例：
//
//	if !mgr.ConsumeTicket(h.BindKey(c), req.CaptchaTicket) {
//	    middleware.Error(c, errcode.BadRequest, "请先完成拼图验证")
//	    return
//	}
func (h *Handlers) BindKey(c *gin.Context) string {
	if h.bindKeyFunc != nil {
		if key := strings.TrimSpace(h.bindKeyFunc(c)); key != "" {
			return key
		}
	}
	return c.ClientIP()
}

// Get 获取拼图验证码挑战
// 返回底图、拼图块图片（data URI）与拼图块垂直位置；调试模式下附带正确偏移量供联调测试
//
// 参数：
//   - c: gin 上下文
func (h *Handlers) Get(c *gin.Context) {
	ch, err := h.manager.Generate(h.BindKey(c))
	if err != nil {
		middleware.Error(c, rateLimitCode(err), err.Error())
		return
	}

	data := captchaGetResponse{
		CaptchaID:       ch.ID,
		BackgroundImage: toDataURI(ch.BackgroundImage),
		PuzzleImage:     toDataURI(ch.PuzzleImage),
		PuzzleTop:       ch.PuzzleTop,
		PuzzleWidth:     ch.PuzzleWidth,
		PuzzleHeight:    ch.PuzzleHeight,
		Width:           ch.Width,
		Height:          ch.Height,
	}
	// 调试模式附带正确答案，供自动化联调测试使用
	if h.debugAnswer {
		answer := ch.AnswerX
		data.DebugMoveX = &answer
	}
	middleware.Success(c, data)
}

// Verify 校验拼图拖拽位置
// 校验通过签发与绑定键（默认客户端 IP）绑定的一次性登录票据；无论成败该验证码立即作废，失败需重新取图
//
// 参数：
//   - c: gin 上下文
func (h *Handlers) Verify(c *gin.Context) {
	var req captchaVerifyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.Error(c, errcode.BadRequest, "参数错误："+err.Error())
		return
	}

	ticket, err := h.manager.Verify(h.BindKey(c), req.CaptchaID, int(math.Round(req.MoveX)), req.Trajectory)
	if err != nil {
		middleware.Error(c, rateLimitCode(err), err.Error())
		return
	}

	middleware.Success(c, gin.H{
		"ticket":     ticket,
		"expires_in": int64(h.manager.cfg.TicketTTL.Seconds()),
	})
}

// Script 返回内嵌的前端验证码脚本
// 纯原生 JS 实现（无框架、无构建步骤），页面以 <script src> 引入后调用
// PuzzleCaptcha.mount 挂载；脚本默认按自身 URL 推断接口地址，天然兼容子路径部署
//
// 参数：
//   - c: gin 上下文
func (h *Handlers) Script(c *gin.Context) {
	content, err := fs.ReadFile(scriptFS, "web/captcha.js")
	if err != nil {
		middleware.Error(c, errcode.InternalServerError, "验证码脚本读取失败")
		return
	}
	c.Data(http.StatusOK, "application/javascript; charset=utf-8", content)
	c.Header("Cache-Control", "no-store")
}

// rateLimitCode 将语义化错误映射为响应码：限频/封禁/存量上限归入 429，其余归入 400
//
// 参数：
//   - err: 管理器返回的错误
//
// 返回值：
//   - int: 响应码
func rateLimitCode(err error) int {
	if errors.Is(err, ErrTooManyRequests) || errors.Is(err, ErrIPBanned) || errors.Is(err, ErrStoreFull) {
		return errcode.TooManyRequests
	}
	return errcode.BadRequest
}

// toDataURI 将 PNG 字节编码为 data URI，便于前端 <img> 直接渲染
//
// 参数：
//   - pngData: PNG 图片字节
//
// 返回值：
//   - string: data:image/png;base64,... 格式的字符串
func toDataURI(pngData []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngData)
}
