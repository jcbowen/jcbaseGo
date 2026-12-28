package remote

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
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

// TestOSSGetUploadPlan_FormToken 验证 OSS 在显式请求 form-token 时返回
// PostObject 表单签名的自描述上传计划（服务端签名后直传）。
func TestOSSGetUploadPlan_FormToken(t *testing.T) {
	client := mustNewClient(t, TypeOSS, OSSConfig(jcbaseGo.OSSStruct{
		Endpoint:        "https://oss-cn-hangzhou.aliyuncs.com",
		AccessKeyId:     "test-access-key-id",
		AccessKeySecret: "test-access-key-secret",
		BucketName:      "test-bucket",
	}))

	plan, err := client.(UploadPlanner).GetUploadPlan(context.Background(), "images/test.jpg", &PresignOptions{
		Expires:     10 * time.Minute,
		ContentType: "image/jpeg",
		Mode:        UploadModeFormToken,
	})
	if err != nil {
		t.Fatalf("GetUploadPlan() error = %v", err)
	}

	if plan.Mode != UploadModeFormToken {
		t.Errorf("GetUploadPlan() mode = %q, want %q", plan.Mode, UploadModeFormToken)
	}
	if plan.Method != http.MethodPost {
		t.Errorf("GetUploadPlan() method = %q, want POST", plan.Method)
	}
	if plan.URL != "https://test-bucket.oss-cn-hangzhou.aliyuncs.com" {
		t.Errorf("GetUploadPlan() url = %q, want bucket host", plan.URL)
	}
	if plan.FileField != "file" {
		t.Errorf("GetUploadPlan() fileField = %q, want file", plan.FileField)
	}
	if plan.Headers != nil {
		t.Errorf("GetUploadPlan() headers = %v, want nil for form-token mode", plan.Headers)
	}
	if !plan.ExpiresAt.After(time.Now()) {
		t.Errorf("GetUploadPlan() expiresAt = %v, want future time", plan.ExpiresAt)
	}

	// 表单字段完整性与签名可重算校验
	fields := plan.FormFields
	if fields["key"] != "images/test.jpg" {
		t.Errorf("formFields[key] = %q, want images/test.jpg", fields["key"])
	}
	if fields["OSSAccessKeyId"] != "test-access-key-id" {
		t.Errorf("formFields[OSSAccessKeyId] = %q, want test-access-key-id", fields["OSSAccessKeyId"])
	}
	if fields["success_action_status"] != "200" {
		t.Errorf("formFields[success_action_status] = %q, want 200", fields["success_action_status"])
	}
	if fields["x-oss-content-type"] != "image/jpeg" {
		t.Errorf("formFields[x-oss-content-type] = %q, want image/jpeg", fields["x-oss-content-type"])
	}
	if fields["policy"] == "" || fields["Signature"] == "" {
		t.Fatalf("formFields policy/signature is empty")
	}

	policyDoc, err := base64.StdEncoding.DecodeString(fields["policy"])
	if err != nil {
		t.Fatalf("policy is not valid base64: %v", err)
	}
	var policy struct {
		Expiration string `json:"expiration"`
		Conditions []any  `json:"conditions"`
	}
	if err := json.Unmarshal(policyDoc, &policy); err != nil {
		t.Fatalf("policy is not valid json: %v", err)
	}
	if policy.Expiration == "" {
		t.Errorf("policy expiration is empty")
	}
	// conditions 必须锁定 bucket、key 与 x-oss-content-type
	condMap := map[string]any{}
	for _, cond := range policy.Conditions {
		if m, ok := cond.(map[string]any); ok {
			for k, v := range m {
				condMap[k] = v
			}
		}
	}
	for k, want := range map[string]string{
		"bucket":             "test-bucket",
		"key":                "images/test.jpg",
		"x-oss-content-type": "image/jpeg",
	} {
		if condMap[k] != want {
			t.Errorf("policy conditions lock %q = %v, want %q: %s", k, condMap[k], want, policyDoc)
		}
	}

	mac := hmac.New(sha1.New, []byte("test-access-key-secret"))
	mac.Write([]byte(fields["policy"]))
	wantSig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if fields["Signature"] != wantSig {
		t.Errorf("Signature = %q, want recomputed %q", fields["Signature"], wantSig)
	}

	// 非法元数据键（下划线/空格/点号）应报错而非静默跳过或下发
	// （OSS 官方限制与 COS 一致：后缀仅减号、数字与小写字母）
	for _, badKey := range []string{"user_id", "user name", "user.name"} {
		_, err = client.(UploadPlanner).GetUploadPlan(context.Background(), "images/test.jpg", &PresignOptions{
			Expires:  10 * time.Minute,
			Metadata: map[string]string{badKey: "u1"},
			Mode:     UploadModeFormToken,
		})
		if err == nil || !errors.Is(err, ErrOptionUnsupported) {
			t.Errorf("GetUploadPlan() invalid meta key %q error = %v, want wrapped ErrOptionUnsupported", badKey, err)
		}
	}

	// 合法键（含大写自动转小写、带前缀写法）正常下发且签入 policy conditions
	plan, err = client.(UploadPlanner).GetUploadPlan(context.Background(), "images/test.jpg", &PresignOptions{
		Expires:  10 * time.Minute,
		Metadata: map[string]string{"User-ID": "u1", "x-oss-meta-sha256": "abc"},
		Mode:     UploadModeFormToken,
	})
	if err != nil {
		t.Fatalf("GetUploadPlan() valid meta keys error = %v", err)
	}
	if plan.FormFields["x-oss-meta-user-id"] != "u1" || plan.FormFields["x-oss-meta-sha256"] != "abc" {
		t.Errorf("formFields meta = %v, want x-oss-meta-user-id/x-oss-meta-sha256 normalized", plan.FormFields)
	}
	decodedPolicy, err := base64.StdEncoding.DecodeString(plan.FormFields["policy"])
	if err != nil {
		t.Fatalf("policy is not valid base64: %v", err)
	}
	if !strings.Contains(string(decodedPolicy), "x-oss-meta-user-id") {
		t.Errorf("policy conditions missing x-oss-meta-user-id: %s", decodedPolicy)
	}
}

