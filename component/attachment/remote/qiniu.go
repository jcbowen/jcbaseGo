package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/qiniu/go-sdk/v7/auth"
	"github.com/qiniu/go-sdk/v7/client"
	"github.com/qiniu/go-sdk/v7/storage"

	"github.com/jcbowen/jcbaseGo"
)

// QiniuConfig 定义了七牛云 kodo 的配置参数。
type QiniuConfig jcbaseGo.QiniuStruct

// 七牛云相关常量
const (
	// defaultQiniuUploadHost 七牛云默认上传域名（官方多区域自动就近调度域名）
	defaultQiniuUploadHost = "https://upload.qiniup.com"

	// defaultQiniuDownloadTTL 内部构造私有下载 URL 的默认有效期。
	// URL 在请求发起时校验签名与有效期，流读取阶段不受其影响。
	defaultQiniuDownloadTTL = time.Hour

	// qiniuMetaPrefix 七牛云自定义元数据前缀（表单上传通过 x-qn-meta-xxx 字段携带）
	qiniuMetaPrefix = "x-qn-meta-"

	// qiniuStatusNotFound 七牛云对象不存在的 HTTP 状态码（file does not exist）
	qiniuStatusNotFound = 612

	// qiniuListMaxLimit 七牛云列举接口单次返回文件数的上限。
	// SDK 在客户端强校验 limit ∈ [1, 1000]，不传或超出直接报错且不发请求，
	// 因此未指定分页数量时需默认取该值，超出时需钳制（其它平台由服务端截断）
	qiniuListMaxLimit = 1000
)

// QiniuClient 实现了七牛云 kodo 存储的客户端。
// 注意：QiniuClient 是并发安全的，因为底层七牛云 SDK 客户端本身是并发安全的。
type QiniuClient struct {
	mac            *auth.Credentials
	uploader       *storage.FormUploader
	bm             *storage.BucketManager
	bucket         string
	uploadHost     string
	downloadDomain string
	maxUploadSize  int64
	httpClient     *http.Client
}

// NewQiniuClient 创建一个新的七牛云 kodo 客户端。
// Region 不在此处指定，由 SDK 通过 UC 服务自动探测空间所在区域。
//
// 参数：
//   - config QiniuConfig: 七牛云配置，AccessKey、SecretKey、Bucket 必填；
//     DownloadDomain 在预签名下载与流式下载场景必填
//
// 返回值：
//   - *QiniuClient: 初始化后的七牛云客户端
//   - error: 必填配置缺失时返回错误
//
// 使用示例：
//
//	client, err := NewQiniuClient(QiniuConfig{
//		AccessKey:      "your-ak",
//		SecretKey:      "your-sk",
//		Bucket:         "my-bucket",
//		DownloadDomain: "https://dl.example.com",
//	})
func NewQiniuClient(config QiniuConfig) (*QiniuClient, error) {
	if config.AccessKey == "" || config.SecretKey == "" {
		return nil, &Error{Op: "NewQiniuClient", Err: errors.New("七牛云 AccessKey 与 SecretKey 不能为空")}
	}
	if config.Bucket == "" {
		return nil, &Error{Op: "NewQiniuClient", Err: errors.New("七牛云 Bucket 不能为空")}
	}

	mac := auth.New(config.AccessKey, config.SecretKey)

	// Region 留空：FormUploader 与 BucketManager 会通过 UC 自动探测空间区域
	cfg := storage.NewConfig()
	cfg.UseHTTPS = true

	uploadHost := strings.TrimSpace(config.UploadHost)
	if uploadHost == "" {
		uploadHost = defaultQiniuUploadHost
	}

	downloadDomain := strings.TrimSpace(config.DownloadDomain)
	if downloadDomain != "" && !strings.Contains(downloadDomain, "://") {
		downloadDomain = "https://" + downloadDomain
	}

	return &QiniuClient{
		mac:            mac,
		uploader:       storage.NewFormUploader(cfg),
		bm:             storage.NewBucketManager(mac, cfg),
		bucket:         config.Bucket,
		uploadHost:     strings.TrimRight(uploadHost, "/"),
		downloadDomain: strings.TrimRight(downloadDomain, "/"),
		maxUploadSize:  config.MaxUploadSize,
		httpClient:     &http.Client{},
	}, nil
}

