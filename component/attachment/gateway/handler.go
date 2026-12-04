// Package gateway 提供可嵌入的自托管附件签名网关。
//
// 本包只提供标准库 http.Handler，不监听端口、不绑定 Web 框架、不读取应用配置。
// 应用负责将其挂载到自己的路由（可叠加鉴权中间件），并复用生成签名 URL 的同一个
// sign.Signer，确保签发与验签的密钥、TTL 完全一致。
//
// 安全边界：验签覆盖 op/key/exp/maxBytes；过期前 URL 可重复使用（无状态 HMAC
// 无法防重放）。上传体积在 Handler 侧用 http.MaxBytesReader 强制，与签发侧
// UploadPlan.Headers 的前置提示形成双重约束。
package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/jcbowen/jcbaseGo/component/attachment/remote"
	"github.com/jcbowen/jcbaseGo/component/attachment/sign"
)

// defaultMaxRequestBodyBytes 网关请求体硬上限（100MB）。
// 签名 payload.MaxBytes 为 0（业务侧不限制）时仍按此值设防，避免持有效签名的请求把任意大 body 读进内存。
const defaultMaxRequestBodyBytes int64 = 100 << 20

// Handler 是基于标准库 http.Handler 的签名网关处理器。
type Handler struct {
	client              remote.Client
	signer              *sign.Signer
	pathPrefix          string
	maxRequestBodyBytes int64
}

// Option 是 NewHandler 的可选配置函数。
type Option func(*Handler)

// WithMaxRequestBodyBytes 设置网关请求体硬上限，与签名 payload.MaxBytes 取较小值生效。
// 传入非正数表示恢复默认值 100MB；这是网关层的连接保护，不等同于业务侧的 MaxUploadSize。
//
// 参数：
//   - limit int64: 请求体最大字节数
//
// 返回值：
//   - Option: 可传给 NewHandler 的配置函数
//
// 使用示例：
//
//	h, _ := gateway.NewHandler(client, signer, gateway.WithMaxRequestBodyBytes(10<<20))
func WithMaxRequestBodyBytes(limit int64) Option {
	return func(h *Handler) { h.maxRequestBodyBytes = limit }
}

// WithPathPrefix 设置网关挂载路径前缀，必须与签发端 SelfHostConfig.PathPrefix 一致。
//
// 参数：
//   - prefix string: 以 / 开头和结尾的路径，如 "/attachments/"
//
// 返回值：
//   - Option: 可传给 NewHandler 的配置函数
//
// 使用示例：
//
//	h := gateway.NewHandler(client, signer, gateway.WithPathPrefix("/files/"))
func WithPathPrefix(prefix string) Option {
	return func(h *Handler) { h.pathPrefix = prefix }
}

