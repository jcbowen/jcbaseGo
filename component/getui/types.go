package getui

import (
	"fmt"
)

// PushNotification 推送通知内容结构
// 对应个推 API 的 notification 字段
type PushNotification struct {
	Title        string `json:"title"`                   // 通知标题，长度 ≤ 50字
	Body         string `json:"body"`                    // 通知内容，长度 ≤ 256字
	BigText      string `json:"big_text,omitempty"`      // 长文本消息内容，与big_image二选一，长度 ≤ 512字
	BigImage     string `json:"big_image,omitempty"`     // 大图URL地址，与big_text二选一，URL长度 ≤ 1024字
	Logo         string `json:"logo,omitempty"`          // 通知图标名称，包含后缀名，长度 ≤ 64字
	LogoUrl      string `json:"logo_url,omitempty"`      // 通知图标URL地址，长度 ≤ 256字
	ChannelId    string `json:"channel_id,omitempty"`    // 通知渠道id，默认值: Default；也用于VIVO本地通知分类
	ChannelName  string `json:"channel_name,omitempty"`  // 通知渠道名称，默认值: Default
	ChannelLevel int    `json:"channel_level,omitempty"` // 通知渠道重要性，默认值: 3
	SlotType     int    `json:"slot_type,omitempty"`     // 鸿蒙通知渠道类型: 0未知,1社交通信,2服务提醒,3内容咨询,5客服消息，默认值: 3
	ClickType    string `json:"click_type,omitempty"`    // 点击类型: intent/url/payload/payload_custom/startapp/none
	Intent       string `json:"intent,omitempty"`        // 安卓系统点击打开应用特定页面，长度 ≤ 4096字
	Want         string `json:"want,omitempty"`          // 鸿蒙系统点击打开应用特定页面，长度 ≤ 4096字
	Url          string `json:"url,omitempty"`           // 点击类型为url时必填，长度 ≤ 1024字
	Payload      string `json:"payload,omitempty"`       // 点击类型为payload/payload_custom时必填，长度 ≤ 3072字
	NotifyId     int    `json:"notify_id,omitempty"`     // 覆盖任务时使用，范围: 0-2147483647
	RingName     string `json:"ring_name,omitempty"`     // 自定义铃声，文件名不包含后缀名
	BadgeAddNum  int    `json:"badge_add_num,omitempty"` // 角标数字叠加，必须大于0
	BadgeClass   string `json:"badge_class,omitempty"`   // 桌面图标红点展示类，值为应用完整包名；个推通道文档未列出此字段，一般无效，华为角标请经厂商通道 options 设置
	ThreadId     string `json:"thread_id,omitempty"`     // 消息折叠分组
	Category     string `json:"category,omitempty"`      // 个推通道华为消息分类
}

// InferClickType 根据通知内容智能推断 click_type
// 当 ClickType 已显式设置时保持原值不变
//
// 推断规则:
//   - 传了 Url 字段 → "url"
//   - 传了 Intent 或 Want 字段 → "intent"
//   - 传了 Payload 字段 → "payload"
//   - 什么都没传 → "none"
func (n *PushNotification) InferClickType() {
	if n.ClickType != "" {
		return
	}
	switch {
	case n.Url != "":
		n.ClickType = "url"
	case n.Intent != "", n.Want != "":
		n.ClickType = "intent"
	case n.Payload != "":
		n.ClickType = "payload"
	default:
		n.ClickType = "none"
	}
}

// validateClickType 校验 click_type 与对应字段的必填联动
// 文档要求：url 必填 url；intent 必填 intent/want 其一；payload/payload_custom 必填 payload
//
// 返回:
//   - error: 校验失败时的错误信息，nil 表示校验通过
func (n *PushNotification) validateClickType() error {
	switch n.ClickType {
	case "":
		return nil // 未显式设置时不拦截（InferClickType 的推断值必然合法）
	case "url":
		if n.Url == "" {
			return fmt.Errorf("click_type 为 url 时 url 不能为空")
		}
	case "intent":
		if n.Intent == "" && n.Want == "" {
			return fmt.Errorf("click_type 为 intent 时 intent/want 至少填一个")
		}
	case "payload", "payload_custom":
		if n.Payload == "" {
			return fmt.Errorf("click_type 为 %s 时 payload 不能为空", n.ClickType)
		}
	case "none", "startapp":
		return nil
	default:
		return fmt.Errorf("click_type 仅支持 intent/url/payload/payload_custom/startapp/none")
	}
	return nil
}

