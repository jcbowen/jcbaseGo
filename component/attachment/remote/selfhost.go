package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jcbowen/jcbaseGo"
	"github.com/jcbowen/jcbaseGo/component/attachment/sign"
)

// SelfHostConfig 定义自托管附件的配置参数。
type SelfHostConfig jcbaseGo.SelfHostedStruct

// SelfHostClient 基于本地文件系统 + HMAC 签名网关实现统一远程存储接口。
// 与 local 模式的区别：本客户端生成签名 URL，由可嵌入网关（component/attachment/gateway）
// 验签后读写同一目录；应用不应再把 RootDir 静态挂载为免鉴权目录。
// SelfHostClient 是并发安全的（所有操作均为无状态的 os 调用）。
type SelfHostClient struct {
	config SelfHostConfig
	signer *sign.Signer
}

// NewSelfHostClient 创建自托管附件客户端。
//
// 参数：
//   - config SelfHostConfig: RootDir 必须为绝对路径，Secret 非空，BaseURL 非空
//
// 返回值：
//   - *SelfHostClient: 创建成功返回客户端实例
//   - error: 配置非法（相对 RootDir、空密钥、空 BaseURL、过期时间为负）时返回
//
// 使用示例：
//
//	c, err := remote.NewSelfHostClient(remote.SelfHostConfig{
//	    RootDir: "/data/attachments", BaseURL: "https://cdn.example.com/",
//	    Secret: "replace-with-random-32-byte-secret", MaxUploadSize: 10 << 20,
//	})
func NewSelfHostClient(config SelfHostConfig) (*SelfHostClient, error) {
	if !filepath.IsAbs(config.RootDir) {
		return nil, &Error{Op: "NewSelfHostClient", Err: fmt.Errorf("RootDir 必须是绝对路径，当前为 %q", config.RootDir)}
	}
	if config.Secret == "" {
		return nil, &Error{Op: "NewSelfHostClient", Err: errors.New("缺少 Secret 配置")}
	}
	if strings.TrimSpace(config.BaseURL) == "" {
		return nil, &Error{Op: "NewSelfHostClient", Err: errors.New("BaseURL 不能为空")}
	}
	if config.PathPrefix == "" {
		config.PathPrefix = "/attachments/"
	}
	if !strings.HasPrefix(config.PathPrefix, "/") || !strings.HasSuffix(config.PathPrefix, "/") {
		return nil, &Error{Op: "NewSelfHostClient", Err: fmt.Errorf("PathPrefix 必须以 / 开头和结尾，当前为 %q", config.PathPrefix)}
	}
	if !strings.HasSuffix(config.BaseURL, "/") {
		config.BaseURL += "/"
	}
	if config.MaxExpires < 0 || config.MaxUploadSize < 0 {
		return nil, &Error{Op: "NewSelfHostClient", Err: errors.New("MaxExpires 与 MaxUploadSize 不能为负数")}
	}

	maxTTL := config.MaxExpires
	if maxTTL == 0 {
		maxTTL = 24 * time.Hour
	}
	signer, err := sign.New([]byte(config.Secret), sign.WithMaxTTL(maxTTL))
	if err != nil {
		return nil, &Error{Op: "NewSelfHostClient", Err: err}
	}
	return &SelfHostClient{config: config, signer: signer}, nil
}

// Signer 返回客户端持有的签名器，供同一进程内挂载网关时复用，避免两处密钥/TTL 配置漂移。
//
// 返回值：
//   - *sign.Signer: 签名器，与生成 UploadPlan / 下载 URL 使用的是同一个实例
//
// 使用示例：
//
//	handler := gateway.NewHandler(client, client.Signer())
func (c *SelfHostClient) Signer() *sign.Signer {
	return c.signer
}

// safePath 将对象键解析为 RootDir 下的安全绝对路径，拒绝路径穿越。
//
// 参数：
//   - remotePath string: 对象键，使用 POSIX 风格 "/"，不能为空
//
// 返回值：
//   - string: RootDir 下的绝对路径
//   - error: 空键、绝对路径、包含 ".." 段或越界时返回错误
func (c *SelfHostClient) safePath(remotePath string) (string, error) {
	if remotePath == "" {
		return "", errors.New("对象键不能为空")
	}
	if strings.HasPrefix(remotePath, "/") || strings.Contains(remotePath, "\\") {
		return "", fmt.Errorf("非法对象键 %q：不允许绝对路径或反斜杠", remotePath)
	}
	for _, seg := range strings.Split(remotePath, "/") {
		if seg == ".." {
			return "", fmt.Errorf("非法对象键 %q：不允许 .. 路径段", remotePath)
		}
	}
	cleaned := path.Clean(remotePath)
	full := filepath.Join(c.config.RootDir, filepath.FromSlash(cleaned))
	rel, err := filepath.Rel(c.config.RootDir, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("非法对象键 %q：越出根目录", remotePath)
	}
	return full, nil
}

