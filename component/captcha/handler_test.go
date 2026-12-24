package captcha

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/jcbowen/jcbaseGo/errcode"
)

// newTestRouter 创建测试用路由：管理器最小时间熵设为 1ns（非零值避免被默认值回填覆盖），
// 使进程内 HTTP 用例可在取图后立即校验
//
// 参数：
//   - t: 测试对象
//
// 返回值：
//   - *gin.Engine: 路由引擎
//   - *Manager: 管理器（供用例直接取图/消费票据）
func newTestRouter(t *testing.T) (*gin.Engine, *Manager) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	m := NewManager(WithConfig(Config{MinVerifyInterval: time.Nanosecond}))
	t.Cleanup(m.Close)

	r := gin.New()
	h := NewHandlers(m, WithDebugAnswer(true))
	h.RegisterRoutes(r.Group("/auth"))
	return r, m
}

// doRequest 执行一次请求并返回记录器
//
// 参数：
//   - r: 路由引擎
//   - method: 请求方法
//   - path: 请求路径
//   - body: 请求体（可为空串）
//
// 返回值：
//   - *httptest.ResponseRecorder: 响应记录器
func doRequest(r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// decodeBody 解析统一响应结构
//
// 参数：
//   - w: 响应记录器
//
// 返回值：
//   - int: 业务响应码
//   - map: data 字段内容
func decodeBody(t *testing.T, w *httptest.ResponseRecorder) (int, map[string]any) {
	t.Helper()
	var resp struct {
		Code    int            `json:"code"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应解析失败: %v body=%s", err, w.Body.String())
	}
	return resp.Code, resp.Data
}

// TestHandlersGetAndVerifyFlow 覆盖取图 →（调试答案）校验 → 票据消费的完整 HTTP 链路
func TestHandlersGetAndVerifyFlow(t *testing.T) {
	r, m := newTestRouter(t)

	// 取图：调试模式下应附带正确偏移量
	w := doRequest(r, http.MethodGet, "/auth/captcha", "")
	if w.Code != http.StatusOK {
		t.Fatalf("取图状态码异常: %d", w.Code)
	}
	code, data := decodeBody(t, w)
	if code != errcode.Success {
		t.Fatalf("取图业务码异常: code=%d msg=%s", code, data["message"])
	}
	captchaID, _ := data["captcha_id"].(string)
	answerX, ok := data["debug_move_x"].(float64)
	if captchaID == "" || !ok {
		t.Fatalf("取图响应缺少 captcha_id/debug_move_x: %v", data)
	}
	if bg, _ := data["background_image"].(string); !strings.HasPrefix(bg, "data:image/png;base64,") {
		t.Fatal("底图应为 data URI 格式")
	}
	if pw, _ := data["puzzle_width"].(float64); int(pw) != puzzleWidth {
		t.Fatalf("取图响应 puzzle_width 应为 %d，得到 %v", puzzleWidth, data["puzzle_width"])
	}
	if ph, _ := data["puzzle_height"].(float64); int(ph) != pieceSize {
		t.Fatalf("取图响应 puzzle_height 应为 %d，得到 %v", pieceSize, data["puzzle_height"])
	}

	// 校验：使用调试答案 + 拟人轨迹
	moveX := int(answerX)
	payload, _ := json.Marshal(map[string]any{
		"captcha_id": captchaID,
		"move_x":     moveX,
		"trajectory": humanTrajectory(moveX),
	})
	w = doRequest(r, http.MethodPost, "/auth/captcha/verify", string(payload))
	code, data = decodeBody(t, w)
	if code != errcode.Success {
		t.Fatalf("校验业务码异常: code=%d", code)
	}
	ticket, _ := data["ticket"].(string)
	if ticket == "" {
		t.Fatal("校验通过应返回 ticket")
	}
	if !m.ConsumeTicket("192.0.2.1", ticket) {
		t.Fatal("签发 IP 应能消费票据")
	}

	// 二次校验：验证码已消费，应返回 400
	w = doRequest(r, http.MethodPost, "/auth/captcha/verify", string(payload))
	code, _ = decodeBody(t, w)
	if code != errcode.BadRequest {
		t.Fatalf("二次校验应返回 400，实际: %d", code)
	}
}

// TestHandlersVerifyParams 覆盖校验接口参数错误分支
func TestHandlersVerifyParams(t *testing.T) {
	r, _ := newTestRouter(t)

	// 缺少必填的 captcha_id
	w := doRequest(r, http.MethodPost, "/auth/captcha/verify", `{"move_x":10}`)
	code, _ := decodeBody(t, w)
	if code != errcode.BadRequest {
		t.Fatalf("缺少 captcha_id 应返回 400，实际: %d", code)
	}

	// 不存在的验证码
	w = doRequest(r, http.MethodPost, "/auth/captcha/verify", `{"captcha_id":"not-exist","move_x":10}`)
	code, _ = decodeBody(t, w)
	if code != errcode.BadRequest {
		t.Fatalf("验证码不存在应返回 400，实际: %d", code)
	}
}

// TestHandlersScript 覆盖内嵌脚本下发路由
func TestHandlersScript(t *testing.T) {
	r, _ := newTestRouter(t)

	w := doRequest(r, http.MethodGet, "/auth/captcha.js", "")
	if w.Code != http.StatusOK {
		t.Fatalf("脚本下发状态码异常: %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("Content-Type 异常: %s", ct)
	}
	if !strings.Contains(w.Body.String(), "PuzzleCaptcha.mount") {
		t.Fatal("脚本应包含挂载入口 PuzzleCaptcha.mount")
	}
}

// TestRateLimitCodeMapping 覆盖语义化错误到响应码的映射
func TestRateLimitCodeMapping(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{ErrTooManyRequests, errcode.TooManyRequests},
		{ErrIPBanned, errcode.TooManyRequests},
		{ErrStoreFull, errcode.TooManyRequests},
		{ErrMismatch, errcode.BadRequest},
		{ErrCaptchaNotFound, errcode.BadRequest},
		{ErrCaptchaExpired, errcode.BadRequest},
	}
	for _, c := range cases {
		if got := rateLimitCode(c.err); got != c.want {
			t.Fatalf("错误 %v 应映射为 %d，实际 %d", c.err, c.want, got)
		}
	}
}

// TestHandlersBindKeyFunc 覆盖 WithBindKeyFunc 选项：取图、校验与票据消费均使用自定义绑定键
func TestHandlersBindKeyFunc(t *testing.T) {
	gin.SetMode(gin.TestMode)
	m := NewManager(WithConfig(Config{MinVerifyInterval: time.Nanosecond}))
	t.Cleanup(m.Close)

	r := gin.New()
	h := NewHandlers(m, WithDebugAnswer(true),
		WithBindKeyFunc(func(c *gin.Context) string { return c.GetHeader("X-Device-Id") }))
	h.RegisterRoutes(r.Group("/auth"))

	// 用同一设备标识取图并校验（返回调试答案）
	doDevice := func(method, path, body string) (*httptest.ResponseRecorder, map[string]any) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Device-Id", "device-001")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		_, data := decodeBody(t, w)
		return w, data
	}

	_, data := doDevice(http.MethodGet, "/auth/captcha", "")
	captchaID, _ := data["captcha_id"].(string)
	answerX, ok := data["debug_move_x"].(float64)
	if captchaID == "" || !ok {
		t.Fatalf("取图响应异常: %v", data)
	}

	moveX := int(answerX)
	payload, _ := json.Marshal(map[string]any{
		"captcha_id": captchaID,
		"move_x":     moveX,
		"trajectory": humanTrajectory(moveX),
	})
	_, data = doDevice(http.MethodPost, "/auth/captcha/verify", string(payload))
	ticket, _ := data["ticket"].(string)
	if ticket == "" {
		t.Fatalf("校验应返回 ticket: %v", data)
	}

	// 票据应绑定到设备标识而非 IP：设备一致可消费，IP 无法消费
	if m.ConsumeTicket("192.0.2.1", ticket) {
		t.Fatal("不同绑定键不应能消费票据")
	}
	if !m.ConsumeTicket("device-001", ticket) {
		t.Fatal("同一设备标识应能消费票据")
	}
}
