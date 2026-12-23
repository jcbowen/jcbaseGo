# 短信发送组件 (sms)

多运营商短信发送组件：直接调用阿里云 / 腾讯云接口并自行实现签名，不引入官方 SDK，避免把依赖带给所有使用 jcbaseGo 的项目。

## 特性

- **多运营商**：内置阿里云（ACS3-HMAC-SHA256）与腾讯云（TC3-HMAC-SHA256）驱动，签名手工实现、零第三方依赖
- **发送链故障转移**：按链配置的账号顺序尝试，网络错误 / 限流 / 服务端错误自动切换下一个账号，最多尝试 `max_attempts` 个
- **模板映射**：业务代码只写模板别名，签名与模板 ID 经配置映射到各运营商，切换运营商不改代码
- **参数错误即失败**：手机号非法、签名或模板未审核等重试也不会成功的错误（`ParamError`）立即失败、不切换账号
- **账号级熔断**：连续失败达到阈值后暂停该账号一段时间，到期自动恢复
- **三格式配置**：与 jcbaseGo 配置体系一致，JSON、YAML、INI 均可（INI 列表以 JSON 字符串保存）

## 快速开始

```go
mgr := sms.NewManager(cfg.Sms) // cfg.Sms 为 sms.Config

// 业务侧只传手机号、模板别名与变量
res, err := mgr.Send(ctx, "13800138000", "login_code", map[string]string{"code": "888888"})
// res.ProviderName / res.Driver / res.MessageID / res.RequestID
```

## 配置样例

```json
{
  "default_chain": "default",
  "chains": [
    {"name": "default", "nodes": ["aliyun-main", "tencent-backup"]}
  ],
  "providers": [
    {"name": "aliyun-main", "driver": "aliyun", "access_key_id": "ak", "access_key_secret": "sk"},
    {"name": "tencent-backup", "driver": "tencent", "secret_id": "id", "secret_key": "key", "sdk_app_id": "1400006666", "region": "ap-guangzhou"}
  ],
  "templates": [
    {"alias": "login_code", "driver": "aliyun", "sign_name": "签名", "template_code": "SMS_123"},
    {"alias": "login_code", "driver": "tencent", "sign_name": "签名", "template_code": "200001"}
  ],
  "failover": {
    "timeout_ms": 5000,
    "open_threshold": 10,
    "open_seconds": 60,
    "max_attempts": 2
  }
}
```

要点：

- **腾讯云账号必须配置 `sdk_app_id`**：腾讯云 SendSms 官方必填参数，控制台添加应用后生成；缺失的账号构建时被跳过，发送时按"节点不存在"切换
- 腾讯云模板变量按位置参数数组（`TemplateParamSet`）传递，约定业务侧用 `"0"`、`"1"`、`"2"`… 作为变量键，顺序与模板变量顺序一致
- 阿里云模板变量直接传 `map[string]string`
- 模板别名需要为每个链上会用到的 driver 各配一条映射；缺映射的账号发送时被跳过

## 错误语义

| 错误 | 触发场景 | 行为 |
| --- | --- | --- |
| `*sms.ParamError` | 手机号非法、签名或模板未审核、缺参数等（运营商参数类错误码） | 立即失败，不切换账号 |
| 普通 error | 网络错误、超时、限流、服务端错误 | 记失败并切换下一个账号 |
| `ErrTemplateNotFound` | 模板别名整体未配置 | 立即失败（切换无意义） |
| `ErrChainNotConfigured` | 发送链未配置或没有可用节点 | 立即失败 |

## 熔断行为

- 计数与暂停状态按**账号名称**记录：同一账号被多条发送链引用时共享熔断状态
- 连续失败 `open_threshold` 次后暂停 `open_seconds` 秒；期间发送请求跳过该账号（不计入"已尝试"数量），到期自动恢复
- 任一账号发送成功即清零其失败计数并解除熔断

## 测试注入

驱动结构体的 `Client`、`Endpoint`、`Now` 等字段均可注入，配合本地 `httptest` 服务器即可走完整发送路径测试；`Manager` 层面可替换内部 `providers` 表使用假驱动（见 `sms_test.go`）。
