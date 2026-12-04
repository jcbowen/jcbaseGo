package gateway

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jcbowen/jcbaseGo"
	"github.com/jcbowen/jcbaseGo/component/attachment/remote"
	"github.com/jcbowen/jcbaseGo/component/attachment/sign"
)

func newTestGateway(t *testing.T) (http.Handler, *remote.SelfHostClient) {
	t.Helper()
	client, err := remote.NewSelfHostClient(remote.SelfHostConfig(jcbaseGo.SelfHostedStruct{
		RootDir: t.TempDir(), BaseURL: "https://self.example.com/",
		Secret: "test-secret-32-bytes-long-enough", MaxUploadSize: 16,
	}))
	if err != nil {
		t.Fatalf("NewSelfHostClient() error: %v", err)
	}
	h, err := NewHandler(client, client.Signer())
	if err != nil {
		t.Fatalf("NewHandler() error: %v", err)
	}
	return h, client
}

// gatewayURL 将签发 URL 改写为测试服务器的本地地址，保留路径与查询参数。
func gatewayURL(t *testing.T, signed string, server *httptest.Server) string {
	t.Helper()
	u, err := url.Parse(signed)
	if err != nil {
		t.Fatalf("Parse() error: %v", err)
	}
	return server.URL + u.RequestURI()
}

func TestHandler_UploadDownloadDelete(t *testing.T) {
	h, client := newTestGateway(t)
	server := httptest.NewServer(h)
	defer server.Close()

	plan, err := client.GetUploadPlan(context.Background(), "images/a.png", nil)
	if err != nil {
		t.Fatalf("GetUploadPlan() error: %v", err)
	}

	req := httptest.NewRequest(http.MethodPut, gatewayURL(t, plan.URL, server), strings.NewReader("hello"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("PUT status = %d, body = %q", rec.Code, rec.Body.String())
	}

	dlURL, _, err := client.PresignGet(context.Background(), "images/a.png", &remote.PresignDownloadOptions{
		ResponseContentType: "image/png",
	})
	if err != nil {
		t.Fatalf("PresignGet() error: %v", err)
	}
	resp, err := http.Get(gatewayURL(t, dlURL, server))
	if err != nil {
		t.Fatalf("GET error: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != "hello" {
		t.Fatalf("GET status = %d, body = %q, err = %v", resp.StatusCode, body, err)
	}
	if got := resp.Header.Get("Content-Type"); got != "image/png" {
		t.Fatalf("Content-Type = %q", got)
	}

	// 过期 token 被拒绝（签发 1 秒有效期，等待跨过整秒后请求）
	expiring, err := client.Signer().Sign(sign.Payload{
		Op: "download", Key: "images/a.png", Expires: time.Now().Add(time.Second).Unix(),
	})
	if err != nil {
		t.Fatalf("Sign(expiring) error: %v", err)
	}
	time.Sleep(2 * time.Second)
	u, _ := url.Parse(gatewayURL(t, dlURL, server))
	q := u.Query()
	q.Set("token", expiring)
	u.RawQuery = q.Encode()
	resp2, err := http.Get(u.String())
	if err != nil {
		t.Fatalf("GET expired error: %v", err)
	}
	defer func() { _ = resp2.Body.Close() }()
	if resp2.StatusCode != http.StatusForbidden {
		t.Fatalf("expired status = %d", resp2.StatusCode)
	}
}

func TestHandler_SizeAndOpMismatch(t *testing.T) {
	h, client := newTestGateway(t)
	server := httptest.NewServer(h)
	defer server.Close()

	plan, err := client.GetUploadPlan(context.Background(), "big.bin", nil)
	if err != nil {
		t.Fatalf("GetUploadPlan() error: %v", err)
	}
	req := httptest.NewRequest(http.MethodPut, gatewayURL(t, plan.URL, server), strings.NewReader(strings.Repeat("x", 17)))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize status = %d", rec.Code)
	}

	// 用 upload token 发起 GET，op 不匹配
	req = httptest.NewRequest(http.MethodGet, gatewayURL(t, plan.URL, server), nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("op mismatch status = %d", rec.Code)
	}

	// 篡改 token
	u, _ := url.Parse(gatewayURL(t, plan.URL, server))
	q := u.Query()
	q.Set("token", "bad")
	u.RawQuery = q.Encode()
	req = httptest.NewRequest(http.MethodPut, u.String(), strings.NewReader("x"))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d", rec.Code)
	}
}