// Capabilities 实现了 CapabilityReporter 接口，返回七牛云客户端的能力矩阵。
// 注意：download / presign-download / stream-download 三项均依赖绑定到空间的
// DownloadDomain，未配置时状态为「支持但暂不可用」，补齐配置后即恢复。
//
// 返回值：
//   - CapabilitySet: 当前实例的能力矩阵
func (c *QiniuClient) Capabilities() CapabilitySet {
	downloadStatus := capSupported()
	if c.downloadDomain == "" {
		downloadStatus = capUnavailable("七牛云下载依赖 DownloadDomain，当前未配置（QiniuStruct.DownloadDomain）")
	}
	return CapabilitySet{
		Upload:          capSupported(),
		Download:        downloadStatus,
		Delete:          capSupported(),
		List:            capSupported(),
		PresignUpload:   capSupported(),
		PresignDownload: downloadStatus,
		ObjectExists:    capSupported(),
		ObjectMeta:      capSupported(),
		StreamDownload:  downloadStatus,
	}
}

// Upload 实现了Client接口的Upload方法。
// 七牛云通过「上传凭证 + 表单上传」完成上传，凭证按 bucket:key 精确授权，有效期 10 分钟。
func (c *QiniuClient) Upload(ctx context.Context, remotePath string, data []byte) error {
	select {
	case <-ctx.Done():
		return &Error{Op: "Upload", Err: ctx.Err()}
	default:
	}

	token := (&storage.PutPolicy{
		Scope:   fmt.Sprintf("%s:%s", c.bucket, remotePath),
		Expires: uint64(defaultPresignExpires.Seconds()),
	}).UploadToken(c.mac)

	var ret storage.PutRet
	err := c.uploader.Put(ctx, &ret, token, remotePath, bytes.NewReader(data), int64(len(data)), nil)
	if err != nil {
		return &Error{Op: "Upload", Err: err}
	}
	return nil
}

