package remote

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tencentyun/cos-go-sdk-v5"

	"github.com/jcbowen/jcbaseGo"
)

// COSConfig 定义了腾讯云COS的配置参数。
type COSConfig jcbaseGo.COSStruct

// cosSignHeaders 是 COS 签名算法会主动参与签名的标准请求头集合（小写）。
// 不在此集合且不以 x-cos- 开头的自定义元数据，需自动添加 x-cos-meta- 前缀。
var cosSignHeaders = map[string]struct{}{
	"host":                           {},
	"range":                          {},
	"x-cos-acl":                      {},
	"x-cos-grant-read":               {},
	"x-cos-grant-write":              {},
	"x-cos-grant-full-control":       {},
	"cache-control":                  {},
	"content-disposition":            {},
	"content-encoding":               {},
	"content-type":                   {},
	"content-length":                 {},
	"content-md5":                    {},
	"transfer-encoding":              {},
	"expect":                         {},
	"expires":                        {},
	"x-cos-content-sha1":             {},
	"x-cos-storage-class":            {},
	"if-match":                       {},
	"if-modified-since":              {},
	"if-none-match":                  {},
	"if-unmodified-since":            {},
	"origin":                         {},
	"access-control-request-method":  {},
	"access-control-request-headers": {},
	"x-cos-object-type":              {},
	"pic-operations":                 {},
}

// COSClient 实现了腾讯云COS存储的客户端。
// 注意：COSClient是并发安全的，因为底层COS SDK客户端本身是并发安全的。
type COSClient struct {
	client *cos.Client

	// 以下副本用于 PostObject 表单签名（COS SDK 的 Presign 仅支持 PUT 预签名，
	// 表单签名的密钥推导流程需要原始凭证，与 OSSClient 保存副本的口径一致）。
	secretID     string // SecretId，表单域 q-ak 与 policy 必含条件的取值
	secretKey    string // SecretKey，SignKey 推导密钥
	sessionToken string // 临时密钥的安全令牌，非空时下发 x-cos-security-token 表单域
	bucket       string // 桶名（用于 PostObject policy 的 bucket 锁定，空表示无法可靠确定）
	bucketURL    string // 表单提交地址（bucket 域名根路径，POST /）
}

// NewCOSClient 创建一个新的COS客户端。
//
// 参数：
//   - config COSConfig: COS 配置，Url 为空时会使用 Bucket 与 Region 自动构造
//
// 返回值：
//   - *COSClient: 初始化后的 COS 客户端
//   - error: 配置错误时返回错误
//
// 使用示例：
//
//	client, err := NewCOSClient(COSConfig{SecretId: "xxx", SecretKey: "xxx", Bucket: "bucket-1250000000", Region: "ap-guangzhou"})
func NewCOSClient(config COSConfig) (*COSClient, error) {
	bucketURL := config.Url
	if bucketURL == "" {
		if config.Bucket == "" || config.Region == "" {
			return nil, &Error{Op: "NewCOSClient", Err: errors.New("cos url 为空时，bucket 与 region 必须同时填写")}
		}
		bucketURL = fmt.Sprintf("https://%s.cos.%s.myqcloud.com", config.Bucket, config.Region)
	}

	u, err := url.Parse(bucketURL)
	if err != nil {
		return nil, &Error{Op: "ParseBucketURL", Err: err}
	}

	b := &cos.BaseURL{BucketURL: u}
	client := cos.NewClient(b, &http.Client{
		Transport: &cos.AuthorizationTransport{
			SecretID:     config.SecretId,
			SecretKey:    config.SecretKey,
			SessionToken: config.Token,
		},
	})

	// 优先使用显式配置的桶名；仅给 Url 时从标准 COS 域名推断，
	// 自定义/CNAME 域名无法可靠推断则留空，避免下发错误的 bucket 条件
	bucket := config.Bucket
	if bucket == "" {
		bucket = cosBucketFromURL(bucketURL)
	}

	return &COSClient{
		client:       client,
		secretID:     config.SecretId,
		secretKey:    config.SecretKey,
		sessionToken: config.Token,
		bucket:       bucket,
		bucketURL:    strings.TrimSuffix(bucketURL, "/"),
	}, nil
}