// Upload 将字节数据写入本地文件，自动创建多级父目录。
//
// 参数：
//   - ctx context.Context: 上下文，取消时不发起写操作
//   - remotePath string: 对象键
//   - data []byte: 文件内容
//
// 返回值：
//   - error: 键非法、路径创建或写入失败时返回
func (c *SelfHostClient) Upload(ctx context.Context, remotePath string, data []byte) error {
	return withContextTimeoutVoid(ctx, "Upload", func() error {
		full, err := c.safePath(remotePath)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		return os.WriteFile(full, data, 0o644)
	})
}

// Download 一次性读取本地文件内容。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象键
//
// 返回值：
//   - []byte: 文件内容
//   - error: 对象不存在返回包装了 ErrObjectNotFound 的错误；其它异常返回 IO 错误
func (c *SelfHostClient) Download(ctx context.Context, remotePath string) ([]byte, error) {
	return withContextTimeout(ctx, "Download", func() ([]byte, error) {
		full, err := c.safePath(remotePath)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(full)
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrObjectNotFound, remotePath)
		}
		return data, err
	})
}

// Delete 删除本地文件。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象键
//
// 返回值：
//   - error: 对象不存在返回包装了 ErrObjectNotFound 的错误；其它异常返回 IO 错误
func (c *SelfHostClient) Delete(ctx context.Context, remotePath string) error {
	return withContextTimeoutVoid(ctx, "Delete", func() error {
		full, err := c.safePath(remotePath)
		if err != nil {
			return err
		}
		err = os.Remove(full)
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: %s", ErrObjectNotFound, remotePath)
		}
		return err
	})
}

// List 列出指定目录下的一级条目，按名称排序，支持 Marker 与 MaxKeys 分页。
// Prefix 为相对 RootDir 的目录键（空表示根目录）；MaxKeys 默认 1000，最大 1000。
//
// 参数：
//   - ctx context.Context: 上下文
//   - options ListOptions: Prefix 目录、Marker 起始名称、MaxKeys 每页数量
//
// 返回值：
//   - ListResult: 文件列表与分页信息
//   - error: 目录键非法或读取失败时返回；目录不存在时返回空列表
func (c *SelfHostClient) List(ctx context.Context, options ListOptions) (ListResult, error) {
	result := ListResult{}
	err := withContextTimeoutVoid(ctx, "List", func() error {
		dir := c.config.RootDir
		if options.Prefix != "" {
			safe, err := c.safePath(options.Prefix)
			if err != nil {
				return err
			}
			dir = safe
		}
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}

		files := make([]FileInfo, 0, len(entries))
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			name := entry.Name()
			key := name
			if options.Prefix != "" {
				key = path.Join(options.Prefix, name)
			}
			files = append(files, FileInfo{Name: key, Size: info.Size(), ModTime: info.ModTime(), IsDir: entry.IsDir()})
		}
		sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })

		if options.Marker != "" {
			idx := sort.Search(len(files), func(i int) bool { return files[i].Name > options.Marker })
			files = files[idx:]
		}
		limit := options.MaxKeys
		if limit <= 0 || limit > 1000 {
			limit = 1000
		}
		result.IsTruncated = len(files) > limit
		if result.IsTruncated {
			result.NextMarker = files[limit-1].Name
			files = files[:limit]
		}
		result.Files = files
		return nil
	})
	return result, err
}

// Close 释放资源。本地文件系统无需显式关闭，始终返回 nil。
//
// 返回值：
//   - error: 恒为 nil
func (c *SelfHostClient) Close() error { return nil }

// Capabilities 返回自托管客户端的能力矩阵：全部矩阵能力均由本地文件系统 + 签名网关提供。
// 注意：SeekDownloader 属于逃生舱类能力（本地文件天然可 Seek），经类型断言探测，
// 不在能力矩阵中登记。
//
// 返回值：
//   - CapabilitySet: 全部矩阵能力均为支持且可用
func (c *SelfHostClient) Capabilities() CapabilitySet {
	return CapabilitySet{
		Upload: capSupported(), Download: capSupported(), Delete: capSupported(), List: capSupported(),
		PresignUpload: capSupported(), PresignDownload: capSupported(), ObjectExists: capSupported(),
		ObjectMeta: capSupported(), StreamDownload: capSupported(),
	}
}

