package attachment

import (
	"testing"

	"github.com/jcbowen/jcbaseGo"
)

// newSelfHostAttachment 构造 selfhost 存储类型的 Attachment 测试实例。
//
// 参数：
//   - t *testing.T: 测试上下文
//   - public bool: SelfHostedStruct.Public 配置值
//   - withRemote bool: 是否传入 RemoteConfig（false 模拟业务端漏传配置）
//
// 返回值：
//   - *Attachment: 测试实例
func newSelfHostAttachment(t *testing.T, public, withRemote bool) *Attachment {
	t.Helper()
	att := &Attachment{
		BaseConfig: &jcbaseGo.AttachmentStruct{
			StorageType:      "selfhost",
			VisitDomain:      "https://cdn.example.com/",
			LocalVisitDomain: "https://localhost:8080/",
		},
	}
	if withRemote {
		att.RemoteConfig = jcbaseGo.SelfHostedStruct{
			BaseURL: "https://self.example.com/", Secret: "test-secret", Public: public,
		}
	}
	return att
}

// TestToMedia_SelfHostPublic 验证 selfhost + Public 开启时拼接免 token 的公有 URL：
// 域名 + 网关前缀 + 相对路径；完整 URL 原样返回；static/ 资源仍走本地域名。
func TestToMedia_SelfHostPublic(t *testing.T) {
	att := newSelfHostAttachment(t, true, true)

	// 相对对象键：VisitDomain + PathPrefix（默认 /attachments/）+ key
	if got := att.ToMedia("images/2026/01/a.png"); got != "https://cdn.example.com/attachments/images/2026/01/a.png" {
		t.Fatalf("ToMedia() = %q", got)
	}
	// 带前导斜杠的键同样处理
	if got := att.ToMedia("/images/a.png"); got != "https://cdn.example.com/attachments/images/a.png" {
		t.Fatalf("ToMedia() = %q", got)
	}
	// 自定义 PathPrefix
	attCustom := newSelfHostAttachment(t, true, true)
	attCustom.RemoteConfig = jcbaseGo.SelfHostedStruct{
		BaseURL: "https://self.example.com/", Secret: "s", Public: true, PathPrefix: "/files/",
	}
	if got := attCustom.ToMedia("images/a.png"); got != "https://cdn.example.com/files/images/a.png" {
		t.Fatalf("ToMedia(custom prefix) = %q", got)
	}
	// 完整 URL：视为最终形态原样返回
	if got := att.ToMedia("https://other.example.com/x.png"); got != "https://other.example.com/x.png" {
		t.Fatalf("ToMedia(full url) = %q", got)
	}
	// static/ 内部资源：不经过签名网关，从 static 段拼接本地域名
	if got := att.ToMedia("static/js/app.js"); got != "https://localhost:8080/static/js/app.js" {
		t.Fatalf("ToMedia(static) = %q", got)
	}
}

// TestToMedia_SelfHostPrivateDegrades 验证 selfhost 私有模式下 ToMedia 降级返回原始路径
// 且不 panic——私有模式拼出的 URL 无签名、必被网关 401 拒绝，组件以日志告警代替 fail-fast，
// 避免模板渲染期一处配置失误打崩整页请求。
func TestToMedia_SelfHostPrivateDegrades(t *testing.T) {
	// Public=false
	att := newSelfHostAttachment(t, false, true)
	if got := att.ToMedia("images/a.png"); got != "images/a.png" {
		t.Fatalf("ToMedia(private) = %q, want degraded raw src", got)
	}
}

// TestToMedia_SelfHostMissingConfigDegrades 验证 selfhost 未传 SelfHostedStruct 形态的
// RemoteConfig 时 ToMedia 降级返回原始路径且不 panic。
func TestToMedia_SelfHostMissingConfigDegrades(t *testing.T) {
	att := newSelfHostAttachment(t, true, false)
	if got := att.ToMedia("images/a.png"); got != "images/a.png" {
		t.Fatalf("ToMedia(without remote config) = %q, want degraded raw src", got)
	}
}
