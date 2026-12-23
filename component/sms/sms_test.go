package sms

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jcbowen/jcbaseGo/component/helper"
	"gopkg.in/ini.v1"
	"gopkg.in/yaml.v3"
)

// fakeDriver 测试用假驱动：按预设返回成功或失败
type fakeDriver struct {
	name    string   // 驱动名
	fail    error    // 每次调用返回的错误；为 nil 时成功
	calls   int      // 累计调用次数
	lastReq Request  // 最近一次收到的请求
}

// Name 返回驱动名
func (f *fakeDriver) Name() string { return f.name }

// Send 记录调用并按预设返回
func (f *fakeDriver) Send(_ context.Context, req Request) (*Result, error) {
	f.calls++
	f.lastReq = req
	if f.fail != nil {
		return nil, f.fail
	}
	return &Result{MessageID: "mid-" + f.name, RequestID: "rid-" + f.name}, nil
}

// TestAliyunSignGolden 用离线计算的基准值校验 ACS3-HMAC-SHA256 签名实现
// 基准值由独立脚本（Node crypto）按阿里云 V3 签名规范计算，与 Go 实现互为印证
func TestAliyunSignGolden(t *testing.T) {
	d := &AliyunDriver{AccessKeyId: "testid", AccessKeySecret: "testsecret"}

	query := newQuery(map[string]string{
		"Action":        "SendSms",
		"Version":       "2017-05-25",
		"PhoneNumbers":  "13800138000",
		"SignName":      "签名",
		"TemplateCode":  "SMS_1",
		"TemplateParam": `{"code":"8888"}`,
	})
	headers := map[string]string{
		"host":                  "dysmsapi.aliyuncs.com",
		"x-acs-action":          "SendSms",
		"x-acs-version":         "2017-05-25",
		"x-acs-date":            "20260102T150405Z",
		"x-acs-signature-nonce": "abc123",
	}

	got := d.sign("GET", query, headers)
	want := "ACS3-HMAC-SHA256 Credential=testid, SignedHeaders=host;x-acs-action;x-acs-date;x-acs-signature-nonce;x-acs-version, " +
		"Signature=7a67dab111bb05559b29669307e5914d683969bd43d81755361b67e48c26d99b"
	if got != want {
		t.Fatalf("签名不一致\n got: %s\nwant: %s", got, want)
	}
}

// TestTencentSignGolden 用离线计算的基准值校验 TC3-HMAC-SHA256 签名实现
func TestTencentSignGolden(t *testing.T) {
	d := &TencentDriver{SecretId: "testid", SecretKey: "testsecret", Region: "ap-guangzhou"}

	// 请求体与驱动 Send 的 json.Marshal 输出一致（Go 对 map 按 key 升序输出）
	payload := map[string]interface{}{
		"PhoneNumberSet":   []string{"+8613800138000"},
		"TemplateID":       "1234567",
		"TemplateParamSet": []string{"8888"},
		"SignName":         "签名",
		"SessionContext":   "",
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}

	headers := map[string]string{
		"content-type": "application/json; charset=utf-8",
		"host":         "sms.tencentcloudapi.com",
		"x-tc-action":  "sendsms",
	}
	// ts=1767225600 对应 2026-01-01T00:00:00Z
	got := d.sign("POST", headers, body, 1767225600, "ap-guangzhou")
	want := "TC3-HMAC-SHA256 Credential=testid/2026-01-01/sms/tc3_request, SignedHeaders=content-type;host;x-tc-action, " +
		"Signature=a7f48a1862ef57b50a14a163a74d190e4d9eb368ef892eee60b905eb26192080"
	if got != want {
		t.Fatalf("签名不一致\n got: %s\nwant: %s", got, want)
	}
}