// PushMessage 推送消息结构
type PushMessage struct {
	Duration     string            `json:"duration,omitempty"`     // 手机端通知展示时间段，毫秒时间戳段，两个时间差必须大于10分钟
	Notification *PushNotification `json:"notification,omitempty"` // 通知内容，与transmission、revoke三选一
	Transmission string            `json:"transmission,omitempty"` // 透传内容，与notification、revoke三选一，长度 ≤ 3072字
	Revoke       *PushRevoke       `json:"revoke,omitempty"`       // 撤回消息时使用，与notification、transmission三选一
}

// Validate 校验推送消息内容
// 根据个推文档，notification、transmission、revoke 必须三选一
//
// 返回:
//   - error: 校验失败时的错误信息，nil 表示校验通过
func (m *PushMessage) Validate() error {
	if m == nil {
		return fmt.Errorf("push_message 不能为空")
	}

	selectedCount := 0
	if m.Notification != nil {
		selectedCount++
	}
	if m.Transmission != "" {
		selectedCount++
	}
	if m.Revoke != nil {
		selectedCount++
	}

	if selectedCount == 0 {
		return fmt.Errorf("push_message 中 notification、transmission、revoke 必须三选一")
	}
	if selectedCount > 1 {
		return fmt.Errorf("push_message 中 notification、transmission、revoke 只能选一个")
	}

	// click_type 与对应字段的必填联动校验
	if m.Notification != nil {
		if err := m.Notification.validateClickType(); err != nil {
			return err
		}
	}
	return nil
}

// PushRevoke 撤回消息参数
type PushRevoke struct {
	OldTaskId string `json:"old_task_id"`     // 需要撤回的taskId
	Force     bool   `json:"force,omitempty"` // 未找到对应taskId时，是否撤回该appId下所有通知
}

// PushChannel 厂商推送通道参数（离线推送）
type PushChannel struct {
	Ios     *IosChannel     `json:"ios,omitempty"`     // iOS推送参数
	Android *AndroidChannel `json:"android,omitempty"` // Android厂商推送参数
	Mp      *MpChannel      `json:"mp,omitempty"`      // 小程序通道推送消息内容，只支持透传消息
	Harmony *HarmonyChannel `json:"harmony,omitempty"` // 鸿蒙通道离线推送消息内容
}

// MpChannel 小程序通道推送消息内容（只支持透传消息）
type MpChannel struct {
	Transmission string `json:"transmission,omitempty"` // 透传消息内容
}

// HarmonyChannel 鸿蒙通道离线推送消息内容
type HarmonyChannel struct {
	Notification *HarmonyNotification `json:"notification,omitempty"` // 鸿蒙通知内容
}

// HarmonyNotification 鸿蒙通知内容
type HarmonyNotification struct {
	Title       string `json:"title,omitempty"`         // 鸿蒙通知标题
	Body        string `json:"body,omitempty"`          // 鸿蒙通知内容
	Category    string `json:"category,omitempty"`      // 鸿蒙华为通知消息类别
	ClickType   string `json:"click_type,omitempty"`    // 点击类型，如startapp/intent/url/payload/payload_custom/none
	Want        string `json:"want,omitempty"`          // 鸿蒙系统点击打开应用特定页面，click_type为intent时必填，长度 ≤ 4096字
	Url         string `json:"url,omitempty"`           // 点击类型为url时必填，长度 ≤ 1024字
	Payload     string `json:"payload,omitempty"`       // 点击类型为payload/payload_custom时必填，长度 ≤ 3072字
	NotifyId    int    `json:"notify_id,omitempty"`     // 覆盖任务时使用，范围: 0-2147483647
	BadgeAddNum int    `json:"badge_add_num,omitempty"` // 角标数字叠加，必须大于0
	RingName    string `json:"ring_name,omitempty"`     // 自定义铃声，文件名不包含后缀名
}

