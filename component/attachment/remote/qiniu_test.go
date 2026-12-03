package remote

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jcbowen/jcbaseGo"
)

// newTestQiniuClient 构造用于本地测试的七牛云客户端。
// 客户端仅用于签名计算与结构校验，测试用例不会发起任何网络请求。
// 参数：
//   - t *testing.T: 测试上下文
//
// 返回值：
//   - *QiniuClient: 已初始化的七牛云客户端
//
// 使用示例：
//
//	client := newTestQiniuClient(t)
//	defer func() { _ = client.Close() }()
func newTestQiniuClient(t *testing.T) *QiniuClient {
	t.Helper()

	client, err := NewQiniuClient(QiniuConfig(jcbaseGo.QiniuStruct{
		AccessKey:      "test-ak",
		SecretKey:      "test-sk",
		Bucket:         "test-bucket",
		DownloadDomain: "https://dl.example.com",
	}))
	if err != nil {
		t.Fatalf("NewQiniuClient() error = %v", err)
	}

	return client
}

// decodeQiniuUpToken 解析上传凭证中的上传策略 JSON，用于本地断言凭证内容。
// 上传凭证格式为 <AccessKey>:<sign>:<base64-policy>。
// 参数：
//   - t *testing.T: 测试上下文
//   - token string: 上传凭证
//
// 返回值：
//   - map[string]any: 上传策略 JSON 的键值对
func decodeQiniuUpToken(t *testing.T, token string) map[string]any {
	t.Helper()

	parts := strings.SplitN(token, ":", 3)
	if len(parts) != 3 || parts[2] == "" {
		t.Fatalf("invalid uptoken format: %q", token)
	}

	policyJSON, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("decode uptoken policy error = %v", err)
	}

	var policy map[string]any
	if err := json.Unmarshal(policyJSON, &policy); err != nil {
		t.Fatalf("unmarshal uptoken policy error = %v", err)
	}
	return policy
}

// TestQiniuClient_Interfaces 验证 QiniuClient 实现了全部可选能力接口。
func TestQiniuClient_Interfaces(t *testing.T) {
	client := newTestQiniuClient(t)
	defer func() { _ = client.Close() }()

	if _, ok := interface{}(client).(Client); !ok {
		t.Fatalf("QiniuClient does not implement Client")
	}
	if _, ok := interface{}(client).(PresignUploader); !ok {
		t.Fatalf("QiniuClient does not implement PresignUploader")
	}
	if _, ok := interface{}(client).(PresignDownloader); !ok {
		t.Fatalf("QiniuClient does not implement PresignDownloader")
	}
	if _, ok := interface{}(client).(ObjectExister); !ok {
		t.Fatalf("QiniuClient does not implement ObjectExister")
	}
	if _, ok := interface{}(client).(ObjectMetaReader); !ok {
		t.Fatalf("QiniuClient does not implement ObjectMetaReader")
	}
	if _, ok := interface{}(client).(StreamDownloader); !ok {
		t.Fatalf("QiniuClient does not implement StreamDownloader")
	}
}

// TestQiniuClient_PresignUpload 验证 PresignUpload 返回上传域名与表单字段。
func TestQiniuClient_PresignUpload(t *testing.T) {
	client := newTestQiniuClient(t)
	defer func() { _ = client.Close() }()

	url, fields, err := client.PresignUpload(context.Background(), "images/test.jpg", &PresignOptions{Expires: 10 * time.Minute})
	if err != nil {
		t.Fatalf("PresignUpload() error = %v", err)
	}

	// 返回的 URL 为上传域名而非对象 URL
	if url != defaultQiniuUploadHost {
		t.Errorf("PresignUpload() url = %q, want %q", url, defaultQiniuUploadHost)
	}

	// 表单字段应包含 key 与 token
	if fields["key"] != "images/test.jpg" {
		t.Errorf("PresignUpload() key field = %q, want %q", fields["key"], "images/test.jpg")
	}
	if fields["token"] == "" {
		t.Errorf("PresignUpload() token field is empty")
	}

	// 上传凭证应包含精确的 bucket:key scope 与有效期
	policy := decodeQiniuUpToken(t, fields["token"])
	if policy["scope"] != "test-bucket:images/test.jpg" {
		t.Errorf("uptoken scope = %v, want test-bucket:images/test.jpg", policy["scope"])
	}
	if policy["deadline"].(float64)-float64(time.Now().Unix()) > defaultPresignExpires.Seconds() {
		t.Errorf("uptoken deadline exceeds %v", defaultPresignExpires)
	}
}