// cosBucketFromURL 从标准 COS 桶域名提取桶名。
//
// 仅识别 <bucket>.cos.<region>.myqcloud.com 形式；自定义/CNAME 域名无法从域名
// 可靠反推桶名，此时返回空字符串，由调用方跳过 bucket policy 条件以免误锁。
//
// 参数：
//   - bucketURL string: 存储桶访问地址（可含协议与端口）
//
// 返回值：
//   - string: 桶名；非标准域名或解析失败时返回空字符串
//
// 异常：
//   - 无panic，url.Parse 失败时返回空字符串
//
// 使用示例：
//
//	cosBucketFromURL("https://test-bucket.cos.ap-guangzhou.myqcloud.com") // "test-bucket"
//	cosBucketFromURL("https://cdn.example.com")                           // ""
func cosBucketFromURL(bucketURL string) string {
	u, err := url.Parse(bucketURL)
	if err != nil {
		return ""
	}
	host := u.Hostname()
	idx := strings.Index(host, ".cos.")
	if idx <= 0 || !strings.HasSuffix(host, ".myqcloud.com") {
		return ""
	}
	return host[:idx]
}

// Upload 实现了Client接口的Upload方法。
func (c *COSClient) Upload(ctx context.Context, remotePath string, data []byte) error {
	select {
	case <-ctx.Done():
		return &Error{Op: "Upload", Err: ctx.Err()}
	default:
	}

	_, err := c.client.Object.Put(ctx, remotePath, bytes.NewReader(data), nil)
	if err != nil {
		return &Error{Op: "Upload", Err: err}
	}
	return nil
}

// Download 实现了Client接口的Download方法。
func (c *COSClient) Download(ctx context.Context, remotePath string) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, &Error{Op: "Download", Err: ctx.Err()}
	default:
	}

	resp, err := c.client.Object.Get(ctx, remotePath, nil)
	if err != nil {
		return nil, &Error{Op: "Download", Err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, &Error{Op: "Download", Err: err}
	}
	return data, nil
}

// Delete 实现了Client接口的Delete方法。
func (c *COSClient) Delete(ctx context.Context, remotePath string) error {
	select {
	case <-ctx.Done():
		return &Error{Op: "Delete", Err: ctx.Err()}
	default:
	}

	_, err := c.client.Object.Delete(ctx, remotePath)
	if err != nil {
		return &Error{Op: "Delete", Err: err}
	}
	return nil
}

// List 实现了Client接口的List方法。
func (c *COSClient) List(ctx context.Context, options ListOptions) (ListResult, error) {
	select {
	case <-ctx.Done():
		return ListResult{}, &Error{Op: "List", Err: ctx.Err()}
	default:
	}

	opt := &cos.BucketGetOptions{
		Prefix:  options.Prefix,
		Marker:  options.Marker,
		MaxKeys: options.MaxKeys,
	}
	result, _, err := c.client.Bucket.Get(ctx, opt)
	if err != nil {
		return ListResult{}, &Error{Op: "List", Err: err}
	}

	var files []FileInfo // 使用 var 声明空切片
	for _, content := range result.Contents {
		modTime, err := time.Parse(time.RFC3339, content.LastModified)
		if err != nil {
			return ListResult{}, &Error{Op: "List", Err: err}
		}

		files = append(files, FileInfo{
			Name:    content.Key,
			Size:    content.Size,
			ModTime: modTime,
			IsDir:   false,
		})
	}

	return ListResult{
		Files:       files,
		NextMarker:  result.NextMarker,
		IsTruncated: result.IsTruncated,
	}, nil
}

// Close 实现了Client接口的Close方法。
func (c *COSClient) Close() error {
	// COS客户端不需要显式关闭连接
	return nil
}

// Capabilities 实现了 CapabilityReporter 接口，返回 COS 客户端的能力矩阵。
// COS 全量支持 CRUD 与全部可选能力，且无配置级可用性限制。
//
// 返回值：
//   - CapabilitySet: 当前实例的能力矩阵
func (c *COSClient) Capabilities() CapabilitySet {
	return CapabilitySet{
		Upload:          capSupported(),
		Download:        capSupported(),
		Delete:          capSupported(),
		List:            capSupported(),
		PresignUpload:   capSupported(),
		PresignDownload: capSupported(),
		ObjectExists:    capSupported(),
		ObjectMeta:      capSupported(),
		StreamDownload:  capSupported(),
	}
}