// IosChannel iOS推送参数
type IosChannel struct {
	Type           string          `json:"type,omitempty"`             // 推送类型: notify/voip/liveactivity/controls
	LaId           string          `json:"laId,omitempty"`             // 灵动岛ID，更新或结束灵动岛时需要
	ControlsId     string          `json:"controls-id,omitempty"`      // 组件id，type为controls时必填
	Aps            *IosAps         `json:"aps,omitempty"`              // APNs通知内容
	AutoBadge      string          `json:"auto_badge,omitempty"`       // 自动角标，如"+1"、"-1"、"1"
	Payload        string          `json:"payload,omitempty"`          // 自定义数据，非组件推送时必填
	Multimedia     []IosMultimedia `json:"multimedia,omitempty"`       // 多媒体设置
	ApnsCollapseId string          `json:"apns-collapse-id,omitempty"` // 使用相同的值可以覆盖之前的消息
}

// IosAps APNs通知内容
type IosAps struct {
	Alert             *IosAlert `json:"alert,omitempty"`              // 通知文本
	ContentAvailable  int       `json:"content-available,omitempty"`  // 静默推送标识，0普通通知，1静默推送
	Sound             string    `json:"sound,omitempty"`              // 通知声音，default为系统铃声
	Category          string    `json:"category,omitempty"`           // 触发特定的action和button显示
	ThreadId          string    `json:"thread-id,omitempty"`          // iOS通知分组，仅支持iOS 12.0以上
	Timestamp         int       `json:"timestamp,omitempty"`          // 灵动岛推送时间戳，秒级10位
	Event             string    `json:"event,omitempty"`              // 灵动岛事件: start/update/end
	AttributesType    string    `json:"attributes-type,omitempty"`    // 灵动岛属性类型，创建时填写
	Badge             int       `json:"badge,omitempty"`              // iOS角标数字
	InterruptionLevel string    `json:"interruption-level,omitempty"` // 通知中断级别，iOS 15+: passive/active/time-sensitive/critical
	RelevanceScore    float64   `json:"relevance-score,omitempty"`    // 相关性分数，iOS 15+, 范围0.0-1.0
	FilterCriteria    string    `json:"filter-criteria,omitempty"`    // 相关性过滤条件
	DismissalDate     int       `json:"dismissal-date,omitempty"`     // 灵动岛关闭时间戳，秒级10位
}

// IosAlert iOS通知文本
type IosAlert struct {
	Title        string   `json:"title,omitempty"`          // 标题
	Body         string   `json:"body,omitempty"`           // 内容
	Subtitle     string   `json:"subtitle,omitempty"`       // 副标题
	TitleLocKey  string   `json:"title-loc-key,omitempty"`  // 标题本地化key
	TitleLocArgs []string `json:"title-loc-args,omitempty"` // 标题本地化参数
	LocKey       string   `json:"loc-key,omitempty"`        // 内容本地化key
	LocArgs      []string `json:"loc-args,omitempty"`       // 内容本地化参数
	LaunchImage  string   `json:"launch-image,omitempty"`   // 启动图片文件名
}

// IosMultimedia iOS多媒体设置
type IosMultimedia struct {
	Url      string `json:"url,omitempty"`       // 多媒体资源地址
	Type     int    `json:"type,omitempty"`      // 资源类型: 1图片,2音频,3视频
	OnlyWifi bool   `json:"only_wifi,omitempty"` // 是否仅在WiFi下加载
}

// AndroidChannel Android厂商推送参数
type AndroidChannel struct {
	Ups *AndroidUps `json:"ups,omitempty"` // 厂商通知包裹层
}

