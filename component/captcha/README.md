# 拼图验证码组件 (captcha)

轻量级拖拽拼图验证码的全栈实现：服务端程序化绘图与行为校验 + 内嵌纯原生 JS 前端脚本，下游项目无需任何前端构建步骤。

## 特性

- **零素材、零第三方绘图依赖**：底图由程序化绘制生成（双色渐变 + 半透明圆形 + 斜向色带），仅依赖 Go 标准库，无许可证风险
- **答案不出服务端**：缺口位置仅存于服务端存储，前端只获得图片与验证码 ID
- **一次性票据**：校验通过签发绑定键（默认客户端 IP，可自定义）的 ticket，登录接口原子消费，消费后立即失效；键不匹配的尝试不销毁票据
- **多层反脚本**：拖拽轨迹行为校验（时长/加减速/非匀速）、取图→校验最小时间熵、按 IP 限频、失败累计临时封禁
- **图像对抗**：拼图形状（圆/方/三角齿）与缺口阴影参数逐次随机化，附「三一致」诱饵阴影（同形/同尺寸/同深浅、强制异行）
- **内嵌前端**：`web/captcha.js` 经 `go:embed` 编译进二进制，纯原生 JS（无框架、无构建），按脚本自身 URL 推断接口地址，天然兼容反向代理子路径部署
- **宿主样式隔离**：组件根上整体 `transition: none`，不被宿主页面全局过渡样式（如 `* { transition: all 0.3s }`）拦截拖拽 `transform` 更新，避免拼图延迟跟手
- **可插拔存储**：验证码与票据经 `Store` 接口存取，默认进程内存实现；多实例部署可注入基于 Redis 等的共享存储实现

## 快速开始

```go
package main

import (
    "github.com/gin-gonic/gin"
    "github.com/jcbowen/jcbaseGo/component/captcha"
)

func main() {
    r := gin.Default()

    // 管理器与处理器均需与登录接口共享同一实例（票据全局唯一）
    mgr := captcha.NewManager()
    defer mgr.Close()

    // 注册路由：GET /captcha、POST /captcha/verify、GET /captcha.js
    h := captcha.NewHandlers(mgr)
    h.RegisterRoutes(r.Group("/auth"))

    // 登录接口消费票据：必须使用 h.BindKey(c) 获取绑定键，
    // 与取图/校验接口的提取逻辑（含回落规则）保持一致
    r.POST("/auth/login", func(c *gin.Context) {
        var req struct {
            CaptchaTicket string `json:"captcha_ticket" binding:"required"`
        }
        if err := c.ShouldBindJSON(&req); err != nil {
            c.JSON(400, gin.H{"message": "参数错误"})
            return
        }
        if !mgr.ConsumeTicket(h.BindKey(c), req.CaptchaTicket) {
            c.JSON(400, gin.H{"message": "请先完成拼图验证"})
            return
        }
        // ... 登录逻辑
    })
    r.Run(":8080")
}
```

页面引入：

```html
<script src="/auth/captcha.js"></script>
<div id="captcha-box"></div>
<script>
  var captcha = PuzzleCaptcha.mount('#captcha-box', {
    onVerified: function (ticket) { /* 拿到一次性票据，随登录请求提交 captcha_ticket */ }
  });
</script>
```

### SPA / 前端工程集成（Vue/React 等）

打包型前端不便在模板里写死脚本地址（构建 BASE_URL 因部署而异，如反向代理子路径
`/merchant/`）。**脚本必须经 `<script src>` 标签加载**——脚本在加载阶段用
`document.currentScript.src` 推断取图/校验接口地址，动态 `import()` 等方式拿不到
currentScript 会导致接口推断失效。项目粘合层只需一个最小引导片段（组件 UI 与交互
全部由脚本自身提供，项目内无需实现任何拼图逻辑）：

```ts
// 粘合层（项目内唯一需要的代码，约 12 行）
async function mountCaptcha(target: string, options: object) {
  const w = window as any
  try {
    if (!w.PuzzleCaptcha?.mount) {
      await new Promise((resolve, reject) => {
        const s = document.createElement('script')
        s.src = `${import.meta.env.BASE_URL}api/auth/captcha.js` // 非打包工程可用 document.baseURI
        s.onload = resolve
        s.onerror = () => reject(new Error('验证码脚本加载失败'))
        document.head.appendChild(s)
      })
    }
  } catch (e) {
    options.onError?.((e as Error).message)
    return null
  }
  return w.PuzzleCaptcha.mount(target, options)
}
```

要点：

- 引导以 `window.PuzzleCaptcha?.mount` 判重，天然幂等；若担心快速重复调用重复注入，
  可给 script 加 id 并复用既有节点