// PublicDownloadEnabled 返回是否开启公有下载模式（对应配置 Public）。
// 开启后网关允许 GET/HEAD 免 token 匿名下载；PUT/DELETE 不受影响，仍强制验签。
//
// 返回值：
//   - bool: SelfHostConfig.Public 为 true 时返回 true
func (c *SelfHostClient) PublicDownloadEnabled() bool {
	return c.config.Public
}

// signExpiry 计算签名过期时间，取 opts.Expires（缺省 10 分钟）并与签名器 maxTTL 钳制。
// 复用 signer.ClampExpires 保证 plan.ExpiresAt 与 token 内 exp 完全一致。
//
// 参数：
//   - opts *PresignOptions: 预签名选项，可为 nil
//
// 返回值：
//   - time.Time: 实际过期时间（已钳制）
func (c *SelfHostClient) signExpiry(opts *PresignOptions) time.Time {
	expires := defaultPresignExpires
	if opts != nil && opts.Expires > 0 {
		expires = opts.Expires
	}
	return c.signer.ClampExpires(time.Now().Add(expires))
}

// buildURL 拼接签名 URL：BaseURL + PathPrefix + 对象键 + ?token=...。
//
// 参数：
//   - remotePath string: 对象键
//   - p sign.Payload: 已填充的签名载荷
//
// 返回值：
//   - string: 可直接供客户端请求的 URL
//   - error: 签名或 URL 解析失败时返回
func (c *SelfHostClient) buildURL(remotePath string, p sign.Payload) (string, error) {
	token, err := c.signer.Sign(p)
	if err != nil {
		return "", &Error{Op: "Sign", Err: err}
	}
	u, err := url.Parse(c.config.BaseURL)
	if err != nil {
		return "", &Error{Op: "BuildURL", Err: err}
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + strings.TrimSuffix(c.config.PathPrefix, "/") + "/" + remotePath
	q := u.Query()
	q.Set("token", token)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// GetUploadPlan 生成自描述直传计划（仅 put-url 模式）。
// 返回 Headers 中的 X-Upload-Max-Bytes 供前端在上传前拦截超大文件，
// 同时该上限已签进 token，网关侧会二次强制，防止绕过前端校验。
// 显式设置 opts.MaxBytes 时，生效上限收紧为调用方值与网关配置上限中的较小值，
// X-Upload-Max-Bytes 同步反映生效值（语义见 PresignOptions.MaxBytes 注释）。
// selfhost 的直传协议是自有签名网关（PUT + 已签名 token），没有表单上传协议，
// 显式请求 UploadModeFormToken 或其他未知模式返回包装 ErrOptionUnsupported 的错误，
// 不做静默降级。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象键
//   - opts *PresignOptions: 预签名选项，可为 nil
//
// 返回值：
//   - *UploadPlan: put-url 模式的上传计划，出错时为 nil
//   - error: 键非法、显式 Mode 不受支持或签名失败时返回
func (c *SelfHostClient) GetUploadPlan(ctx context.Context, remotePath string, opts *PresignOptions) (*UploadPlan, error) {
	// 显式 Mode 校验：selfhost 无第三方表单上传协议，form-token 不可实现，
	// 显式请求时按包内语义报错（对齐 qiniu 对不支持选项「不做静默降级」的先例）
	if opts != nil && opts.Mode != "" && opts.Mode != UploadModePutURL {
		if opts.Mode == UploadModeFormToken {
			return nil, &Error{Op: "GetUploadPlan", Err: fmt.Errorf("%w: selfhost 直传仅支持 put-url 模式（自有签名网关无表单上传协议）", ErrOptionUnsupported)}
		}
		return nil, &Error{Op: "GetUploadPlan", Err: fmt.Errorf("%w: selfhost 不支持上传模式 %q", ErrOptionUnsupported, opts.Mode)}
	}

	// 统一规范化：签名 payload、URL path、落盘 safePath 使用同一个键，
	// 避免 a/./b.png 这类键在网关侧被 Clean 后与签名 key 比对失败。
	if remotePath == "" {
		return nil, &Error{Op: "GetUploadPlan", Err: errors.New("对象键不能为空")}
	}
	remotePath = path.Clean(remotePath)
	if _, err := c.safePath(remotePath); err != nil {
		return nil, &Error{Op: "GetUploadPlan", Err: err}
	}
	select {
	case <-ctx.Done():
		return nil, &Error{Op: "GetUploadPlan", Err: ctx.Err()}
	default:
	}

	expiresAt := c.signExpiry(opts)
	// 每次请求的大小上限：调用方 MaxBytes 仅能收紧（取与网关配置上限的较小值，不能放宽），
	// 生效值签进 token 由网关侧二次强制，防止绕过前端校验
	maxBytes := c.config.MaxUploadSize
	if opts != nil && opts.MaxBytes > 0 && (maxBytes <= 0 || opts.MaxBytes < maxBytes) {
		maxBytes = opts.MaxBytes
	}

	u, err := c.buildURL(remotePath, sign.Payload{
		Op: "upload", Key: remotePath, Expires: expiresAt.Unix(), MaxBytes: maxBytes,
	})
	if err != nil {
		return nil, err
	}
	plan := &UploadPlan{
		Mode: UploadModePutURL, Method: "PUT", URL: u,
		Headers:   map[string]string{},
		ExpiresAt: expiresAt,
	}
	if maxBytes > 0 {
		plan.Headers["X-Upload-Max-Bytes"] = strconv.FormatInt(maxBytes, 10)
	}
	return plan, nil
}

// PresignUpload 生成上传 URL（旧三元组接口）。
//
// Deprecated: 请使用 GetUploadPlan，按 plan.Mode 统一执行直传。
func (c *SelfHostClient) PresignUpload(ctx context.Context, remotePath string, opts *PresignOptions) (string, map[string]string, error) {
	plan, err := c.GetUploadPlan(ctx, remotePath, opts)
	if err != nil {
		return "", nil, err
	}
	return plan.URL, plan.Headers, nil
}

// PresignGet 生成预签名下载 URL，下载响应头覆盖项均签进 token。
// 公有下载模式（Public=true）不影响本方法：签名 URL 依然有效，公有只是「免 token 也可访问」，
// 需要响应头覆盖或更强控制时仍应使用签名链接。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象键
//   - opts *PresignDownloadOptions: 下载选项，可为 nil；响应头覆盖项写入签名载荷
//
// 返回值：
//   - string: 预签名下载 URL
//   - map[string]string: 空 map（签名全部在 URL 查询参数中）
//   - error: 键非法或签名失败时返回
func (c *SelfHostClient) PresignGet(ctx context.Context, remotePath string, opts *PresignDownloadOptions) (string, map[string]string, error) {
	if remotePath == "" {
		return "", nil, &Error{Op: "PresignGet", Err: errors.New("对象键不能为空")}
	}
	remotePath = path.Clean(remotePath)
	if _, err := c.safePath(remotePath); err != nil {
		return "", nil, &Error{Op: "PresignGet", Err: err}
	}
	select {
	case <-ctx.Done():
		return "", nil, &Error{Op: "PresignGet", Err: ctx.Err()}
	default:
	}

	expires := defaultPresignExpires
	p := sign.Payload{Op: "download", Key: remotePath}
	if opts != nil {
		if opts.Expires > 0 {
			expires = opts.Expires
		}
		p.Disposition = opts.ResponseContentDisposition
		p.ContentType = opts.ResponseContentType
		p.CacheControl = opts.ResponseCacheControl
	}
	p.Expires = time.Now().Add(expires).Unix()
	u, err := c.buildURL(remotePath, p)
	if err != nil {
		return "", nil, err
	}
	return u, map[string]string{}, nil
}

// Exists 判断对象是否存在。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象键
//
// 返回值：
//   - bool: 存在返回 true，不存在返回 false
//   - error: 键非法或 stat 异常时返回
func (c *SelfHostClient) Exists(ctx context.Context, remotePath string) (bool, error) {
	exists := false
	err := withContextTimeoutVoid(ctx, "Exists", func() error {
		full, err := c.safePath(remotePath)
		if err != nil {
			return err
		}
		_, err = os.Stat(full)
		switch {
		case errors.Is(err, os.ErrNotExist):
			return nil
		case err != nil:
			return err
		default:
			exists = true
			return nil
		}
	})
	return exists, err
}

// HeadObjectMeta 读取对象元信息（大小、类型、修改时间），不读取内容。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象键
//
// 返回值：
//   - *ObjectMeta: 元信息，出错时为 nil
//   - error: 对象不存在返回包装了 ErrObjectNotFound 的错误
func (c *SelfHostClient) HeadObjectMeta(ctx context.Context, remotePath string) (*ObjectMeta, error) {
	return withContextTimeout(ctx, "HeadObjectMeta", func() (*ObjectMeta, error) {
		full, err := c.safePath(remotePath)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(full)
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrObjectNotFound, remotePath)
		}
		if err != nil {
			return nil, err
		}
		return &ObjectMeta{
			Size: info.Size(), ContentType: mime.TypeByExtension(filepath.Ext(full)),
			LastModified: info.ModTime(), Metadata: map[string]string{},
		}, nil
	})
}

