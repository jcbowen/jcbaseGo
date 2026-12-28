// Package remote 提供多种远程存储方式的统一接口。
package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// 存储类型常量定义
const (
	TypeFTP      = "ftp"      // FTP存储类型
	TypeSFTP     = "sftp"     // SFTP存储类型
	TypeCOS      = "cos"      // 腾讯云COS存储类型
	TypeOSS      = "oss"      // 阿里云OSS存储类型
	TypeQiniu    = "qiniu"    // 七牛云kodo存储类型
	TypeSelfHost = "selfhost" // 自托管文件（本地目录 + 签名网关）存储类型
)

// Error 定义了统一的错误类型
type Error struct {
	Op  string // 操作名称，如"Upload"
	Err error  // 实际的错误
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s operation failed: %v", e.Op, e.Err)
}

func (e *Error) Unwrap() error {
	return e.Err
}

// 错误语义三件套：区分「平台不支持」「配置不完整暂不可用」「显式选项不支持」三种情况，
// 调用方通过 errors.Is 细分处理，替代原先用一个哨兵错误表达所有能力缺失的做法。
var (
	// ErrCapabilityUnsupported 表示当前存储类型在协议层面不支持该能力
	// （如 FTP/SFTP 不支持预签名），换存储类型或绕过统一接口才能解决。
	ErrCapabilityUnsupported = errors.New("capability not supported by this storage type")

	// ErrCapabilityUnavailable 表示平台支持该能力，但当前实例配置不完整导致暂不可用
	// （如七牛云未配置 DownloadDomain）。补齐配置后即可恢复。
	ErrCapabilityUnavailable = errors.New("capability unavailable due to incomplete configuration")

	// ErrOptionUnsupported 表示存储类型支持该操作，但不支持调用方显式传入的某个选项
	// （如七牛云下载不支持 ResponseContentType）。此时操作不会静默降级，而是直接报错。
	ErrOptionUnsupported = errors.New("option not supported by this storage type")
)

// ErrPresignNotSupported 表示当前存储类型不支持预签名上传。
//
// Deprecated: 新代码请使用 ErrCapabilityUnsupported（能力缺失）与
// ErrCapabilityUnavailable（配置不完整）细分表达。本哨兵仅为兼容旧
// Attachment.GetPresignURL 三元组路径而保留。
var ErrPresignNotSupported = errors.New("current storage type does not support presigned upload")

// ErrObjectNotFound 表示远程对象不存在。
// 上层可通过 errors.Is(err, ErrObjectNotFound) 区分「对象不存在」与「请求失败」，
// 避免把权限不足、网络异常等错误误判为对象缺失。
var ErrObjectNotFound = errors.New("remote object not found")

// defaultPresignExpires 预签名 URL 的默认有效期。
// PresignOptions.Expires 为零时，各存储类型统一使用该默认值。
const defaultPresignExpires = 10 * time.Minute

// PresignOptions 定义了生成预签名 URL 的可选参数。
// 不同存储类型对字段的支持程度可能不同，不支持的字段会被忽略。
type PresignOptions struct {
	Expires     time.Duration     // 预签名 URL 的有效期，为零时使用存储类型的默认有效期
	ContentType string            // 上传文件的 Content-Type，为空时不参与签名（见 PresignUpload 的签名契约说明）
	Metadata    map[string]string // 自定义元数据，为空时不参与签名

	// Mode 期望的直传协议模式（可选）。
	// 空值或 UploadModePutURL 时保持各存储类型的既有默认行为（OSS/COS/selfhost 为
	// put-url，七牛为 form-token），保证旧调用方零改动；
	// 显式指定 UploadModeFormToken 时，OSS/COS 走 PostObject 表单签名分支（七牛为其
	// 唯一实现）；显式指定 UploadModePutURL 时 OSS/COS/selfhost 走 put-url、七牛视作
	// 「保持默认行为」的别名放行；
	// 显式传入存储类型不支持的模式返回包装 ErrOptionUnsupported 的错误，不做静默降级。
	Mode UploadMode

	// MaxBytes 单次上传文件大小上限（字节，可选约束）。
	// 零值或负数不限制，保持既有默认行为（沿用各存储客户端已配置的体积上限）；
	// 正数时按存储类型下发（均与客户端已有配置上限并存，服务端按更严者拒绝）：
	//   - OSS/COS（form-token）：policy conditions 注入官方 content-length-range 条件；
	//     put-url 模式无法通过预签名约束请求体大小，该字段被忽略（需强约束时改用 form-token）；
	//   - 七牛（form-token）：PutPolicy.FsizeLimit 收紧为与客户端配置上限中的较小值；
	//   - selfhost（put-url）：签进 token 的 MaxBytes 收紧为与网关配置中的较小值，
	//     X-Upload-Max-Bytes 响应头同步反映生效上限，网关侧二次强制。
	MaxBytes int64
}

