package jcbaseGo

import "testing"

// TestClientTypeConstants 验证客户端类型常量与 jcbaseYii2 src/config/bootstrap.php
// 的 CLIENT_* 常量数值逐一对齐（跨语言枚举契约，数值漂移会导致下游客户端类型错乱）。
func TestClientTypeConstants(t *testing.T) {
	cases := []struct {
		name  string
		value int
	}{
		{"ClientUnknown", ClientUnknown},
		{"ClientAndroid", ClientAndroid},
		{"ClientIOS", ClientIOS},
		{"ClientPC", ClientPC},
		{"ClientH5", ClientH5},
		{"ClientWechat", ClientWechat},
		{"ClientWechatMiniProgram", ClientWechatMiniProgram},
		{"ClientWechatWork", ClientWechatWork},
		{"ClientAlipay", ClientAlipay},
		{"ClientAlipayMiniProgram", ClientAlipayMiniProgram},
		{"ClientBaiduSmartProgram", ClientBaiduSmartProgram},
		{"ClientBytedanceMicroApp", ClientBytedanceMicroApp},
		{"ClientQuickApp", ClientQuickApp},
		{"ClientQQ", ClientQQ},
		{"ClientQQMiniProgram", ClientQQMiniProgram},
		{"Client360MiniProgram", Client360MiniProgram},
		{"ClientKuaishouMiniProgram", ClientKuaishouMiniProgram},
		{"ClientFeishu", ClientFeishu},
		{"ClientFeishuMicroApp", ClientFeishuMicroApp},
		{"ClientDingTalk", ClientDingTalk},
		{"ClientDingTalkMiniProgram", ClientDingTalkMiniProgram},
		{"ClientJingdongMiniProgram", ClientJingdongMiniProgram},
		{"ClientHarmony", ClientHarmony},
	}

	want := map[string]int{
		"ClientUnknown": 0, "ClientAndroid": 1, "ClientIOS": 2, "ClientPC": 3,
		"ClientH5": 4, "ClientWechat": 5, "ClientWechatMiniProgram": 6, "ClientWechatWork": 7,
		"ClientAlipay": 8, "ClientAlipayMiniProgram": 9, "ClientBaiduSmartProgram": 10,
		"ClientBytedanceMicroApp": 11, "ClientQuickApp": 12, "ClientQQ": 13,
		"ClientQQMiniProgram": 14, "Client360MiniProgram": 15, "ClientKuaishouMiniProgram": 16,
		"ClientFeishu": 17, "ClientFeishuMicroApp": 18, "ClientDingTalk": 19,
		"ClientDingTalkMiniProgram": 20, "ClientJingdongMiniProgram": 21, "ClientHarmony": 22,
	}

	for _, tc := range cases {
		if tc.value != want[tc.name] {
			t.Errorf("%s = %d, want %d（与 Yii2 对齐的数值被改动）", tc.name, tc.value, want[tc.name])
		}
	}
}

// TestClientName 验证客户端类型的中文名称映射及未注册编号的兜底行为。
func TestClientName(t *testing.T) {
	cases := map[int]string{
		ClientUnknown:             "未知",
		ClientAndroid:             "安卓",
		ClientIOS:                 "IOS",
		ClientPC:                  "PC",
		ClientH5:                  "H5",
		ClientWechat:              "微信公众号",
		ClientWechatMiniProgram:   "微信小程序",
		ClientWechatWork:          "企业微信",
		ClientAlipay:              "支付宝",
		ClientAlipayMiniProgram:   "支付宝小程序",
		ClientBaiduSmartProgram:   "百度小程序",
		ClientBytedanceMicroApp:   "字节跳动小程序",
		ClientQuickApp:            "快应用",
		ClientQQ:                  "QQ",
		ClientQQMiniProgram:       "QQ小程序",
		Client360MiniProgram:      "360小程序",
		ClientKuaishouMiniProgram: "快手小程序",
		ClientFeishu:              "飞书",
		ClientFeishuMicroApp:      "飞书小程序",
		ClientDingTalk:            "钉钉",
		ClientDingTalkMiniProgram: "钉钉小程序",
		ClientJingdongMiniProgram: "京东小程序",
		ClientHarmony:             "鸿蒙",
	}

	for clientType, want := range cases {
		if got := ClientName(clientType); got != want {
			t.Errorf("ClientName(%d) = %q, want %q", clientType, got, want)
		}
	}

	// 未注册编号（含 30~49 自定义保留段）兜底返回「未知」
	for _, unknown := range []int{-1, 23, 30, 49, 99} {
		if got := ClientName(unknown); got != "未知" {
			t.Errorf("ClientName(%d) = %q, want 未知", unknown, got)
		}
	}
}