// TestOSSGetUploadPlan_DefaultPutURL 验证不指定 Mode 时 OSS 保持 put-url 默认行为
// （保证既有 web 版直传调用方零改动）。
func TestOSSGetUploadPlan_DefaultPutURL(t *testing.T) {
	client := mustNewClient(t, TypeOSS, OSSConfig(jcbaseGo.OSSStruct{
		Endpoint:        "https://oss-cn-hangzhou.aliyuncs.com",
		AccessKeyId:     "test-access-key-id",
		AccessKeySecret: "test-access-key-secret",
		BucketName:      "test-bucket",
	}))

	plan, err := client.(UploadPlanner).GetUploadPlan(context.Background(), "images/test.jpg",
		&PresignOptions{Expires: 10 * time.Minute, ContentType: "image/jpeg"})
	if err != nil {
		t.Fatalf("GetUploadPlan() error = %v", err)
	}
	if plan.Mode != UploadModePutURL {
		t.Errorf("GetUploadPlan() mode = %q, want default %q", plan.Mode, UploadModePutURL)
	}
	if plan.Method != "PUT" {
		t.Errorf("GetUploadPlan() method = %q, want PUT", plan.Method)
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

// TestCOSGetUploadPlan_FormToken 验证 COS 在显式请求 form-token 时返回
// PostObject 表单签名的自描述上传计划（腾讯云官方签名流程，签名三步独立重算）。
func TestCOSGetUploadPlan_FormToken(t *testing.T) {
	client := mustNewClient(t, TypeCOS, COSConfig(jcbaseGo.COSStruct{
		Url:       "https://test-bucket.cos.ap-guangzhou.myqcloud.com",
		SecretId:  "test-secret-id",
		SecretKey: "test-secret-key",
	}))

	plan, err := client.(UploadPlanner).GetUploadPlan(context.Background(), "images/test.jpg", &PresignOptions{
		Expires:     10 * time.Minute,
		ContentType: "image/jpeg",
		Metadata:    map[string]string{"UUID": "u1"},
		Mode:        UploadModeFormToken,
	})
	if err != nil {
		t.Fatalf("GetUploadPlan() error = %v", err)
	}

	if plan.Mode != UploadModeFormToken {
		t.Errorf("GetUploadPlan() mode = %q, want %q", plan.Mode, UploadModeFormToken)
	}
	if plan.Method != http.MethodPost {
		t.Errorf("GetUploadPlan() method = %q, want POST", plan.Method)
	}
	if plan.URL != "https://test-bucket.cos.ap-guangzhou.myqcloud.com" {
		t.Errorf("GetUploadPlan() url = %q, want bucket host", plan.URL)
	}
	if plan.FileField != "file" {
		t.Errorf("GetUploadPlan() fileField = %q, want file", plan.FileField)
	}
	if plan.Headers != nil {
		t.Errorf("GetUploadPlan() headers = %v, want nil for form-token mode", plan.Headers)
	}
	if !plan.ExpiresAt.After(time.Now()) {
		t.Errorf("GetUploadPlan() expiresAt = %v, want future time", plan.ExpiresAt)
	}

	// 表单字段完整性与签名三步独立重算校验（SignKey → StringToSign → Signature）
	fields := plan.FormFields
	if fields["key"] != "images/test.jpg" {
		t.Errorf("formFields[key] = %q, want images/test.jpg", fields["key"])
	}
	if fields["q-sign-algorithm"] != "sha1" || fields["q-ak"] != "test-secret-id" {
		t.Errorf("formFields q-sign-algorithm/q-ak = %q/%q, want sha1/test-secret-id", fields["q-sign-algorithm"], fields["q-ak"])
	}
	if fields["Content-Type"] != "image/jpeg" {
		t.Errorf("formFields[Content-Type] = %q, want image/jpeg", fields["Content-Type"])
	}
	// 元数据后缀官方要求小写（大写自动转小写）
	if fields["x-cos-meta-uuid"] != "u1" {
		t.Errorf("formFields[x-cos-meta-uuid] = %q, want u1", fields["x-cos-meta-uuid"])
	}
	if fields["policy"] == "" || fields["q-key-time"] == "" || fields["q-signature"] == "" {
		t.Fatalf("formFields policy/q-key-time/q-signature is empty")
	}

	policyDoc, err := base64.StdEncoding.DecodeString(fields["policy"])
	if err != nil {
		t.Fatalf("policy is not valid base64: %v", err)
	}
	var policy struct {
		Expiration string `json:"expiration"`
		Conditions []any  `json:"conditions"`
	}
	if err := json.Unmarshal(policyDoc, &policy); err != nil {
		t.Fatalf("policy is not valid json: %v", err)
	}
	// conditions 必须锁定 bucket 与 key，且官方必含 q-sign-algorithm/q-ak/q-sign-time
	// 三个精确匹配，Content-Type 与元数据须与表单域成对声明
	locks := map[string]string{
		"bucket":           "test-bucket",
		"key":              "images/test.jpg",
		"q-sign-algorithm": "sha1",
		"q-ak":             "test-secret-id",
		"q-sign-time":      fields["q-key-time"],
		"Content-Type":     "image/jpeg",
		"x-cos-meta-uuid":  "u1",
	}
	found := map[string]bool{}
	for _, cond := range policy.Conditions {
		m, ok := cond.(map[string]any)
		if !ok {
			continue
		}
		for k, want := range locks {
			if v, ok := m[k].(string); ok && v == want {
				found[k] = true
			}
		}
	}
	for k := range locks {
		if !found[k] {
			t.Errorf("policy conditions missing lock %q: %s", k, policyDoc)
		}
	}

	// 签名三步重算（官方规范）：SignKey=hex(HMAC-SHA1(SecretKey,KeyTime))
	// → StringToSign=hex(SHA1(policy JSON 明文))（官方步骤 5「策略文本」，非 Base64 串，
	//   错用会导致服务端校验 403）→ Signature=hex(HMAC-SHA1(SignKey,StringToSign))
	signKey := func(key, message string) string {
		mac := hmac.New(sha1.New, []byte(key))
		mac.Write([]byte(message))
		return hex.EncodeToString(mac.Sum(nil))
	}
	key := signKey("test-secret-key", fields["q-key-time"])
	stringToSign := func(message string) string {
		sum := sha1.Sum([]byte(message))
		return hex.EncodeToString(sum[:])
	}
	wantSig := signKey(key, stringToSign(string(policyDoc)))
	if fields["q-signature"] != wantSig {
		t.Errorf("q-signature = %q, want recomputed %q", fields["q-signature"], wantSig)
	}

	// 非法元数据键（含下划线）应报错而非静默生效
	_, err = client.(UploadPlanner).GetUploadPlan(context.Background(), "images/test.jpg", &PresignOptions{
		Metadata: map[string]string{"user_id": "u1"},
		Mode:     UploadModeFormToken,
	})
	if err == nil || !errors.Is(err, ErrOptionUnsupported) {
		t.Errorf("GetUploadPlan() invalid meta key error = %v, want wrapped ErrOptionUnsupported", err)
	}

	// 官方白名单外字符（空格/点号/中文）同样报错，杜绝静默下发
	for _, badKey := range []string{"user name", "user.name", "用户"} {
		_, err = client.(UploadPlanner).GetUploadPlan(context.Background(), "images/test.jpg", &PresignOptions{
			Metadata: map[string]string{badKey: "u1"},
			Mode:     UploadModeFormToken,
		})
		if err == nil || !errors.Is(err, ErrOptionUnsupported) {
			t.Errorf("GetUploadPlan() invalid meta key %q error = %v, want wrapped ErrOptionUnsupported", badKey, err)
		}
	}
}

// TestGetUploadPlan_UnsupportedMode 验证显式请求存储类型不支持的模式时
// 返回包装 ErrOptionUnsupported 的错误，不做静默降级（selfhost 无表单协议、
// 各平台未知模式一律报错）。
func TestGetUploadPlan_UnsupportedMode(t *testing.T) {
	clients := map[string]UploadPlanner{
		string(TypeSelfHost): mustNewClient(t, TypeSelfHost, SelfHostConfig(jcbaseGo.SelfHostedStruct{
			RootDir: t.TempDir(), BaseURL: "https://self.example.com/", Secret: "test-secret",
		})).(UploadPlanner),
		string(TypeOSS): mustNewClient(t, TypeOSS, OSSConfig(jcbaseGo.OSSStruct{
			Endpoint:        "https://oss-cn-hangzhou.aliyuncs.com",
			AccessKeyId:     "test-access-key-id",
			AccessKeySecret: "test-access-key-secret",
			BucketName:      "test-bucket",
		})).(UploadPlanner),
		string(TypeCOS): mustNewClient(t, TypeCOS, COSConfig(jcbaseGo.COSStruct{
			Url:       "https://test-bucket.cos.ap-guangzhou.myqcloud.com",
			SecretId:  "test-secret-id",
			SecretKey: "test-secret-key",
		})).(UploadPlanner),
		string(TypeQiniu): mustNewClient(t, TypeQiniu, QiniuConfig(jcbaseGo.QiniuStruct{
			AccessKey: "test-ak", SecretKey: "test-sk", Bucket: "test-bucket",
		})).(UploadPlanner),
	}

	for name, planner := range clients {
		t.Run(name+"/unknown-mode", func(t *testing.T) {
			_, err := planner.GetUploadPlan(context.Background(), "images/test.jpg", &PresignOptions{Mode: UploadMode("sse")})
			if err == nil || !errors.Is(err, ErrOptionUnsupported) {
				t.Errorf("GetUploadPlan() unknown mode error = %v, want wrapped ErrOptionUnsupported", err)
			}
		})
	}

	// selfhost 无表单上传协议，显式 form-token 必须报错
	t.Run("selfhost/form-token", func(t *testing.T) {
		planner := clients[string(TypeSelfHost)]
		_, err := planner.GetUploadPlan(context.Background(), "images/test.jpg", &PresignOptions{Mode: UploadModeFormToken})
		if err == nil || !errors.Is(err, ErrOptionUnsupported) {
			t.Errorf("GetUploadPlan() form-token error = %v, want wrapped ErrOptionUnsupported", err)
		}
	})
}

// TestGetUploadPlan_MaxBytes 验证显式 MaxBytes 时各存储按官方协议下发大小上限约束，
// 零值时不下发（保持既有默认行为），selfhost 仅收紧不放宽。
func TestGetUploadPlan_MaxBytes(t *testing.T) {
	const (
		maxBytes       = int64(1024 * 1024)     // 调用方单次上限 1MB
		selfhostConfig = int64(2 * 1024 * 1024) // selfhost 网关配置上限 2MB
	)

	// decodePolicyConditions 从 form-token 计划的 policy 表单域解码 conditions（OSS/COS 通用）。
	decodePolicyConditions := func(t *testing.T, policyB64 string) []any {
		t.Helper()
		policyDoc, err := base64.StdEncoding.DecodeString(policyB64)
		if err != nil {
			t.Fatalf("policy base64 decode: %v", err)
		}
		var policy struct {
			Conditions []any `json:"conditions"`
		}
		if err := json.Unmarshal(policyDoc, &policy); err != nil {
			t.Fatalf("policy json unmarshal: %v", err)
		}
		return policy.Conditions
	}

	// findContentLengthRange 在 conditions 中查找 content-length-range 条件，未找到返回 nil。
	findContentLengthRange := func(conditions []any) []any {
		for _, cond := range conditions {
			if arr, ok := cond.([]any); ok && len(arr) == 3 && arr[0] == "content-length-range" {
				return arr
			}
		}
		return nil
	}

	// assertMaxCondition 断言 content-length-range 条件存在且上限值正确。
	assertMaxCondition := func(t *testing.T, conditions []any, want int64) {
		t.Helper()
		cond := findContentLengthRange(conditions)
		if cond == nil {
			t.Fatalf("conditions = %v, want content-length-range condition", conditions)
		}
		// JSON 数字反序列化为 float64，按官方协议下限为 0（仅约束上限）
		if cond[1] != float64(0) || cond[2] != float64(want) {
			t.Errorf("content-length-range = %v, want [0 %d]", cond, want)
		}
	}

	t.Run("oss/form-token", func(t *testing.T) {
		client := mustNewClient(t, TypeOSS, OSSConfig(jcbaseGo.OSSStruct{
			Endpoint:        "https://oss-cn-hangzhou.aliyuncs.com",
			AccessKeyId:     "test-access-key-id",
			AccessKeySecret: "test-access-key-secret",
			BucketName:      "test-bucket",
		}))

		plan, err := client.(UploadPlanner).GetUploadPlan(context.Background(), "images/test.jpg",
			&PresignOptions{Mode: UploadModeFormToken, MaxBytes: maxBytes})
		if err != nil {
			t.Fatalf("GetUploadPlan() error = %v", err)
		}
		assertMaxCondition(t, decodePolicyConditions(t, plan.FormFields["policy"]), maxBytes)

		// 零值不下发条件，保持既有行为
		plan0, err := client.(UploadPlanner).GetUploadPlan(context.Background(), "images/test.jpg",
			&PresignOptions{Mode: UploadModeFormToken})
		if err != nil {
			t.Fatalf("GetUploadPlan() error = %v", err)
		}
		if cond := findContentLengthRange(decodePolicyConditions(t, plan0.FormFields["policy"])); cond != nil {
			t.Errorf("zero MaxBytes conditions contains content-length-range = %v, want absent", cond)
		}
	})

	t.Run("cos/form-token", func(t *testing.T) {
		client := mustNewClient(t, TypeCOS, COSConfig(jcbaseGo.COSStruct{
			Url:       "https://test-bucket.cos.ap-guangzhou.myqcloud.com",
			SecretId:  "test-secret-id",
			SecretKey: "test-secret-key",
		}))

		plan, err := client.(UploadPlanner).GetUploadPlan(context.Background(), "images/test.jpg",
			&PresignOptions{Mode: UploadModeFormToken, MaxBytes: maxBytes})
		if err != nil {
			t.Fatalf("GetUploadPlan() error = %v", err)
		}
		assertMaxCondition(t, decodePolicyConditions(t, plan.FormFields["policy"]), maxBytes)

		// 零值不下发条件，保持既有行为
		plan0, err := client.(UploadPlanner).GetUploadPlan(context.Background(), "images/test.jpg",
			&PresignOptions{Mode: UploadModeFormToken})
		if err != nil {
			t.Fatalf("GetUploadPlan() error = %v", err)
		}
		if cond := findContentLengthRange(decodePolicyConditions(t, plan0.FormFields["policy"])); cond != nil {
			t.Errorf("zero MaxBytes conditions contains content-length-range = %v, want absent", cond)
		}
	})

	t.Run("qiniu/fsize-limit", func(t *testing.T) {
		client := newTestQiniuClient(t)
		defer func() { _ = client.Close() }()

		plan, err := client.GetUploadPlan(context.Background(), "images/test.jpg", &PresignOptions{MaxBytes: maxBytes})
		if err != nil {
			t.Fatalf("GetUploadPlan() error = %v", err)
		}

		// 上传凭证格式为 ak:sign:base64(policy)，第三段可直接解码出 putPolicy JSON
		parts := strings.SplitN(plan.FormFields["token"], ":", 3)
		if len(parts) != 3 {
			t.Fatalf("token = %q, want ak:sign:policy format", plan.FormFields["token"])
		}
		policyDoc, err := base64.URLEncoding.DecodeString(parts[2])
		if err != nil {
			if policyDoc, err = base64.RawURLEncoding.DecodeString(parts[2]); err != nil {
				t.Fatalf("token policy decode: %v", err)
			}
		}
		var policy struct {
			FsizeLimit int64 `json:"fsizeLimit"`
		}
		if err := json.Unmarshal(policyDoc, &policy); err != nil {
			t.Fatalf("putPolicy json unmarshal: %v", err)
		}
		if policy.FsizeLimit != maxBytes {
			t.Errorf("putPolicy fsizeLimit = %d, want %d", policy.FsizeLimit, maxBytes)
		}
	})

	t.Run("selfhost/clamp", func(t *testing.T) {
		// 配置上限 2MB：调用方 1MB → 生效 1MB；调用方 4MB → 收敛到配置 2MB；零值 → 配置 2MB
		client := newTestSelfHostClient(t, selfhostConfig)
		cases := []struct {
			name     string
			maxBytes int64
			want     string
		}{
			{"tighten", maxBytes, "1048576"},
			{"no-relax", 4 * 1024 * 1024, "2097152"},
			{"zero-keep-config", 0, "2097152"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				plan, err := client.GetUploadPlan(context.Background(), "images/test.jpg",
					&PresignOptions{MaxBytes: tc.maxBytes})
				if err != nil {
					t.Fatalf("GetUploadPlan() error = %v", err)
				}
				if got := plan.Headers["X-Upload-Max-Bytes"]; got != tc.want {
					t.Errorf("X-Upload-Max-Bytes = %q, want %q", got, tc.want)
				}
			})
		}

		// 无配置上限时调用方 MaxBytes 直接生效；零值则不下发
		noLimit := newTestSelfHostClient(t, 0)
		plan, err := noLimit.GetUploadPlan(context.Background(), "images/test.jpg", &PresignOptions{MaxBytes: maxBytes})
		if err != nil {
			t.Fatalf("GetUploadPlan() error = %v", err)
		}
		if got := plan.Headers["X-Upload-Max-Bytes"]; got != "1048576" {
			t.Errorf("X-Upload-Max-Bytes = %q, want 1048576", got)
		}
		plan0, err := noLimit.GetUploadPlan(context.Background(), "images/test.jpg", &PresignOptions{})
		if err != nil {
			t.Fatalf("GetUploadPlan() error = %v", err)
		}
		if got := plan0.Headers["X-Upload-Max-Bytes"]; got != "" {
			t.Errorf("X-Upload-Max-Bytes = %q, want empty", got)
		}
	})
}

// TestCOSFormTokenBucketLock 验证 COS form-token 的 bucket 条件在显式配置、
// 标准域名推断与自定义域名三种场景下的行为，避免误锁导致 PostObject 403。
//
// 参数：无
// 返回值：无
// 异常：无
// 使用示例：go test ./component/attachment/remote -run TestCOSFormTokenBucketLock
func TestCOSFormTokenBucketLock(t *testing.T) {
	// cosBucketFromURL 仅识别标准 COS 桶域名，自定义域名返回空
	for _, tc := range []struct {
		url  string
		want string
	}{
		{"https://test-bucket.cos.ap-guangzhou.myqcloud.com", "test-bucket"},
		{"http://test-bucket.cos.ap-guangzhou.myqcloud.com:8080/", "test-bucket"},
		{"https://cdn.example.com", ""},
		{"https://cos.ap-guangzhou.myqcloud.com", ""},
	} {
		if got := cosBucketFromURL(tc.url); got != tc.want {
			t.Errorf("cosBucketFromURL(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}

	// 显式 Bucket + 自定义域名：bucket 条件取显式配置值
	client := mustNewClient(t, TypeCOS, COSConfig(jcbaseGo.COSStruct{
		Url:       "https://cdn.example.com",
		Bucket:    "test-bucket-1250000000",
		SecretId:  "test-secret-id",
		SecretKey: "test-secret-key",
	}))
	plan, err := client.(UploadPlanner).GetUploadPlan(context.Background(), "images/test.jpg",
		&PresignOptions{Mode: UploadModeFormToken})
	if err != nil {
		t.Fatalf("GetUploadPlan() error = %v", err)
	}
	policyDoc, err := base64.StdEncoding.DecodeString(plan.FormFields["policy"])
	if err != nil {
		t.Fatalf("policy is not valid base64: %v", err)
	}
	if !strings.Contains(string(policyDoc), `"bucket":"test-bucket-1250000000"`) {
		t.Errorf("policy conditions missing explicit bucket lock: %s", policyDoc)
	}

	// 仅自定义域名且无 Bucket 配置：不下发 bucket 条件，避免错误桶名导致 403
	client = mustNewClient(t, TypeCOS, COSConfig(jcbaseGo.COSStruct{
		Url:       "https://cdn.example.com",
		SecretId:  "test-secret-id",
		SecretKey: "test-secret-key",
	}))
	plan, err = client.(UploadPlanner).GetUploadPlan(context.Background(), "images/test.jpg",
		&PresignOptions{Mode: UploadModeFormToken})
	if err != nil {
		t.Fatalf("GetUploadPlan() error = %v", err)
	}
	policyDoc, err = base64.StdEncoding.DecodeString(plan.FormFields["policy"])
	if err != nil {
		t.Fatalf("policy is not valid base64: %v", err)
	}
	if strings.Contains(string(policyDoc), `"bucket"`) {
		t.Errorf("policy conditions should omit bucket for custom domain: %s", policyDoc)
	}
}
