package getui

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// newTestServer 创建个推模拟服务器
// 记录收到的请求路径与请求体，按 needAuth 决定是否校验 token
type testServer struct {
	*httptest.Server
	mu       sync.Mutex
	paths    []string         // 收到的请求路径（按顺序）
	bodies   []map[string]any // 收到的请求体（按顺序）
	token    string           // 签发的 token
	authFail bool             // 模拟鉴权失败
	code     int              // 模拟业务返回码，默认 0
}

// newTestServer 构建模拟服务器
//
// 参数:
//   - t: 测试对象
//   - needAuth: 是否校验请求头 token（校验失败返回 10001）
//
// 返回:
//   - *testServer: 模拟服务器实例（内嵌 httptest.Server，测试结束自动关闭）
func newTestServer(t *testing.T, needAuth bool) *testServer {
	t.Helper()
	ts := &testServer{token: "test-token-123", code: 0}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ts.mu.Lock()
		defer ts.mu.Unlock()

		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		ts.paths = append(ts.paths, r.URL.Path)
		ts.bodies = append(ts.bodies, body)

		// 鉴权接口：按 authFail 决定返回
		if strings.HasSuffix(r.URL.Path, "/auth") {
			code := 0
			token := ts.token
			if ts.authFail {
				code, token = 10003, ""
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": code,
				"msg":  "ok",
				"data": map[string]any{
					"token":       token,
					"expire_time": strconv.FormatInt(time.Now().Add(24*time.Hour).UnixMilli(), 10),
				},
			})
			return
		}

		// 创建消息接口：返回固定任务ID
		if strings.HasSuffix(r.URL.Path, "/push/list/message") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": ts.code,
				"msg":  "ok",
				"data": map[string]any{"taskid": "mock-task-001"},
			})
			return
		}

		// 业务接口：未带 token 或 token 不对时返回 10001
		if needAuth && r.Header.Get("token") != ts.token {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": tokenInvalidCode, "msg": "token invalid"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": ts.code,
			"msg":  "ok",
			"data": map[string]any{"req_1": map[string]string{"cid-001": "successed_online"}},
		})
	}))
	t.Cleanup(ts.Close)
	return ts
}

// newTestClient 创建指向模拟服务器的客户端（内存缓存、静默日志）
//
// 参数:
//   - t: 测试对象
//   - baseURL: 模拟服务器地址
//
// 返回:
//   - *Client: 客户端实例
func newTestClient(t *testing.T, baseURL string) *Client {
	t.Helper()
	cfg := GetuiStruct{AppID: "app-001", AppKey: "key-001", MasterSecret: "secret-001", BaseURL: baseURL}
	return NewClient(cfg, nil, nil)
}

// TestGenerateSign 校验鉴权签名算法: sha256(appkey + timestamp + masterSecret)
func TestGenerateSign(t *testing.T) {
	client := NewClient(GetuiStruct{AppKey: "key", MasterSecret: "secret"}, nil, nil)
	got := client.generateSign("1234567890")

	// 手工计算期望值
	plain := "key" + "1234567890" + "secret"
	sum := sha256.Sum256([]byte(plain))
	want := hex.EncodeToString(sum[:])
	if got != want {
		t.Fatalf("签名不一致 got=%s want=%s", got, want)
	}
}

// TestGetTokenCache 校验 token 缓存: 首次请求鉴权接口，第二次命中缓存不再请求
func TestGetTokenCache(t *testing.T) {
	ts := newTestServer(t, false)
	client := newTestClient(t, ts.URL)

	token1, err := client.GetToken()
	if err != nil {
		t.Fatalf("首次获取token失败: %v", err)
	}
	if token1 != ts.token {
		t.Fatalf("token 不一致 got=%s want=%s", token1, ts.token)
	}

	token2, err := client.GetToken()
	if err != nil {
		t.Fatalf("二次获取token失败: %v", err)
	}
	if token2 != token1 {
		t.Fatalf("缓存命中后 token 应一致")
	}

	// 仅应有一次鉴权请求（缓存命中后不再请求）
	if len(ts.paths) != 1 {
		t.Fatalf("鉴权请求次数应为1，实际=%d paths=%v", len(ts.paths), ts.paths)
	}
}