// AndroidUps Android厂商通知包裹层
type AndroidUps struct {
	Notification *AndroidNotification         `json:"notification,omitempty"` // 厂商通知内容
	Options      map[string]map[string]string `json:"options,omitempty"`      // 厂商特定选项，如小米channel_id
}

// AndroidNotification Android厂商通知内容
type AndroidNotification struct {
	Title        string `json:"title,omitempty"`         // 标题
	Body         string `json:"body,omitempty"`          // 内容
	BigText      string `json:"big_text,omitempty"`      // 长文本消息内容，与big_image二选一
	BigImage     string `json:"big_image,omitempty"`     // 大图URL地址，与big_text二选一
	Logo         string `json:"logo,omitempty"`          // 通知图标名称，包含后缀名
	LogoUrl      string `json:"logo_url,omitempty"`      // 通知图标URL地址
	ChannelName  string `json:"channel_name,omitempty"`  // 通知渠道名称
	ChannelLevel int    `json:"channel_level,omitempty"` // 通知渠道重要性
	ClickType    string `json:"click_type,omitempty"`    // 点击类型: intent/url/payload/payload_custom/startapp/none
	Intent       string `json:"intent,omitempty"`        // 安卓系统点击打开应用特定页面，长度 ≤ 4096字
	Url          string `json:"url,omitempty"`           // 点击类型为url时必填，长度 ≤ 1024字
	Payload      string `json:"payload,omitempty"`       // 点击类型为payload/payload_custom时必填，长度 ≤ 3072字
	NotifyId     int    `json:"notify_id,omitempty"`     // 覆盖任务时使用，范围: 0-2147483647
	RingName     string `json:"ring_name,omitempty"`     // 自定义铃声，文件名不包含后缀名
	BadgeAddNum  int    `json:"badge_add_num,omitempty"` // 角标数字叠加，必须大于0
	BadgeClass   string `json:"badge_class,omitempty"`   // 桌面图标红点展示类，值为应用完整包名；个推通道文档未列出此字段，一般无效，华为角标请经厂商通道 options 设置
	Badge        string `json:"badge,omitempty"`         // 角标数字，可设置固定值或自动增减如"+1"、"-1"
	ThreadId     string `json:"thread_id,omitempty"`     // 消息折叠分组
	Category     string `json:"category,omitempty"`      // 华为消息分类
	Sound        string `json:"sound,omitempty"`         // 自定义铃声，包含后缀名的完整文件名
	Importance   string `json:"importance,omitempty"`    // 通知重要性: LOW/NORMAL/HIGH
	Style        int    `json:"style,omitempty"`         // 通知样式: 0标准,1大图,2长文本
	SmallIcon    string `json:"small_icon,omitempty"`    // 小图标名称
	LargeIcon    string `json:"large_icon,omitempty"`    // 大图标URL地址
	IconColor    string `json:"icon_color,omitempty"`    // 图标颜色
	Foreground   bool   `json:"foreground,omitempty"`    // 是否前台展示
}

// PushSettings 推送设置结构
// 对应个推文档 settings 参数: https://docs.getui.com/getui/server/rest_v2/common_args/
type PushSettings struct {
	Ttl                int           `json:"ttl,omitempty"`                  // 消息有效期（毫秒），-1表示不设离线，最大3天，默认值: 7200000(2小时)
	Strategy           *PushStrategy `json:"strategy,omitempty"`             // 厂商通道策略
	Speed              int           `json:"speed,omitempty"`                // 定速推送（条/秒），0表示不限速
	ScheduleTime       int64         `json:"schedule_time,omitempty"`        // 定时推送时间（毫秒时间戳），必须是7天内的时间
	CustomCallback     string        `json:"custom_callback,omitempty"`      // 自定义回执字段，用于自定义消息标识
	FilterNotifyOff    bool          `json:"filter_notify_off,omitempty"`    // 是否过滤通知关闭用户，默认不过滤
	ActiveDays         int           `json:"active_days,omitempty"`          // 厂商智能配额策略-用户连续活跃天数，限制3~15天，默认值: 7
	NeedBackup         bool          `json:"need_backup,omitempty"`          // 厂商智能配额策略-是否需要兜底，默认不需要
	ActivateFilterDay  int           `json:"activate_filter_day,omitempty"`  // 活跃行为的自定义天数，限制1~90
	ActivateFilterType int           `json:"activate_filter_type,omitempty"` // 活跃行为的类型，1表示活跃，-1表示非活跃
	TestMode           bool          `json:"test_mode,omitempty"`            // 测试模式推送，仅推送至应用已添加的测试设备（VIP 功能）
}