// Download 实现了Client接口的Download方法。
// 统一使用私有下载签名 URL 获取内容，兼容私有空间与公有空间。
// 注意：与 COS/OSS 走 SDK 凭证下载不同，七牛云下载必须依赖已绑定到空间的
// DownloadDomain 配置，未配置时本方法返回错误（上传与管理操作不受影响）。
func (c *QiniuClient) Download(ctx context.Context, remotePath string) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, &Error{Op: "Download", Err: ctx.Err()}
	default:
	}

	u, err := c.buildPrivateURL(remotePath, nil, defaultQiniuDownloadTTL)
	if err != nil {
		return nil, &Error{Op: "Download", Err: err}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, &Error{Op: "Download", Err: err}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, &Error{Op: "Download", Err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	if err := checkQiniuDownloadResponse(resp, "Download", remotePath); err != nil {
		return nil, err
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, &Error{Op: "Download", Err: err}
	}
	return data, nil
}

// Delete 实现了Client接口的Delete方法。
func (c *QiniuClient) Delete(ctx context.Context, remotePath string) error {
	select {
	case <-ctx.Done():
		return &Error{Op: "Delete", Err: ctx.Err()}
	default:
	}

	// 底层 SDK 不支持 context，此处仅保证在 ctx 已取消时不发起操作
	if err := c.bm.Delete(c.bucket, remotePath); err != nil {
		return &Error{Op: "Delete", Err: err}
	}
	return nil
}

// List 实现了Client接口的List方法。
// Prefix 为对象键前缀过滤，Marker 为下次列举的起始位置。
// MaxKeys 未指定或超出范围时按七牛云单次列举上限（1000）处理，
// 与其它平台的「服务端截断」语义保持一致。
func (c *QiniuClient) List(ctx context.Context, options ListOptions) (ListResult, error) {
	select {
	case <-ctx.Done():
		return ListResult{}, &Error{Op: "List", Err: ctx.Err()}
	default:
	}

	var opts []storage.ListInputOption
	if options.Prefix != "" {
		opts = append(opts, storage.ListInputOptionsPrefix(options.Prefix))
	}
	if options.Marker != "" {
		opts = append(opts, storage.ListInputOptionsMarker(options.Marker))
	}

	// SDK 强校验 limit ∈ [1, 1000]（bucket_list.go），不传或超出直接报错；
	// 统一接口语义为「未指定则服务端决定单页大小，超出则服务端截断」，
	// 此处用上限值 1000 等价实现该语义
	limit := options.MaxKeys
	if limit <= 0 || limit > qiniuListMaxLimit {
		limit = qiniuListMaxLimit
	}
	opts = append(opts, storage.ListInputOptionsLimit(limit))

	ret, hasNext, err := c.bm.ListFilesWithContext(ctx, c.bucket, opts...)
	if err != nil {
		return ListResult{}, &Error{Op: "List", Err: err}
	}

	// SDK 契约：成功时 ret 恒非 nil（ListFilesWithContext 在请求前即构造 ret），
	// 失败时已提前返回错误，无需判空防御
	var files []FileInfo
	for i := range ret.Items {
		files = append(files, FileInfo{
			Name:    ret.Items[i].Key,
			Size:    ret.Items[i].Fsize,
			ModTime: qiniuPutTimeToTime(ret.Items[i].PutTime),
			IsDir:   false,
		})
	}

	return ListResult{
		Files:       files,
		NextMarker:  ret.Marker,
		IsTruncated: hasNext,
	}, nil
}

// Close 实现了Client接口的Close方法。
func (c *QiniuClient) Close() error {
	// 七牛云客户端不需要显式关闭连接
	return nil
}

// Exists 判断指定对象是否已存在于七牛云空间中。
// 底层使用 Stat 接口，仅获取对象元信息，开销较低。
//
// 参数：
//   - ctx context.Context: 上下文，可用于控制探测超时
//   - remotePath string: 对象在空间中的路径（Key）
//
// 返回值：
//   - bool: 对象存在返回 true；对象不存在返回 false
//   - error: 网络异常或权限不足时返回错误
//
// 使用示例：
//
//	ok, err := client.Exists(ctx, "images/2026/08/xxx.png")
func (c *QiniuClient) Exists(ctx context.Context, remotePath string) (bool, error) {
	select {
	case <-ctx.Done():
		return false, &Error{Op: "Exists", Err: ctx.Err()}
	default:
	}

	_, err := c.bm.Stat(c.bucket, remotePath)
	if err == nil {
		return true, nil
	}

	// 612 表示对象确实不存在，属于正常的判定结果而非错误
	if isQiniuObjectNotFound(err) {
		return false, nil
	}

	return false, &Error{Op: "Exists", Err: err}
}

// GetUploadPlan 生成七牛云的自描述直传计划（form-token 模式）。
//
// 模型差异说明（与 OSS/COS 必读）：七牛云表单上传没有「预签名 PUT URL」的概念，
// 服务端只需生成上传凭证（upToken）。因此计划为 form-token 模式：
// 客户端以 multipart/form-data 将 FormFields 与文件字段 FileField 一并 POST 至 URL：
//
//   - token: 上传凭证（必填），由上传策略生成并按 bucket:key 精确授权
//   - key:   目标对象键
//   - x-qn-meta-xxx: 自定义元数据（Metadata 会自动补齐 x-qn-meta- 前缀）
//
// 显式 Mode 语义：仅实现 form-token（官方直传方式为表单上传与分片上传，无
// PUT 整体直传的推荐路径）；显式传入 UploadModePutURL 视为「保持默认行为」
// 的别名放行（与 PresignOptions.Mode 注释约定一致），传入其他未知模式返回
// 包装 ErrOptionUnsupported 的错误，不做静默降级。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象在空间中的路径（Key）
//   - opts *PresignOptions: 预签名选项，nil 时表示使用默认选项（默认有效期 10 分钟）
//
// 返回值：
//   - *UploadPlan: 自描述上传计划（Mode=form-token），恒为非 nil（出错时为 nil）
//   - error: 生成过程中出现的错误
//
// 说明：
//   - opts.ContentType 无法像 OSS/COS 那样签入请求头，此处转换为上传策略的
//     MimeLimit 限制，服务端会校验文件真实 MimeType，不匹配时返回 403；
//   - 直传体积上限由 QiniuStruct.MaxUploadSize 写入上传策略 FsizeLimit（零表示
//     不限制），超限上传由七牛服务端直接拒绝；
//   - 自定义元数据若未使用 x-qn-meta- 前缀，会自动补齐为 x-qn-meta-{key}；
//     七牛云要求元数据字段值非空，空值会被忽略（与 SDK 行为一致）。
func (c *QiniuClient) GetUploadPlan(ctx context.Context, remotePath string, opts *PresignOptions) (*UploadPlan, error) {
	select {
	case <-ctx.Done():
		return nil, &Error{Op: "GetUploadPlan", Err: ctx.Err()}
	default:
	}

	// 显式 Mode 校验：put-url 视为默认别名放行，未知模式报错（见函数头说明）
	if opts != nil && opts.Mode != "" && opts.Mode != UploadModePutURL && opts.Mode != UploadModeFormToken {
		return nil, &Error{Op: "GetUploadPlan", Err: fmt.Errorf("%w: 七牛云不支持上传模式 %q（仅实现 form-token）", ErrOptionUnsupported, opts.Mode)}
	}

	expires := defaultPresignExpires
	putPolicy := &storage.PutPolicy{
		Scope:   fmt.Sprintf("%s:%s", c.bucket, remotePath),
		Expires: uint64(expires.Seconds()),
		// 直传体积上限（对齐 selfhost MaxUploadSize 语义）：零值表示不限制，
		// 非零时由七牛服务端强校验，超限表单上传直接被拒绝
		FsizeLimit: c.maxUploadSize,
	}

	// 表单字段（非已签名 HTTP 请求头）
	fields := map[string]string{"key": remotePath}

	if opts != nil {
		if opts.Expires > 0 {
			expires = opts.Expires
			putPolicy.Expires = uint64(expires.Seconds())
		}
		if opts.ContentType != "" {
			putPolicy.MimeLimit = opts.ContentType
		}
		// 按次收紧体积上限：调用方 MaxBytes 仅能收紧（取与客户端配置上限的较小值），不能放宽
		if opts.MaxBytes > 0 && (c.maxUploadSize <= 0 || opts.MaxBytes < c.maxUploadSize) {
			putPolicy.FsizeLimit = opts.MaxBytes
		}
		for key, value := range opts.Metadata {
			signKey := qiniuMetaKey(key)
			// 七牛云要求 x-qn-meta- 字段值非空（SDK 同样丢弃空值），空值会导致服务端拒绝表单
			if signKey == "" || value == "" {
				continue
			}
			fields[signKey] = value
		}
	}

	fields["token"] = putPolicy.UploadToken(c.mac)

	return &UploadPlan{
		Mode:       UploadModeFormToken,
		Method:     http.MethodPost,
		URL:        c.uploadHost,
		FormFields: fields,
		FileField:  "file",
		ExpiresAt:  time.Now().Add(expires),
	}, nil
}

// PresignUpload 生成七牛云的上传授权三元组（URL 为上传域名，map 为表单字段）。
//
// Deprecated: 请使用 GetUploadPlan 获取自描述上传计划，调用方无需再按存储类型
// 解释返回的 map 语义。本方法保留以兼容旧 PresignUploader 路径。
func (c *QiniuClient) PresignUpload(ctx context.Context, remotePath string, opts *PresignOptions) (string, map[string]string, error) {
	plan, err := c.GetUploadPlan(ctx, remotePath, opts)
	if err != nil {
		return "", nil, err
	}
	return plan.URL, plan.FormFields, nil
}

// PresignGet 生成用于下载指定对象的预签名 URL（私有空间签名，公有空间同样适用）。
// 底层使用七牛云 SDK 的 MakePrivateURLv2WithQuery，key 会被正确转义并参与签名。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象在空间中的路径（Key）
//   - opts *PresignDownloadOptions: 下载选项，nil 时表示使用默认选项（默认有效期 10 分钟）
//
// 返回值：
//   - string: 预签名下载 URL（e 与 token 查询参数承载签名）
//   - map[string]string: 使用该 URL 发起请求时需携带的请求头，七牛云签名全部在 URL 中，恒返回空 map
//   - error: 下载域名未配置或生成过程中出现错误
//
// 说明：
//   - ResponseContentDisposition 通过 attname 查询参数实现，仅取其中的 filename 值；
//   - ResponseContentType 与 ResponseCacheControl 七牛云普通下载不支持，
//     显式传入时返回包装了 ErrOptionUnsupported 的错误，不做静默降级。
//
// 使用示例：
//
//	url, headers, err := client.PresignGet(ctx, "releases/pkg.zip", &PresignDownloadOptions{
//		Expires:                    60 * time.Minute,
//		ResponseContentDisposition: "attachment;filename=pkg.zip",
//	})
func (c *QiniuClient) PresignGet(ctx context.Context, remotePath string, opts *PresignDownloadOptions) (string, map[string]string, error) {
	select {
	case <-ctx.Done():
		return "", nil, &Error{Op: "PresignGet", Err: ctx.Err()}
	default:
	}

	if c.downloadDomain == "" {
		return "", nil, &Error{Op: "PresignGet", Err: fmt.Errorf("%w: 七牛云下载域名未配置（QiniuStruct.DownloadDomain），无法生成预签名下载 URL", ErrCapabilityUnavailable)}
	}

	expires := defaultPresignExpires
	query := url.Values{}
	if opts != nil {
		// 七牛云普通下载不支持响应头覆盖参数，显式传入时报错而非静默忽略；
		// 调用方可先通过 Capabilities()/文档确认平台差异再决定是否传这些选项
		if opts.ResponseContentType != "" || opts.ResponseCacheControl != "" {
			return "", nil, &Error{Op: "PresignGet", Err: fmt.Errorf("%w: 七牛云下载不支持 ResponseContentType 与 ResponseCacheControl（PresignDownloadOptions）", ErrOptionUnsupported)}
		}
		if opts.Expires > 0 {
			expires = opts.Expires
		}
		if opts.ResponseContentDisposition != "" {
			if filename := extractQiniuAttachmentName(opts.ResponseContentDisposition); filename != "" {
				query.Set("attname", filename)
			}
		}
		// ResponseContentType / ResponseCacheControl 已在上方显式报错（ErrOptionUnsupported）
	}

	u, err := c.buildPrivateURL(remotePath, query, expires)
	if err != nil {
		return "", nil, &Error{Op: "PresignGet", Err: err}
	}

	// 签名全部通过 URL 查询参数（e、token）承载，无额外请求头
	return u, map[string]string{}, nil
}

// HeadObjectMeta 读取指定对象的元信息，不下载对象内容。
// 底层使用 Stat 接口，PutTime（100 纳秒精度）换算为标准时间，自定义元数据去除 x-qn-meta- 前缀。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象在空间中的路径（Key）
//
// 返回值：
//   - *ObjectMeta: 对象元信息；Metadata 一定非 nil
//   - error: 对象不存在时返回包装了 ErrObjectNotFound 的错误；其它异常返回请求错误
//
// 使用示例：
//
//	meta, err := client.HeadObjectMeta(ctx, "releases/pkg.zip")
//	if errors.Is(err, ErrObjectNotFound) { /* 对象不存在 */ }
func (c *QiniuClient) HeadObjectMeta(ctx context.Context, remotePath string) (*ObjectMeta, error) {
	select {
	case <-ctx.Done():
		return nil, &Error{Op: "HeadObjectMeta", Err: ctx.Err()}
	default:
	}

	info, err := c.bm.Stat(c.bucket, remotePath)
	if err != nil {
		if isQiniuObjectNotFound(err) {
			return nil, &Error{Op: "HeadObjectMeta", Err: fmt.Errorf("%w: %s", ErrObjectNotFound, remotePath)}
		}
		return nil, &Error{Op: "HeadObjectMeta", Err: err}
	}

	metadata := make(map[string]string, len(info.MetaData))
	for key, value := range info.MetaData {
		metadata[strings.TrimPrefix(key, qiniuMetaPrefix)] = value
	}

	return &ObjectMeta{
		Size:         info.Fsize,
		ContentType:  info.MimeType,
		LastModified: qiniuPutTimeToTime(info.PutTime),
		ETag:         info.Hash,
		Metadata:     metadata,
	}, nil
}

// OpenDownload 打开指定对象的下载流，不在内存中缓存完整对象。
// 底层通过私有下载签名 URL 发起 HTTP GET，返回的 io.ReadCloser 由调用方负责关闭。
// 注意：依赖已绑定到空间的 DownloadDomain 配置，未配置时返回错误（同 Download）。
//
// 参数：
//   - ctx context.Context: 上下文，可用于控制请求取消
//   - remotePath string: 对象在空间中的路径（Key）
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
func (c *QiniuClient) OpenDownload(ctx context.Context, remotePath string, opts *OpenDownloadOptions) (io.ReadCloser, error) {
	select {
	case <-ctx.Done():
		return nil, &Error{Op: "OpenDownload", Err: ctx.Err()}
	default:
	}

	u, err := c.buildPrivateURL(remotePath, nil, defaultQiniuDownloadTTL)
	if err != nil {
		return nil, &Error{Op: "OpenDownload", Err: err}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, &Error{Op: "OpenDownload", Err: err}
	}
	if opts != nil && opts.Range != "" {
		req.Header.Set("Range", opts.Range)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, &Error{Op: "OpenDownload", Err: err}
	}

	if err := checkQiniuDownloadResponse(resp, "OpenDownload", remotePath); err != nil {
		_ = resp.Body.Close()
		return nil, err
	}

	return resp.Body, nil
}

// buildPrivateURL 构造七牛云私有空间下载 URL（公有空间同样适用）。
//
// 参数：
//   - remotePath string: 对象在空间中的路径（Key）
//   - query url.Values: 附加查询参数（如 attname），会参与签名
//   - ttl time.Duration: 签名有效期
//
// 返回值：
//   - string: 带签名的下载 URL
//   - error: 下载域名未配置时返回包装了 ErrCapabilityUnavailable 的错误
func (c *QiniuClient) buildPrivateURL(remotePath string, query url.Values, ttl time.Duration) (string, error) {
	if c.downloadDomain == "" {
		return "", fmt.Errorf("%w: 七牛云下载域名未配置（QiniuStruct.DownloadDomain）", ErrCapabilityUnavailable)
	}
	deadline := time.Now().Add(ttl).Unix()
	return storage.MakePrivateURLv2WithQuery(c.mac, c.downloadDomain, remotePath, query, deadline), nil
}

// isQiniuObjectNotFound 判断错误是否为七牛云返回的对象不存在（612）。
//
// 参数：
//   - err error: Stat / Delete 等管理接口返回的错误
//
// 返回值：
//   - bool: 对象不存在返回 true；权限不足、网络异常等其它错误返回 false
func isQiniuObjectNotFound(err error) bool {
	if errors.Is(err, storage.ErrNoSuchFile) {
		return true
	}
	var errInfo *client.ErrorInfo
	return errors.As(err, &errInfo) && errInfo.Code == qiniuStatusNotFound
}

// checkQiniuDownloadResponse 校验私有下载 HTTP 响应状态。
//
// 参数：
//   - resp *http.Response: 下载响应
//   - op string: 操作名称（Download / OpenDownload），用于错误定位
//   - remotePath string: 对象路径，用于「对象不存在」错误信息
//
// 返回值：
//   - error: 404/612 时返回包装了 ErrObjectNotFound 的错误；其它非 2xx 状态返回请求错误；成功返回 nil
func checkQiniuDownloadResponse(resp *http.Response, op, remotePath string) error {
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == qiniuStatusNotFound:
		return &Error{Op: op, Err: fmt.Errorf("%w: %s", ErrObjectNotFound, remotePath)}
	case resp.StatusCode >= http.StatusMultipleChoices:
		return &Error{Op: op, Err: fmt.Errorf("七牛云下载请求失败，状态码 %d", resp.StatusCode)}
	}
	return nil
}