// TestTokenInvalidRetry 校验 token 失效自动重试:
// 第一次业务请求返回 10001，客户端应刷新 token 后重试成功
func TestTokenInvalidRetry(t *testing.T) {
	ts := newTestServer(t, true)
	client := newTestClient(t, ts.URL)

	// 先预埋一个错误 token（模拟缓存中 token 已失效）
	if err := client.cache.SetToken(client.CacheKey, "expired-token", time.Hour); err != nil {
		t.Fatalf("预埋token失败: %v", err)
	}

	svc := NewService(client)
	resp, err := svc.PushToSingle("cid-001", "req_1234567890_1", "", &PushMessage{
		Notification: &PushNotification{Title: "标题", Body: "内容"},
	}, nil, nil)
	if err != nil {
		t.Fatalf("token失效重试应成功: %v", err)
	}
	if resp.Code != 0 {
		t.Fatalf("业务码应为0: %+v", resp)
	}

	// 请求序列：业务(预埋token失效返回10001) → 鉴权 → 业务(重试成功)，共 3 次
	cidCount := 0
	for _, p := range ts.paths {
		if strings.HasSuffix(p, "/push/single/cid") {
			cidCount++
		}
	}
	if cidCount != 2 {
		t.Fatalf("业务请求应为2次（含重试），实际=%d paths=%v", cidCount, ts.paths)
	}
}

