package remote

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jcbowen/jcbaseGo"
)

// TestClientCapabilities_Matrix 验证五种存储客户端均实现 CapabilityReporter，
// 且能力矩阵与 README「各存储能力对照」表一致。
// FTP/SFTP 连接本地内存测试服务器，云客户端仅本地构造，全程不访问外部网络。
func TestClientCapabilities_Matrix(t *testing.T) {
	ftpConfig, _ := newLocalFTPConfig(t)
	sftpConfig, _ := newLocalSFTPConfig(t)

	clients := map[string]Client{
		string(TypeFTP):  mustNewClient(t, TypeFTP, ftpConfig),
		string(TypeSFTP): mustNewClient(t, TypeSFTP, sftpConfig),
		string(TypeCOS): mustNewClient(t, TypeCOS, COSConfig(jcbaseGo.COSStruct{
			Url:       "https://test.cos.ap-guangzhou.myqcloud.com",
			SecretId:  "test-secret-id",
			SecretKey: "test-secret-key",
		})),
		string(TypeOSS): mustNewClient(t, TypeOSS, OSSConfig(jcbaseGo.OSSStruct{
			Endpoint:        "https://oss-cn-hangzhou.aliyuncs.com",
			AccessKeyId:     "test-access-key-id",
			AccessKeySecret: "test-access-key-secret",
			BucketName:      "test-bucket",
		})),
		string(TypeQiniu): mustNewClient(t, TypeQiniu, QiniuConfig(jcbaseGo.QiniuStruct{
			AccessKey:      "test-ak",
			SecretKey:      "test-sk",
			Bucket:         "test-bucket",
			DownloadDomain: "https://dl.example.com",
		})),
		string(TypeSelfHost): mustNewClient(t, TypeSelfHost, SelfHostConfig(jcbaseGo.SelfHostedStruct{
			RootDir: t.TempDir(), BaseURL: "https://self.example.com/", Secret: "test-secret",
		})),
	}

	// 全部客户端均应支持基础 CRUD 四项
	crudCapabilities := []Capability{CapabilityUpload, CapabilityDownload, CapabilityDelete, CapabilityList}
	for name, client := range clients {
		reporter, ok := client.(CapabilityReporter)
		if !ok {
			t.Fatalf("%s does not implement CapabilityReporter", name)
		}
		caps := reporter.Capabilities()
		for _, c := range crudCapabilities {
			assertStatus(t, name, caps, c, true, true)
		}
	}

	// FTP/SFTP：可选能力全部不受支持
	for _, name := range []string{string(TypeFTP), string(TypeSFTP)} {
		caps := clients[name].(CapabilityReporter).Capabilities()
		optional := []Capability{
			CapabilityPresignUpload, CapabilityPresignDownload,
			CapabilityObjectExists, CapabilityObjectMeta, CapabilityStreamDownload,
		}
		for _, c := range optional {
			assertStatus(t, name, caps, c, false, false)
			status, _ := caps.status(c)
			if status.Reason == "" {
				t.Errorf("%s %s unsupported status should carry a reason", name, c)
			}
		}
	}

	// COS/OSS：可选能力全部支持且可用
	// （SeekDownloader 属逃生舱能力，不进能力矩阵，仅 selfhost 经类型断言实现）
	for _, name := range []string{string(TypeCOS), string(TypeOSS)} {
		caps := clients[name].(CapabilityReporter).Capabilities()
		optional := []Capability{
			CapabilityPresignUpload, CapabilityPresignDownload,
			CapabilityObjectExists, CapabilityObjectMeta, CapabilityStreamDownload,
		}
		for _, c := range optional {
			assertStatus(t, name, caps, c, true, true)
		}
		if _, ok := clients[name].(SeekDownloader); ok {
			t.Errorf("%s should not implement SeekDownloader", name)
		}
	}

	// selfhost：可选能力全部支持且可用；SeekDownloader 经类型断言探测（逃生舱能力，不在矩阵中登记）
	selfHostCaps := clients[string(TypeSelfHost)].(CapabilityReporter).Capabilities()
	for _, c := range []Capability{
		CapabilityPresignUpload, CapabilityPresignDownload,
		CapabilityObjectExists, CapabilityObjectMeta, CapabilityStreamDownload,
	} {
		assertStatus(t, string(TypeSelfHost), selfHostCaps, c, true, true)
	}
	if _, ok := clients[string(TypeSelfHost)].(SeekDownloader); !ok {
		t.Errorf("selfhost client should implement SeekDownloader (逃生舱能力)")
	}

	// 七牛（已配置 DownloadDomain）：下载系能力全部可用
	qiniuCaps := clients[string(TypeQiniu)].(CapabilityReporter).Capabilities()
	for _, c := range []Capability{CapabilityDownload, CapabilityPresignDownload, CapabilityStreamDownload} {
		assertStatus(t, string(TypeQiniu), qiniuCaps, c, true, true)
	}

	// 七牛（未配置 DownloadDomain）：下载系能力「支持但暂不可用」
	qiniuNoDomain := mustNewClient(t, TypeQiniu, QiniuConfig(jcbaseGo.QiniuStruct{
		AccessKey: "test-ak",
		SecretKey: "test-sk",
		Bucket:    "test-bucket",
	})).(CapabilityReporter).Capabilities()
	for _, c := range []Capability{CapabilityDownload, CapabilityPresignDownload, CapabilityStreamDownload} {
		assertStatus(t, string(TypeQiniu), qiniuNoDomain, c, true, false)
		status, _ := qiniuNoDomain.status(c)
		if !strings.Contains(status.Reason, "DownloadDomain") {
			t.Errorf("qiniu %s unavailable reason = %q, want mention DownloadDomain", c, status.Reason)
		}
	}
}