// NewHandler 创建一个可嵌入的签名网关处理器。
//
// 参数：
//   - client remote.Client: 实际读写文件的远程客户端（通常为 *remote.SelfHostClient）
//   - signer *sign.Signer: 与签发端共用的签名器；nil 时返回错误
//   - opts ...Option: 可选配置，如 WithPathPrefix
//
// 返回值：
//   - http.Handler: 可直接挂载的处理器
//   - error: client/signer 为 nil 或路径前缀非法时返回
//
// 使用示例：
//
//	client, _ := remote.NewSelfHostClient(config)
//	h, err := gateway.NewHandler(client, client.Signer())
//	http.Handle("/attachments/", h)
func NewHandler(client remote.Client, signer *sign.Signer, opts ...Option) (http.Handler, error) {
	if client == nil || signer == nil {
		return nil, errors.New("gateway: client and signer are required")
	}
	h := &Handler{
		client: client, signer: signer, pathPrefix: "/attachments/",
		maxRequestBodyBytes: defaultMaxRequestBodyBytes,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	if h.maxRequestBodyBytes <= 0 {
		h.maxRequestBodyBytes = defaultMaxRequestBodyBytes
	}
	if !strings.HasPrefix(h.pathPrefix, "/") || !strings.HasSuffix(h.pathPrefix, "/") {
		return nil, fmt.Errorf("gateway: invalid path prefix %q", h.pathPrefix)
	}
	return h, nil
}

// ServeHTTP 处理签名上传（PUT）、下载（GET/HEAD）与删除（DELETE）请求。
// 客户端开启公有下载（PublicDownloadReporter 且 PublicDownloadEnabled() 为 true）时，
// GET/HEAD 允许无 token 匿名访问；PUT/DELETE 不受影响，始终强制验签。
//
// 参数：
//   - w http.ResponseWriter: 响应写入器
//   - r *http.Request: 请求，查询参数 token 为签名 token（公有下载模式下可省略）
//
// 返回值：
//   - 无；错误通过 HTTP 状态码与文本响应返回，不泄露签名细节
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")

	// 公有下载分支：无 token 的 GET/HEAD 走匿名下载，使用空载荷（无响应头覆盖项）。
	if token == "" {
		if h.publicDownload() && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			key, err := h.objectKey(r.URL.Path)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid object key")
				return
			}
			h.handleDownload(w, r, sign.Payload{}, key, r.Method == http.MethodHead)
			return
		}
		writeError(w, http.StatusUnauthorized, "missing token")
		return
	}

	payload, err := h.signer.Verify(token)
	if err != nil {
		switch {
		case errors.Is(err, sign.ErrExpired):
			writeError(w, http.StatusForbidden, "token expired")
		default:
			writeError(w, http.StatusUnauthorized, "invalid token")
		}
		return
	}
	key, err := h.objectKey(r.URL.Path)
	if err != nil || key != payload.Key {
		writeError(w, http.StatusBadRequest, "object key mismatch")
		return
	}

	switch r.Method {
	case http.MethodPut:
		if payload.Op != "upload" {
			writeError(w, http.StatusForbidden, "operation mismatch")
			return
		}
		h.handleUpload(w, r, payload)
	case http.MethodGet, http.MethodHead:
		if payload.Op != "download" {
			writeError(w, http.StatusForbidden, "operation mismatch")
			return
		}
		h.handleDownload(w, r, payload, key, r.Method == http.MethodHead)
	case http.MethodDelete:
		if payload.Op != "delete" {
			writeError(w, http.StatusForbidden, "operation mismatch")
			return
		}
		h.handleDelete(w, r, key)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// publicDownload 探测客户端是否开启公有下载（免 token 读）。
// 经 remote.PublicDownloadReporter 类型断言实现，客户端未实现或未开启时返回 false。
//
// 返回值：
//   - bool: 客户端实现 PublicDownloadReporter 且开启时为 true
func (h *Handler) publicDownload() bool {
	reporter, ok := h.client.(remote.PublicDownloadReporter)
	return ok && reporter.PublicDownloadEnabled()
}

// objectKey 从请求路径中提取对象键，并校验其位于网关前缀之下。
//
// 参数：
//   - requestPath string: r.URL.Path
//
// 返回值：
//   - string: 对象键（POSIX 风格）
//   - error: 路径不含前缀或对象键为空时返回
func (h *Handler) objectKey(requestPath string) (string, error) {
	if !strings.HasPrefix(requestPath, h.pathPrefix) {
		return "", errors.New("path outside gateway prefix")
	}
	key := strings.TrimPrefix(requestPath, h.pathPrefix)
	if key == "" || strings.Contains(key, "\\") {
		return "", errors.New("invalid object key")
	}
	// 与签发端 safePath 语义一致：按路径段判断「..」，避免误伤文件名本身含「..」的合法键（如 a..b.png）。
	for _, seg := range strings.Split(key, "/") {
		if seg == ".." {
			return "", errors.New("invalid object key")
		}
	}
	return path.Clean(key), nil
}

// handleUpload 读取请求体并写入客户端，强制「签名上限」与「网关硬上限」两者中的较小值。
// 即使签名 payload.MaxBytes 为 0（业务不限制），网关硬上限仍生效，避免无界内存读取。
//
// 参数：
//   - w http.ResponseWriter: 响应写入器
//   - r *http.Request: 上传请求
//   - payload sign.Payload: 已校验的签名载荷
//
// 返回值：
//   - 无
func (h *Handler) handleUpload(w http.ResponseWriter, r *http.Request, payload sign.Payload) {
	limit := h.maxRequestBodyBytes
	if payload.MaxBytes > 0 && payload.MaxBytes < limit {
		limit = payload.MaxBytes
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload too large")
			return
		}
		writeError(w, http.StatusBadRequest, "read body failed")
		return
	}
	if err := h.client.Upload(r.Context(), payload.Key, data); err != nil {
		writeError(w, http.StatusInternalServerError, "upload failed")
		return
	}
	w.WriteHeader(http.StatusCreated)
}

// handleDownload 从客户端读取对象并写入响应，支持签名中的响应头覆盖。
// 优先使用 SeekDownloader + http.ServeContent 处理完整 HTTP 语义（Range/206/If-Modified-Since）；
// 不可 Seek 的客户端降级到 StreamDownloader 并补齐 206 协议头；最差退化为一次性全量下载。
//
// 参数：
//   - w http.ResponseWriter: 响应写入器
//   - r *http.Request: 下载请求
//   - payload sign.Payload: 已校验的签名载荷
//   - key string: 对象键
//   - headOnly bool: 为 true 时只返回响应头不写内容
//
// 返回值：
//   - 无
func (h *Handler) handleDownload(w http.ResponseWriter, r *http.Request, payload sign.Payload, key string, headOnly bool) {
	h.applyDownloadHeaders(w, payload)

	if seeker, ok := h.client.(remote.SeekDownloader); ok {
		h.serveSeekable(w, r, seeker, key)
		return
	}
	if streamer, ok := h.client.(remote.StreamDownloader); ok {
		h.serveStream(w, r, streamer, key, headOnly)
		return
	}
	h.serveFull(w, r, key, headOnly)
}