// OpenDownload 打开对象下载流，支持 bytes=start-end 形式的 Range。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象键
//   - opts *OpenDownloadOptions: Range 选项，可为 nil
//
// 返回值：
//   - io.ReadCloser: 调用方负责关闭
//   - error: 对象不存在返回包装了 ErrObjectNotFound 的错误；Range 语法错误返回 ErrOptionUnsupported
func (c *SelfHostClient) OpenDownload(ctx context.Context, remotePath string, opts *OpenDownloadOptions) (io.ReadCloser, error) {
	full, err := c.safePath(remotePath)
	if err != nil {
		return nil, &Error{Op: "OpenDownload", Err: err}
	}
	select {
	case <-ctx.Done():
		return nil, &Error{Op: "OpenDownload", Err: ctx.Err()}
	default:
	}

	file, err := os.Open(full)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrObjectNotFound, remotePath)
	}
	if err != nil {
		return nil, &Error{Op: "OpenDownload", Err: err}
	}
	if opts == nil || opts.Range == "" {
		return file, nil
	}

	start, end, err := ParseByteRange(opts.Range)
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("%w: invalid Range %q: %v", ErrOptionUnsupported, opts.Range, err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, &Error{Op: "OpenDownload", Err: err}
	}
	if start >= info.Size() || info.Size() == 0 {
		_ = file.Close()
		return nil, fmt.Errorf("%w: Range %q out of bounds", ErrOptionUnsupported, opts.Range)
	}
	if end < start || end >= info.Size() {
		end = info.Size() - 1
	}
	return &sectionReadCloser{Reader: io.NewSectionReader(file, start, end-start+1), Closer: file}, nil
}