// TestRequireCapabilities_Pass 验证能力齐备时校验通过。
func TestRequireCapabilities_Pass(t *testing.T) {
	qiniu := mustNewClient(t, TypeQiniu, QiniuConfig(jcbaseGo.QiniuStruct{
		AccessKey:      "test-ak",
		SecretKey:      "test-sk",
		Bucket:         "test-bucket",
		DownloadDomain: "https://dl.example.com",
	}))
	if err := RequireCapabilities(qiniu, CapabilityUpload, CapabilityDownload, CapabilityPresignDownload, CapabilityList); err != nil {
		t.Errorf("RequireCapabilities(qiniu) error = %v, want nil", err)
	}

	ftpConfig, _ := newLocalFTPConfig(t)
	ftp := mustNewClient(t, TypeFTP, ftpConfig)
	if err := RequireCapabilities(ftp, CapabilityUpload, CapabilityDownload, CapabilityList, CapabilityDelete); err != nil {
		t.Errorf("RequireCapabilities(ftp) error = %v, want nil", err)
	}

	// 空需求列表直接通过
	if err := RequireCapabilities(qiniu); err != nil {
		t.Errorf("RequireCapabilities(qiniu, no requirements) error = %v, want nil", err)
	}
}

// TestRequireCapabilities_Unsupported 验证平台不支持的能力返回 ErrCapabilityUnsupported。
func TestRequireCapabilities_Unsupported(t *testing.T) {
	ftpConfig, _ := newLocalFTPConfig(t)
	ftp := mustNewClient(t, TypeFTP, ftpConfig)

	err := RequireCapabilities(ftp, CapabilityPresignUpload)
	if err == nil {
		t.Fatalf("RequireCapabilities(ftp, presign-upload) expected error, got nil")
	}
	if !errors.Is(err, ErrCapabilityUnsupported) {
		t.Errorf("RequireCapabilities() error = %v, want ErrCapabilityUnsupported", err)
	}
	if !strings.Contains(err.Error(), string(CapabilityPresignUpload)) {
		t.Errorf("RequireCapabilities() error = %v, want mention capability name", err)
	}
}

// TestRequireCapabilities_Unavailable 验证配置残缺返回 ErrCapabilityUnavailable，
// 且多个缺失能力聚合在同一个错误中。
func TestRequireCapabilities_Unavailable(t *testing.T) {
	qiniu := mustNewClient(t, TypeQiniu, QiniuConfig(jcbaseGo.QiniuStruct{
		AccessKey: "test-ak",
		SecretKey: "test-sk",
		Bucket:    "test-bucket",
	}))

	err := RequireCapabilities(qiniu, CapabilityDownload, CapabilityPresignDownload)
	if err == nil {
		t.Fatalf("RequireCapabilities(qiniu without domain) expected error, got nil")
	}
	if !errors.Is(err, ErrCapabilityUnavailable) {
		t.Errorf("RequireCapabilities() error = %v, want ErrCapabilityUnavailable", err)
	}
	// 两项缺失都应在聚合错误中出现
	if !strings.Contains(err.Error(), string(CapabilityDownload)) ||
		!strings.Contains(err.Error(), string(CapabilityPresignDownload)) {
		t.Errorf("RequireCapabilities() error = %v, want mention both capabilities", err)
	}
}