// withContextTimeout 包装一个操作，使其能够响应上下文的取消信号。
// 注意：该函数同步执行 fn，仅在操作前后检查 ctx 状态。由于底层 FTP/SFTP SDK 不支持
// context，无法中断正在进行的 IO 操作，但可保证在 ctx 已取消时不发起新操作，并在操作
// 完成后及时发现取消状态。此实现消除了早期 goroutine 方案带来的并发安全隐患。
func withContextTimeout[T any](ctx context.Context, op string, fn func() (T, error)) (T, error) {
	select {
	case <-ctx.Done():
		var zero T
		return zero, &Error{Op: op, Err: ctx.Err()}
	default:
	}

	result, err := fn()
	if err != nil {
		var zero T
		return zero, &Error{Op: op, Err: err}
	}

	select {
	case <-ctx.Done():
		var zero T
		return zero, &Error{Op: op, Err: ctx.Err()}
	default:
		return result, nil
	}
}

// withContextTimeoutVoid 包装一个无返回值的操作，使其能够响应上下文的取消信号。
// 实现逻辑与 withContextTimeout 一致，均为同步执行并在操作前后检查 ctx 状态。
func withContextTimeoutVoid(ctx context.Context, op string, fn func() error) error {
	select {
	case <-ctx.Done():
		return &Error{Op: op, Err: ctx.Err()}
	default:
	}

	if err := fn(); err != nil {
		return &Error{Op: op, Err: err}
	}

	select {
	case <-ctx.Done():
		return &Error{Op: op, Err: ctx.Err()}
	default:
		return nil
	}
}

// normalizeAddress 校验并规范化 FTP/SFTP 服务器地址。
// - 去除可能存在的 scheme（如 ftp:// / sftp://）
// - 若未指定端口，则追加 defaultPort
// 返回值：
//   - 规范化后的 host:port 地址
//   - 地址非法时返回错误
func normalizeAddress(address, defaultPort string) (string, error) {
	address = strings.TrimSpace(address)
	if address == "" {
		return "", errors.New("服务器地址不能为空")
	}

	// 去除 scheme
	if strings.Contains(address, "://") {
		u, err := url.Parse(address)
		if err != nil {
			return "", fmt.Errorf("服务器地址格式错误: %w", err)
		}
		address = u.Host
	}

	if address == "" {
		return "", errors.New("服务器地址不能为空")
	}

	// 未指定端口时追加默认端口
	if !strings.Contains(address, ":") {
		address = net.JoinHostPort(address, defaultPort)
	}

	return address, nil
}

// ListOptions 定义了分页和过滤选项
// 注意：不同存储类型对 Prefix 的语义不同：
//   - COS/OSS：对象键前缀过滤
//   - FTP/SFTP：待列出内容的目录路径
type ListOptions struct {
	Prefix  string // 文件名前缀过滤或目录路径，可选
	Marker  string // 分页标记，可选
	MaxKeys int    // 每次返回的最大文件数量，可选
}

// FileInfo 定义了文件的元数据信息
type FileInfo struct {
	Name    string    // 文件名
	Size    int64     // 文件大小（字节）
	ModTime time.Time // 修改时间
	IsDir   bool      // 是否为目录
}

// ListResult 定义了List方法的返回结果
type ListResult struct {
	Files       []FileInfo // 文件信息列表
	NextMarker  string     // 下一个分页标记
	IsTruncated bool       // 是否还有更多数据
}