// TestQiniuClient_PresignUpload_ContentType 验证 ContentType 转换为上传策略的 MimeLimit。
func TestQiniuClient_PresignUpload_ContentType(t *testing.T) {
	client := newTestQiniuClient(t)
	defer func() { _ = client.Close() }()

	_, fields, err := client.PresignUpload(context.Background(), "images/test.jpg", &PresignOptions{
		Expires:     10 * time.Minute,
		ContentType: "image/jpeg",
	})
	if err != nil {
		t.Fatalf("PresignUpload() error = %v", err)
	}

	policy := decodeQiniuUpToken(t, fields["token"])
	if policy["mimeLimit"] != "image/jpeg" {
		t.Errorf("uptoken mimeLimit = %v, want image/jpeg", policy["mimeLimit"])
	}
}

// TestQiniuClient_PresignUpload_AutoMetaPrefix 验证自定义元数据缺少 x-qn-meta- 前缀时会自动补齐。
func TestQiniuClient_PresignUpload_AutoMetaPrefix(t *testing.T) {
	client := newTestQiniuClient(t)
	defer func() { _ = client.Close() }()

	_, fields, err := client.PresignUpload(context.Background(), "images/test.jpg", &PresignOptions{
		Expires: 10 * time.Minute,
		Metadata: map[string]string{
			"uid":           "12345",
			"x-qn-meta-src": "web",
		},
	})
	if err != nil {
		t.Fatalf("PresignUpload() error = %v", err)
	}

	if fields["x-qn-meta-uid"] != "12345" {
		t.Errorf("PresignUpload() fields = %v, want x-qn-meta-uid=12345", fields)
	}
	if fields["x-qn-meta-src"] != "web" {
		t.Errorf("PresignUpload() fields = %v, want x-qn-meta-src=web", fields)
	}
}

// TestQiniuClient_PresignGet 验证 PresignGet 生成私有下载签名 URL。
func TestQiniuClient_PresignGet(t *testing.T) {
	client := newTestQiniuClient(t)
	defer func() { _ = client.Close() }()

	url, headers, err := client.PresignGet(context.Background(), "releases/pkg.zip", &PresignDownloadOptions{
		Expires:                    60 * time.Minute,
		ResponseContentDisposition: `attachment;filename="pkg.zip"`,
	})
	if err != nil {
		t.Fatalf("PresignGet() error = %v", err)
	}

	// URL 应基于下载域名，key 应被正确转义
	if !strings.HasPrefix(url, "https://dl.example.com/releases/pkg.zip") {
		t.Errorf("PresignGet() url = %q, want download domain prefixed url", url)
	}

	// 私有下载签名应包含 e（有效期）与 token 查询参数
	if !strings.Contains(url, "e=") {
		t.Errorf("PresignGet() url does not contain deadline param")
	}
	if !strings.Contains(url, "token=") {
		t.Errorf("PresignGet() url does not contain token param")
	}

	// attname 参数应携带从 Content-Disposition 提取的文件名
	if !strings.Contains(url, "attname=pkg.zip") {
		t.Errorf("PresignGet() url does not contain attname param")
	}

	// 签名全部在 URL 中，headers 应为空 map 而非 nil
	if headers == nil {
		t.Errorf("PresignGet() headers is nil")
	}
	if len(headers) != 0 {
		t.Errorf("PresignGet() headers = %v, want empty", headers)
	}
}

// TestQiniuClient_PresignGet_MissingDomain 验证未配置下载域名时返回错误。
func TestQiniuClient_PresignGet_MissingDomain(t *testing.T) {
	client, err := NewQiniuClient(QiniuConfig(jcbaseGo.QiniuStruct{
		AccessKey: "test-ak",
		SecretKey: "test-sk",
		Bucket:    "test-bucket",
	}))
	if err != nil {
		t.Fatalf("NewQiniuClient() error = %v", err)
	}
	defer func() { _ = client.Close() }()

	_, _, err = client.PresignGet(context.Background(), "releases/pkg.zip", nil)
	if err == nil {
		t.Fatalf("PresignGet() expected error when download domain is empty, got nil")
	}
	if !strings.Contains(err.Error(), "下载域名") {
		t.Errorf("PresignGet() error = %v, want download domain missing", err)
	}
}