// putURL 向测试服务器发起 PUT 请求（标准库无 http.Put 快捷函数）。
//
// 参数：
//   - t *testing.T: 测试上下文
//   - target string: 目标 URL
//   - body string: 请求体
//
// 返回值：
//   - *http.Response: 响应，调用方负责关闭 Body
func putURL(t *testing.T, target, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPut, target, strings.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest(PUT) error: %v", err)
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT error: %v", err)
	}
	return resp
}

func TestHandler_MaxBytesZeroStillHardLimited(t *testing.T) {
	// 业务侧不限制（MaxUploadSize=0），网关硬上限设为 8 字节
	client, err := remote.NewSelfHostClient(remote.SelfHostConfig(jcbaseGo.SelfHostedStruct{
		RootDir: t.TempDir(), BaseURL: "https://x/", Secret: "secret",
	}))
	if err != nil {
		t.Fatalf("NewSelfHostClient() error: %v", err)
	}
	h, err := NewHandler(client, client.Signer(), WithMaxRequestBodyBytes(8))
	if err != nil {
		t.Fatalf("NewHandler() error: %v", err)
	}
	plan, err := client.GetUploadPlan(context.Background(), "big.bin", nil)
	if err != nil {
		t.Fatalf("GetUploadPlan() error: %v", err)
	}
	if _, ok := plan.Headers["X-Upload-Max-Bytes"]; ok {
		t.Fatal("business unlimited plan should not carry X-Upload-Max-Bytes")
	}

	server := httptest.NewServer(h)
	defer server.Close()
	resp := putURL(t, gatewayURL(t, plan.URL, server), strings.Repeat("x", 9))
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize status = %d, want 413", resp.StatusCode)
	}
}

func TestHandler_SeekableRange206(t *testing.T) {
	h, client := newTestGateway(t)
	server := httptest.NewServer(h)
	defer server.Close()

	plan, err := client.GetUploadPlan(context.Background(), "docs/a.txt", nil)
	if err != nil {
		t.Fatalf("GetUploadPlan() error: %v", err)
	}
	uploadResp := putURL(t, gatewayURL(t, plan.URL, server), "0123456789")
	_ = uploadResp.Body.Close()

	dlURL, _, err := client.PresignGet(context.Background(), "docs/a.txt", nil)
	if err != nil {
		t.Fatalf("PresignGet() error: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, gatewayURL(t, dlURL, server), nil)
	req.Header.Set("Range", "bytes=2-5")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d, want 206", rec2.Code)
	}
	if got := rec2.Header().Get("Content-Range"); got != "bytes 2-5/10" {
		t.Fatalf("Content-Range = %q", got)
	}
	if got := rec2.Header().Get("Content-Length"); got != "4" {
		t.Fatalf("Content-Length = %q", got)
	}
	if rec2.Body.String() != "2345" {
		t.Fatalf("body = %q", rec2.Body.String())
	}
}

func TestHandler_CleanKeyEndToEnd(t *testing.T) {
	h, client := newTestGateway(t)
	server := httptest.NewServer(h)
	defer server.Close()

	// 签发含 . 段的键，URL 与签名 key 都应规范化为 images/a.png
	plan, err := client.GetUploadPlan(context.Background(), "images/./a.png", nil)
	if err != nil {
		t.Fatalf("GetUploadPlan() error: %v", err)
	}
	if !strings.Contains(plan.URL, "/attachments/images/a.png?") {
		t.Fatalf("URL not normalized: %q", plan.URL)
	}
	resp := putURL(t, gatewayURL(t, plan.URL, server), "ok")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT status = %d", resp.StatusCode)
	}
	data, err := client.Download(context.Background(), "images/a.png")
	if err != nil || string(data) != "ok" {
		t.Fatalf("Download() = %q, %v", data, err)
	}
}

func TestHandler_NewHandlerInvalidArgs(t *testing.T) {
	if _, err := NewHandler(nil, nil); err == nil {
		t.Fatal("expected error for nil args")
	}
	client := newTestGatewayClient(t)
	if _, err := NewHandler(client, client.Signer(), WithPathPrefix("bad")); err == nil {
		t.Fatal("expected error for invalid prefix")
	}
}