// Exists 判断指定对象是否已存在于COS中。
// 底层使用 HEAD Object，只取对象元信息不下载内容，开销较低。
// 参数：
//   - ctx context.Context: 上下文，可用于控制探测超时
//   - remotePath string: 对象在存储桶中的路径（Key）
//
// 返回值：
//   - bool: 对象存在返回 true；对象不存在返回 false
//   - error: 网络异常或权限不足时返回错误
//
// 使用示例：
//
//	ok, err := client.Exists(ctx, "images/2026/08/xxx.png")
func (c *COSClient) Exists(ctx context.Context, remotePath string) (bool, error) {
	select {
	case <-ctx.Done():
		return false, &Error{Op: "Exists", Err: ctx.Err()}
	default:
	}

	_, err := c.client.Object.Head(ctx, remotePath, nil)
	if err == nil {
		return true, nil
	}

	// 404 表示对象确实不存在，属于正常的判定结果而非错误
	if isCOSNotFound(err) {
		return false, nil
	}

	return false, &Error{Op: "Exists", Err: err}
}

// GetUploadPlan 生成用于上传指定对象的自描述直传计划。
// 默认（Mode 为空或 UploadModePutURL）返回 put-url 模式（V1 请求签名预签名 PUT）；
// 显式指定 UploadModeFormToken 时返回 COS PostObject 表单签名的 multipart 直传计划
// （适用于 uni.uploadFile 等仅支持 multipart/form-data 的客户端）；
// 显式传入其他未知模式返回包装 ErrOptionUnsupported 的错误，不做静默降级。
// 客户端需按 plan.Mode 分流执行，无需感知具体存储类型。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象在存储桶中的路径（Key）
//   - opts *PresignOptions: 预签名选项，nil 时表示使用默认选项（默认有效期 10 分钟，不签名额外请求头）
//
// 返回值：
//   - *UploadPlan: 自描述上传计划（Mode=put-url 或 form-token），恒为非 nil（出错时为 nil）
//   - error: 生成过程中出现的错误
//
// 说明：
//   - COS 仅对 Content-Type 等特定请求头以及 x-cos- 前缀的请求头参与签名，
//     因此自定义元数据需使用 x-cos-meta- 前缀才会真正生效，其他 key 不会参与签名。
//   - 签名默认签入 Host，客户端必须使用返回的域名访问，不可改写。
//
// 使用示例：
//
//	plan, err := client.GetUploadPlan(ctx, "images/2026/08/xxx.png", &PresignOptions{
//	    Expires:     10 * time.Minute,
//	    ContentType: "image/jpeg",
//	    Metadata:    map[string]string{"uid": "12345"},
//	})
func (c *COSClient) GetUploadPlan(ctx context.Context, remotePath string, opts *PresignOptions) (*UploadPlan, error) {
	select {
	case <-ctx.Done():
		return nil, &Error{Op: "GetUploadPlan", Err: ctx.Err()}
	default:
	}

	// 显式 Mode 校验：未知模式报错，显式 form-token 走 PostObject 表单签名分支
	// （腾讯云「服务端签名后直传」，适用于 uni.uploadFile 等仅支持 multipart 的客户端）
	if opts != nil && opts.Mode != "" && opts.Mode != UploadModePutURL {
		if opts.Mode != UploadModeFormToken {
			return nil, &Error{Op: "GetUploadPlan", Err: fmt.Errorf("%w: COS 不支持上传模式 %q（支持 put-url / form-token）", ErrOptionUnsupported, opts.Mode)}
		}
		expires := defaultPresignExpires
		if opts.Expires > 0 {
			expires = opts.Expires
		}
		return c.buildFormTokenPlan(remotePath, opts, expires)
	}

	expires := defaultPresignExpires
	if opts != nil && opts.Expires > 0 {
		expires = opts.Expires
	}

	presignOpt, signedHeaders := buildCOSPresignHeader(opts)
	presignedURL, err := c.client.Object.GetPresignedURL2(ctx, http.MethodPut, remotePath, expires, presignOpt)
	if err != nil {
		return nil, &Error{Op: "GetUploadPlan", Err: err}
	}

	return &UploadPlan{
		Mode:      UploadModePutURL,
		Method:    http.MethodPut,
		URL:       presignedURL.String(),
		Headers:   signedHeaders,
		ExpiresAt: time.Now().Add(expires),
	}, nil
}

