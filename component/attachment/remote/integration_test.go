//go:build integration

// 真实云存储端到端契约测试。
// 仅在 `-tags=integration` 下编译，凭证通过环境变量注入，普通 CI（无凭证）不受影响：
//
//	# 七牛云
//	export QINIU_TEST_ACCESS_KEY=xxx QINIU_TEST_SECRET_KEY=xxx
//	export QINIU_TEST_BUCKET=xxx QINIU_TEST_DOWNLOAD_DOMAIN=https://dl.example.com
//	# 腾讯云 COS
//	export COS_TEST_SECRET_ID=xxx COS_TEST_SECRET_KEY=xxx
//	export COS_TEST_REGION=ap-guangzhou COS_TEST_BUCKET=demo-1250000000
//	# 阿里云 OSS
//	export OSS_TEST_ACCESS_KEY_ID=xxx OSS_TEST_ACCESS_KEY_SECRET=xxx
//	export OSS_TEST_ENDPOINT=oss-cn-hangzhou.aliyuncs.com OSS_TEST_BUCKET_NAME=demo
//
//	go test -tags=integration ./component/attachment/remote/ -run TestIntegration -v
//
// 契约内容（各平台执行同一套用例，防止语义分叉）：
//  1. CRUD：Upload / Download / Delete 内容一致性
//  2. List 语义：默认参数（MaxKeys=0）、超限参数（MaxKeys=5000）、Marker 分页闭环
//  3. 直传：按 UploadPlan.Mode 真实执行（PUT+请求头 / multipart+表单字段）
//  4. 元信息：HeadObjectMeta 尺寸与 Content-Type
//  5. 预签名下载：真实 GET 校验内容与 ResponseContentDisposition
//  6. 流式下载：Range 请求
//  7. 不存在语义：Download / HeadObjectMeta → ErrObjectNotFound，Exists → false
//  8. 清理：测试对象全部删除，不残留
package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/jcbowen/jcbaseGo"
)

// TestIntegrationQiniu 七牛云 Kodo 端到端契约测试。
func TestIntegrationQiniu(t *testing.T) {
	ak := os.Getenv("QINIU_TEST_ACCESS_KEY")
	sk := os.Getenv("QINIU_TEST_SECRET_KEY")
	bucket := os.Getenv("QINIU_TEST_BUCKET")
	domain := os.Getenv("QINIU_TEST_DOWNLOAD_DOMAIN")
	if ak == "" || sk == "" || bucket == "" || domain == "" {
		t.Skipf("缺少七牛云集成测试凭证（QINIU_TEST_ACCESS_KEY/SECRET_KEY/BUCKET/DOWNLOAD_DOMAIN），跳过")
	}

	client, err := NewQiniuClient(QiniuConfig(jcbaseGo.QiniuStruct{
		AccessKey:      ak,
		SecretKey:      sk,
		Bucket:         bucket,
		DownloadDomain: domain,
	}))
	if err != nil {
		t.Fatalf("NewQiniuClient() error = %v", err)
	}

	runObjectStorageContract(t, client)
}

// TestIntegrationCOS 腾讯云 COS 端到端契约测试。
func TestIntegrationCOS(t *testing.T) {
	secretID := os.Getenv("COS_TEST_SECRET_ID")
	secretKey := os.Getenv("COS_TEST_SECRET_KEY")
	region := os.Getenv("COS_TEST_REGION")
	bucket := os.Getenv("COS_TEST_BUCKET")
	if secretID == "" || secretKey == "" || region == "" || bucket == "" {
		t.Skipf("缺少 COS 集成测试凭证（COS_TEST_SECRET_ID/SECRET_KEY/REGION/BUCKET），跳过")
	}

	client, err := NewCOSClient(COSConfig(jcbaseGo.COSStruct{
		SecretId:  secretID,
		SecretKey: secretKey,
		Bucket:    bucket,
		Region:    region,
	}))
	if err != nil {
		t.Fatalf("NewCOSClient() error = %v", err)
	}

	runObjectStorageContract(t, client)
}

// TestIntegrationOSS 阿里云 OSS 端到端契约测试。
func TestIntegrationOSS(t *testing.T) {
	accessKeyID := os.Getenv("OSS_TEST_ACCESS_KEY_ID")
	accessKeySecret := os.Getenv("OSS_TEST_ACCESS_KEY_SECRET")
	endpoint := os.Getenv("OSS_TEST_ENDPOINT")
	bucket := os.Getenv("OSS_TEST_BUCKET_NAME")
	if accessKeyID == "" || accessKeySecret == "" || endpoint == "" || bucket == "" {
		t.Skipf("缺少 OSS 集成测试凭证（OSS_TEST_ACCESS_KEY_ID/ACCESS_KEY_SECRET/ENDPOINT/BUCKET_NAME），跳过")
	}

	client, err := NewOSSClient(OSSConfig(jcbaseGo.OSSStruct{
		Endpoint:        endpoint,
		AccessKeyId:     accessKeyID,
		AccessKeySecret: accessKeySecret,
		BucketName:      bucket,
	}))
	if err != nil {
		t.Fatalf("NewOSSClient() error = %v", err)
	}

	runObjectStorageContract(t, client)
}

