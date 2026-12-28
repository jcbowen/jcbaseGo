package remote

import "testing"

// TestFormUploadURL 验证 OSS PostObject 上传域名构造：默认地域域名拼接 bucket 前缀；
// 已携带 bucket 前缀的完整域名（CNAME 解析到 bucket 等场景）不再重复拼接，避免拼出
// bucket.bucket.example.com 这类错误地址。
func TestFormUploadURL(t *testing.T) {
	cases := []struct {
		name     string
		endpoint string
		bucket   string
		want     string
	}{
		{"默认地域域名", "oss-cn-hangzhou.aliyuncs.com", "test-bucket", "https://test-bucket.oss-cn-hangzhou.aliyuncs.com"},
		{"带协议与端口", "http://oss-cn-hangzhou.aliyuncs.com:8080", "test-bucket", "http://test-bucket.oss-cn-hangzhou.aliyuncs.com:8080"},
		{"完整bucket域名", "https://test-bucket.oss-cn-hangzhou.aliyuncs.com", "test-bucket", "https://test-bucket.oss-cn-hangzhou.aliyuncs.com"},
		{"带路径尾缀", "https://test-bucket.oss-cn-hangzhou.aliyuncs.com/", "test-bucket", "https://test-bucket.oss-cn-hangzhou.aliyuncs.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formUploadURL(tc.endpoint, tc.bucket); got != tc.want {
				t.Errorf("formUploadURL(%q, %q) = %q, want %q", tc.endpoint, tc.bucket, got, tc.want)
			}
		})
	}
}