// TestTemplateMapping 校验模板别名到各驱动的映射填充
func TestTemplateMapping(t *testing.T) {
	aliyun := &fakeDriver{name: "aliyun"}
	tencent := &fakeDriver{name: "tencent"}

	m := NewManager(Config{
		Providers: []ProviderConfig{
			{Name: "aliyun-main", Driver: "aliyun"},
			{Name: "tencent-main", Driver: "tencent"},
		},
		Chains: []Chain{{Name: "default", Nodes: []string{"aliyun-main", "tencent-main"}}},
		Templates: []TemplateConfig{
			{Alias: "login_code", Driver: "aliyun", SignName: "阿里签名", TemplateCode: "SMS_1"},
			{Alias: "login_code", Driver: "tencent", SignName: "腾讯签名", TemplateCode: "100001"},
		},
	})
	// 注入测试驱动（同包测试可直接替换 providers）
	m.providers["aliyun-main"] = aliyun
	m.providers["tencent-main"] = tencent

	res, err := m.Send(context.Background(), "13800138000", "login_code", map[string]string{"0": "8888"})
	if err != nil {
		t.Fatalf("发送失败: %v", err)
	}
	if res.ProviderName != "aliyun-main" {
		t.Fatalf("应优先使用链上第一个账号, got %s", res.ProviderName)
	}
	if aliyun.lastReq.SignName != "阿里签名" || aliyun.lastReq.TemplateCode != "SMS_1" {
		t.Fatalf("阿里云映射填充错误: %+v", aliyun.lastReq)
	}
	if tencent.calls != 0 {
		t.Fatalf("第一个账号成功时不应尝试第二个账号")
	}

	// 未配置的模板别名应报模板未配置
	if _, err := m.Send(context.Background(), "13800138000", "unknown_alias", nil); !errors.Is(err, ErrTemplateNotFound) {
		t.Fatalf("未知模板别名应返回 ErrTemplateNotFound, got %v", err)
	}
}

// TestFailoverSwitch 校验网络错误切换到下一个账号
func TestFailoverSwitch(t *testing.T) {
	first := &fakeDriver{name: "aliyun", fail: errors.New("connection refused")}
	second := &fakeDriver{name: "tencent"}

	m := NewManager(Config{
		Providers: []ProviderConfig{
			{Name: "aliyun-main", Driver: "aliyun"},
			{Name: "tencent-main", Driver: "tencent"},
		},
		Chains: []Chain{{Name: "default", Nodes: []string{"aliyun-main", "tencent-main"}}},
		Templates: []TemplateConfig{
			{Alias: "login_code", Driver: "aliyun", SignName: "签名", TemplateCode: "SMS_1"},
			{Alias: "login_code", Driver: "tencent", SignName: "签名", TemplateCode: "100001"},
		},
	})
	m.providers["aliyun-main"] = first
	m.providers["tencent-main"] = second

	res, err := m.Send(context.Background(), "13800138000", "login_code", nil)
	if err != nil {
		t.Fatalf("故障转移后应发送成功: %v", err)
	}
	if res.ProviderName != "tencent-main" {
		t.Fatalf("应切换到第二个账号, got %s", res.ProviderName)
	}
	if first.calls != 1 || second.calls != 1 {
		t.Fatalf("调用次数错误: first=%d second=%d", first.calls, second.calls)
	}
}

// TestParamErrorNoSwitch 校验参数错误立即失败、不切换账号
func TestParamErrorNoSwitch(t *testing.T) {
	first := &fakeDriver{name: "aliyun", fail: &ParamError{Reason: "isv.MOBILE_NUMBER_ILLEGAL: 手机号非法"}}
	second := &fakeDriver{name: "tencent"}

	m := NewManager(testChainConfig())
	m.providers["aliyun-main"] = first
	m.providers["tencent-main"] = second

	_, err := m.Send(context.Background(), "13800138000", "login_code", nil)
	if err == nil || !strings.Contains(err.Error(), "参数错误") {
		t.Fatalf("参数错误应立即失败, got %v", err)
	}
	if second.calls != 0 {
		t.Fatalf("参数错误不应切换账号")
	}
}

