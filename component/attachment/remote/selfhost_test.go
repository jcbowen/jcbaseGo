package remote

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jcbowen/jcbaseGo"
)

func newTestSelfHostClient(t *testing.T, maxBytes int64) *SelfHostClient {
	t.Helper()
	client, err := NewSelfHostClient(SelfHostConfig(jcbaseGo.SelfHostedStruct{
		RootDir: t.TempDir(), BaseURL: "https://self.example.com/",
		Secret: "test-secret-32-bytes-long-enough", MaxUploadSize: maxBytes,
	}))
	if err != nil {
		t.Fatalf("NewSelfHostClient() error: %v", err)
	}
	return client
}

func TestNewSelfHostClient_InvalidConfig(t *testing.T) {
	tests := []struct {
		name   string
		config SelfHostConfig
	}{
		{"relative root", SelfHostConfig(jcbaseGo.SelfHostedStruct{RootDir: "./uploads", Secret: "s", BaseURL: "https://x/"})},
		{"empty secret", SelfHostConfig(jcbaseGo.SelfHostedStruct{RootDir: t.TempDir(), BaseURL: "https://x/"})},
		{"empty base url", SelfHostConfig(jcbaseGo.SelfHostedStruct{RootDir: t.TempDir(), Secret: "s"})},
		{"negative max", SelfHostConfig(jcbaseGo.SelfHostedStruct{RootDir: t.TempDir(), Secret: "s", BaseURL: "https://x/", MaxUploadSize: -1})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewSelfHostClient(tt.config); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestSelfHostClient_CRUDAndPathSafety(t *testing.T) {
	client := newTestSelfHostClient(t, 0)
	ctx := context.Background()
	if err := client.Upload(ctx, "images/a.png", []byte("hello")); err != nil {
		t.Fatalf("Upload() error: %v", err)
	}
	data, err := client.Download(ctx, "images/a.png")
	if err != nil || string(data) != "hello" {
		t.Fatalf("Download() = %q, %v", data, err)
	}
	meta, err := client.HeadObjectMeta(ctx, "images/a.png")
	if err != nil || meta.Size != 5 {
		t.Fatalf("HeadObjectMeta() = %+v, %v", meta, err)
	}
	exists, err := client.Exists(ctx, "images/a.png")
	if err != nil || !exists {
		t.Fatalf("Exists() = %v, %v", exists, err)
	}
	reader, err := client.OpenDownload(ctx, "images/a.png", &OpenDownloadOptions{Range: "bytes=1-3"})
	if err != nil {
		t.Fatalf("OpenDownload() error: %v", err)
	}
	buf := make([]byte, 3)
	if _, err := reader.Read(buf); err != nil || string(buf) != "ell" {
		t.Fatalf("Range read = %q, %v", buf, err)
	}
	_ = reader.Close()

	for _, key := range []string{"../escape.txt", "/abs.txt", "a/../../b.txt", "", `a\b.txt`} {
		if _, err := client.Download(ctx, key); err == nil {
			t.Errorf("Download(%q) expected path safety error", key)
		}
	}

	if err := client.Delete(ctx, "images/a.png"); err != nil {
		t.Fatalf("Delete() error: %v", err)
	}
	if _, err := client.Download(ctx, "images/a.png"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("Download after delete error = %v, want ErrObjectNotFound", err)
	}
}

func TestSelfHostClient_ListPagination(t *testing.T) {
	client := newTestSelfHostClient(t, 0)
	ctx := context.Background()
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		if err := client.Upload(ctx, name, []byte(name)); err != nil {
			t.Fatalf("Upload(%q) error: %v", name, err)
		}
	}
	first, err := client.List(ctx, ListOptions{MaxKeys: 2})
	if err != nil || len(first.Files) != 2 || !first.IsTruncated || first.NextMarker != "b.txt" {
		t.Fatalf("List(first) = %+v, %v", first, err)
	}
	second, err := client.List(ctx, ListOptions{MaxKeys: 2, Marker: first.NextMarker})
	if err != nil || len(second.Files) != 1 || second.Files[0].Name != "c.txt" {
		t.Fatalf("List(second) = %+v, %v", second, err)
	}
}

func TestSelfHostClient_GetUploadPlan(t *testing.T) {
	client := newTestSelfHostClient(t, 10<<20)
	plan, err := client.GetUploadPlan(context.Background(), "images/a.png", nil)
	if err != nil {
		t.Fatalf("GetUploadPlan() error: %v", err)
	}
	if plan.Mode != UploadModePutURL || plan.Method != "PUT" {
		t.Fatalf("mode/method = %s/%s", plan.Mode, plan.Method)
	}
	if !strings.HasPrefix(plan.URL, "https://self.example.com/attachments/images/a.png?token=") {
		t.Fatalf("URL = %q", plan.URL)
	}
	if plan.Headers["X-Upload-Max-Bytes"] != "10485760" {
		t.Fatalf("headers = %+v", plan.Headers)
	}

	// 旧接口与 UploadPlan 保持同源
	url, headers, err := client.PresignUpload(context.Background(), "images/a.png", nil)
	if err != nil || url != plan.URL || headers["X-Upload-Max-Bytes"] != plan.Headers["X-Upload-Max-Bytes"] {
		t.Fatalf("PresignUpload() = %q, %+v, %v", url, headers, err)
	}
}

func TestSelfHostClient_PresignGet(t *testing.T) {
	client := newTestSelfHostClient(t, 0)
	url, headers, err := client.PresignGet(context.Background(), "docs/a.pdf", &PresignDownloadOptions{
		ResponseContentDisposition: `attachment;filename=a.pdf`,
	})
	if err != nil || len(headers) != 0 {
		t.Fatalf("PresignGet() = %q, %+v, %v", url, headers, err)
	}
	if !strings.HasPrefix(url, "https://self.example.com/attachments/docs/a.pdf?token=") {
		t.Fatalf("URL = %q", url)
	}
}

func TestSelfHostClient_FactoryAndAbsRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "files")
	client, err := NewClient(TypeSelfHost, SelfHostConfig(jcbaseGo.SelfHostedStruct{
		RootDir: root, BaseURL: "https://x/", Secret: "s",
	}))
	if err != nil {
		t.Fatalf("NewClient(selfhost) error: %v", err)
	}
	if _, ok := client.(*SelfHostClient); !ok {
		t.Fatalf("NewClient returned %T", client)
	}
}