// buildFormTokenPlan 生成 COS PostObject 表单签名的 form-token 直传计划。
// 显式设置 opts.MaxBytes 时在 policy conditions 注入官方 content-length-range
// 大小上限条件（语义见 PresignOptions.MaxBytes 注释）。
// POST 提交到 bucket 域名根路径（POST /），key 由表单域指定，无需编码进 URL。
//
// 签名流程（腾讯云官方 PostObject 规范，与常规请求签名不同，与阿里云 OSS 同构但
// 密钥推导为两层）：
//
//  1. KeyTime = "StartTimestamp;EndTimestamp"
//  2. SignKey      = hex(HMAC-SHA1(SecretKey 为密钥, KeyTime 为消息))
//  3. StringToSign = hex(SHA1(policy JSON 明文))（policy 的 Base64 串仅用于表单域提交）
//  4. Signature    = hex(HMAC-SHA1(SignKey（字符串密钥）, StringToSign 为消息))
//
// policy conditions 除锁定 key 外，桶名可识别时还会锁定 bucket（避免签名表单被
// 提交到同账号其他有写权限的桶），且官方必含 q-sign-algorithm、q-ak、q-sign-time
// 三个精确匹配条件（缺声明会导致签名校验失败）；Content-Type 与 x-cos-meta-*
// 自定义元数据同样需要表单域与 policy conditions 成对出现，确保签名覆盖这些字段。
//
// 表单域顺序契约：签名表单字段需在 file 之前、file 必须为整个表单最后一个域。
//
// 参数：
//   - remotePath string: 对象在存储桶中的路径（Key）
//   - opts *PresignOptions: 预签名选项（ContentType/Metadata 参与签名与表单）
//   - expires time.Duration: policy 与 KeyTime 的有效期
//
// 返回值：
//   - *UploadPlan: form-token 模式的上传计划
//   - error: policy 序列化或元数据键非法时返回
//
// 使用示例：
//
//	plan, err := client.GetUploadPlan(ctx, "images/2026/12/xxx.jpg",
//		&remote.PresignOptions{Mode: remote.UploadModeFormToken,
//			ContentType: "image/jpeg", Expires: 10 * time.Minute})
//	// 前端：multipart POST plan.URL，逐个写入 plan.FormFields，文件域 plan.FileField 在最后
func (c *COSClient) buildFormTokenPlan(remotePath string, opts *PresignOptions, expires time.Duration) (*UploadPlan, error) {
	now := time.Now()
	keyTime := fmt.Sprintf("%d;%d", now.Unix(), now.Add(expires).Unix())

	// 自定义元数据：OSS/COS 官方限制一致（后缀仅减号/数字/小写字母，大写转小写），
	// 非法键在生成计划时直接报错而非静默丢弃，避免调用方误以为元数据已生效
	metas := make(map[string]string, len(opts.Metadata))
	for key, value := range opts.Metadata {
		metaKey, err := validateMetaSuffix("x-cos-meta-", key)
		if err != nil {
			return nil, &Error{Op: "GetUploadPlan", Err: fmt.Errorf("%w: %v", ErrOptionUnsupported, err)}
		}
		metas[metaKey] = value
	}

	conditions := make([]any, 0, 7)
	if c.bucket != "" {
		// 锁定目标桶：避免同一签名表单被提交到同账号其他有写权限的桶
		conditions = append(conditions, map[string]string{"bucket": c.bucket})
	}
	conditions = append(conditions,
		map[string]string{"key": remotePath},
		map[string]string{"q-sign-algorithm": "sha1"},
		map[string]string{"q-ak": c.secretID},
		map[string]string{"q-sign-time": keyTime},
	)

	// 可选大小上限：显式设置 MaxBytes 时注入官方 content-length-range 条件
	// （下限 0 表示仅约束上限，不禁止空文件）；语义见 PresignOptions.MaxBytes 注释
	if opts.MaxBytes > 0 {
		conditions = append(conditions, []any{"content-length-range", int64(0), opts.MaxBytes})
	}

	// 表单域与 policy conditions 成对声明：COS 签名仅绑定 policy，
	// 未声明的 Content-Type 与元数据可被客户端篡改
	if opts.ContentType != "" {
		conditions = append(conditions, map[string]string{"Content-Type": opts.ContentType})
	}
	for metaKey, value := range metas {
		conditions = append(conditions, map[string]string{metaKey: value})
	}

	policyDoc, err := json.Marshal(map[string]any{
		"expiration": now.Add(expires).UTC().Format("2006-01-02T15:04:05.000Z"),
		"conditions": conditions,
	})
	if err != nil {
		return nil, &Error{Op: "GetUploadPlan", Err: fmt.Errorf("序列化 policy 失败: %w", err)}
	}
	policy := base64.StdEncoding.EncodeToString(policyDoc)

	// 两层密钥推导：SignKey ← SecretKey×KeyTime；Signature ← SignKey×StringToSign。
	// StringToSign 对 Marshal 出的 policy JSON 明文计算（官方规范步骤 5「策略（Policy）文本」），
	// Base64 串仅用于 policy 表单域提交，二者不可混用（错用会导致服务端校验 403）
	signKey := hexSignKey(c.secretKey, keyTime)
	stringToSign := hexSHA1(string(policyDoc))
	mac := hmac.New(sha1.New, []byte(signKey))
	mac.Write([]byte(stringToSign))
	signature := hex.EncodeToString(mac.Sum(nil))

	fields := map[string]string{
		"key":                   remotePath,
		"policy":                policy,
		"q-sign-algorithm":      "sha1",
		"q-ak":                  c.secretID,
		"q-key-time":            keyTime,
		"q-signature":           signature,
		"success_action_status": "200",
	}
	if opts.ContentType != "" {
		// COS 表单上传不使用客户端自动携带的 MIME，需显式指定 Content-Type 表单域
		fields["Content-Type"] = opts.ContentType
	}
	if c.sessionToken != "" {
		fields["x-cos-security-token"] = c.sessionToken
	}
	for metaKey, value := range metas {
		fields[metaKey] = value
	}

	return &UploadPlan{
		Mode:       UploadModeFormToken,
		Method:     http.MethodPost,
		URL:        c.bucketURL,
		FormFields: fields,
		FileField:  "file",
		ExpiresAt:  now.Add(expires),
	}, nil
}