// TestRequireCapabilities_UnknownCapability 验证未知能力标识返回 ErrCapabilityUnsupported。
func TestRequireCapabilities_UnknownCapability(t *testing.T) {
	qiniu := mustNewClient(t, TypeQiniu, QiniuConfig(jcbaseGo.QiniuStruct{
		AccessKey: "test-ak",
		SecretKey: "test-sk",
		Bucket:    "test-bucket",
	}))

	err := RequireCapabilities(qiniu, Capability("no-such-capability"))
	if err == nil {
		t.Fatalf("RequireCapabilities(unknown) expected error, got nil")
	}
	if !errors.Is(err, ErrCapabilityUnsupported) {
		t.Errorf("RequireCapabilities() error = %v, want ErrCapabilityUnsupported", err)
	}
	if !strings.Contains(err.Error(), "未知能力") {
		t.Errorf("RequireCapabilities() error = %v, want mention unknown capability", err)
	}
}

// stubNonReporterClient 仅实现 Client 而不实现 CapabilityReporter，
// 用于验证能力校验对未实现自省接口的客户端给出明确错误。
type stubNonReporterClient struct {
	Client
}

// TestRequireCapabilities_NonReporter 验证未实现 CapabilityReporter 时的错误提示。
func TestRequireCapabilities_NonReporter(t *testing.T) {
	err := RequireCapabilities(stubNonReporterClient{}, CapabilityDownload)
	if err == nil {
		t.Fatalf("RequireCapabilities(stub) expected error, got nil")
	}
	if !strings.Contains(err.Error(), "CapabilityReporter") {
		t.Errorf("RequireCapabilities() error = %v, want mention CapabilityReporter", err)
	}
}

// TestGetUploadPlan_FormToken 验证七牛云返回 form-token 模式的自描述上传计划。
func TestGetUploadPlan_FormToken(t *testing.T) {
	client := newTestQiniuClient(t)
	defer func() { _ = client.Close() }()

	plan, err := client.GetUploadPlan(context.Background(), "images/test.jpg", &PresignOptions{Expires: 10 * time.Minute})
	if err != nil {
		t.Fatalf("GetUploadPlan() error = %v", err)
	}

	if plan.Mode != UploadModeFormToken {
		t.Errorf("GetUploadPlan() mode = %q, want %q", plan.Mode, UploadModeFormToken)
	}
	if plan.Method != "POST" {
		t.Errorf("GetUploadPlan() method = %q, want POST", plan.Method)
	}
	if plan.URL != defaultQiniuUploadHost {
		t.Errorf("GetUploadPlan() url = %q, want %q", plan.URL, defaultQiniuUploadHost)
	}
	if plan.FileField != "file" {
		t.Errorf("GetUploadPlan() fileField = %q, want file", plan.FileField)
	}
	if plan.FormFields["key"] != "images/test.jpg" || plan.FormFields["token"] == "" {
		t.Errorf("GetUploadPlan() formFields = %v, want key+token", plan.FormFields)
	}
	if plan.Headers != nil {
		t.Errorf("GetUploadPlan() headers = %v, want nil for form-token mode", plan.Headers)
	}
	if !plan.ExpiresAt.After(time.Now()) {
		t.Errorf("GetUploadPlan() expiresAt = %v, want future time", plan.ExpiresAt)
	}
}

// TestGetUploadPlan_PutURL 验证 COS/OSS 返回 put-url 模式的自描述上传计划。
func TestGetUploadPlan_PutURL(t *testing.T) {
	clients := map[string]Client{
		string(TypeCOS): mustNewClient(t, TypeCOS, COSConfig(jcbaseGo.COSStruct{
			Url:       "https://test.cos.ap-guangzhou.myqcloud.com",
			SecretId:  "test-secret-id",
			SecretKey: "test-secret-key",
		})),
		string(TypeOSS): mustNewClient(t, TypeOSS, OSSConfig(jcbaseGo.OSSStruct{
			Endpoint:        "https://oss-cn-hangzhou.aliyuncs.com",
			AccessKeyId:     "test-access-key-id",
			AccessKeySecret: "test-access-key-secret",
			BucketName:      "test-bucket",
		})),
	}

	for name, client := range clients {
		t.Run(name, func(t *testing.T) {
			plan, err := client.(UploadPlanner).GetUploadPlan(context.Background(), "images/test.jpg", &PresignOptions{
				Expires:     10 * time.Minute,
				ContentType: "image/jpeg",
			})
			if err != nil {
				t.Fatalf("GetUploadPlan() error = %v", err)
			}

			if plan.Mode != UploadModePutURL {
				t.Errorf("GetUploadPlan() mode = %q, want %q", plan.Mode, UploadModePutURL)
			}
			if plan.Method != "PUT" {
				t.Errorf("GetUploadPlan() method = %q, want PUT", plan.Method)
			}
			if plan.URL == "" {
				t.Errorf("GetUploadPlan() url is empty")
			}
			if plan.FormFields != nil {
				t.Errorf("GetUploadPlan() formFields = %v, want nil for put-url mode", plan.FormFields)
			}
			if plan.FileField != "" {
				t.Errorf("GetUploadPlan() fileField = %q, want empty for put-url mode", plan.FileField)
			}
			if !plan.ExpiresAt.After(time.Now()) {
				t.Errorf("GetUploadPlan() expiresAt = %v, want future time", plan.ExpiresAt)
			}
		})
	}
}

