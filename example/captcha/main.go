// 拼图验证码组件示例：注册路由 + 内嵌前端脚本 + 登录接口消费一次性票据
// 运行方式：
//
//	go run ./example/captcha
//	# 浏览器打开 http://localhost:8088/，完成拼图后观察控制台输出的票据
package main

import (
	"log"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/jcbowen/jcbaseGo/component/captcha"
	"github.com/jcbowen/jcbaseGo/errcode"
	"github.com/jcbowen/jcbaseGo/middleware"
)

// main 启动演示服务：验证码路由 + 示例登录接口 + 静态演示页
func main() {
	r := gin.Default()

	// 管理器需与登录接口共享同一实例（票据全局唯一）
	mgr := captcha.NewManager()
	defer mgr.Close()

	// 注册验证码路由：GET /auth/captcha、POST /auth/captcha/verify、GET /auth/captcha.js
	// 处理器实例需与登录接口共享，消费票据用 h.BindKey(c) 取绑定键
	h := captcha.NewHandlers(mgr)
	h.RegisterRoutes(r.Group("/auth"))

	// loginRequest 登录请求参数
	type loginRequest struct {
		Username      string `json:"username" binding:"required"`
		Password      string `json:"password" binding:"required"`
		CaptchaTicket string `json:"captcha_ticket" binding:"required"` // 拼图验证通过后签发的一次性票据
	}

	// 登录接口：先消费票据再执行登录逻辑
	r.POST("/auth/login", func(c *gin.Context) {
		var req loginRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			middleware.Error(c, errcode.BadRequest, "参数错误："+err.Error())
			return
		}
		if !mgr.ConsumeTicket(h.BindKey(c), req.CaptchaTicket) {
			middleware.Error(c, errcode.BadRequest, captcha.ErrInvalidTicket.Error())
			return
		}
		middleware.Success(c, gin.H{"token": "demo-token", "user": req.Username})
	})

	// 演示页：引入内嵌脚本并挂载验证码
	r.GET("/", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>拼图验证码示例</title>
</head>
<body style="display:flex;flex-direction:column;align-items:center;gap:16px;padding-top:48px;font-family:sans-serif">
  <h3 style="margin:0">拼图验证码示例</h3>
  <div id="captcha-box"></div>
  <script src="/auth/captcha.js"></script>
  <script>
    PuzzleCaptcha.mount('#captcha-box', {
      onVerified: function (ticket) {
        fetch('/auth/login', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ username: 'demo', password: 'demo', captcha_ticket: ticket })
        }).then(function (res) { return res.json(); })
          .then(function (body) { console.log('登录结果:', body); alert('票据已消费，登录结果见控制台'); });
      },
      onError: function (msg) { console.warn('验证失败:', msg); }
    });
  </script>
</body>
</html>`))
	})

	log.Println("示例已启动: http://localhost:8088/")
	if err := r.Run(":8088"); err != nil {
		log.Fatalf("服务启动失败: %v", err)
	}
}