// hexSignKey 计算 COS PostObject 签名的 SignKey：hex(HMAC-SHA1(key, message))。
// PostObject 的两层签名（SignKey → Signature）均使用十六进制小写字符串。
func hexSignKey(key, message string) string {
	mac := hmac.New(sha1.New, []byte(key))
	mac.Write([]byte(message))
	return hex.EncodeToString(mac.Sum(nil))
}

// hexSHA1 计算消息的 SHA1 十六进制小写摘要（COS PostObject 的 StringToSign）。
func hexSHA1(message string) string {
	sum := sha1.Sum([]byte(message))
	return hex.EncodeToString(sum[:])
}

// PresignUpload 生成用于上传指定对象的预签名三元组（URL + 已签名请求头）。
//
// Deprecated: 请使用 GetUploadPlan 获取自描述上传计划，调用方无需再按存储类型
// 解释返回的 map 语义。本方法保留以兼容旧 PresignUploader 路径。
func (c *COSClient) PresignUpload(ctx context.Context, remotePath string, opts *PresignOptions) (string, map[string]string, error) {
	plan, err := c.GetUploadPlan(ctx, remotePath, opts)
	if err != nil {
		return "", nil, err
	}
	return plan.URL, plan.Headers, nil
}

// buildCOSPresignHeader 将预签名选项转换为参与签名的请求头。
// 参数：
//   - opts *PresignOptions: 预签名选项，nil 时不签名任何额外请求头
//
// 返回值：
//   - *cos.PresignedURLOptions: 供 COS SDK 使用的预签名选项，恒为非 nil
//   - map[string]string: 需要在上传请求中原样携带的已签名请求头，恒为非 nil
//
// 说明：
//   - 自定义元数据若未使用 x-cos-meta- 前缀，会自动补齐该前缀，确保参与签名。
//   - 返回的 header key 已规范化，调用方可直接设置到 HTTP 请求中。
//
// 使用示例：
//
//	opt, headers := buildCOSPresignHeader(&PresignOptions{ContentType: "image/jpeg"})
func buildCOSPresignHeader(opts *PresignOptions) (*cos.PresignedURLOptions, map[string]string) {
	signHeader := make(http.Header)
	headers := make(map[string]string)
	if opts == nil {
		return &cos.PresignedURLOptions{Header: &signHeader}, headers
	}

	if opts.ContentType != "" {
		key := textproto.CanonicalMIMEHeaderKey("Content-Type")
		signHeader.Set(key, opts.ContentType)
		headers[key] = opts.ContentType
	}

	for key, value := range opts.Metadata {
		signKey := cosSignHeaderKey(key)
		if signKey == "" {
			continue
		}
		signHeader.Set(signKey, value)
		headers[signKey] = value
	}

	return &cos.PresignedURLOptions{Header: &signHeader}, headers
}