// Client 定义了远程存储的统一接口。
// 注意：所有方法都应是并发安全的。
type Client interface {
	Upload(ctx context.Context, remotePath string, data []byte) error
	Download(ctx context.Context, remotePath string) ([]byte, error)
	Delete(ctx context.Context, remotePath string) error
	List(ctx context.Context, options ListOptions) (ListResult, error)
	Close() error
}

// PresignUploader 定义了支持预签名上传的存储类型需要实现的接口。
// 注意：该接口是可选的，FTP/SFTP 等不支持预签名 URL 的存储类型无需实现。
//
// Deprecated: 返回的三元组无法自描述上传协议（OSS/COS 是 PUT+请求头，
// 七牛是 POST+表单字段），调用方需按存储类型分别解释。新代码请使用
// UploadPlanner.GetUploadPlan，按返回的 UploadPlan.Mode 统一执行直传。
type PresignUploader interface {
	// PresignUpload 生成用于上传指定对象的预签名 URL。
	// - remotePath: 对象在存储桶中的路径（Key）。
	// - opts: 预签名选项，nil 时表示使用默认选项。
	// 返回值：
	//   - string: 预签名 URL。
	//   - map[string]string: 需要在上传请求中携带的已签名请求头。
	//   - error: 生成过程中出现的错误。
	PresignUpload(ctx context.Context, remotePath string, opts *PresignOptions) (string, map[string]string, error)
}

// UploadMode 标识客户端直传的上传协议模式。
type UploadMode string

// 上传协议模式常量。
const (
	// UploadModePutURL 预签名 PUT 模式：客户端按 plan.Method（PUT）携带
	// plan.Headers 将文件体直接请求到 plan.URL（OSS/COS/selfhost）。
	UploadModePutURL UploadMode = "put-url"

	// UploadModeFormToken 表单凭证模式：客户端以 multipart/form-data 将
	// plan.FormFields 与文件字段 plan.FileField 一并 POST 到 plan.URL
	// （OSS/COS 为 PostObject 表单签名，七牛云为上传凭证表单）。
	UploadModeFormToken UploadMode = "form-token"
)

// UploadPlan 自描述的客户端直传上传计划。
// 调用方只需按 Mode 分流执行，无需感知具体存储类型：
//
//	switch plan.Mode {
//	case remote.UploadModePutURL:
//		// PUT plan.URL，原样携带 plan.Headers，body 为文件内容
//	case remote.UploadModeFormToken:
//		// multipart POST plan.URL，逐个写入 plan.FormFields，文件字段为 plan.FileField
//	}
type UploadPlan struct {
	Mode       UploadMode        // 上传协议模式
	Method     string            // HTTP 方法：put-url 模式为 PUT，form-token 模式为 POST
	URL        string            // 上传目标 URL
	Headers    map[string]string // put-url 模式需原样携带的已签名请求头；form-token 模式为空
	FormFields map[string]string // form-token 模式需随表单携带的字段（七牛为 token/key/x-qn-meta-*，OSS 为 key/policy/OSSAccessKeyId/Signature，COS 为 key/policy/q-sign-* 系列）；put-url 模式为空
	FileField  string            // form-token 模式的文件字段名（恒为 file）；put-url 模式为空
	ExpiresAt  time.Time         // 签名/凭证到期时间，调用方应在到期前完成上传
}

// UploadPlanner 定义了支持自描述直传计划的存储类型需要实现的接口。
// 是 PresignUploader 的升级替代：返回值自带协议模式，调用方无需按
// 存储类型分别解释返回的 map 语义。
type UploadPlanner interface {
	// GetUploadPlan 生成指定对象的自描述直传计划。
	// - remotePath: 对象在存储桶中的路径（Key）。
	// - opts: 预签名选项，nil 时表示使用默认选项。
	// 返回值：
	//   - *UploadPlan: 上传计划，恒为非 nil（出错时返回 nil）。
	//   - error: 生成过程中出现的错误。
	GetUploadPlan(ctx context.Context, remotePath string, opts *PresignOptions) (*UploadPlan, error)
}

