package remote

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"

	"github.com/jcbowen/jcbaseGo"
)

// OSSConfig 定义了阿里云OSS的配置参数。
type OSSConfig jcbaseGo.OSSStruct

// OSSClient 实现了阿里云OSS存储的客户端。
// 注意：OSSClient是并发安全的，因为底层OSS SDK客户端本身是并发安全的。
type OSSClient struct {
	client *oss.Client
	bucket string

	// endpoint 记录配置的原始访问域名，供 PostObject 表单签名分支构造 bucket 上传域名
	endpoint string
	// accessKeyID / accessKeySecret 为静态凭证副本，仅用于 PostObject policy 的
	// 本地 HMAC 签名（V1 签名不经过 SDK），不参与其他网络请求
	accessKeyID     string
	accessKeySecret string
}

// regionFromEndpoint 从 OSS 访问域名推导地域 ID。
// V4 签名的 credential 需要地域 ID（如 cn-shanghai），
// 而配置中的 Endpoint 形如 oss-cn-shanghai.aliyuncs.com，需去掉 oss- 前缀与 -internal 后缀。
// 参数：
//   - endpoint string: OSS 访问域名，允许带协议头与端口
//
// 返回值：
//   - string: 地域 ID；域名不符合预期格式时返回原主机名的第一段
//
// 使用示例：
//
//	regionFromEndpoint("oss-cn-shanghai.aliyuncs.com")          // "cn-shanghai"
//	regionFromEndpoint("oss-cn-shanghai-internal.aliyuncs.com") // "cn-shanghai"
func regionFromEndpoint(endpoint string) string {
	host := endpoint

	// 去掉协议头
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	// 去掉端口
	if i := strings.Index(host, ":"); i >= 0 {
		host = host[:i]
	}
	// 取主机名的第一段
	if i := strings.Index(host, "."); i > 0 {
		host = host[:i]
	}

	return strings.TrimSuffix(strings.TrimPrefix(host, "oss-"), "-internal")
}

// NewOSSClient 创建一个新的OSS客户端。
func NewOSSClient(config OSSConfig) (*OSSClient, error) {
	// 创建凭证提供器
	cred := credentials.NewStaticCredentialsProvider(config.AccessKeyId, config.AccessKeySecret)

	// 创建客户端配置
	// Region 必填：V4 签名的 credential 需要地域ID，缺失会导致生成的预签名URL被OSS拒绝
	region := regionFromEndpoint(config.Endpoint)
	clientConfig := &oss.Config{
		Endpoint:            &config.Endpoint,
		Region:              &region,
		CredentialsProvider: cred,
	}

	// 创建客户端
	client := oss.NewClient(clientConfig)

	return &OSSClient{
		client:          client,
		bucket:          config.BucketName,
		endpoint:        config.Endpoint,
		accessKeyID:     config.AccessKeyId,
		accessKeySecret: config.AccessKeySecret,
	}, nil
}

// Upload 实现了Client接口的Upload方法。
func (c *OSSClient) Upload(ctx context.Context, remotePath string, data []byte) error {
	select {
	case <-ctx.Done():
		return &Error{Op: "Upload", Err: ctx.Err()}
	default:
	}

	reader := bytes.NewReader(data)
	_, err := c.client.PutObject(ctx, &oss.PutObjectRequest{
		Bucket: &c.bucket,
		Key:    &remotePath,
		Body:   reader,
	})
	if err != nil {
		return &Error{Op: "Upload", Err: err}
	}
	return nil
}

// Download 实现了Client接口的Download方法。
func (c *OSSClient) Download(ctx context.Context, remotePath string) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, &Error{Op: "Download", Err: ctx.Err()}
	default:
	}

	resp, err := c.client.GetObject(ctx, &oss.GetObjectRequest{
		Bucket: &c.bucket,
		Key:    &remotePath,
	})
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
func (c *OSSClient) Delete(ctx context.Context, remotePath string) error {
	select {
	case <-ctx.Done():
		return &Error{Op: "Delete", Err: ctx.Err()}
	default:
	}

	_, err := c.client.DeleteObject(ctx, &oss.DeleteObjectRequest{
		Bucket: &c.bucket,
		Key:    &remotePath,
	})
	if err != nil {
		return &Error{Op: "Delete", Err: err}
	}
	return nil
}