// cosSignHeaderKey 返回参与 COS 签名的 header key。
// 不在标准签名头集合中且不以 x-cos- 开头的 key，会自动添加 x-cos-meta- 前缀。
//
// 参数：
//   - key string: 原始 header key
//
// 返回值：
//   - string: 处理后的 header key；空字符串表示输入非法
func cosSignHeaderKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}

	lower := strings.ToLower(key)
	if _, ok := cosSignHeaders[lower]; ok {
		return textproto.CanonicalMIMEHeaderKey(key)
	}
	if strings.HasPrefix(lower, "x-cos-") {
		return textproto.CanonicalMIMEHeaderKey(key)
	}
	return textproto.CanonicalMIMEHeaderKey("x-cos-meta-" + key)
}

// PresignGet 生成用于下载指定对象的预签名 URL，客户端需使用 GET 方法请求该 URL。
// 覆盖响应头的参数（response-content-disposition 等）会作为查询参数参与 COS 签名。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象在存储桶中的路径（Key）
//   - opts *PresignDownloadOptions: 下载选项，nil 时表示使用默认选项（默认有效期 10 分钟）
//
// 返回值：
//   - string: 预签名 URL
//   - map[string]string: 使用该 URL 发起请求时需要携带的请求头，签名全部在 URL 中，恒返回空 map
//   - error: 生成过程中出现的错误
//
// 使用示例：
//
//	url, headers, err := client.PresignGet(ctx, "releases/pkg.zip", &PresignDownloadOptions{
//		Expires:                    60 * time.Minute,
//		ResponseContentDisposition: "attachment;filename=pkg.zip",
//	})
func (c *COSClient) PresignGet(ctx context.Context, remotePath string, opts *PresignDownloadOptions) (string, map[string]string, error) {
	select {
	case <-ctx.Done():
		return "", nil, &Error{Op: "PresignGet", Err: ctx.Err()}
	default:
	}

	expires := defaultPresignExpires
	query := url.Values{}
	presignOpt := &cos.PresignedURLOptions{Query: &query, Header: &http.Header{}}

	if opts != nil {
		if opts.Expires > 0 {
			expires = opts.Expires
		}
		if opts.ResponseContentDisposition != "" {
			query.Set("response-content-disposition", opts.ResponseContentDisposition)
		}
		if opts.ResponseContentType != "" {
			query.Set("response-content-type", opts.ResponseContentType)
		}
		if opts.ResponseCacheControl != "" {
			query.Set("response-cache-control", opts.ResponseCacheControl)
		}
	}

	presignedURL, err := c.client.Object.GetPresignedURL2(ctx, http.MethodGet, remotePath, expires, presignOpt)
	if err != nil {
		return "", nil, &Error{Op: "PresignGet", Err: err}
	}

	// 签名全部通过 URL 查询参数承载，无额外请求头
	return presignedURL.String(), map[string]string{}, nil
}

