package sms

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// tencentEndpoint 腾讯云短信 API 入口
const tencentEndpoint = "https://sms.tencentcloudapi.com/"

// tencentParamErrorCodePrefixes 腾讯云侧参数类错误码前缀：重试或换账号也不会成功，立即失败
var tencentParamErrorCodePrefixes = []string{
	"InvalidParameter", // 参数不合法（如模板、签名、手机号格式）
	"InvalidParameterValue",
	"MissingParameter",      // 缺少参数
	"UnauthorizedOperation", // 未开通或未授权该服务
}

// TencentDriver 腾讯云短信驱动：直接调用运营商接口并自行实现 TC3-HMAC-SHA256 签名
type TencentDriver struct {
	SecretId  string           // 腾讯云 SecretId
	SecretKey string           // 腾讯云 SecretKey
	SdkAppId  string           // 短信应用 SdkAppId（控制台添加应用后生成），SendSms 官方必填参数
	Region    string           // 地域，如 ap-guangzhou
	Client    *http.Client     // HTTP 客户端；为空时使用默认客户端
	Endpoint  string           // API 入口；为空时用 tencentEndpoint，测试可注入
	Now       func() time.Time // 时间源；为空时用 time.Now，测试可注入
}

// Name 返回驱动名
//
// 返回值：
//   - string: 驱动名
func (d *TencentDriver) Name() string {
	return "tencent"
}