// qiniuMetaKey 返回参与七牛云签名的元数据字段名。
// 不以 x-qn-meta- 开头的 key 会自动添加该前缀。
//
// 参数：
//   - key string: 原始字段名
//
// 返回值：
//   - string: 处理后的字段名；空字符串表示输入非法
func qiniuMetaKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(key), qiniuMetaPrefix) {
		return key
	}
	return qiniuMetaPrefix + key
}

// extractQiniuAttachmentName 从 Content-Disposition 值中提取 filename，
// 兼容 filename="pkg.zip" 与 filename*=utf-8”pkg.zip 两种形式。
//
// 参数：
//   - contentDisposition string: Content-Disposition 头的值
//
// 返回值：
//   - string: 文件名；未找到时返回空字符串
func extractQiniuAttachmentName(contentDisposition string) string {
	for _, part := range strings.Split(contentDisposition, ";") {
		part = strings.TrimSpace(part)
		switch {
		case strings.HasPrefix(strings.ToLower(part), "filename*="):
			value := strings.TrimSpace(part[len("filename*="):])
			// 扩展格式形如 utf-8''pkg.zip，取语言集与文件名之间的 '' 之后部分
			if i := strings.Index(value, "''"); i >= 0 {
				value = value[i+2:]
			}
			return strings.Trim(value, `"`)
		case strings.HasPrefix(strings.ToLower(part), "filename="):
			value := strings.TrimSpace(part[len("filename="):])
			return strings.Trim(value, `"`)
		}
	}
	return ""
}

// qiniuPutTimeToTime 将七牛云 PutTime（100 纳秒精度 Unix 时间）换算为标准时间。
//
// 参数：
//   - putTime int64: 七牛云 Stat / List 返回的上传时间
//
// 返回值：
//   - time.Time: 标准时间；putTime 非法时返回零值时间
func qiniuPutTimeToTime(putTime int64) time.Time {
	if putTime <= 0 {
		return time.Time{}
	}
	return time.Unix(putTime/1e7, (putTime%1e7)*100)
}