// HeadObjectMeta 读取指定对象的元信息，不下载对象内容。
// 底层使用 HEAD Object，自定义元数据（x-cos-meta-xxx）去除前缀后放入 Metadata。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象在存储桶中的路径（Key）
//
// 返回值：
//   - *ObjectMeta: 对象元信息；Metadata 一定非 nil
//   - error: 对象不存在时返回包装了 ErrObjectNotFound 的错误；其它异常返回请求错误
//
// 使用示例：
//
//	meta, err := client.HeadObjectMeta(ctx, "releases/pkg.zip")
//	if errors.Is(err, ErrObjectNotFound) { /* 对象不存在 */ }
//	sha256 := meta.Metadata["sha256"]
func (c *COSClient) HeadObjectMeta(ctx context.Context, remotePath string) (*ObjectMeta, error) {
	select {
	case <-ctx.Done():
		return nil, &Error{Op: "HeadObjectMeta", Err: ctx.Err()}
	default:
	}

	resp, err := c.client.Object.Head(ctx, remotePath, nil)
	if err != nil {
		if isCOSNotFound(err) {
			return nil, &Error{Op: "HeadObjectMeta", Err: fmt.Errorf("%w: %s", ErrObjectNotFound, remotePath)}
		}
		return nil, &Error{Op: "HeadObjectMeta", Err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	meta := &ObjectMeta{
		Metadata: make(map[string]string),
	}
	for key, values := range resp.Header {
		lower := strings.ToLower(key)
		if len(values) == 0 {
			continue
		}
		switch {
		case lower == "content-length":
			if size, parseErr := strconv.ParseInt(values[0], 10, 64); parseErr == nil {
				meta.Size = size
			}
		case lower == "content-type":
			meta.ContentType = values[0]
		case lower == "last-modified":
			if t, parseErr := http.ParseTime(values[0]); parseErr == nil {
				meta.LastModified = t
			}
		case lower == "etag":
			meta.ETag = values[0]
		case strings.HasPrefix(lower, "x-cos-meta-"):
			meta.Metadata[strings.TrimPrefix(lower, "x-cos-meta-")] = values[0]
		}
	}

	return meta, nil
}

// OpenDownload 打开指定对象的下载流，不在内存中缓存完整对象。
// 底层使用 GET Object，返回的 io.ReadCloser 由调用方负责关闭。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象在存储桶中的路径（Key）
//   - opts *OpenDownloadOptions: 下载选项，nil 时表示下载完整对象；设置 Range 时只读取指定范围
//
// 返回值：
//   - io.ReadCloser: 流式读取器；读取阶段的错误会在 Read 时返回
//   - error: 建立下载流失败时返回错误；对象不存在时返回包装了 ErrObjectNotFound 的错误
//
// 使用示例：
//
//	reader, err := client.OpenDownload(ctx, "releases/pkg.zip", nil)
//	if err != nil { return err }
//	defer reader.Close()
//	_, _ = io.Copy(file, reader)
func (c *COSClient) OpenDownload(ctx context.Context, remotePath string, opts *OpenDownloadOptions) (io.ReadCloser, error) {
	select {
	case <-ctx.Done():
		return nil, &Error{Op: "OpenDownload", Err: ctx.Err()}
	default:
	}

	opt := &cos.ObjectGetOptions{XOptionHeader: &http.Header{}}
	if opts != nil && opts.Range != "" {
		opt.Range = opts.Range
	}

	resp, err := c.client.Object.Get(ctx, remotePath, opt)
	if err != nil {
		if isCOSNotFound(err) {
			return nil, &Error{Op: "OpenDownload", Err: fmt.Errorf("%w: %s", ErrObjectNotFound, remotePath)}
		}
		return nil, &Error{Op: "OpenDownload", Err: err}
	}
	if resp.Body == nil {
		return nil, &Error{Op: "OpenDownload", Err: errors.New("COS 返回空响应体")}
	}

	return resp.Body, nil
}

// isCOSNotFound 判断错误是否为 COS 返回的 404（对象不存在）。
//
// 参数：
//   - err error: Head / Get 等对象接口返回的错误
//
// 返回值：
//   - bool: 对象不存在返回 true；权限不足、网络异常等其它错误返回 false
func isCOSNotFound(err error) bool {
	var respErr *cos.ErrorResponse
	return errors.As(err, &respErr) && respErr.Response != nil && respErr.Response.StatusCode == http.StatusNotFound
}