- 脚本按自身 URL 推断接口地址，`s.src` 带对部署前缀即可，无需配置 `apiBase`
- 在弹窗/抽屉中挂载时，容器元素须已渲染（Vue 用 `v-if` 就绪后的 `nextTick` 再调 mount），
  关闭时调用控制器 `destroy()` 清理监听与 DOM
- 宿主项目若存在全局过渡样式（常见于管理端模板：`* { transition: all 0.3s }`），
  组件已通过 `.jc-captcha, .jc-captcha * { transition: none !important }` 自行隔离，
  拖拽位置更新不会被宿主过渡动画拖慢；无需在业务侧额外处理

## 前端挂载选项

| 选项 | 类型 | 说明 |
| --- | --- | --- |
| `onVerified(ticket, expiresIn)` | function | 校验通过回调（业务入口，票据随登录请求提交） |
| `onError(message)` | function | 取图/校验失败回调（可选） |
| `apiBase` | string | 接口基路径，默认按脚本 URL 推断（可选） |
| `parse(body)` | function | 响应解析函数，默认按 `{code, message, data}` 约定、`code === 200` 为成功（可选） |

控制器方法：`reload()` 重新取图、`reset()` 同 `reload`、`destroy()` 移除监听与 DOM。

## 配置选项

```go
// 策略默认值（均可经选项覆盖）
captcha.Config{
    CaptchaTTL:          2 * time.Minute, // 验证码有效期
    TicketTTL:           2 * time.Minute, // 票据有效期
    Tolerance:           3,               // 位置容差（像素）
    MaxStoreSize:        1000,            // 待校验验证码存量上限
    GenerateLimitPerMin: 30,              // 单 IP 每分钟取图上限
    VerifyLimitPerMin:   60,              // 单 IP 每分钟校验上限
    MinVerifyInterval:   500 * time.Millisecond, // 取图→校验最小间隔（时间熵）
                                                 // 注：Windows 上 Go 单调时钟为内核 InterruptTime
                                                 //（约 0.5~15.6ms 一个 tick），Since<=0（同一 tick
                                                 // 或时钟回退）时视为无法测量，放行不判时间熵违规
    MinTrajectoryPoints: 6,               // 轨迹最少采样点
    MinDragDuration:     250 * time.Millisecond, // 轨迹最短时长
    MaxDragDuration:     15 * time.Second,       // 轨迹最长时长
    BanFailureLimit:     10,              // 封禁失败次数阈值
    BanWindow:           10 * time.Minute, // 失败计数窗口
    BanDuration:         5 * time.Minute, // 封禁时长
    CleanupInterval:     30 * time.Second, // 过期清理周期
}

// 示例：放宽限频并缩短验证码有效期
mgr := captcha.NewManager(
    captcha.WithRateLimit(60, 120),
    captcha.WithCaptchaTTL(time.Minute),
)
```

路由调试开关：`captcha.WithDebugAnswer(true)` 会在取图响应中附带正确偏移量（`debug_move_x`），仅供本地/测试环境自动化联调，**release 环境严禁开启**。

### 自定义绑定键（WithBindKeyFunc）

默认绑定键为客户端 IP。移动网络下出口 IP 易变化，App 场景可改为客户端设备标识：

```go
h := captcha.NewHandlers(mgr, captcha.WithBindKeyFunc(func(c *gin.Context) string {
    return c.GetHeader("X-Device-Id")
}))
```

规则与配合要求：

- 提取函数返回空串时自动回落为客户端 IP，与不设置本选项时的行为一致
- 限频、封禁与票据绑定均使用该键；**登录接口消费票据必须用 `h.BindKey(c)`** 取键（含回落逻辑），
  手工复刻提取逻辑容易遗漏空值回落导致票据无法消费

## 多实例部署

验证码与票据状态经 `Store` 接口存取，默认实现为进程内存（单实例）。多实例部署时实现基于 Redis 等共享存储的 `Store` 并注入：

```go
mgr := captcha.NewManager(captcha.WithStore(myRedisStore{client: rdb}))
```

接口约定：

- `SaveCaptcha(id, entry, ttl)` / `TakeCaptcha(id)`（原子消费）
- `SaveTicket(ticket, entry, ttl)` / `TakeTicket(ticket, ip)`（仅 IP 匹配且未过期时原子消费）
- 可选实现 `Counter`（存量上限保护）与 `Cleaner`（过期清理）

注意：限频、失败计数与封禁为进程内状态，多实例部署时限频阈值按实例数倍增（可经 `WithRateLimit` 等比调小）。

## 安全须知

- `web/captcha.js` 默认按 `{code, message, data}` 约定解析响应，响应格式不同的项目传入 `parse` 自定义
- 票据绑定签发时的绑定键（默认客户端 IP），登录接口消费时务必使用 `h.BindKey(c)` 获取同一键；
  未自定义绑定键时即 `c.ClientIP()`，且反代层不要透传伪造的 `X-Forwarded-For`