// Validate 校验推送设置参数
//
// 返回:
//   - error: 校验失败时的错误信息，nil 表示校验通过
func (s *PushSettings) Validate() error {
	if s == nil {
		return nil
	}

	// 校验 ttl: -1 ～ 3 * 24 * 3600 * 1000(3天)
	if s.Ttl != 0 {
		maxTtl := 3 * 24 * 3600 * 1000
		if s.Ttl < -1 || s.Ttl > maxTtl {
			return fmt.Errorf("ttl 必须在 -1 到 %d 之间", maxTtl)
		}
	}

	// 校验 schedule_time: 必须是7天内的时间
	if s.ScheduleTime > 0 {
		now := timeNowUnixMilli()
		sevenDays := int64(7 * 24 * 3600 * 1000)
		if s.ScheduleTime < now {
			return fmt.Errorf("schedule_time 不能是过去的时间")
		}
		if s.ScheduleTime > now+sevenDays {
			return fmt.Errorf("schedule_time 必须是7天内的时间")
		}
	}

	// 校验 active_days: 3~15天
	if s.ActiveDays != 0 {
		if s.ActiveDays < 3 || s.ActiveDays > 15 {
			return fmt.Errorf("active_days 必须在 3~15 之间")
		}
	}

	// 校验 activate_filter_day: 1~90
	if s.ActivateFilterDay != 0 {
		if s.ActivateFilterDay < 1 || s.ActivateFilterDay > 90 {
			return fmt.Errorf("activate_filter_day 必须在 1~90 之间")
		}
	}

	// 校验 activate_filter_type: 1 或 -1
	if s.ActivateFilterType != 0 {
		if s.ActivateFilterType != 1 && s.ActivateFilterType != -1 {
			return fmt.Errorf("activate_filter_type 必须是 1(活跃) 或 -1(非活跃)")
		}
	}
	return nil
}

// PushStrategy 厂商通道策略
type PushStrategy struct {
	Default int `json:"default,omitempty"` // 默认所有通道策略: 1在线个推离线厂商,2只厂商,3只个推,4优先厂商失败转个推
	Ios     int `json:"ios,omitempty"`     // iOS通道策略，建议填写2或4
	Hw      int `json:"hw,omitempty"`      // 华为通道策略
	Ho      int `json:"ho,omitempty"`      // 荣耀通道策略
	Xm      int `json:"xm,omitempty"`      // 小米通道策略，支持1-4和6
	Vv      int `json:"vv,omitempty"`      // vivo通道策略，支持1-4和6
	Op      int `json:"op,omitempty"`      // oppo通道策略，支持1-4和6
	Opg     int `json:"opg,omitempty"`     // oppo海外通道策略
	Mz      int `json:"mz,omitempty"`      // 魅族通道策略，支持1-4和6
	Hoshw   int `json:"hoshw,omitempty"`   // 鸿蒙华为通道策略
	St      int `json:"st,omitempty"`      // 锤子/坚果通道策略
	Wx      int `json:"wx,omitempty"`      // 微信通道策略
}

// PushTarget 推送目标结构（CID单推）
type PushTarget struct {
	Cid []string `json:"cid,omitempty"` // 个推CID数组（只能填一个）
}