// TestQiniuPresignGet_UnsupportedOptions 验证七牛云对显式传入的不支持下载选项报错而非静默忽略。
func TestQiniuPresignGet_UnsupportedOptions(t *testing.T) {
	client := newTestQiniuClient(t)
	defer func() { _ = client.Close() }()

	cases := map[string]*PresignDownloadOptions{
		"ResponseContentType":  {ResponseContentType: "application/octet-stream"},
		"ResponseCacheControl": {ResponseCacheControl: "no-cache"},
	}

	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := client.PresignGet(context.Background(), "releases/pkg.zip", opts)
			if err == nil {
				t.Fatalf("PresignGet(%s) expected error, got nil", name)
			}
			if !errors.Is(err, ErrOptionUnsupported) {
				t.Errorf("PresignGet(%s) error = %v, want ErrOptionUnsupported", name, err)
			}
		})
	}
}

// TestQiniuDownloadCapabilityWithoutDomain 验证未配置下载域名时，下载系方法返回
// ErrCapabilityUnavailable（校验发生在发起网络请求之前，可离线验证）。
func TestQiniuDownloadCapabilityWithoutDomain(t *testing.T) {
	client, err := NewQiniuClient(QiniuConfig(jcbaseGo.QiniuStruct{
		AccessKey: "test-ak",
		SecretKey: "test-sk",
		Bucket:    "test-bucket",
	}))
	if err != nil {
		t.Fatalf("NewQiniuClient() error = %v", err)
	}
	defer func() { _ = client.Close() }()

	ctx := context.Background()
	cases := map[string]func() error{
		"Download":     func() error { _, err := client.Download(ctx, "x.txt"); return err },
		"OpenDownload": func() error { _, err := client.OpenDownload(ctx, "x.txt", nil); return err },
		"PresignGet":   func() error { _, _, err := client.PresignGet(ctx, "x.txt", nil); return err },
	}

	for name, op := range cases {
		t.Run(name, func(t *testing.T) {
			err := op()
			if err == nil {
				t.Fatalf("%s expected error without download domain, got nil", name)
			}
			if !errors.Is(err, ErrCapabilityUnavailable) {
				t.Errorf("%s error = %v, want ErrCapabilityUnavailable", name, err)
			}
			if !strings.Contains(err.Error(), "下载域名") {
				t.Errorf("%s error = %v, want mention download domain", name, err)
			}
		})
	}
}

// mustNewClient 通过工厂方法创建客户端，失败时直接终止测试。
// 参数：
//   - t *testing.T: 测试上下文
//   - storageType string: 存储类型
//   - config interface{}: 对应类型的配置
//
// 返回值：
//   - Client: 已创建的客户端
func mustNewClient(t *testing.T, storageType string, config interface{}) Client {
	t.Helper()

	client, err := NewClient(storageType, config)
	if err != nil {
		t.Fatalf("NewClient(%s) error = %v", storageType, err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// assertStatus 断言能力矩阵中指定能力的支持/可用状态。
// 参数：
//   - t *testing.T: 测试上下文
//   - clientName string: 客户端名称（用于错误信息定位）
//   - caps CapabilitySet: 能力矩阵
//   - c Capability: 能力标识
//   - wantSupported bool: 期望的 Supported 值
//   - wantAvailable bool: 期望的 Available 值
func assertStatus(t *testing.T, clientName string, caps CapabilitySet, c Capability, wantSupported, wantAvailable bool) {
	t.Helper()

	status, ok := caps.status(c)
	if !ok {
		t.Fatalf("%s: capability %s not found in CapabilitySet", clientName, c)
	}
	if status.Supported != wantSupported || status.Available != wantAvailable {
		t.Errorf("%s %s = {Supported:%v Available:%v}, want {Supported:%v Available:%v}",
			clientName, c, status.Supported, status.Available, wantSupported, wantAvailable)
	}
}