// ObjectExister 定义了支持对象存在性探测的存储类型需要实现的接口。
// 注意：该接口是可选的，FTP/SFTP 等不支持低成本探测的存储类型无需实现；
// 未实现时上层会按「对象存在」处理，以保持原有秒传行为不被改变。
//
// 该接口与 PresignUploader 成对出现：预签名上传存在「客户端拿到URL却未真正上传」的情况，
// 秒传命中时必须探测对象是否真实存在。服务端直传的存储类型（FTP/SFTP）不存在这个问题。
// 目前 OSS 与 COS 均已实现 PresignUploader，因此两者也一并实现了本接口；
// 若后续为其他存储类型补充 PresignUploader，请同步实现本接口。
type ObjectExister interface {
	// Exists 判断指定对象是否已存在于存储中。
	// - remotePath: 对象在存储中的相对路径（Key）。
	// 返回值：
	//   - bool: 对象存在返回 true，不存在返回 false。
	//   - error: 探测过程中出现异常时返回错误。
	Exists(ctx context.Context, remotePath string) (bool, error)
}

// PresignDownloadOptions 定义了生成预签名下载 URL 的可选参数。
// 不同存储类型对字段的支持程度可能不同，不支持的字段会被忽略。
type PresignDownloadOptions struct {
	Expires                    time.Duration // 预签名 URL 的有效期，为零时使用存储类型的默认有效期
	ResponseContentDisposition string        // 覆盖响应头 Content-Disposition，例如 attachment;filename=xxx.zip
	ResponseContentType        string        // 覆盖响应头 Content-Type
	ResponseCacheControl       string        // 覆盖响应头 Cache-Control
}

// ObjectMeta 定义了对象元信息。
// Metadata 为自定义元数据（已去除 x-oss-meta- 等存储类型前缀），例如 sha256 对应 x-oss-meta-sha256。
type ObjectMeta struct {
	Size         int64             // 对象大小（字节）
	ContentType  string            // 对象 Content-Type
	LastModified time.Time         // 最后修改时间
	ETag         string            // 对象 ETag
	Metadata     map[string]string // 自定义元数据
}

// OpenDownloadOptions 定义了流式下载的可选参数。
type OpenDownloadOptions struct {
	Range string // HTTP Range 请求头，例如 bytes=0-1023；为空表示下载完整对象
}

// PresignDownloader 定义了支持预签名下载的存储类型需要实现的接口。
// 注意：该接口是可选的，FTP/SFTP 等不支持预签名 URL 的存储类型无需实现。
type PresignDownloader interface {
	// PresignGet 生成用于下载指定对象的预签名 URL。
	// - remotePath: 对象在存储桶中的路径（Key）。
	// - opts: 下载选项，nil 时表示使用默认选项。
	// 返回值：
	//   - string: 预签名 URL。
	//   - map[string]string: 使用该 URL 发起请求时需要携带的已签名请求头。
	//   - error: 生成过程中出现的错误。
	PresignGet(ctx context.Context, remotePath string, opts *PresignDownloadOptions) (string, map[string]string, error)
}

// ObjectMetaReader 定义了支持读取对象元信息的存储类型需要实现的接口。
type ObjectMetaReader interface {
	// HeadObjectMeta 读取指定对象的元信息，不下载对象内容。
	// - remotePath: 对象在存储桶中的路径（Key）。
	// 返回值：
	//   - *ObjectMeta: 对象元信息。
	//   - error: 对象不存在时返回包装了 ErrObjectNotFound 的错误；其它异常返回请求错误。
	HeadObjectMeta(ctx context.Context, remotePath string) (*ObjectMeta, error)
}

// StreamDownloader 定义了支持流式下载的存储类型需要实现的接口。
// 与 Client.Download 一次性读入内存不同，本接口返回流式读取器，适合大文件边读边算。
type StreamDownloader interface {
	// OpenDownload 打开指定对象的下载流。
	// - remotePath: 对象在存储桶中的路径（Key）。
	// - opts: 下载选项，nil 时表示下载完整对象。
	// 返回值：
	//   - io.ReadCloser: 调用方负责关闭；读取过程中的错误会在 Read 时返回。
	//   - error: 建立下载流失败时返回错误；对象不存在时返回包装了 ErrObjectNotFound 的错误。
	OpenDownload(ctx context.Context, remotePath string, opts *OpenDownloadOptions) (io.ReadCloser, error)
}

