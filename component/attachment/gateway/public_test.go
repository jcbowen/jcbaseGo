package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jcbowen/jcbaseGo"
	"github.com/jcbowen/jcbaseGo/component/attachment/remote"
)

// newPublicTestGateway 构造开启公有下载（Public=true）的测试网关。
func newPublicTestGateway(t *testing.T) (http.Handler, *remote.SelfHostClient) {
	t.Helper()
	client, err := remote.NewSelfHostClient(remote.SelfHostConfig(jcbaseGo.SelfHostedStruct{
		RootDir: t.TempDir(), BaseURL: "https://self.example.com/",
		Secret: "test-secret-32-bytes-long-enough", MaxUploadSize: 16, Public: true,
	}))
	if err != nil {
		t.Fatalf("NewSelfHostClient() error: %v", err)
	}
	if !client.PublicDownloadEnabled() {
		t.Fatal("PublicDownloadEnabled() = false, want true")
	}
	h, err := NewHandler(client, client.Signer())
	if err != nil {
		t.Fatalf("NewHandler() error: %v", err)
	}
	return h, client
}

// TestHandler_PublicDownloadAnonymous 验证公有下载模式：
// GET/HEAD 免 token 匿名访问；PUT/DELETE 仍强制验签，不受 Public 影响。
func TestHandler_PublicDownloadAnonymous(t *testing.T) {
	h, client := newPublicTestGateway(t)
	server := httptest.NewServer(h)
	defer server.Close()

	// 带签名上传（上传验签不被公有模式放宽）
	plan, err := client.GetUploadPlan(context.Background(), "images/a.png", nil)
	if err != nil {
		t.Fatalf("GetUploadPlan() error: %v", err)
	}
	resp := putURL(t, gatewayURL(t, plan.URL, server), "hello")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("signed PUT status = %d, body = %q", resp.StatusCode, resp.Body)
	}

	// 匿名 GET（无 token）：200 + 内容
	anonResp, err := http.Get(server.URL + "/attachments/images/a.png")
	if err != nil {
		t.Fatalf("anonymous GET error: %v", err)
	}
	body, err := io.ReadAll(anonResp.Body)
	_ = anonResp.Body.Close()
	if err != nil || anonResp.StatusCode != http.StatusOK || string(body) != "hello" {
		t.Fatalf("anonymous GET status = %d, body = %q, err = %v", anonResp.StatusCode, body, err)
	}

	// 匿名 HEAD：200 + Content-Length
	headReq, err := http.NewRequest(http.MethodHead, server.URL+"/attachments/images/a.png", nil)
	if err != nil {
		t.Fatalf("NewRequest(HEAD) error: %v", err)
	}
	headResp, err := http.DefaultClient.Do(headReq)
	if err != nil {
		t.Fatalf("anonymous HEAD error: %v", err)
	}
	_ = headResp.Body.Close()
	if headResp.StatusCode != http.StatusOK || headResp.Header.Get("Content-Length") != "5" {
		t.Fatalf("anonymous HEAD status = %d, Content-Length = %q",
			headResp.StatusCode, headResp.Header.Get("Content-Length"))
	}

	// 匿名 PUT（无 token）：仍 401，公有模式不放宽写操作
	anonPut := putURL(t, server.URL+"/attachments/images/b.png", "x")
	_ = anonPut.Body.Close()
	if anonPut.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous PUT status = %d, want 401", anonPut.StatusCode)
	}

	// 匿名 DELETE（无 token）：仍 401
	delReq, err := http.NewRequest(http.MethodDelete, server.URL+"/attachments/images/a.png", nil)
	if err != nil {
		t.Fatalf("NewRequest(DELETE) error: %v", err)
	}
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatalf("anonymous DELETE error: %v", err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous DELETE status = %d, want 401", delResp.StatusCode)
	}

	// 匿名 GET 不存在对象：404
	missResp, err := http.Get(server.URL + "/attachments/images/missing.png")
	if err != nil {
		t.Fatalf("anonymous GET missing error: %v", err)
	}
	_ = missResp.Body.Close()
	if missResp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing object status = %d, want 404", missResp.StatusCode)
	}

	// 公有模式下带 token 的签名下载依然可用
	dlURL, _, err := client.PresignGet(context.Background(), "images/a.png", nil)
	if err != nil {
		t.Fatalf("PresignGet() error: %v", err)
	}
	signedResp, err := http.Get(gatewayURL(t, dlURL, server))
	if err != nil {
		t.Fatalf("signed GET error: %v", err)
	}
	signedBody, err := io.ReadAll(signedResp.Body)
	_ = signedResp.Body.Close()
	if err != nil || signedResp.StatusCode != http.StatusOK || string(signedBody) != "hello" {
		t.Fatalf("signed GET status = %d, body = %q, err = %v", signedResp.StatusCode, signedBody, err)
	}
}

// TestHandler_PrivateDownloadRejectsAnonymous 验证私有模式（默认）下匿名 GET 仍被 401 拒绝。
func TestHandler_PrivateDownloadRejectsAnonymous(t *testing.T) {
	h, client := newTestGateway(t)
	if client.PublicDownloadEnabled() {
		t.Fatal("PublicDownloadEnabled() = true, want false (default private)")
	}
	server := httptest.NewServer(h)
	defer server.Close()

	// 先签名上传一个对象，保证 401 是验签拒绝而非对象不存在
	plan, err := client.GetUploadPlan(context.Background(), "images/a.png", nil)
	if err != nil {
		t.Fatalf("GetUploadPlan() error: %v", err)
	}
	resp := putURL(t, gatewayURL(t, plan.URL, server), "hello")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("signed PUT status = %d", resp.StatusCode)
	}

	anonResp, err := http.Get(server.URL + "/attachments/images/a.png")
	if err != nil {
		t.Fatalf("anonymous GET error: %v", err)
	}
	_ = anonResp.Body.Close()
	if anonResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("private anonymous GET status = %d, want 401", anonResp.StatusCode)
	}
}

// TestHandler_StreamClientWithoutPublicReporter 验证未实现 PublicDownloadReporter 的客户端
// 即便请求无 token 也按 401 处理（探测缺失视为私有）。
func TestHandler_StreamClientWithoutPublicReporter(t *testing.T) {
	h, _, _ := newStreamGateway(t)
	req := httptest.NewRequest(http.MethodGet, strings.ReplaceAll("/attachments/docs/a.txt", " ", ""), nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}