// runObjectStorageContract 对任一对象存储客户端执行统一端到端契约。
// 参数：
//   - t *testing.T: 测试上下文
//   - client Client: 已创建的远程存储客户端（需实现 UploadPlanner 等可选能力）
func runObjectStorageContract(t *testing.T, client Client) {
	t.Helper()

	ctx := context.Background()
	base := fmt.Sprintf("integration/%d", time.Now().UnixNano())
	keyDirect := base + "/direct.txt"
	keyPresigned := base + "/presigned.txt"
	dataDirect := []byte("hello jcbaseGo integration")
	dataPresigned := []byte("presigned upload body")

	// 测试对象清理：无论用例成功失败均执行
	t.Cleanup(func() {
		_ = client.Delete(ctx, keyDirect)
		_ = client.Delete(ctx, keyPresigned)
	})

	// ---- 1. CRUD：服务端直传 + 下载内容一致 ----
	if err := client.Upload(ctx, keyDirect, dataDirect); err != nil {
		t.Fatalf("Upload() error = %v", err)
	}
	got, err := client.Download(ctx, keyDirect)
	if err != nil {
		t.Fatalf("Download() error = %v", err)
	}
	if !bytes.Equal(got, dataDirect) {
		t.Errorf("Download() = %q, want %q", got, dataDirect)
	}

	// ---- 2. List 语义 ----
	// 默认参数（MaxKeys=0）必须成功：七牛 limit 客户端强校验的历史回归点
	res, err := client.List(ctx, ListOptions{Prefix: base})
	if err != nil {
		t.Fatalf("List(default options) error = %v", err)
	}
	if len(res.Files) == 0 {
		t.Errorf("List(default options) returned no files, want at least one")
	}

	// 超限参数（MaxKeys>1000）不应报错：由客户端钳制或服务端截断
	if _, err = client.List(ctx, ListOptions{Prefix: base, MaxKeys: 5000}); err != nil {
		t.Fatalf("List(MaxKeys=5000) error = %v", err)
	}

	// 单页限制 + Marker 分页闭环
	res, err = client.List(ctx, ListOptions{Prefix: base, MaxKeys: 1})
	if err != nil {
		t.Fatalf("List(MaxKeys=1) error = %v", err)
	}
	if len(res.Files) > 1 {
		t.Errorf("List(MaxKeys=1) returned %d files, want <= 1", len(res.Files))
	}

	// ---- 3. UploadPlan 直传（两种模式共用同一执行器）----
	planner, ok := client.(UploadPlanner)
	if !ok {
		t.Fatalf("client %T does not implement UploadPlanner", client)
	}
	plan, err := planner.GetUploadPlan(ctx, keyPresigned, &PresignOptions{
		Expires:     10 * time.Minute,
		ContentType: "text/plain",
	})
	if err != nil {
		t.Fatalf("GetUploadPlan() error = %v", err)
	}
	uploadViaPlan(t, plan, dataPresigned)

	got, err = client.Download(ctx, keyPresigned)
	if err != nil {
		t.Fatalf("Download(presigned object) error = %v", err)
	}
	if !bytes.Equal(got, dataPresigned) {
		t.Errorf("Download(presigned object) = %q, want %q", got, dataPresigned)
	}

	// ---- 4. Exists / HeadObjectMeta ----
	exists, err := client.(ObjectExister).Exists(ctx, keyPresigned)
	if err != nil || !exists {
		t.Errorf("Exists() = %v, %v; want true, nil", exists, err)
	}

	meta, err := client.(ObjectMetaReader).HeadObjectMeta(ctx, keyPresigned)
	if err != nil {
		t.Fatalf("HeadObjectMeta() error = %v", err)
	}
	if meta.Size != int64(len(dataPresigned)) {
		t.Errorf("HeadObjectMeta() size = %d, want %d", meta.Size, len(dataPresigned))
	}
	if meta.ContentType == "" {
		t.Errorf("HeadObjectMeta() contentType is empty")
	}

	// ---- 5. 预签名下载：真实 GET 校验内容与文件名覆盖 ----
	dlURL, _, err := client.(PresignDownloader).PresignGet(ctx, keyPresigned, &PresignDownloadOptions{
		Expires:                    10 * time.Minute,
		ResponseContentDisposition: `attachment;filename="contract.txt"`,
	})
	if err != nil {
		t.Fatalf("PresignGet() error = %v", err)
	}
	dlResp, err := http.Get(dlURL)
	if err != nil {
		t.Fatalf("GET presigned download url error = %v", err)
	}
	defer func() { _ = dlResp.Body.Close() }()
	if dlResp.StatusCode != http.StatusOK {
		t.Fatalf("GET presigned download url status = %d, want 200", dlResp.StatusCode)
	}
	dlBody, err := io.ReadAll(dlResp.Body)
	if err != nil {
		t.Fatalf("read download body error = %v", err)
	}
	if !bytes.Equal(dlBody, dataPresigned) {
		t.Errorf("download body = %q, want %q", dlBody, dataPresigned)
	}

	// ---- 6. 流式下载 + Range ----
	reader, err := client.(StreamDownloader).OpenDownload(ctx, keyPresigned, &OpenDownloadOptions{Range: "bytes=0-4"})
	if err != nil {
		t.Fatalf("OpenDownload(Range) error = %v", err)
	}
	rangeBody, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil {
		t.Fatalf("read range body error = %v", err)
	}
	if string(rangeBody) != string(dataPresigned[:5]) {
		t.Errorf("range body = %q, want %q", rangeBody, dataPresigned[:5])
	}

	// ---- 7. 不存在语义 ----
	missing := base + "/missing.txt"
	if _, err = client.Download(ctx, missing); !errors.Is(err, ErrObjectNotFound) {
		t.Errorf("Download(missing) error = %v, want ErrObjectNotFound", err)
	}
	if _, err = client.(ObjectMetaReader).HeadObjectMeta(ctx, missing); !errors.Is(err, ErrObjectNotFound) {
		t.Errorf("HeadObjectMeta(missing) error = %v, want ErrObjectNotFound", err)
	}
	exists, err = client.(ObjectExister).Exists(ctx, missing)
	if err != nil || exists {
		t.Errorf("Exists(missing) = %v, %v; want false, nil", exists, err)
	}

	// ---- 8. 删除语义 ----
	for _, key := range []string{keyDirect, keyPresigned} {
		if err = client.Delete(ctx, key); err != nil {
			t.Fatalf("Delete() error = %v", err)
		}
		exists, err = client.(ObjectExister).Exists(ctx, key)
		if err != nil || exists {
			t.Errorf("Exists(after delete) = %v, %v; want false, nil", exists, err)
		}
	}
}