// TestBreakerOpen 校验连续失败达到阈值后账号熔断暂停、到期恢复
func TestBreakerOpen(t *testing.T) {
	now := time.Now()
	target := &fakeDriver{name: "aliyun", fail: errors.New("timeout")}

	m := NewManager(Config{
		Providers: []ProviderConfig{{Name: "aliyun-main", Driver: "aliyun"}},
		Chains:    []Chain{{Name: "default", Nodes: []string{"aliyun-main"}}},
		Templates: []TemplateConfig{{Alias: "login_code", Driver: "aliyun", SignName: "签名", TemplateCode: "SMS_1"}},
		Failover:  FailoverConfig{TimeoutMs: 1000, OpenThreshold: 2, OpenSeconds: 60, MaxAttempts: 1},
	})
	m.providers["aliyun-main"] = target
	m.now = func() time.Time { return now }

	// 连续失败两次触发熔断
	for i := 0; i < 2; i++ {
		_, _ = m.Send(context.Background(), "13800138000", "login_code", nil)
	}
	if target.calls != 2 {
		t.Fatalf("熔断前应实际调用, got %d", target.calls)
	}

	// 熔断期内不再实际调用
	_, err := m.Send(context.Background(), "13800138000", "login_code", nil)
	if err == nil || !strings.Contains(err.Error(), "已尝试 0 个账号") {
		t.Fatalf("熔断期内应跳过账号, got %v", err)
	}
	if target.calls != 2 {
		t.Fatalf("熔断期内不应实际调用, got %d", target.calls)
	}

	// 时间前进超过暂停时长后恢复调用
	now = now.Add(90 * time.Second)
	target.fail = nil
	res, err := m.Send(context.Background(), "13800138000", "login_code", nil)
	if err != nil || res.ProviderName != "aliyun-main" {
		t.Fatalf("熔断到期后应恢复: res=%v err=%v", res, err)
	}
}

// TestChainNotConfigured 校验发送链未配置时的报错
func TestChainNotConfigured(t *testing.T) {
	m := NewManager(Config{
		Providers: []ProviderConfig{{Name: "aliyun-main", Driver: "aliyun"}},
		Templates: []TemplateConfig{{Alias: "login_code", Driver: "aliyun", SignName: "签名", TemplateCode: "SMS_1"}},
	})
	m.providers["aliyun-main"] = &fakeDriver{name: "aliyun"}

	if _, err := m.Send(context.Background(), "13800138000", "login_code", nil); !errors.Is(err, ErrChainNotConfigured) {
		t.Fatalf("未配置发送链应返回 ErrChainNotConfigured, got %v", err)
	}
}

// TestConfigJSON 校验 JSON 配置读取（json 标签 + default 填充）
func TestConfigJSON(t *testing.T) {
	raw := `{
	  "chains": [{"name": "default", "nodes": ["aliyun-main", "tencent-backup"]}],
	  "providers": [
	    {"name": "aliyun-main", "driver": "aliyun", "access_key_id": "ak", "access_key_secret": "sk"},
	    {"name": "tencent-backup", "driver": "tencent", "secret_id": "id", "secret_key": "key", "region": ""}
	  ],
	  "templates": [
	    {"alias": "login_code", "driver": "aliyun", "sign_name": "签名", "template_code": "SMS_1"},
	    {"alias": "login_code", "driver": "tencent", "sign_name": "签名", "template_code": "100001"}
	  ]
	}`
	var cfg Config
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("JSON 解析失败: %v", err)
	}
	// default tag 由 helper 统一填充
	if err := helper.CheckAndSetDefault(&cfg); err != nil {
		t.Fatalf("默认值填充失败: %v", err)
	}
	if cfg.DefaultChain != "default" {
		t.Fatalf("default_chain 应为 default, got %q", cfg.DefaultChain)
	}
	if cfg.Failover.TimeoutMs != 5000 || cfg.Failover.MaxAttempts != 2 {
		t.Fatalf("failover 默认值错误: %+v", cfg.Failover)
	}
	if cfg.Chains[0].Nodes[1] != "tencent-backup" {
		t.Fatalf("发送链节点错误: %+v", cfg.Chains[0])
	}
}

// TestConfigYAML 校验 YAML 配置读取（yaml 标签，yaml 库不读 json 标签）
func TestConfigYAML(t *testing.T) {
	raw := `
default_chain: default
chains:
  - name: default
    nodes: ["aliyun-main"]
providers:
  - name: aliyun-main
    driver: aliyun
    access_key_id: ak
    access_key_secret: sk
templates:
  - alias: login_code
    driver: aliyun
    sign_name: 签名
    template_code: SMS_1
failover:
  timeout_ms: 3000
  open_threshold: 5
  open_seconds: 30
  max_attempts: 1
`
	var cfg Config
	if err := yaml.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("YAML 解析失败: %v", err)
	}
	if cfg.DefaultChain != "default" || len(cfg.Chains) != 1 {
		t.Fatalf("YAML 读取错误: %+v", cfg)
	}
	if cfg.Failover.TimeoutMs != 3000 || cfg.Failover.OpenSeconds != 30 {
		t.Fatalf("failover 读取错误: %+v", cfg.Failover)
	}
}