// List 实现了Client接口的List方法。
func (c *OSSClient) List(ctx context.Context, options ListOptions) (ListResult, error) {
	select {
	case <-ctx.Done():
		return ListResult{}, &Error{Op: "List", Err: ctx.Err()}
	default:
	}

	var files []FileInfo
	continuationToken := options.Marker
	prefix := options.Prefix
	maxKeys := int32(options.MaxKeys)

	// 构建ListObjectsV2请求
	req := &oss.ListObjectsV2Request{
		Bucket:            &c.bucket,
		Prefix:            &prefix,
		ContinuationToken: &continuationToken,
	}
	if maxKeys > 0 {
		req.MaxKeys = maxKeys
	}

	// 调用ListObjectsV2 API
	lsRes, err := c.client.ListObjectsV2(ctx, req)
	if err != nil {
		return ListResult{}, &Error{Op: "List", Err: err}
	}

	// 处理返回的对象列表
	for _, object := range lsRes.Contents {
		files = append(files, FileInfo{
			Name:    *object.Key,
			Size:    object.Size,
			ModTime: *object.LastModified,
			IsDir:   false,
		})
	}

	isTruncated := lsRes.IsTruncated
	nextMarker := ""
	if lsRes.NextContinuationToken != nil {
		nextMarker = *lsRes.NextContinuationToken
	}

	return ListResult{
		Files:       files,
		NextMarker:  nextMarker,
		IsTruncated: isTruncated,
	}, nil
}

// Close 实现了Client接口的Close方法。
func (c *OSSClient) Close() error {
	// OSS客户端不需要显式关闭连接
	return nil
}