func newTestGatewayClient(t *testing.T) *remote.SelfHostClient {
	t.Helper()
	client, err := remote.NewSelfHostClient(remote.SelfHostConfig(jcbaseGo.SelfHostedStruct{
		RootDir: t.TempDir(), BaseURL: "https://x/", Secret: "s",
	}))
	if err != nil {
		t.Fatalf("NewSelfHostClient() error: %v", err)
	}
	return client
}

// streamOnlyClient 仅实现 Client + StreamDownloader + ObjectMetaReader（不含 SeekDownloader），
// 模拟不可 Seek 的云存储客户端，用于测试网关的流式降级路径（206/416 协议头）。
type streamOnlyClient struct{}

func (c *streamOnlyClient) Upload(_ context.Context, _ string, _ []byte) error { return nil }
func (c *streamOnlyClient) Delete(_ context.Context, _ string) error           { return nil }
func (c *streamOnlyClient) List(_ context.Context, _ remote.ListOptions) (remote.ListResult, error) {
	return remote.ListResult{}, nil
}
func (c *streamOnlyClient) Close() error { return nil }

func (c *streamOnlyClient) Download(_ context.Context, _ string) ([]byte, error) {
	return []byte("0123456789"), nil
}

func (c *streamOnlyClient) HeadObjectMeta(_ context.Context, _ string) (*remote.ObjectMeta, error) {
	return &remote.ObjectMeta{Size: 10}, nil
}

// OpenDownload 模拟单段 Range 语义：越界或非法返回 ErrOptionUnsupported，成功时返回定位后的流。
func (c *streamOnlyClient) OpenDownload(_ context.Context, _ string, opts *remote.OpenDownloadOptions) (io.ReadCloser, error) {
	data := "0123456789"
	if opts == nil || opts.Range == "" {
		return io.NopCloser(strings.NewReader(data)), nil
	}
	value := strings.TrimPrefix(opts.Range, "bytes=")
	startStr, endStr, found := strings.Cut(value, "-")
	if !found {
		return nil, fmt.Errorf("%w: malformed Range %q", remote.ErrOptionUnsupported, opts.Range)
	}
	start, err := strconv.Atoi(startStr)
	if err != nil || start < 0 {
		return nil, fmt.Errorf("%w: malformed Range %q", remote.ErrOptionUnsupported, opts.Range)
	}
	end := len(data) - 1 // bytes=start- 为 open-ended
	if endStr != "" {
		if end, err = strconv.Atoi(endStr); err != nil || end < 0 {
			return nil, fmt.Errorf("%w: malformed Range %q", remote.ErrOptionUnsupported, opts.Range)
		}
	}
	if start >= len(data) {
		return nil, fmt.Errorf("%w: Range %q out of bounds", remote.ErrOptionUnsupported, opts.Range)
	}
	if end >= len(data) {
		end = len(data) - 1
	}
	return io.NopCloser(strings.NewReader(data[start : end+1])), nil
}

func newStreamGateway(t *testing.T) (http.Handler, *streamOnlyClient, *sign.Signer) {
	t.Helper()
	signer, err := sign.New([]byte("stream-secret"))
	if err != nil {
		t.Fatalf("sign.New() error: %v", err)
	}
	h, err := NewHandler(&streamOnlyClient{}, signer)
	if err != nil {
		t.Fatalf("NewHandler() error: %v", err)
	}
	return h, &streamOnlyClient{}, signer
}