// TestQiniuClient_PresignGet_ContextCanceled 验证上下文取消时返回错误。
func TestQiniuClient_PresignGet_ContextCanceled(t *testing.T) {
	client := newTestQiniuClient(t)
	defer func() { _ = client.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, _, err := client.PresignGet(ctx, "releases/pkg.zip", nil)
	if err == nil {
		t.Fatalf("PresignGet() expected error when context canceled, got nil")
	}
	if !strings.Contains(err.Error(), "context canceled") {
		t.Errorf("PresignGet() error = %v, want context canceled", err)
	}
}

// TestQiniuClient_ContextCanceled 验证上下文取消时 Upload/Download/Delete/List/Exists 均返回错误。
func TestQiniuClient_ContextCanceled(t *testing.T) {
	client := newTestQiniuClient(t)
	defer func() { _ = client.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	cases := []struct {
		name string
		op   func() error
	}{
		{
			name: "Upload",
			op: func() error {
				return client.Upload(ctx, "canceled/upload.txt", []byte("test"))
			},
		},
		{
			name: "Download",
			op: func() error {
				_, err := client.Download(ctx, "canceled/download.txt")
				return err
			},
		},
		{
			name: "Delete",
			op: func() error {
				return client.Delete(ctx, "canceled/delete.txt")
			},
		},
		{
			name: "List",
			op: func() error {
				_, err := client.List(ctx, ListOptions{})
				return err
			},
		},
		{
			name: "Exists",
			op: func() error {
				_, err := client.Exists(ctx, "canceled/exists.txt")
				return err
			},
		},
		{
			name: "HeadObjectMeta",
			op: func() error {
				_, err := client.HeadObjectMeta(ctx, "canceled/meta.txt")
				return err
			},
		},
		{
			name: "OpenDownload",
			op: func() error {
				_, err := client.OpenDownload(ctx, "canceled/open.txt", nil)
				return err
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.op()
			if err == nil {
				t.Fatalf("%s() expected error when context canceled, got nil", tc.name)
			}
			if !strings.Contains(err.Error(), "context canceled") {
				t.Errorf("%s() error = %v, want context canceled", tc.name, err)
			}
		})
	}
}

// TestQiniuClient_NewQiniuClient_MissingConfig 验证必填配置缺失时返回错误。
func TestQiniuClient_NewQiniuClient_MissingConfig(t *testing.T) {
	cases := []struct {
		name   string
		config QiniuConfig
	}{
		{
			name:   "EmptyKeys",
			config: QiniuConfig(jcbaseGo.QiniuStruct{Bucket: "test-bucket"}),
		},
		{
			name:   "EmptyBucket",
			config: QiniuConfig(jcbaseGo.QiniuStruct{AccessKey: "ak", SecretKey: "sk"}),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewQiniuClient(tc.config)
			if err == nil {
				t.Fatalf("NewQiniuClient() expected error for %s, got nil", tc.name)
			}
		})
	}
}

// TestQiniuClient_NewClient_Factory 验证工厂方法能创建七牛云客户端。
func TestQiniuClient_NewClient_Factory(t *testing.T) {
	client, err := NewClient(TypeQiniu, QiniuConfig(jcbaseGo.QiniuStruct{
		AccessKey: "test-ak",
		SecretKey: "test-sk",
		Bucket:    "test-bucket",
	}))
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	defer func() { _ = client.Close() }()

	if _, ok := client.(*QiniuClient); !ok {
		t.Fatalf("NewClient() = %T, want *QiniuClient", client)
	}
}

// TestQiniuPutTimeToTime 验证七牛 PutTime（100 纳秒精度）换算正确。
func TestQiniuPutTimeToTime(t *testing.T) {
	// 17280000000000000 纳秒 = 1728000000 秒（2024-10-05 00:00:00 UTC）
	got := qiniuPutTimeToTime(17280000000000000)
	if got.Unix() != 1728000000 {
		t.Errorf("qiniuPutTimeToTime() = %v, want unix 1728000000", got)
	}
	if !qiniuPutTimeToTime(0).IsZero() {
		t.Errorf("qiniuPutTimeToTime(0) should be zero time")
	}
}

// TestExtractQiniuAttachmentName 验证从 Content-Disposition 中提取文件名。
func TestExtractQiniuAttachmentName(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{input: `attachment;filename="pkg.zip"`, want: "pkg.zip"},
		{input: "attachment;filename=pkg.zip", want: "pkg.zip"},
		{input: "attachment;filename*=utf-8''%E5%8C%85.zip", want: "%E5%8C%85.zip"},
		{input: "inline", want: ""},
	}

	for _, tc := range cases {
		if got := extractQiniuAttachmentName(tc.input); got != tc.want {
			t.Errorf("extractQiniuAttachmentName(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

// TestQiniuMetaKey 验证元数据字段名自动补齐 x-qn-meta- 前缀。
func TestQiniuMetaKey(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{input: "uid", want: "x-qn-meta-uid"},
		{input: "X-QN-Meta-Uid", want: "X-QN-Meta-Uid"},
		{input: "  ", want: ""},
	}

	for _, tc := range cases {
		if got := qiniuMetaKey(tc.input); got != tc.want {
			t.Errorf("qiniuMetaKey(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}