// Capabilities 实现了 CapabilityReporter 接口，返回 OSS 客户端的能力矩阵。
// OSS 全量支持 CRUD 与全部可选能力，且无配置级可用性限制。
//
// 返回值：
//   - CapabilitySet: 当前实例的能力矩阵
func (c *OSSClient) Capabilities() CapabilitySet {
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

// Exists 判断指定对象是否已存在于OSS中。
// 底层使用 HeadObject，只取对象元信息不下载内容，开销较低。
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
func (c *OSSClient) Exists(ctx context.Context, remotePath string) (bool, error) {
	select {
	case <-ctx.Done():
		return false, &Error{Op: "Exists", Err: ctx.Err()}
	default:
	}

	_, err := c.client.HeadObject(ctx, &oss.HeadObjectRequest{
		Bucket: &c.bucket,
		Key:    &remotePath,
	})
	if err == nil {
		return true, nil
	}

	// 404 表示对象确实不存在，属于正常的判定结果而非错误
	var svcErr *oss.ServiceError
	if errors.As(err, &svcErr) && svcErr.StatusCode == http.StatusNotFound {
		return false, nil
	}

	return false, &Error{Op: "Exists", Err: err}
}

// GetUploadPlan 生成用于上传指定对象的自描述直传计划。
// 默认（Mode 为空或 UploadModePutURL）返回 put-url 模式（OSS SDK V4 签名
// OSS4-HMAC-SHA256 预签名 PUT）；显式指定 UploadModeFormToken 时返回 PostObject
// 表单签名的 multipart 直传计划（适用于 uni.uploadFile 等仅支持 multipart 的客户端）；
// 显式传入其他未知模式返回包装 ErrOptionUnsupported 的错误，不做静默降级。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象在存储桶中的路径（Key）
//   - opts *PresignOptions: 预签名选项，nil 时表示使用默认选项（仅签名 bucket 与 key，默认有效期 10 分钟）
//
// 返回值：
//   - *UploadPlan: 自描述上传计划（Mode=put-url 或 form-token），恒为非 nil（出错时为 nil）
//   - error: 生成过程中出现的错误
//
// 签名契约（浏览器直传必读）：
//
//  1. 客户端发起 PUT 时必须原样携带 plan.Headers 中的 SignedHeaders（键名与值都不能改），
//     且不得额外出现任何被签名的头。被签名的头缺失或值不一致，OSS 会返回 403
//     SignatureDoesNotMatch；未被签名的头（如 Accept、Origin）不影响校验。
//
//  2. opts.ContentType 为空时 Content-Type 不参与签名，此时若客户端是浏览器 fetch
//     且 body 为带 type 的 Blob/File，浏览器会自动补发一个未签名的 Content-Type 头，
//     同样触发 403 SignatureDoesNotMatch。规避方式二选一：
//     - 签发时显式传入 ContentType 并将 plan.Headers 交由前端原样携带
//     （fetch/XHR 显式设置该头后浏览器不再自动补）；
//     - 或保证上传 body 为无 type 的 Blob（浏览器不自动补头）。
//
// 使用示例：
//
//	plan, err := client.GetUploadPlan(ctx, "images/2026/08/xxx.png",
//		&PresignOptions{Expires: 10 * time.Minute, ContentType: "image/jpeg"})
//	// 前端：fetch(plan.URL, { method: plan.Method, headers: plan.Headers, body: file })
func (c *OSSClient) GetUploadPlan(ctx context.Context, remotePath string, opts *PresignOptions) (*UploadPlan, error) {
	select {
	case <-ctx.Done():
		return nil, &Error{Op: "GetUploadPlan", Err: ctx.Err()}
	default:
	}

	// 显式 Mode 校验：未知模式报错；显式 form-token 走 PostObject 表单签名分支
	// （阿里云「服务端签名后直传」最佳实践，适用于 uni.uploadFile 等仅支持
	// multipart/form-data 的客户端）；其余情况维持 put-url 默认行为。
	if opts != nil && opts.Mode != "" && opts.Mode != UploadModePutURL {
		if opts.Mode != UploadModeFormToken {
			return nil, &Error{Op: "GetUploadPlan", Err: fmt.Errorf("%w: OSS 不支持上传模式 %q（支持 put-url / form-token）", ErrOptionUnsupported, opts.Mode)}
		}
		expires := defaultPresignExpires
		if opts.Expires > 0 {
			expires = opts.Expires
		}
		return c.buildFormTokenPlan(remotePath, opts, expires)
	}

	expires := defaultPresignExpires
	req := &oss.PutObjectRequest{
		Bucket: &c.bucket,
		Key:    &remotePath,
	}

	if opts != nil {
		if opts.Expires > 0 {
			expires = opts.Expires
		}
		if opts.ContentType != "" {
			req.ContentType = &opts.ContentType
		}
		if len(opts.Metadata) > 0 {
			req.Metadata = opts.Metadata
		}
	}

	result, err := c.client.Presign(ctx, req, oss.PresignExpires(expires))
	if err != nil {
		return nil, &Error{Op: "GetUploadPlan", Err: err}
	}

	headers := result.SignedHeaders
	if headers == nil {
		headers = make(map[string]string)
	}

	return &UploadPlan{
		Mode:      UploadModePutURL,
		Method:    http.MethodPut,
		URL:       result.URL,
		Headers:   headers,
		ExpiresAt: time.Now().Add(expires),
	}, nil
}

// buildFormTokenPlan 生成 OSS PostObject 表单签名的 form-token 直传计划。
// 显式设置 opts.MaxBytes 时在 policy conditions 注入官方 content-length-range
// 大小上限条件（仅 form-token 分支生效，语义见 PresignOptions.MaxBytes 注释）。
//
// 协议说明（阿里云「服务端签名后直传」）：客户端以 multipart/form-data 将
// FormFields 与文件字段 file 一并 POST 至 bucket 域名，OSS 校验 policy 的
// Signature（HMAC-SHA1）后落对象。与 put-url 模式安全边界对等——policy 的
// conditions 精确锁定 bucket 与 key，并将 Content-Type 与自定义元数据成对声明，
// 拿到凭证的客户端只能上传到签发时的对象路径且无法篡改这些字段。
//
// 表单字段构成：
//   - key: 目标对象键（conditions 中精确匹配）
//   - policy: Base64(JSON{expiration, conditions})
//   - OSSAccessKeyId / Signature: V1 签名，Base64(HMAC-SHA1(policy, AccessKeySecret))
//   - success_action_status: 200（成功时返回空文档与 200，避免客户端解析 XML）
//   - x-oss-content-type: opts.ContentType 非空时下发，优先级高于文件表单域自带的
//     Content-Type，规避客户端（浏览器/uni.uploadFile）自动补的类型不一致问题
//     （同步声明进 policy conditions）
//   - x-oss-meta-xxx: 自定义元数据（同时在 policy conditions 中声明）
//
// 与 put-url 的取舍：显式设置 opts.MaxBytes 时通过 policy conditions 注入
// content-length-range 条件，由 OSS 服务端硬校验上传体积；未设置时不限制单次
// 上传大小，put-url 模式则无法下发该约束（MaxBytes 仅在 form-token 分支生效）。
//
// 参数：
//   - remotePath string: 对象在存储桶中的路径（Key）
//   - opts *PresignOptions: 预签名选项（由 GetUploadPlan 保证非 nil）
//   - expires time.Duration: 凭证有效期
//
// 返回值：
//   - *UploadPlan: form-token 模式上传计划
//   - error: policy 序列化失败时返回错误
//
// 使用示例：
//
//	plan, err := client.GetUploadPlan(ctx, "images/2026/12/xxx.png",
//		&remote.PresignOptions{Mode: remote.UploadModeFormToken,
//			Expires: 10 * time.Minute, ContentType: "image/jpeg"})
//	// 客户端：multipart POST plan.URL，逐个写入 plan.FormFields，文件字段为 plan.FileField
func (c *OSSClient) buildFormTokenPlan(remotePath string, opts *PresignOptions, expires time.Duration) (*UploadPlan, error) {
	expiration := time.Now().Add(expires).UTC().Format("2006-01-02T15:04:05.000Z")

	conditions := []any{
		map[string]string{"bucket": c.bucket},
		map[string]string{"key": remotePath},
	}

	// 可选大小上限：显式设置 MaxBytes 时注入官方 content-length-range 条件
	// （下限 0 表示仅约束上限，不禁止空文件）；put-url 模式无法下发该约束，
	// 该字段仅在 form-token 分支生效（语义见 PresignOptions.MaxBytes 注释）
	if opts.MaxBytes > 0 {
		conditions = append(conditions, []any{"content-length-range", int64(0), opts.MaxBytes})
	}

	fields := map[string]string{
		"key":                   remotePath,
		"success_action_status": "200",
	}

	if opts.ContentType != "" {
		fields["x-oss-content-type"] = opts.ContentType
		// 与表单域成对声明进 policy，确保 V1 签名锁定 Content-Type 防篡改
		conditions = append(conditions, map[string]string{"x-oss-content-type": opts.ContentType})
	}

	// 自定义元数据：表单域与 policy conditions 成对声明，使签名覆盖元数据；
	// OSS V1 对 policy 未涉及的额外表单域不校验（不会直接 403），但会失去签名
	// 保护而被客户端篡改。后缀字符限制与 COS 官方一致（仅减号/数字/小写字母，
	// 大写转小写），非法键在生成计划时直接报错而非静默跳过，避免调用方误以为
	// 元数据已生效
	for key, value := range opts.Metadata {
		metaKey, err := validateMetaSuffix("x-oss-meta-", key)
		if err != nil {
			return nil, &Error{Op: "GetUploadPlan", Err: fmt.Errorf("%w: %v", ErrOptionUnsupported, err)}
		}
		fields[metaKey] = value
		conditions = append(conditions, map[string]string{metaKey: value})
	}

	policyDoc, err := json.Marshal(map[string]any{
		"expiration": expiration,
		"conditions": conditions,
	})
	if err != nil {
		return nil, &Error{Op: "GetUploadPlan", Err: fmt.Errorf("序列化 policy 失败: %w", err)}
	}
	policy := base64.StdEncoding.EncodeToString(policyDoc)

	mac := hmac.New(sha1.New, []byte(c.accessKeySecret))
	mac.Write([]byte(policy))
	fields["policy"] = policy
	fields["OSSAccessKeyId"] = c.accessKeyID
	fields["Signature"] = base64.StdEncoding.EncodeToString(mac.Sum(nil))

	return &UploadPlan{
		Mode:       UploadModeFormToken,
		Method:     http.MethodPost,
		URL:        formUploadURL(c.endpoint, c.bucket),
		FormFields: fields,
		FileField:  "file",
		ExpiresAt:  time.Now().Add(expires),
	}, nil
}

// formUploadURL 由配置的 Endpoint 构造 PostObject 的提交地址。
// PostObject 请求行为 POST /（bucket 域名根路径），不得拼接对象键。
// endpoint 为 OSS 默认地域域名（如 oss-cn-hangzhou.aliyuncs.com）时拼接 bucket 前缀；
// 已是以 bucket+"." 开头的完整 bucket 域名（如 CNAME 解析到 bucket 的自定义域名）
// 直接使用，避免拼出 bucket.bucket.example.com 这类错误地址。
//
// 参数：
//   - endpoint string: OSS 访问域名，允许带协议头与端口
//   - bucket string: 存储桶名称
//
// 返回值：
//   - string: 形如 https://{bucket}.{host} 的上传域名
func formUploadURL(endpoint, bucket string) string {
	scheme := "https"
	host := endpoint

	if i := strings.Index(host, "://"); i >= 0 {
		scheme = host[:i]
		host = host[i+3:]
	}
	if i := strings.Index(host, "/"); i >= 0 {
		host = host[:i]
	}

	// endpoint 已携带 bucket 前缀（完整 bucket 域名 / 已含前缀的 CNAME）时不再重复拼接
	if bucket != "" && strings.HasPrefix(host, bucket+".") {
		return fmt.Sprintf("%s://%s", scheme, host)
	}

	return fmt.Sprintf("%s://%s.%s", scheme, bucket, host)
}

// PresignUpload 生成用于上传指定对象的预签名三元组（URL + 已签名请求头）。
//
// Deprecated: 请使用 GetUploadPlan 获取自描述上传计划，调用方无需再按存储类型
// 解释返回的 map 语义。本方法保留以兼容旧 PresignUploader 路径。
func (c *OSSClient) PresignUpload(ctx context.Context, remotePath string, opts *PresignOptions) (string, map[string]string, error) {
	plan, err := c.GetUploadPlan(ctx, remotePath, opts)
	if err != nil {
		return "", nil, err
	}
	return plan.URL, plan.Headers, nil
}

// PresignGet 生成用于下载指定对象的预签名 URL。
// 底层使用 OSS Go SDK V2 的 GetObject 预签名能力，签名版本为 V4（OSS4-HMAC-SHA256）。
// - remotePath: 对象在存储桶中的路径（Key）。
// - opts: 下载选项，nil 时表示使用默认选项（仅签名 bucket 与 key，默认有效期 10 分钟）。
//
// 返回值：
//   - string: 预签名 URL。
//   - map[string]string: 使用该 URL 发起请求时需要携带的已签名请求头。
//   - error: 生成过程中出现的错误。
//
// 签名契约（与 PresignUpload 相同）：请求必须原样携带返回的 SignedHeaders，
// 被签名的头缺失或值不一致时服务端返回 403 SignatureDoesNotMatch。
//
// 使用示例：
//
//	url, headers, err := client.PresignGet(ctx, "releases/pkg.zip", &PresignDownloadOptions{
//		Expires:                    60 * time.Minute,
//		ResponseContentDisposition: "attachment;filename=pkg.zip",
//	})
func (c *OSSClient) PresignGet(ctx context.Context, remotePath string, opts *PresignDownloadOptions) (string, map[string]string, error) {
	select {
	case <-ctx.Done():
		return "", nil, &Error{Op: "PresignGet", Err: ctx.Err()}
	default:
	}

	expires := defaultPresignExpires
	req := &oss.GetObjectRequest{
		Bucket: &c.bucket,
		Key:    &remotePath,
	}

	if opts != nil {
		if opts.Expires > 0 {
			expires = opts.Expires
		}
		if opts.ResponseContentDisposition != "" {
			req.ResponseContentDisposition = &opts.ResponseContentDisposition
		}
		if opts.ResponseContentType != "" {
			req.ResponseContentType = &opts.ResponseContentType
		}
		if opts.ResponseCacheControl != "" {
			req.ResponseCacheControl = &opts.ResponseCacheControl
		}
	}

	result, err := c.client.Presign(ctx, req, oss.PresignExpires(expires))
	if err != nil {
		return "", nil, &Error{Op: "PresignGet", Err: err}
	}

	headers := result.SignedHeaders
	if headers == nil {
		headers = make(map[string]string)
	}

	return result.URL, headers, nil
}

// HeadObjectMeta 读取指定对象的元信息，不下载对象内容。
// 底层使用 HeadObject，元数据中的自定义字段（如 x-oss-meta-sha256）会去除前缀后放入 Metadata。
// - remotePath: 对象在存储桶中的路径（Key）。
//
// 返回值：
//   - *ObjectMeta: 对象元信息；Metadata 一定非 nil。
//   - error: 对象不存在时返回包装了 ErrObjectNotFound 的错误；其它异常返回请求错误。
//
// 使用示例：
//
//	meta, err := client.HeadObjectMeta(ctx, "releases/pkg.zip")
//	if errors.Is(err, ErrObjectNotFound) { /* 对象不存在 */ }
//	sha256 := meta.Metadata["sha256"]
func (c *OSSClient) HeadObjectMeta(ctx context.Context, remotePath string) (*ObjectMeta, error) {
	select {
	case <-ctx.Done():
		return nil, &Error{Op: "HeadObjectMeta", Err: ctx.Err()}
	default:
	}

	resp, err := c.client.HeadObject(ctx, &oss.HeadObjectRequest{
		Bucket: &c.bucket,
		Key:    &remotePath,
	})
	if err != nil {
		if isObjectNotFound(err) {
			return nil, &Error{Op: "HeadObjectMeta", Err: fmt.Errorf("%w: %s", ErrObjectNotFound, remotePath)}
		}
		return nil, &Error{Op: "HeadObjectMeta", Err: err}
	}

	meta := &ObjectMeta{
		Size:     resp.ContentLength,
		Metadata: resp.Metadata,
	}
	if resp.ContentType != nil {
		meta.ContentType = *resp.ContentType
	}
	if resp.LastModified != nil {
		meta.LastModified = *resp.LastModified
	}
	if resp.ETag != nil {
		meta.ETag = *resp.ETag
	}
	if meta.Metadata == nil {
		meta.Metadata = make(map[string]string)
	}

	return meta, nil
}

// OpenDownload 打开指定对象的下载流，不在内存中缓存完整对象。
// 底层使用 GetObject，返回的 io.ReadCloser 由调用方负责关闭。
// - remotePath: 对象在存储桶中的路径（Key）。
// - opts: 下载选项，nil 时表示下载完整对象；设置 Range 时只读取指定范围。
//
// 返回值：
//   - io.ReadCloser: 流式读取器；读取阶段的错误会在 Read 时返回。
//   - error: 建立下载流失败时返回错误；对象不存在时返回包装了 ErrObjectNotFound 的错误。
//
// 使用示例：
//
//	reader, err := client.OpenDownload(ctx, "releases/pkg.zip", nil)
//	if err != nil { return err }
//	defer reader.Close()
//	_, _ = io.Copy(io.MultiWriter(file, hasher), reader)
func (c *OSSClient) OpenDownload(ctx context.Context, remotePath string, opts *OpenDownloadOptions) (io.ReadCloser, error) {
	select {
	case <-ctx.Done():
		return nil, &Error{Op: "OpenDownload", Err: ctx.Err()}
	default:
	}

	req := &oss.GetObjectRequest{
		Bucket: &c.bucket,
		Key:    &remotePath,
	}
	if opts != nil && opts.Range != "" {
		req.Range = &opts.Range
	}

	resp, err := c.client.GetObject(ctx, req)
	if err != nil {
		if isObjectNotFound(err) {
			return nil, &Error{Op: "OpenDownload", Err: fmt.Errorf("%w: %s", ErrObjectNotFound, remotePath)}
		}
		return nil, &Error{Op: "OpenDownload", Err: err}
	}
	if resp.Body == nil {
		return nil, &Error{Op: "OpenDownload", Err: errors.New("OSS 返回空响应体")}
	}

	return resp.Body, nil
}

// isObjectNotFound 判断错误是否为 OSS 返回的 404（对象不存在）。
// 参数：
//   - err error: HeadObject / GetObject 返回的错误
//
// 返回值：
//   - bool: 对象不存在返回 true；权限不足、网络异常等其它错误返回 false
func isObjectNotFound(err error) bool {
	var svcErr *oss.ServiceError
	return errors.As(err, &svcErr) && svcErr.StatusCode == http.StatusNotFound
}