// signedDownloadURL 以 download token 构造指向网关的下载请求，rangeHeader 非空时设置 Range 头。
func signedDownloadURL(t *testing.T, signer *sign.Signer, key, rangeHeader string) *http.Request {
	t.Helper()
	token, err := signer.Sign(sign.Payload{Op: "download", Key: key, Expires: time.Now().Add(time.Minute).Unix()})
	if err != nil {
		t.Fatalf("Sign() error: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/attachments/"+key+"?token="+url.QueryEscape(token), nil)
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	return req
}

func TestHandler_StreamRange206OpenEnded(t *testing.T) {
	h, _, signer := newStreamGateway(t)

	// bytes=7- open-ended：206 + Content-Range bytes 7-9/10 + Content-Length 3
	req := signedDownloadURL(t, signer, "docs/a.txt", "bytes=7-")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("status = %d, body = %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Range"); got != "bytes 7-9/10" {
		t.Fatalf("Content-Range = %q", got)
	}
	if got := rec.Header().Get("Content-Length"); got != "3" {
		t.Fatalf("Content-Length = %q", got)
	}
	if rec.Body.String() != "789" {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

func TestHandler_StreamRange416CarriesTotal(t *testing.T) {
	h, _, signer := newStreamGateway(t)

	// 越界 Range：416 + Content-Range bytes */10（带真实总大小而非写死 0）
	req := signedDownloadURL(t, signer, "docs/a.txt", "bytes=100-200")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("status = %d, body = %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Range"); got != "bytes */10" {
		t.Fatalf("Content-Range = %q", got)
	}
}

func TestHandler_StreamInvalidRangeIgnoredAs200(t *testing.T) {
	h, _, signer := newStreamGateway(t)

	// suffix range（bytes=-500）无法产出完整 Content-Range：忽略 Range 按 200 全量返回，
	// 而不是输出违反 RFC 7233 的无 Content-Range 206
	req := signedDownloadURL(t, signer, "docs/a.txt", "bytes=-500")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "0123456789" {
		t.Fatalf("body = %q, want full object", rec.Body.String())
	}
}

func TestHandler_HEADCarriesContentLength(t *testing.T) {
	// Seek 路径（selfhost）：http.ServeContent 正确处理 HEAD
	h, client := newTestGateway(t)
	server := httptest.NewServer(h)
	defer server.Close()

	plan, err := client.GetUploadPlan(context.Background(), "docs/a.txt", nil)
	if err != nil {
		t.Fatalf("GetUploadPlan() error: %v", err)
	}
	resp := putURL(t, gatewayURL(t, plan.URL, server), "abc")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT status = %d", resp.StatusCode)
	}
	dlURL, _, err := client.PresignGet(context.Background(), "docs/a.txt", nil)
	if err != nil {
		t.Fatalf("PresignGet() error: %v", err)
	}
	headReq, err := http.NewRequest(http.MethodHead, gatewayURL(t, dlURL, server), nil)
	if err != nil {
		t.Fatalf("NewRequest(HEAD) error: %v", err)
	}
	headResp, err := http.DefaultClient.Do(headReq)
	if err != nil {
		t.Fatalf("HEAD error: %v", err)
	}
	defer func() { _ = headResp.Body.Close() }()
	if headResp.StatusCode != http.StatusOK {
		t.Fatalf("HEAD status = %d", headResp.StatusCode)
	}
	if got := headResp.Header.Get("Content-Length"); got != "3" {
		t.Fatalf("seek HEAD Content-Length = %q, want 3", got)
	}

	// 降级路径（不可 Seek 客户端）：HEAD 用元信息直接回 Content-Length，不打开下载流
	streamH, _, streamSigner := newStreamGateway(t)
	headReq2 := signedDownloadURL(t, streamSigner, "docs/a.txt", "")
	headReq2.Method = http.MethodHead
	rec := httptest.NewRecorder()
	streamH.ServeHTTP(rec, headReq2)
	if rec.Code != http.StatusOK {
		t.Fatalf("stream HEAD status = %d, body = %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Length"); got != "10" {
		t.Fatalf("stream HEAD Content-Length = %q, want 10", got)
	}
	if rec.Body.String() != "" {
		t.Fatalf("stream HEAD should not carry body, got %q", rec.Body.String())
	}
}

func TestHandler_DotsInFilenameEndToEnd(t *testing.T) {
	h, client := newTestGateway(t)
	server := httptest.NewServer(h)
	defer server.Close()

	// 文件名含「..」但路径段不含「..」的合法键：签发、上传、下载全链路应畅通
	plan, err := client.GetUploadPlan(context.Background(), "docs/a..b..png", nil)
	if err != nil {
		t.Fatalf("GetUploadPlan() error: %v", err)
	}
	resp := putURL(t, gatewayURL(t, plan.URL, server), "pngdata")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("PUT status = %d", resp.StatusCode)
	}

	dlURL, _, err := client.PresignGet(context.Background(), "docs/a..b..png", nil)
	if err != nil {
		t.Fatalf("PresignGet() error: %v", err)
	}
	getResp, err := http.Get(gatewayURL(t, dlURL, server))
	if err != nil {
		t.Fatalf("GET error: %v", err)
	}
	defer func() { _ = getResp.Body.Close() }()
	body, err := io.ReadAll(getResp.Body)
	if err != nil {
		t.Fatalf("read body error: %v", err)
	}
	if getResp.StatusCode != http.StatusOK || string(body) != "pngdata" {
		t.Fatalf("GET status = %d, body = %q", getResp.StatusCode, body)
	}
}
