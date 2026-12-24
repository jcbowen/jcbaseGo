# 个推推送组件 (getui)

个推 RestAPI V2 服务端推送客户端：直接调用个推 REST 接口并自行实现鉴权签名，不引入官方 SDK，避免把依赖带给所有使用 jcbaseGo 的项目。

## 特性

- **零第三方依赖**：鉴权签名（`sha256(appkey+timestamp+mastersecret)`）与 HTTP 请求手工实现
- **token 缓存**：`TokenCache` 接口注入，多实例部署注入 Redis 实现共享 token；未注入时使用进程内内存缓存
- **故障降级**：主缓存（Redis）读失败时自动降级读进程内兜底缓存，避免缓存抖动期间反复请求鉴权接口（官方鉴权限流 100 次/分钟）
- **token 失效自动重试**：业务接口返回 10001 时自动删缓存、刷新 token 并重试一次
- **并发安全**：互斥锁 + 双重检查，防止并发重复鉴权
- **分层设计**：Client 负责鉴权与 HTTP，Service 负责推送业务与参数校验
- **本地校验**：request_id 长度、group_name 规则、消息三选一、settings 范围、click_type 必填联动、cid 数量上限

## 快速开始

```go
cfg := getui.GetuiStruct{AppID: "...", AppKey: "...", MasterSecret: "..."}

// 进程内 token 缓存（单实例部署足够）
client := getui.NewClient(cfg, nil, nil)
// 多实例部署注入 Redis 共享 token：
// client := getui.NewClient(cfg, getui.NewRedisTokenCache(redisCache), logger)

svc := getui.NewService(client)

// 简化单推：自动推断 click_type；带角标时自动构建三平台厂商通道
resp, err := svc.PushToSingleSimple(cid, "血压提醒", "今日血压偏高", `{"jump":...}`, 0, nil, nil)

// 批量推：同一内容推给多个 CID（≤200），内部先创建消息任务再推送
resp, err := svc.PushToListSimple(cids, "标题", "内容", payload, 0, false, "", nil, nil)
```

## 接口覆盖

| 能力 | 方法 | 对应接口 |
| --- | --- | --- |
| CID 单推 | `Service.PushToSingle` / `PushToSingleSimple` | `POST /{appid}/push/single/cid` |
| 创建消息 | `Service.CreateMessage` | `POST /{appid}/push/list/message` |
| CID 批量推 | `Service.PushToList` / `PushToListSimple` | `POST /{appid}/push/list/cid` |

## Token 缓存策略

- 缓存时长按鉴权响应的 `expire_time` 动态计算（减去 5 分钟安全余量）；官方调整 token 有效期无需改代码。解析失败时回落固定 23 小时（个推当前有效期为调用时间 + 1 天，23h 安全）；剩余不足安全余量时按真实剩余时长缓存；`expire_time` 已过期则本次使用、不缓存
- 多实例部署**必须**注入 `NewRedisTokenCache`，否则各实例各自鉴权，叠加易触发官方 100 次/分钟限流
- Redis 故障期间自动降级到进程内兜底缓存（每次鉴权成功后同步写入），恢复后自动回到主缓存
- token 失效（10001）时自动刷新并重试一次，无需业务处理；官方建议的"被动刷新"即此语义

## 已知限制

- `badge_class` 字段为兼容保留：个推通道官方文档未列出该字段，一般无效；华为角标请经厂商通道 `ups.options.HW` 设置
- 仅实现被动刷新（10001 触发），未做定时刷新；token 有效期恒定 1 天，属合理简化