// TestPushToSingleValidation 校验单推参数校验：request_id 长度、消息三选一
func TestPushToSingleValidation(t *testing.T) {
	ts := newTestServer(t, false)
	svc := NewService(newTestClient(t, ts.URL))

	// request_id 过短
	_, err := svc.PushToSingle("cid", "short", "", &PushMessage{Notification: &PushNotification{Title: "t", Body: "b"}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "request_id") {
		t.Fatalf("request_id 过短应报错，实际 err=%v", err)
	}

	// push_message 三选一冲突
	_, err = svc.PushToSingle("cid", "req_1234567890_1", "", &PushMessage{
		Notification: &PushNotification{Title: "t"},
		Transmission: "x",
	}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "只能选一个") {
		t.Fatalf("三选一冲突应报错，实际 err=%v", err)
	}

	// group_name 含非法字符
	_, err = svc.PushToSingle("cid", "req_1234567890_1", "bad group!", &PushMessage{Notification: &PushNotification{Title: "t", Body: "b"}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "group_name") {
		t.Fatalf("非法 group_name 应报错，实际 err=%v", err)
	}
}

// TestPushToSingleSuccess 校验单推成功路径与请求体结构
func TestPushToSingleSuccess(t *testing.T) {
	ts := newTestServer(t, false)
	svc := NewService(newTestClient(t, ts.URL))

	payload := `{"jump":{"type":"page","value":"/P-bp/detail"}}`
	resp, err := svc.PushToSingle("cid-001", "req_1234567890_1", "", &PushMessage{
		Notification: &PushNotification{Title: "标题", Body: "内容", Payload: payload},
	}, nil, nil)
	if err != nil {
		t.Fatalf("单推失败: %v", err)
	}
	if resp.Code != 0 {
		t.Fatalf("业务码应为0: %+v", resp)
	}

	// 校验请求体：audience.cid、notification、request_id
	last := ts.bodies[len(ts.bodies)-1]
	audience, _ := last["audience"].(map[string]any)
	if audience == nil {
		t.Fatalf("请求体缺少 audience")
	}
	cids, _ := audience["cid"].([]any)
	if len(cids) != 1 || cids[0] != "cid-001" {
		t.Fatalf("audience.cid 不正确: %v", audience["cid"])
	}
	reqId, _ := last["request_id"].(string)
	if reqId != "req_1234567890_1" {
		t.Fatalf("request_id 不正确: %s", reqId)
	}
}

// TestPushToSingleSimple 校验简化单推：click_type 自动推断与厂商通道自动构建
func TestPushToSingleSimple(t *testing.T) {
	ts := newTestServer(t, false)
	svc := NewService(newTestClient(t, ts.URL))

	// 带角标：应自动构建三平台厂商通道
	payload := `{"k":"v"}`
	_, err := svc.PushToSingleSimple("cid-001", "标题", "内容", payload, 3, nil, nil)
	if err != nil {
		t.Fatalf("简化单推失败: %v", err)
	}

	last := ts.bodies[len(ts.bodies)-1]
	channel, _ := last["push_channel"].(map[string]any)
	if channel == nil {
		t.Fatalf("带角标时应自动构建 push_channel")
	}
	if _, ok := channel["android"]; !ok {
		t.Fatalf("push_channel 缺少 android")
	}
	if _, ok := channel["ios"]; !ok {
		t.Fatalf("push_channel 缺少 ios")
	}
	if _, ok := channel["harmony"]; !ok {
		t.Fatalf("push_channel 缺少 harmony")
	}

	// 不带角标、未传通道：不应有 push_channel
	_, err = svc.PushToSingleSimple("cid-001", "标题", "内容", payload, 0, nil, nil)
	if err != nil {
		t.Fatalf("简化单推失败: %v", err)
	}
	last = ts.bodies[len(ts.bodies)-1]
	if _, ok := last["push_channel"]; ok {
		t.Fatalf("无角标且未传通道时不应构建 push_channel")
	}

	// request_id 应为 10-32 位
	reqId, _ := last["request_id"].(string)
	if len(reqId) < 10 || len(reqId) > 32 {
		t.Fatalf("自动生成的 request_id 长度不合法: %s", reqId)
	}
}

// TestPushToListSimple 校验批量推：先创建消息再推送，两步请求齐备
func TestPushToListSimple(t *testing.T) {
	ts := newTestServer(t, false)
	svc := NewService(newTestClient(t, ts.URL))

	resp, err := svc.PushToListSimple([]string{"cid-001", "cid-002"}, "标题", "内容", "", 0, false, "", nil, nil)
	if err != nil {
		t.Fatalf("批量推失败: %v", err)
	}
	if resp.Code != 0 {
		t.Fatalf("业务码应为0: %+v", resp)
	}

	// 请求序列：鉴权 → 创建消息 → 批量推
	hasCreate, hasList := false, false
	for _, p := range ts.paths {
		if strings.HasSuffix(p, "/push/list/message") {
			hasCreate = true
		}
		if strings.HasSuffix(p, "/push/list/cid") {
			hasList = true
		}
	}
	if !hasCreate || !hasList {
		t.Fatalf("批量推请求链路不完整 create=%v list=%v paths=%v", hasCreate, hasList, ts.paths)
	}

	// 批量推请求体应携带创建消息返回的 taskId（模拟服务器固定返回 "taskid":"req_1"）
	last := ts.bodies[len(ts.bodies)-1]
	if _, ok := last["taskid"]; !ok {
		t.Fatalf("批量推请求体缺少 taskid: %v", last)
	}

	// 超长 cid 列表应被拒绝
	many := make([]string, 201)
	for i := range many {
		many[i] = fmt.Sprintf("cid-%03d", i)
	}
	_, err = svc.PushToListSimple(many, "标题", "内容", "", 0, false, "", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "200") {
		t.Fatalf("超过200个 cid 应报错，实际 err=%v", err)
	}
}

// TestMemoryTokenCache 校验内存缓存读写与过期
func TestMemoryTokenCache(t *testing.T) {
	c := NewMemoryTokenCache()

	if v, _ := c.GetToken("k"); v != "" {
		t.Fatalf("未命中应返回空串")
	}
	_ = c.SetToken("k", "v1", time.Hour)
	if v, _ := c.GetToken("k"); v != "v1" {
		t.Fatalf("命中应返回 v1，实际 %s", v)
	}
	_ = c.SetToken("k", "v2", -time.Second) // 已过期
	if v, _ := c.GetToken("k"); v != "" {
		t.Fatalf("过期后应返回空串，实际 %s", v)
	}
	_ = c.DelToken("k")
	if v, _ := c.GetToken("k"); v != "" {
		t.Fatalf("删除后应返回空串")
	}
}

// TestAuthFailure 校验鉴权失败时返回错误
func TestAuthFailure(t *testing.T) {
	ts := newTestServer(t, false)
	ts.mu.Lock()
	ts.authFail = true
	ts.mu.Unlock()

	client := newTestClient(t, ts.URL)
	_, err := client.GetToken()
	if err == nil || !strings.Contains(err.Error(), "鉴权失败") {
		t.Fatalf("鉴权失败应报错，实际 err=%v", err)
	}
}

// TestClickTypeValidation 校验 click_type 与对应字段的必填联动
func TestClickTypeValidation(t *testing.T) {
	cases := []struct {
		name    string
		notify  PushNotification
		wantErr string // 空串表示不应报错，否则为错误信息需包含的子串
	}{
		{"url缺url", PushNotification{ClickType: "url"}, "url"},
		{"intent缺intent", PushNotification{ClickType: "intent"}, "intent"},
		{"payload缺payload", PushNotification{ClickType: "payload"}, "payload"},
		{"payload_custom缺payload", PushNotification{ClickType: "payload_custom"}, "payload"},
		{"url合法", PushNotification{ClickType: "url", Url: "https://x.com"}, ""},
		{"intent带want合法", PushNotification{ClickType: "intent", Want: "want://x"}, ""},
		{"none合法", PushNotification{ClickType: "none"}, ""},
		{"未显式设置不拦截", PushNotification{Title: "t"}, ""},
		{"非法值", PushNotification{ClickType: "openapp"}, "click_type"},
	}
	for _, tc := range cases {
		msg := &PushMessage{Notification: &tc.notify}
		err := msg.Validate()
		if tc.wantErr == "" {
			if err != nil {
				t.Fatalf("%s: 不应报错，实际 err=%v", tc.name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("%s: 应报错且包含 %q，实际 err=%v", tc.name, tc.wantErr, err)
		}
	}
}

// failingCache 模拟故障缓存：读、写、删全部失败（如 Redis 宕机）
type failingCache struct{}

func (f failingCache) GetToken(string) (string, error) {
	return "", fmt.Errorf("redis down")
}

func (f failingCache) SetToken(string, string, time.Duration) error {
	return fmt.Errorf("redis down")
}

func (f failingCache) DelToken(string) error {
	return fmt.Errorf("redis down")
}

// TestTokenFallbackCache 校验主缓存故障时降级读进程内兜底缓存:
// Redis 读失败期间不重复请求鉴权接口，避免多实例叠加触发鉴权限流
func TestTokenFallbackCache(t *testing.T) {
	ts := newTestServer(t, false)
	cfg := GetuiStruct{AppID: "app-001", AppKey: "key-001", MasterSecret: "secret-001", BaseURL: ts.URL}
	client := NewClient(cfg, failingCache{}, nil)

	token1, err := client.GetToken()
	if err != nil {
		t.Fatalf("主缓存故障时获取token失败: %v", err)
	}

	// 第二次获取：主缓存仍故障，应命中进程内兜底缓存，不再发起鉴权
	token2, err := client.GetToken()
	if err != nil {
		t.Fatalf("兜底缓存读取失败: %v", err)
	}
	if token2 != token1 {
		t.Fatalf("兜底缓存 token 应与首次一致")
	}
	if len(ts.paths) != 1 {
		t.Fatalf("鉴权请求应仅1次，实际=%d paths=%v", len(ts.paths), ts.paths)
	}
}

// TestTokenCacheTTL 校验按 expire_time 动态计算 token 缓存时长
func TestTokenCacheTTL(t *testing.T) {
	// 正常：2 小时后过期，应返回约 2h - 5m 安全余量
	ms := time.Now().Add(2 * time.Hour).UnixMilli()
	got := tokenCacheTTL(strconv.FormatInt(ms, 10))
	want := 2*time.Hour - tokenCacheSafetyMargin
	if got < want-time.Minute || got > want+time.Minute {
		t.Fatalf("TTL 计算异常 got=%v want≈%v", got, want)
	}

	// 剩余不足安全余量（如剩 2 分钟）：按真实剩余时长缓存，不回落 23h
	ms = time.Now().Add(2 * time.Minute).UnixMilli()
	got = tokenCacheTTL(strconv.FormatInt(ms, 10))
	if got < time.Minute || got > 2*time.Minute {
		t.Fatalf("剩余不足余量时应按真实剩余时长缓存，实际 %v", got)
	}

	// 异常值：解析失败回落默认 23h；已过期返回 0 表示不缓存
	if got := tokenCacheTTL(""); got != tokenCacheExpire {
		t.Fatalf("空 expire_time 应回落默认值，实际 %v", got)
	}
	if got := tokenCacheTTL("not-a-number"); got != tokenCacheExpire {
		t.Fatalf("非法 expire_time 应回落默认值，实际 %v", got)
	}
	if got := tokenCacheTTL("1000"); got != 0 {
		t.Fatalf("已过期时间应返回 0（不缓存），实际 %v", got)
	}
}

// TestConfigReady 校验配置就绪判定
func TestConfigReady(t *testing.T) {
	if (GetuiStruct{AppID: "a", AppKey: "b"}).Ready() {
		t.Fatalf("缺少 MasterSecret 应判定未就绪")
	}
	if !(GetuiStruct{AppID: "a", AppKey: "b", MasterSecret: "c"}).Ready() {
		t.Fatalf("三要素齐备应判定就绪")
	}
}