// PushRequest CID单推请求结构
type PushRequest struct {
	RequestId   string        `json:"request_id"`             // 请求ID，用于幂等控制（必填，10-32位）
	GroupName   string        `json:"group_name,omitempty"`   // 任务组名
	Audience    *PushTarget   `json:"audience"`               // 推送目标
	PushMessage *PushMessage  `json:"push_message"`           // 推送消息
	PushChannel *PushChannel  `json:"push_channel,omitempty"` // 厂商推送参数
	Settings    *PushSettings `json:"settings,omitempty"`     // 推送设置
}

// PushSingleResponse 单推响应结构
// 对应文档返回格式: {"code":0,"msg":"","data":{"$taskid":{"$cid":"$status"}}}
type PushSingleResponse struct {
	Code int                          `json:"code"`
	Msg  string                       `json:"msg"`
	Data map[string]map[string]string `json:"data"` // key: taskid, value: map[cid]status
}

// GetPushResult 从响应中获取推送结果
//
// 返回:
//   - taskId: 任务ID
//   - cid: 目标CID
//   - status: 推送状态
//   - ok: 是否获取成功
func (r *PushSingleResponse) GetPushResult() (taskId, cid, status string, ok bool) {
	for tid, cidMap := range r.Data {
		for c, s := range cidMap {
			return tid, c, s, true
		}
	}
	return "", "", "", false
}

// CreateMessageResponse 创建消息响应结构
type CreateMessageResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		TaskId string `json:"taskid"` // 任务ID
	} `json:"data"`
}

// PushListResponse 批量推响应结构
type PushListResponse struct {
	Code int                          `json:"code"`
	Msg  string                       `json:"msg"`
	Data map[string]map[string]string `json:"data"` // key: taskid, value: map[cid]status
}

// GetPushResult 从响应中获取批量推结果
//
// 返回:
//   - taskId: 任务ID
//   - results: map[cid]status 推送结果
//   - ok: 是否获取成功
func (r *PushListResponse) GetPushResult() (taskId string, results map[string]string, ok bool) {
	for tid, cidMap := range r.Data {
		return tid, cidMap, true
	}
	return "", nil, false
}

// PushListRequest 批量推请求结构
type PushListRequest struct {
	Audience *PushListAudience `json:"audience"`           // 推送目标列表
	TaskId   string            `json:"taskid"`             // 创建消息返回的任务ID
	IsAsync  bool              `json:"is_async,omitempty"` // 是否异步推送
}

// PushListAudience 批量推目标结构
// 注意: cid、smart_crowd_task_id、crowd_id 必须三选一
type PushListAudience struct {
	Cid              []string `json:"cid,omitempty"`                 // CID列表（≤200）
	SmartCrowdTaskId string   `json:"smart_crowd_task_id,omitempty"` // 文案圈人任务ID
	CrowdId          string   `json:"crowd_id,omitempty"`            // 用户群ID
}

// Validate 校验批量推目标参数
//
// 返回:
//   - error: 校验失败时的错误信息，nil 表示校验通过
func (a *PushListAudience) Validate() error {
	if a == nil {
		return fmt.Errorf("audience 不能为空")
	}

	selectedCount := 0
	if len(a.Cid) > 0 {
		selectedCount++
	}
	if a.SmartCrowdTaskId != "" {
		selectedCount++
	}
	if a.CrowdId != "" {
		selectedCount++
	}

	if selectedCount == 0 {
		return fmt.Errorf("cid、smart_crowd_task_id、crowd_id 必须三选一")
	}
	if selectedCount > 1 {
		return fmt.Errorf("cid、smart_crowd_task_id、crowd_id 只能选一个")
	}

	// 选了 cid 时校验长度
	if len(a.Cid) > 200 {
		return fmt.Errorf("cid 列表长度不能超过200")
	}
	return nil
}

// CreateMessageRequest 创建消息请求结构
type CreateMessageRequest struct {
	GroupName   string        `json:"group_name,omitempty"`   // 任务组名
	PushMessage *PushMessage  `json:"push_message"`           // 推送消息
	PushChannel *PushChannel  `json:"push_channel,omitempty"` // 厂商推送参数
	Settings    *PushSettings `json:"settings,omitempty"`     // 推送设置
}