// TestConfigINI 校验 INI 配置读取约定（ini 标签；列表以 JSON 字符串保存）
// 读取方式与 jcbaseGo config.go 的 INI 约定一致：标量按点号路径展开，列表键值是 JSON 数组
func TestConfigINI(t *testing.T) {
	raw := `[sms]
default_chain = default
failover.timeout_ms = 8000
failover.open_threshold = 3
failover.open_seconds = 45
failover.max_attempts = 2

chains = [{"name":"default","nodes":["aliyun-main"]}]
providers = [{"name":"aliyun-main","driver":"aliyun","access_key_id":"ak","access_key_secret":"sk"}]
templates = [{"alias":"login_code","driver":"aliyun","sign_name":"签名","template_code":"SMS_1"}]
`
	cfg, err := loadINIConvention(raw)
	if err != nil {
		t.Fatalf("INI 读取失败: %v", err)
	}
	if cfg.DefaultChain != "default" {
		t.Fatalf("default_chain 读取错误: %q", cfg.DefaultChain)
	}
	if cfg.Failover.TimeoutMs != 8000 {
		t.Fatalf("failover 读取错误: %+v", cfg.Failover)
	}
	if len(cfg.Chains) != 1 || cfg.Chains[0].Nodes[0] != "aliyun-main" {
		t.Fatalf("chains 列表读取错误: %+v", cfg.Chains)
	}
	if len(cfg.Providers) != 1 || cfg.Providers[0].Name != "aliyun-main" {
		t.Fatalf("providers 列表读取错误: %+v", cfg.Providers)
	}
	if len(cfg.Templates) != 1 || cfg.Templates[0].Alias != "login_code" {
		t.Fatalf("templates 列表读取错误: %+v", cfg.Templates)
	}
}

// loadINIConvention 按 jcbaseGo 的 INI 约定把配置文本读入 Config：
// 一级字段对应节名；键名按点号连接嵌套字段；列表键值是 JSON 字符串；键名与 ini/json 标签一致
//
// 参数：
//   - raw: INI 配置文本
//
// 返回值：
//   - Config: 解析结果
//   - error: 解析失败时返回
func loadINIConvention(raw string) (Config, error) {
	var cfg Config
	f, err := ini.Load([]byte(raw))
	if err != nil {
		return cfg, err
	}

	// 取配置节：测试文本为 [sms]，对应一级字段 tag "sms"
	section := f.Section("sms")
	if section.Name() == ini.DefaultSection {
		section = f.Section("")
	}

	// 把键值对展开为嵌套 map：标量直接放值（能 JSON 解析则解析为数值/数组，否则保留字符串）
	root := make(map[string]interface{})
	for _, key := range section.Keys() {
		parts := strings.Split(key.Name(), ".")
		cur := root
		for _, p := range parts[:len(parts)-1] {
			next, ok := cur[p].(map[string]interface{})
			if !ok {
				next = make(map[string]interface{})
				cur[p] = next
			}
			cur = next
		}
		var parsed interface{}
		if err := json.Unmarshal([]byte(key.Value()), &parsed); err == nil {
			cur[parts[len(parts)-1]] = parsed
		} else {
			cur[parts[len(parts)-1]] = key.Value()
		}
	}

	flat, err := json.Marshal(root)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(flat, &cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// testChainConfig 构造标准双账号测试配置
//
// 返回值：
//   - Config: 测试配置
func testChainConfig() Config {
	return Config{
		Providers: []ProviderConfig{
			{Name: "aliyun-main", Driver: "aliyun"},
			{Name: "tencent-main", Driver: "tencent"},
		},
		Chains: []Chain{{Name: "default", Nodes: []string{"aliyun-main", "tencent-main"}}},
		Templates: []TemplateConfig{
			{Alias: "login_code", Driver: "aliyun", SignName: "签名", TemplateCode: "SMS_1"},
			{Alias: "login_code", Driver: "tencent", SignName: "签名", TemplateCode: "100001"},
		},
	}
}

// newQuery 由键值 map 构造查询参数
//
// 参数：
//   - kv: 键值对
//
// 返回值：
//   - url.Values: 查询参数
func newQuery(kv map[string]string) url.Values {
	q := make(url.Values, len(kv))
	for k, v := range kv {
		q.Set(k, v)
	}
	return q
}