// OpenSeekDownload 打开对象的可 Seek 下载流，供网关 http.ServeContent 使用。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象键
//
// 返回值：
//   - io.ReadSeekCloser: 定位在起始位置的文件流，调用方负责关闭
//   - error: 对象不存在返回包装了 ErrObjectNotFound 的错误；其它异常返回错误
func (c *SelfHostClient) OpenSeekDownload(ctx context.Context, remotePath string) (io.ReadSeekCloser, error) {
	full, err := c.safePath(remotePath)
	if err != nil {
		return nil, &Error{Op: "OpenSeekDownload", Err: err}
	}
	select {
	case <-ctx.Done():
		return nil, &Error{Op: "OpenSeekDownload", Err: ctx.Err()}
	default:
	}

	file, err := os.Open(full)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrObjectNotFound, remotePath)
	}
	if err != nil {
		return nil, &Error{Op: "OpenSeekDownload", Err: err}
	}
	return file, nil
}

// sectionReadCloser 将 SectionReader 与文件句柄组合成 io.ReadCloser。
type sectionReadCloser struct {
	io.Reader
	io.Closer
}

// ParseByteRange 解析 bytes=start-end 形式的单段 Range 头，是 remote 包内
// 各实现与 gateway 降级路径共用的统一解析器。
//   - 支持开区间 bytes=start-（end 返回 -1，表示「到文件末尾」）；
//   - 不支持 suffix range（bytes=-500）与多段 Range，返回错误；
//   - 不支持倒序区间（bytes=100-50，end < start），返回错误。
//     调用方收到错误时应忽略 Range 按 200 全量处理（RFC 7233 对无法识别的
//     Range 单位/语法要求忽略；§2.1 明确 last-byte-pos < first-byte-pos 属语法无效）。
//
// 参数：
//   - value string: Range 头值，如 "bytes=0-1023"、"bytes=100-"
//
// 返回值：
//   - int64: 起始偏移（含）
//   - int64: 结束偏移（含），-1 表示未指定（开区间）
//   - error: 格式非法时返回错误
func ParseByteRange(value string) (int64, int64, error) {
	if !strings.HasPrefix(value, "bytes=") {
		return 0, 0, errors.New("missing bytes= prefix")
	}
	parts := strings.SplitN(strings.TrimPrefix(value, "bytes="), "-", 2)
	if len(parts) != 2 || parts[0] == "" {
		return 0, 0, errors.New("expected bytes=start-end")
	}
	start, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || start < 0 {
		return 0, 0, errors.New("invalid start")
	}
	if parts[1] == "" {
		return start, -1, nil
	}
	end, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || end < 0 {
		return 0, 0, errors.New("invalid end")
	}
	// 倒序区间（end < start）属语法无效，必须拒绝：否则网关降级路径会产出
	// 非法 Content-Range 与负数 Content-Length（RFC 7233 §2.1）
	if end < start {
		return 0, 0, errors.New("end less than start")
	}
	return start, end, nil
}
