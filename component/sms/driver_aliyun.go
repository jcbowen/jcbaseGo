package sms

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// aliyunEndpoint 阿里云短信 API 入口（短信服务统一入口，无需按地域区分）
const aliyunEndpoint = "https://dysmsapi.aliyuncs.com/"

// aliyunEmptyPayloadHash 空请求体的 SHA256 十六进制值（官方规定值）
// 本驱动为 GET 请求、无请求体，x-acs-content-sha256 头与签名规范化请求中的负载哈希共用此值
const aliyunEmptyPayloadHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// aliyunParamErrorCodes 阿里云侧参数类错误码：重试或换账号也不会成功，立即失败
// 错误码以官方《国内消息 API 错误码》页面为准
var aliyunParamErrorCodes = map[string]bool{
	"isv.MOBILE_NUMBER_ILLEGAL":       true, // 手机号非法
	"isv.SMS_SIGNATURE_ILLEGAL":       true, // 签名未通过审核或不存在
	"isv.SMS_TEMPLATE_ILLEGAL":        true, // 模板未通过审核或不存在
	"isv.TEMPLATE_MISSING_PARAMETERS": true, // 模板变量缺失
	"isv.SIGN_NAME_ILLEGAL":           true, // 签名名称非法
}

// AliyunDriver 阿里云短信驱动：直接调用运营商接口并自行实现 ACS3-HMAC-SHA256 签名
type AliyunDriver struct {
	AccessKeyId     string           // 阿里云 AccessKey ID
	AccessKeySecret string           // 阿里云 AccessKey Secret
	Client          *http.Client     // HTTP 客户端；为空时使用默认客户端
	Endpoint        string           // API 入口；为空时用 aliyunEndpoint，测试可注入
	Now             func() time.Time // 时间源；为空时用 time.Now，测试可注入
	Nonce           func() string    // 随机串源；为空时用时间戳+固定后缀，测试可注入
}

// Name 返回驱动名
//
// 返回值：
//   - string: 驱动名
func (d *AliyunDriver) Name() string {
	return "aliyun"
}