func TestParseByteRange(t *testing.T) {
	tests := []struct {
		name      string
		value     string
		wantStart int64
		wantEnd   int64
		wantErr   bool
	}{
		{"normal range", "bytes=0-1023", 0, 1023, false},
		{"offset range", "bytes=100-200", 100, 200, false},
		{"open ended", "bytes=100-", 100, -1, false},
		{"single byte", "bytes=0-0", 0, 0, false},
		{"missing prefix", "items=0-10", 0, 0, true},
		{"empty start", "bytes=-10", 0, 0, true},
		{"suffix range rejected", "bytes=-500", 0, 0, true},
		{"multi range rejected", "bytes=0-10,20-30", 0, 0, true},
		{"negative start", "bytes=-1-10", 0, 0, true},
		{"negative end", "bytes=0--1", 0, 0, true},
		{"non numeric start", "bytes=a-10", 0, 0, true},
		{"non numeric end", "bytes=0-b", 0, 0, true},
		// RFC 7233 §2.1：last-byte-pos < first-byte-pos 属语法无效，必须拒绝，
		// 否则网关降级路径会产出非法 Content-Range 与负数 Content-Length
		{"reversed range rejected", "bytes=100-50", 0, 0, true},
		{"equal start end ok", "bytes=50-50", 50, 50, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start, end, err := ParseByteRange(tt.value)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ParseByteRange(%q) error = %v, wantErr %v", tt.value, err, tt.wantErr)
			}
			if !tt.wantErr && (start != tt.wantStart || end != tt.wantEnd) {
				t.Fatalf("ParseByteRange(%q) = (%d, %d), want (%d, %d)", tt.value, start, end, tt.wantStart, tt.wantEnd)
			}
		})
	}
}