// Send 调用腾讯云 SendSms 接口发送短信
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
//	d := &sms.TencentDriver{SecretId: "id", SecretKey: "key", Region: "ap-guangzhou"}
//	res, err := d.Send(ctx, sms.Request{Phone: "13800138000", SignName: "签名",
//	    TemplateCode: "1234567", TemplateParams: map[string]string{"0": "8888"}})
func (d *TencentDriver) Send(ctx context.Context, req Request) (*Result, error) {
	// 腾讯云要求 E.164 格式（+86 前缀），国内号码自动补齐
	phone := req.Phone
	if !strings.HasPrefix(phone, "+") {
		phone = "+86" + phone
	}

	// 模板变量按位置参数数组传递：按键排序后取值（数字键按数值排序），
	// 约定业务侧用 "0"、"1"、"2"… 作为键，保证顺序与模板变量顺序一致
	templateParams := templateParamValues(req.TemplateParams)

	// 参数名以官方 2021-01-11 版本为准：SmsSdkAppId 必填、模板键名为 TemplateId（旧版 TemplateID 已废弃）
	payload := map[string]interface{}{
		"PhoneNumberSet":   []string{phone},
		"SmsSdkAppId":      d.SdkAppId,
		"TemplateId":       req.TemplateCode,
		"TemplateParamSet": templateParams,
		"SignName":         req.SignName,
		"SessionContext":   "",
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, &ParamError{Reason: "请求体序列化失败: " + err.Error()}
	}

	now := d.Now
	if now == nil {
		now = time.Now
	}
	ts := now().Unix()
	region := d.Region

	// endpoint 与签名 host 从同一来源推导：自定义 Endpoint 时签名与实际请求目标保持一致
	endpoint := d.Endpoint
	if endpoint == "" {
		endpoint = tencentEndpoint
	}
	headers := map[string]string{
		"content-type": "application/json; charset=utf-8",
		"host":         endpointHost(endpoint),
		"x-tc-action":  "sendsms",
	}
	authorization := d.sign("POST", headers, body, ts, region)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		httpReq.Header.Set(k, v)
	}
	// 显式设置 host 保证与签名一致；值已由 endpointHost 规范化，不含斜杠等非法字符
	httpReq.Host = headers["host"]
	httpReq.Header.Set("X-TC-Action", "SendSms")
	httpReq.Header.Set("X-TC-Version", "2021-01-11")
	httpReq.Header.Set("X-TC-Timestamp", fmt.Sprintf("%d", ts))
	if region != "" {
		httpReq.Header.Set("X-TC-Region", region)
	}
	httpReq.Header.Set("Authorization", authorization)

	client := d.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var data struct {
		Response struct {
			Error *struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
			SendStatusSet []struct {
				SerialNo string `json:"SerialNo"`
				Phone    string `json:"PhoneNumber"`
				Code     string `json:"Code"`
				Message  string `json:"Message"`
			} `json:"SendStatusSet"`
			RequestId string `json:"RequestId"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(respBody, &data); err != nil {
		return nil, fmt.Errorf("响应解析失败(HTTP %d): %s", resp.StatusCode, truncateBody(respBody))
	}

	if apiErr := data.Response.Error; apiErr != nil {
		if isTencentParamError(apiErr.Code) {
			return nil, &ParamError{Reason: fmt.Sprintf("%s: %s", apiErr.Code, apiErr.Message)}
		}
		return nil, fmt.Errorf("%s: %s", apiErr.Code, apiErr.Message)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncateBody(respBody))
	}

	// 无 Error 时逐条检查发送状态
	for _, st := range data.Response.SendStatusSet {
		if st.Code != "Ok" {
			if isTencentParamError(st.Code) {
				return nil, &ParamError{Reason: fmt.Sprintf("%s: %s", st.Code, st.Message)}
			}
			return nil, fmt.Errorf("%s: %s", st.Code, st.Message)
		}
	}
	if len(data.Response.SendStatusSet) == 0 {
		return nil, fmt.Errorf("响应缺少发送状态: %s", truncateBody(respBody))
	}

	return &Result{MessageID: data.Response.SendStatusSet[0].SerialNo, RequestID: data.Response.RequestId}, nil
}

// sign 按腾讯云 V3 签名规范（TC3-HMAC-SHA256）计算 Authorization 头
// 流程：规范请求哈希 → 待签串 → 派生签名密钥（日期→服务→tc3_request 三级 HMAC）
//
// 参数：
//   - method: HTTP 方法
//   - headers: 参与签名的请求头（须含 content-type、host、x-tc-action，x-tc-action 为小写）
//   - body: 请求体字节
//   - ts: 签名时间戳（秒）
//   - region: 地域
//
// 返回值：
//   - string: Authorization 头的值
func (d *TencentDriver) sign(method string, headers map[string]string, body []byte, ts int64, region string) string {
	service := "sms"
	date := time.Unix(ts, 0).UTC().Format("2006-01-02")

	// 规范请求：方法、URI、查询串（空）、规范化头、已签名头列表、请求体哈希
	signedNames := make([]string, 0, len(headers))
	for k := range headers {
		signedNames = append(signedNames, strings.ToLower(k))
	}
	// 签名对头名排序（x-tc-action 必须小写，调用方已保证）
	sort.Strings(signedNames)
	var canonicalHeaders strings.Builder
	for _, name := range signedNames {
		canonicalHeaders.WriteString(name)
		canonicalHeaders.WriteString(":")
		canonicalHeaders.WriteString(strings.TrimSpace(headers[name]))
		canonicalHeaders.WriteString("\n")
	}
	signedHeaders := strings.Join(signedNames, ";")

	bodyHash := sha256.Sum256(body)
	canonicalRequest := strings.Join([]string{
		method,
		"/",
		"",
		canonicalHeaders.String(),
		signedHeaders,
		hex.EncodeToString(bodyHash[:]),
	}, "\n")

	// 待签串：算法、时间戳、日期/服务/凭证范围、规范请求哈希
	requestHash := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := strings.Join([]string{
		"TC3-HMAC-SHA256",
		fmt.Sprintf("%d", ts),
		fmt.Sprintf("%s/%s/tc3_request", date, service),
		hex.EncodeToString(requestHash[:]),
	}, "\n")

	// 派生密钥：TC3+SecretKey → 日期 → 服务 → tc3_request
	kDate := hmacSHA256([]byte("TC3"+d.SecretKey), []byte(date))
	kService := hmacSHA256(kDate, []byte(service))
	kSigning := hmacSHA256(kService, []byte("tc3_request"))
	signature := hex.EncodeToString(hmacSHA256(kSigning, []byte(stringToSign)))

	return fmt.Sprintf("TC3-HMAC-SHA256 Credential=%s/%s/%s/tc3_request, SignedHeaders=%s, Signature=%s",
		d.SecretId, date, service, signedHeaders, signature)
}

// isTencentParamError 判断错误码是否为参数类错误（换账号重试也不会成功）
//
// 参数：
//   - code: 腾讯云错误码
//
// 返回值：
//   - bool: 是否参数类错误
func isTencentParamError(code string) bool {
	for _, prefix := range tencentParamErrorCodePrefixes {
		if strings.HasPrefix(code, prefix) {
			return true
		}
	}
	return false
}

// templateParamValues 把模板变量按键排序后取值列表
// 腾讯云模板变量是位置参数（TemplateParamSet 数组的顺序必须与模板变量顺序一致），
// 约定业务侧用 "0"、"1"、"2"… 作为键；键全部为数字时按数值排序，否则按字典序排序
//
// 参数：
//   - params: 模板变量
//
// 返回值：
//   - []string: 排序后的值列表
func templateParamValues(params map[string]string) []string {
	keys := make([]string, 0, len(params))
	allNumeric := len(params) > 0
	for k := range params {
		keys = append(keys, k)
		if !isNumericString(k) {
			allNumeric = false
		}
	}
	if allNumeric {
		sort.Slice(keys, func(i, j int) bool {
			a, _ := strconv.Atoi(keys[i])
			b, _ := strconv.Atoi(keys[j])
			return a < b
		})
	} else {
		sort.Strings(keys)
	}

	values := make([]string, 0, len(keys))
	for _, k := range keys {
		values = append(values, params[k])
	}
	return values
}

// isNumericString 判断字符串是否为十进制数字
//
// 参数：
//   - s: 待判断字符串
//
// 返回值：
//   - bool: 是否为纯数字
func isNumericString(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// hmacSHA256 计算 HMAC-SHA256
//
// 参数：
//   - key: 密钥
//   - data: 数据
//
// 返回值：
//   - []byte: 摘要
func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}