// Send 调用阿里云 SendSms 接口发送短信
//
// 参数：
//   - ctx: 上下文
//   - req: 发送请求（签名与模板 ID 已由 Manager 映射填充）
//
// 返回值：
//   - *Result: 发送成功时返回运营商侧消息 ID 与请求 ID
//   - error: 参数错误返回 ParamError；网络、限流或服务端错误返回普通 error
//
// 使用示例：
//
//	d := &sms.AliyunDriver{AccessKeyId: "ak", AccessKeySecret: "sk"}
//	res, err := d.Send(ctx, sms.Request{Phone: "13800138000", SignName: "签名",
//	    TemplateCode: "SMS_123", TemplateParams: map[string]string{"code": "8888"}})
func (d *AliyunDriver) Send(ctx context.Context, req Request) (*Result, error) {
	endpoint := d.Endpoint
	if endpoint == "" {
		endpoint = aliyunEndpoint
	}

	templateParam, err := json.Marshal(req.TemplateParams)
	if err != nil {
		return nil, &ParamError{Reason: "模板变量序列化失败: " + err.Error()}
	}
	// json.Marshal(nil map) 输出 "null"，官方要求 JSON 对象字符串，nil 兜底为空对象
	if req.TemplateParams == nil {
		templateParam = []byte("{}")
	}

	query := url.Values{}
	query.Set("Action", "SendSms")
	query.Set("Version", "2017-05-25")
	query.Set("PhoneNumbers", req.Phone)
	query.Set("SignName", req.SignName)
	query.Set("TemplateCode", req.TemplateCode)
	query.Set("TemplateParam", string(templateParam))

	now := d.Now
	if now == nil {
		now = time.Now
	}
	nonce := d.Nonce
	if nonce == nil {
		nonce = func() string { return fmt.Sprintf("%d%s", now().UnixNano(), randomSuffix()) }
	}

	headers := map[string]string{
		"host":          endpointHost(endpoint),
		"x-acs-action":  "SendSms",
		"x-acs-version": "2017-05-25",
		// 官方规定 x-acs-date 为 ISO 8601 的 yyyy-MM-ddTHH:mm:ssZ 格式（如 2018-01-01T12:00:00Z）
		"x-acs-date":            now().UTC().Format("2006-01-02T15:04:05Z"),
		"x-acs-signature-nonce": nonce(),
		"x-acs-content-sha256":  aliyunEmptyPayloadHash, // GET 空请求体的负载哈希，官方必选头
	}
	headers["Authorization"] = d.sign("GET", query, headers)

	fullURL := endpoint + "?" + query.Encode()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		// host 不放进 Header：Go transport 忽略 Header 中的 host 条目，实际 Host 取自 URL 主机名；
		// 签名用的 host 已由 endpointHost 从同一 endpoint 推导，两边天然一致
		if k == "host" {
			continue
		}
		httpReq.Header.Set(k, v)
	}

	client := d.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var data struct {
		Code      string `json:"Code"`
		Message   string `json:"Message"`
		BizId     string `json:"BizId"`
		RequestId string `json:"RequestId"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, fmt.Errorf("响应解析失败(HTTP %d): %s", resp.StatusCode, truncateBody(body))
	}

	if data.Code != "" && data.Code != "OK" {
		if aliyunParamErrorCodes[data.Code] {
			return nil, &ParamError{Reason: fmt.Sprintf("%s: %s", data.Code, data.Message)}
		}
		return nil, fmt.Errorf("%s: %s", data.Code, data.Message)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncateBody(body))
	}

	return &Result{MessageID: data.BizId, RequestID: data.RequestId}, nil
}

// sign 按阿里云 V3 签名规范（ACS3-HMAC-SHA256）计算 Authorization 头
// 流程：构造规范请求 → 计算哈希 → 拼接待签串 → HMAC-SHA256
//
// 参数：
//   - method: HTTP 方法
//   - query: 已编码前的查询参数（本函数负责排序与编码）
//   - headers: 参与签名的请求头
//
// 返回值：
//   - string: Authorization 头的值
func (d *AliyunDriver) sign(method string, query url.Values, headers map[string]string) string {
	// 规范化查询串：按参数名 ASCII 升序排序，RFC3986 编码（空格用 %20）
	keys := make([]string, 0, len(query))
	for k := range query {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var canonicalQuery strings.Builder
	for i, k := range keys {
		if i > 0 {
			canonicalQuery.WriteString("&")
		}
		canonicalQuery.WriteString(aliyunEscape(k))
		canonicalQuery.WriteString("=")
		canonicalQuery.WriteString(aliyunEscape(query.Get(k)))
	}

	// 规范化头：头名转小写按 ASCII 升序，格式 name:value\n
	signedNames := make([]string, 0, len(headers))
	for k := range headers {
		signedNames = append(signedNames, strings.ToLower(k))
	}
	sort.Strings(signedNames)
	var canonicalHeaders strings.Builder
	for _, name := range signedNames {
		canonicalHeaders.WriteString(name)
		canonicalHeaders.WriteString(":")
		canonicalHeaders.WriteString(strings.TrimSpace(headers[name]))
		canonicalHeaders.WriteString("\n")
	}
	signedHeaders := strings.Join(signedNames, ";")

	// 规范请求：方法、URI、查询串、头、已签名头列表、请求体哈希（GET 请求体为空，哈希为官方规定值）
	canonicalRequest := strings.Join([]string{
		method,
		"/",
		canonicalQuery.String(),
		canonicalHeaders.String(),
		signedHeaders,
		aliyunEmptyPayloadHash,
	}, "\n")

	// 待签串：算法名 + 规范请求哈希
	requestHash := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := "ACS3-HMAC-SHA256\n" + hex.EncodeToString(requestHash[:])

	// HMAC-SHA256 签名
	mac := hmac.New(sha256.New, []byte(d.AccessKeySecret))
	mac.Write([]byte(stringToSign))
	signature := hex.EncodeToString(mac.Sum(nil))

	// Authorization 头本身不参与签名，但格式必须与官方一致：键值对用逗号连接，逗号后不加空格
	return fmt.Sprintf("ACS3-HMAC-SHA256 Credential=%s,SignedHeaders=%s,Signature=%s",
		d.AccessKeyId, signedHeaders, signature)
}

// aliyunEscape 按 RFC3986 编码查询参数（空格用 %20 而非 +）
//
// 参数：
//   - s: 原始字符串
//
// 返回值：
//   - string: 编码后的字符串
func aliyunEscape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// truncateBody 截断响应体用于错误信息
//
// 参数：
//   - body: 响应体字节
//
// 返回值：
//   - string: 截断后的字符串
func truncateBody(body []byte) string {
	s := string(body)
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// endpointHost 从 endpoint 推导签名与请求使用的主机名：去协议前缀、路径与尾斜杠，
// 保证带尾斜杠或带路径的 endpoint 不会污染 host 值（阿里云与腾讯云驱动共用）。
// 保留端口：签名 host 必须与实际请求的 Host 头（含端口）一致
//
// 参数：
//   - endpoint: API 入口，如 "https://dysmsapi.aliyuncs.com/"
//
// 返回值：
//   - string: 主机名，如 "dysmsapi.aliyuncs.com"（自定义端口时含端口）
func endpointHost(endpoint string) string {
	if u, err := url.Parse(endpoint); err == nil && u.Host != "" {
		return u.Host
	}
	// url.Parse 失败时兜底：手工去协议前缀与尾斜杠
	return strings.TrimRight(strings.TrimPrefix(strings.TrimPrefix(endpoint, "https://"), "http://"), "/")
}

// randomSuffix 返回进程内随机短后缀，配合时间戳生成签名 nonce
// 使用 crypto/rand：阿里云拒绝 15 分钟内重复的 nonce，同一时间戳下后缀必须尽量不重复
//
// 返回值：
//   - string: 4 位十六进制随机串（65536 种取值）；熵源失败时回落为时间戳取模
func randomSuffix() string {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%04d", time.Now().UnixNano()%10000)
	}
	return hex.EncodeToString(b[:])
}