// SeekDownloader 定义了支持可随机定位下载流的存储类型需要实现的接口。
// 是 StreamDownloader 的增强补充：返回 io.ReadSeekCloser，可直接交给 http.ServeContent，
// 由标准库完整处理 Range / 206 / If-Modified-Since / Content-Length，避免各平台手写 HTTP 协议细节。
// 注意：本接口属于「逃生舱」类平台特有能力，仅本地文件类存储（selfhost）天然满足，
// 经类型断言探测（client.(SeekDownloader)），不参与 CapabilitySet 能力矩阵与 RequireCapabilities 校验；
// 网关对不可 Seek 的平台自动降级到 StreamDownloader / Client.Download 路径。
type SeekDownloader interface {
	// OpenSeekDownload 打开指定对象的可 Seek 下载流，定位在对象起始位置。
	// - remotePath: 对象在存储中的相对路径（Key）。
	// 返回值：
	//   - io.ReadSeekCloser: 调用方负责关闭；返回的流 Seek(0, io.SeekStart) 位于对象首字节。
	//   - error: 对象不存在时返回包装了 ErrObjectNotFound 的错误。
	OpenSeekDownload(ctx context.Context, remotePath string) (io.ReadSeekCloser, error)
}

// PublicDownloadReporter 定义了支持公有下载（免签名读取）的存储类型需要实现的接口。
// 属于部署配置语义：开启后网关允许 GET/HEAD 匿名下载（无 token），
// PUT/DELETE 等写操作仍强制验签；调用方通过类型断言探测，不参与 CapabilitySet 能力矩阵。
type PublicDownloadReporter interface {
	// PublicDownloadEnabled 返回当前实例是否开启公有下载模式。
	PublicDownloadEnabled() bool
}

// NewClient 创建一个新的远程存储客户端。
// - storageType 远程附件类型
// - config 远程附件连接配置
// - hostKeyCallback 主机密钥回调，选填，仅sftp有效
func NewClient(storageType string, config interface{}, args ...ssh.HostKeyCallback) (Client, error) {
	// 仅sftp需要
	var hostKeyCallback ssh.HostKeyCallback
	if storageType == TypeSFTP && len(args) > 0 {
		hostKeyCallback = args[0]
	}

	switch storageType {
	case TypeFTP:
		ftpConfig, ok := config.(FTPConfig)
		if !ok {
			return nil, errors.New("invalid config for FTP")
		}
		c, err := NewFTPClient(ftpConfig)
		if err != nil {
			return nil, err
		}
		return c, nil
	case TypeSFTP:
		sftpConfig, ok := config.(SFTPConfig)
		if !ok {
			return nil, errors.New("invalid config for SFTP")
		}
		c, err := NewSFTPClient(sftpConfig, hostKeyCallback)
		if err != nil {
			return nil, err
		}
		return c, nil
	case TypeCOS:
		cosConfig, ok := config.(COSConfig)
		if !ok {
			return nil, errors.New("invalid config for COS")
		}
		c, err := NewCOSClient(cosConfig)
		if err != nil {
			return nil, err
		}
		return c, nil
	case TypeOSS:
		ossConfig, ok := config.(OSSConfig)
		if !ok {
			return nil, errors.New("invalid config for OSS")
		}
		c, err := NewOSSClient(ossConfig)
		if err != nil {
			return nil, err
		}
		return c, nil
	case TypeQiniu:
		qiniuConfig, ok := config.(QiniuConfig)
		if !ok {
			return nil, errors.New("invalid config for Qiniu")
		}
		c, err := NewQiniuClient(qiniuConfig)
		if err != nil {
			return nil, err
		}
		return c, nil
	case TypeSelfHost:
		selfHostConfig, ok := config.(SelfHostConfig)
		if !ok {
			return nil, errors.New("invalid config for SelfHost")
		}
		c, err := NewSelfHostClient(selfHostConfig)
		if err != nil {
			return nil, err
		}
		return c, nil
	default:
		return nil, errors.New("unsupported storage type")
	}
}