// applyDownloadHeaders 将签名载荷中的下载响应头覆盖项写入响应。
//
// 参数：
//   - w http.ResponseWriter: 响应写入器
//   - payload sign.Payload: 已校验的签名载荷
//
// 返回值：
//   - 无
func (h *Handler) applyDownloadHeaders(w http.ResponseWriter, payload sign.Payload) {
	if payload.Disposition != "" {
		w.Header().Set("Content-Disposition", payload.Disposition)
	}
	if payload.ContentType != "" {
		w.Header().Set("Content-Type", payload.ContentType)
	}
	if payload.CacheControl != "" {
		w.Header().Set("Cache-Control", payload.CacheControl)
	}
}

// serveSeekable 用 http.ServeContent 输出可 Seek 的下载流，标准库完整处理 Range/206/条件请求。
//
// 参数：
//   - w http.ResponseWriter: 响应写入器
//   - r *http.Request: 下载请求
//   - seeker remote.SeekDownloader: 可 Seek 的客户端
//   - key string: 对象键
//
// 返回值：
//   - 无
func (h *Handler) serveSeekable(w http.ResponseWriter, r *http.Request, seeker remote.SeekDownloader, key string) {
	reader, err := seeker.OpenSeekDownload(r.Context(), key)
	if errors.Is(err, remote.ErrObjectNotFound) {
		writeError(w, http.StatusNotFound, "object not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "download failed")
		return
	}
	defer func() { _ = reader.Close() }()

	modTime := time.Time{}
	if meta := h.objectMeta(r.Context(), key); meta != nil {
		modTime = meta.LastModified
		if w.Header().Get("Content-Type") == "" && meta.ContentType != "" {
			w.Header().Set("Content-Type", meta.ContentType)
		}
	}
	http.ServeContent(w, r, path.Base(key), modTime, reader)
}

// objectMeta 从客户端读取对象元信息，客户端不支持元信息接口或读取失败时返回 nil。
//
// 参数：
//   - ctx context.Context: 上下文
//   - key string: 对象键
//
// 返回值：
//   - *remote.ObjectMeta: 对象元信息；不可用时为 nil
func (h *Handler) objectMeta(ctx context.Context, key string) *remote.ObjectMeta {
	metaReader, ok := h.client.(remote.ObjectMetaReader)
	if !ok {
		return nil
	}
	meta, err := metaReader.HeadObjectMeta(ctx, key)
	if err != nil {
		return nil
	}
	return meta
}

// serveStream 输出不可 Seek 的流式下载。
// 仅当「Range 语法合法且可产出完整 Content-Range」时返回 206；否则忽略 Range
// 以全量方式打开流按 200 返回（RFC 7233：206 必须携带 Content-Range）。
// 非法或越界 Range 返回 416；其余错误按 404/500 分类。
//
// 参数：
//   - w http.ResponseWriter: 响应写入器
//   - r *http.Request: 下载请求
//   - streamer remote.StreamDownloader: 流式下载客户端
//   - key string: 对象键
//   - headOnly bool: 是否仅返回响应头
//
// 返回值：
//   - 无
func (h *Handler) serveStream(w http.ResponseWriter, r *http.Request, streamer remote.StreamDownloader, key string, headOnly bool) {
	rangeHeader := r.Header.Get("Range")

	// HEAD：优先用元信息直接回 Content-Length，不打开下载流；元信息不可用时才回退到打开流。
	if headOnly {
		if meta := h.objectMeta(r.Context(), key); meta != nil {
			w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
			w.WriteHeader(http.StatusOK)
			return
		}
	}

	start, end, rangeErr := remote.ParseByteRange(rangeHeader)
	useRange := rangeErr == nil // rangeHeader 为空时 ParseByteRange 返回错误，useRange 自然为 false

	reader, ok := h.openStream(w, r, streamer, key, useRange, rangeHeader)
	if !ok {
		return
	}
	defer func() { _ = reader.Close() }()

	if !useRange {
		w.Header().Set("Accept-Ranges", "bytes")
		w.WriteHeader(http.StatusOK)
		if !headOnly {
			_, _ = io.Copy(w, reader)
		}
		return
	}

	// 206 响应必须带 Content-Range；从对象元信息取总大小，无法获取时改按 200 全量输出。
	total, totalKnown := int64(0), false
	if meta := h.objectMeta(r.Context(), key); meta != nil {
		total, totalKnown = meta.Size, true
	}
	if !totalKnown || start >= total {
		// reader 由上方 defer 统一关闭，此处不再显式 Close（避免双关闭）
		fullReader, ok2 := h.openStream(w, r, streamer, key, false, "")
		if !ok2 {
			return
		}
		defer func() { _ = fullReader.Close() }()
		w.Header().Set("Accept-Ranges", "bytes")
		w.WriteHeader(http.StatusOK)
		if !headOnly {
			_, _ = io.Copy(w, fullReader)
		}
		return
	}
	if end < 0 || end >= total {
		end = total - 1
	}
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
	w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	w.Header().Set("Accept-Ranges", "bytes")
	w.WriteHeader(http.StatusPartialContent)
	if !headOnly {
		_, _ = io.Copy(w, reader)
	}
}

// openStream 建立下载流并把客户端错误映射为 HTTP 响应。返回 false 表示错误响应
// 已写出，调用方直接返回。
//
// 参数：
//   - w http.ResponseWriter: 响应写入器
//   - r *http.Request: 下载请求
//   - streamer remote.StreamDownloader: 流式下载客户端
//   - key string: 对象键
//   - useRange bool: 是否向客户端透传 Range
//   - rangeHeader string: 原始 Range 头（useRange 为 true 时透传；用于 416 判定）
//
// 返回值：
//   - io.ReadCloser: 下载流，调用方负责关闭；失败时为 nil
//   - bool: 是否成功建立
func (h *Handler) openStream(w http.ResponseWriter, r *http.Request, streamer remote.StreamDownloader, key string, useRange bool, rangeHeader string) (io.ReadCloser, bool) {
	var opts *remote.OpenDownloadOptions
	if useRange {
		opts = &remote.OpenDownloadOptions{Range: rangeHeader}
	}
	reader, err := streamer.OpenDownload(r.Context(), key, opts)
	if err == nil {
		return reader, true
	}
	switch {
	case errors.Is(err, remote.ErrObjectNotFound):
		writeError(w, http.StatusNotFound, "object not found")
	case errors.Is(err, remote.ErrOptionUnsupported) && rangeHeader != "":
		// RFC 7233：416 时 Content-Range 为「bytes 星号 / 总大小」，总大小未知时该位用星号。
		contentRange := "bytes */*"
		if meta := h.objectMeta(r.Context(), key); meta != nil {
			contentRange = fmt.Sprintf("bytes */%d", meta.Size)
		}
		w.Header().Set("Content-Range", contentRange)
		writeError(w, http.StatusRequestedRangeNotSatisfiable, "range not satisfiable")
	default:
		writeError(w, http.StatusInternalServerError, "download failed")
	}
	return nil, false
}

// serveFull 以一次性下载方式输出对象，忽略 Range 请求头。
//
// 参数：
//   - w http.ResponseWriter: 响应写入器
//   - r *http.Request: 下载请求
//   - key string: 对象键
//   - headOnly bool: 是否仅返回响应头
//
// 返回值：
//   - 无
func (h *Handler) serveFull(w http.ResponseWriter, r *http.Request, key string, headOnly bool) {
	// HEAD：优先用元信息直接回 Content-Length，避免为读长度而把整个对象载入内存。
	if headOnly {
		if meta := h.objectMeta(r.Context(), key); meta != nil {
			w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
			w.WriteHeader(http.StatusOK)
			return
		}
	}
	data, err := h.client.Download(r.Context(), key)
	if errors.Is(err, remote.ErrObjectNotFound) {
		writeError(w, http.StatusNotFound, "object not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "download failed")
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if !headOnly {
		_, _ = w.Write(data)
	}
}

// handleDelete 删除对象。
//
// 参数：
//   - w http.ResponseWriter: 响应写入器
//   - r *http.Request: 删除请求
//   - key string: 对象键
//
// 返回值：
//   - 无
func (h *Handler) handleDelete(w http.ResponseWriter, r *http.Request, key string) {
	err := h.client.Delete(r.Context(), key)
	if errors.Is(err, remote.ErrObjectNotFound) {
		writeError(w, http.StatusNotFound, "object not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "delete failed")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeError 以纯文本返回错误状态，不暴露底层错误细节。
//
// 参数：
//   - w http.ResponseWriter: 响应写入器
//   - status int: HTTP 状态码
//   - message string: 对外展示的简要错误说明
//
// 返回值：
//   - 无
func writeError(w http.ResponseWriter, status int, message string) {
	http.Error(w, message, status)
}
