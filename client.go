package jcbaseGo

// 客户端类型常量（与 jcbaseYii2 src/config/bootstrap.php 的 CLIENT_* 常量逐一对齐）
//
// 对齐说明（2026-12-28）：
//   - 编号 0~22 与 jcbaseYii2 完全一致（含鸿蒙），跨语言项目（PHP/Go）共享同一套枚举值；
//   - 30~49 为自定义客户端保留段（与 Yii2 约定一致，本文件不使用）。

const (
	// ClientUnknown 未知
	ClientUnknown = 0
	// ClientAndroid 安卓 App
	ClientAndroid = 1
	// ClientIOS iOS App
	ClientIOS = 2
	// ClientPC PC 端
	ClientPC = 3
	// ClientH5 H5 移动网页
	ClientH5 = 4
	// ClientWechat 微信公众号
	ClientWechat = 5
	// ClientWechatMiniProgram 微信小程序
	ClientWechatMiniProgram = 6
	// ClientWechatWork 企业微信
	ClientWechatWork = 7
	// ClientAlipay 支付宝
	ClientAlipay = 8
	// ClientAlipayMiniProgram 支付宝小程序
	ClientAlipayMiniProgram = 9
	// ClientBaiduSmartProgram 百度小程序
	ClientBaiduSmartProgram = 10
	// ClientBytedanceMicroApp 字节跳动小程序
	ClientBytedanceMicroApp = 11
	// ClientQuickApp 快应用
	ClientQuickApp = 12
	// ClientQQ QQ
	ClientQQ = 13
	// ClientQQMiniProgram QQ小程序
	ClientQQMiniProgram = 14
	// Client360MiniProgram 360小程序
	Client360MiniProgram = 15
	// ClientKuaishouMiniProgram 快手小程序
	ClientKuaishouMiniProgram = 16
	// ClientFeishu 飞书
	ClientFeishu = 17
	// ClientFeishuMicroApp 飞书小程序
	ClientFeishuMicroApp = 18
	// ClientDingTalk 钉钉
	ClientDingTalk = 19
	// ClientDingTalkMiniProgram 钉钉小程序
	ClientDingTalkMiniProgram = 20
	// ClientJingdongMiniProgram 京东小程序
	ClientJingdongMiniProgram = 21
	// ClientHarmony 鸿蒙（HarmonyOS）App——2026-12-28 双侧同步新增（Go/Yii2 均为 22）
	ClientHarmony = 22
)

// clientNames 客户端类型 → 中文名称映射（对齐 Yii2 CLIENT_LIST）
var clientNames = map[int]string{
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

// ClientName 返回客户端类型的中文显示名
//
// 参数:
//   - clientType: 客户端类型编号（ClientUnknown~ClientHarmony，30~49 自定义段返回"未知"）
//
// 返回值:
//   - string: 中文名称；未注册的编号返回"未知"
//
// 使用示例:
//
//	name := jcbaseGo.ClientName(jcbaseGo.ClientAndroid) // "安卓"
func ClientName(clientType int) string {
	if name, ok := clientNames[clientType]; ok {
		return name
	}
	return clientNames[ClientUnknown]
}