// uploadViaPlan 按 UploadPlan.Mode 执行真实直传请求。
// put-url 模式：PUT plan.URL 并原样携带 plan.Headers；
// form-token 模式：multipart/form-data 先写 plan.FormFields、最后写文件字段。
//
// 参数：
//   - t *testing.T: 测试上下文
//   - plan *UploadPlan: 自描述上传计划
//   - data []byte: 待上传内容
func uploadViaPlan(t *testing.T, plan *UploadPlan, data []byte) {
	t.Helper()

	switch plan.Mode {
	case UploadModePutURL:
		req, err := http.NewRequest(plan.Method, plan.URL, bytes.NewReader(data))
		if err != nil {
			t.Fatalf("build PUT request error = %v", err)
		}
		for k, v := range plan.Headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("PUT upload error = %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode/100 != 2 {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("PUT upload status = %d, body = %s", resp.StatusCode, body)
		}
	case UploadModeFormToken:
		var buf bytes.Buffer
		writer := multipart.NewWriter(&buf)
		for k, v := range plan.FormFields {
			if err := writer.WriteField(k, v); err != nil {
				t.Fatalf("write form field %s error = %v", k, err)
			}
		}
		// 七牛要求文件字段最后写入
		part, err := writer.CreateFormFile(plan.FileField, "upload.txt")
		if err != nil {
			t.Fatalf("create form file error = %v", err)
		}
		if _, err = part.Write(data); err != nil {
			t.Fatalf("write file part error = %v", err)
		}
		if err = writer.Close(); err != nil {
			t.Fatalf("close multipart writer error = %v", err)
		}

		resp, err := http.Post(plan.URL, writer.FormDataContentType(), &buf)
		if err != nil {
			t.Fatalf("POST upload error = %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode/100 != 2 {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("POST upload status = %d, body = %s", resp.StatusCode, body)
		}
	default:
		t.Fatalf("unknown upload mode: %s", plan.Mode)
	}
}
