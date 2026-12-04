package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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
