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
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/jcbowen/jcbaseGo/component/attachment/remote"
	"github.com/jcbowen/jcbaseGo/component/attachment/sign"
)

// Handler 是基于标准库 http.Handler 的签名网关处理器。
type Handler struct {
	client     remote.Client
	signer     *sign.Signer
	pathPrefix string
}

// Option 是 NewHandler 的可选配置函数。
type Option func(*Handler)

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
	h := &Handler{client: client, signer: signer, pathPrefix: "/attachments/"}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	if !strings.HasPrefix(h.pathPrefix, "/") || !strings.HasSuffix(h.pathPrefix, "/") {
		return nil, fmt.Errorf("gateway: invalid path prefix %q", h.pathPrefix)
	}
	return h, nil
}

// ServeHTTP 处理签名上传（PUT）、下载（GET/HEAD）与删除（DELETE）请求。
//
// 参数：
//   - w http.ResponseWriter: 响应写入器
//   - r *http.Request: 请求，查询参数 token 为签名 token
//
// 返回值：
//   - 无；错误通过 HTTP 状态码与文本响应返回，不泄露签名细节
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if token == "" {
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
	if key == "" || strings.Contains(key, "..") || strings.Contains(key, "\\") {
		return "", errors.New("invalid object key")
	}
	return path.Clean(key), nil
}

// handleUpload 读取请求体并写入客户端，强制签名中的体积上限。
//
// 参数：
//   - w http.ResponseWriter: 响应写入器
//   - r *http.Request: 上传请求
//   - payload sign.Payload: 已校验的签名载荷
//
// 返回值：
//   - 无
func (h *Handler) handleUpload(w http.ResponseWriter, r *http.Request, payload sign.Payload) {
	var body io.Reader = r.Body
	if payload.MaxBytes > 0 {
		body = http.MaxBytesReader(w, r.Body, payload.MaxBytes)
	}
	data, err := io.ReadAll(body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload too large")
			return
		}
		writeError(w, http.StatusBadRequest, "read body failed")
		return
	}
	if payload.MaxBytes > 0 && int64(len(data)) > payload.MaxBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "payload too large")
		return
	}
	if err := h.client.Upload(r.Context(), payload.Key, data); err != nil {
		writeError(w, http.StatusInternalServerError, "upload failed")
		return
	}
	w.WriteHeader(http.StatusCreated)
}

// handleDownload 从客户端读取对象并写入响应，支持签名中的响应头覆盖。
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
	if payload.Disposition != "" {
		w.Header().Set("Content-Disposition", payload.Disposition)
	}
	if payload.ContentType != "" {
		w.Header().Set("Content-Type", payload.ContentType)
	}
	if payload.CacheControl != "" {
		w.Header().Set("Cache-Control", payload.CacheControl)
	}

	streamer, ok := h.client.(remote.StreamDownloader)
	if !ok {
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
		if !headOnly {
			_, _ = w.Write(data)
		}
		return
	}

	reader, err := streamer.OpenDownload(r.Context(), key, &remote.OpenDownloadOptions{Range: r.Header.Get("Range")})
	if errors.Is(err, remote.ErrObjectNotFound) {
		writeError(w, http.StatusNotFound, "object not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "download failed")
		return
	}
	defer func() { _ = reader.Close() }()

	if r.Header.Get("Range") != "" {
		w.Header().Set("Accept-Ranges", "bytes")
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	if !headOnly {
		_, _ = io.Copy(w, reader)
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
