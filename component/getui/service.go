package getui

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sync/atomic"
	"time"
)

const (
	pushSinglePath    = "/%s/push/single/cid"   // CID单推路径
	pushCreateMsgPath = "/%s/push/list/message" // 创建消息路径
	pushListPath      = "/%s/push/list/cid"     // CID批量推路径
)

// groupNameRegex 任务组名校验正则
// 根据个推文档，group_name 只能包含数字、字母、横杠、下划线
var groupNameRegex = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// requestIdCounter 请求ID原子计数器，避免同一毫秒内生成重复的 request_id
var requestIdCounter uint32

// timeNowUnixMilli 当前毫秒时间戳（独立函数便于测试）
func timeNowUnixMilli() int64 {
	return time.Now().UnixMilli()
}

// Service 个推推送服务
// 在 Client 之上封装推送 API 的业务逻辑与参数校验
type Service struct {
	client *Client
}

// NewService 创建个推推送服务
//
// 参数:
//   - client: 个推客户端，不能为空
//
// 返回:
//   - *Service: 服务实例
//
// 使用示例:
//
//	client := getui.NewClient(cfg, nil, nil)
//	svc := getui.NewService(client)
//	svc.PushToSingleSimple(cid, "标题", "内容", "", 0, nil, nil)
func NewService(client *Client) *Service {
	return &Service{client: client}
}

// generateRequestId 生成请求ID
// 根据个推文档，request_id 长度需在 10-32 位之间
//
// 返回:
//   - string: 格式为 req_毫秒时间戳_计数器 的请求ID
func generateRequestId() string {
	counter := atomic.AddUint32(&requestIdCounter, 1)
	return fmt.Sprintf("req_%d_%d", timeNowUnixMilli(), counter)
}

// validateGroupName 校验任务组名
// 根据个推文档，group_name 长度限制100字符，且只能含有数字、字母、横杠、下划线
//
// 参数:
//   - groupName: 任务组名
//
// 返回:
//   - error: 校验失败时的错误信息，nil 表示校验通过
func validateGroupName(groupName string) error {
	if groupName == "" {
		return nil
	}
	if len(groupName) > 100 {
		return fmt.Errorf("group_name 长度不能超过100字符")
	}
	if !groupNameRegex.MatchString(groupName) {
		return fmt.Errorf("group_name 只能包含数字、字母、横杠、下划线")
	}
	return nil
}

// PushToSingle 执行 CID 单推
// 向单个用户推送消息
//
// 参数:
//   - cid: 目标用户的个推CID
//   - requestId: 请求ID，用于幂等控制（必填，10-32位之间）
//   - groupName: 任务组名（可选）
//   - message: 推送消息内容
//   - pushChannel: 厂商推送通道参数（可选）
//   - settings: 推送设置（可选）
//
// 返回:
//   - *PushSingleResponse: 单推响应结果
//   - error: 推送失败时的错误信息
//
// 使用示例:
//
//	resp, err := svc.PushToSingle(cid, generateRequestId(), "", &getui.PushMessage{
//	    Notification: &getui.PushNotification{Title: "标题", Body: "内容"},
//	}, nil, nil)
func (s *Service) PushToSingle(cid, requestId, groupName string, message *PushMessage, pushChannel *PushChannel, settings *PushSettings) (*PushSingleResponse, error) {
	if len(requestId) < 10 || len(requestId) > 32 {
		return nil, fmt.Errorf("request_id 长度需在10-32位之间")
	}
	if err := validateGroupName(groupName); err != nil {
		return nil, err
	}
	if err := message.Validate(); err != nil {
		return nil, err
	}
	if err := settings.Validate(); err != nil {
		return nil, err
	}

	req := &PushRequest{
		RequestId:   requestId,
		GroupName:   groupName,
		Audience:    &PushTarget{Cid: []string{cid}},
		PushMessage: message,
		PushChannel: pushChannel,
		Settings:    settings,
	}

	respBody, err := s.client.DoAuthRequest("POST", pushSinglePath, req)
	if err != nil {
		return nil, fmt.Errorf("单推请求失败: %w", err)
	}

	var resp PushSingleResponse
	if err := json.Unmarshal(respBody, &resp); err != nil {
		return nil, fmt.Errorf("解析单推响应失败: %w", err)
	}
	if resp.Code != 0 {
		return nil, fmt.Errorf("单推失败: code=%d, msg=%s", resp.Code, resp.Msg)
	}
	return &resp, nil
}

// PushToSingleSimple 简化版单推
// 快速向单个用户发送通知栏消息，自动推断 click_type；
// 未传厂商通道且设置了角标时，自动构建三平台默认厂商通道
//
// 参数:
//   - cid: 目标用户的个推CID
//   - title: 通知标题
//   - body: 通知内容
//   - payload: 自定义透传内容（JSON字符串），点击通知后由客户端解析
//   - badge: 角标数字，大于0时生效
//   - pushChannel: 厂商推送通道参数（可选）
//   - settings: 推送设置（可选）
//
// 返回:
//   - *PushSingleResponse: 单推响应结果
//   - error: 推送失败时的错误信息
//
// 使用示例:
//
//	svc.PushToSingleSimple(cid, "血压提醒", "今日血压偏高", `{"jump":{"type":"page","value":"/P-bp/detail"}}`, 0, nil, nil)
func (s *Service) PushToSingleSimple(cid, title, body, payload string, badge int, pushChannel *PushChannel, settings *PushSettings) (*PushSingleResponse, error) {
	notification := &PushNotification{
		Title:   title,
		Body:    body,
		Payload: payload,
	}
	if badge > 0 {
		notification.BadgeAddNum = badge
	}
	notification.InferClickType()

	message := &PushMessage{Notification: notification}

	if pushChannel == nil && badge > 0 {
		pushChannel = BuildDefaultPushChannel(title, body, payload, badge, notification.ClickType)
	}

	return s.PushToSingle(cid, generateRequestId(), "", message, pushChannel, settings)
}

// BuildDefaultPushChannel 构建默认的厂商推送通道
// 离线设备走厂商通道（华为/小米/APNs/鸿蒙等）收通知栏消息，
// 一次调用内三平台字段齐备，无需按平台分别请求
//
// 参数:
//   - title: 通知标题
//   - body: 通知内容
//   - payload: 自定义透传内容
//   - badge: 角标数字
//   - clickType: 点击类型
//
// 返回:
//   - *PushChannel: 构建好的厂商推送通道
func BuildDefaultPushChannel(title, body, payload string, badge int, clickType string) *PushChannel {
	// Android 厂商通知（UPS 包裹层）
	androidNotification := &AndroidNotification{
		Title:     title,
		Body:      body,
		ClickType: clickType,
		Payload:   payload,
	}
	if badge > 0 {
		androidNotification.BadgeAddNum = badge
	}

	// iOS APNs 通知
	iosChannel := &IosChannel{
		Type: "notify",
		Aps: &IosAps{
			Alert: &IosAlert{Title: title, Body: body},
			Sound: "default",
			Badge: badge,
		},
		Payload: payload,
	}

	// 鸿蒙厂商通知
	harmonyNotification := &HarmonyNotification{
		Title:     title,
		Body:      body,
		Category:  "CATEGORY_REMINDER", // 服务/提醒类，运营类（PROMO）易被厂商限频
		ClickType: clickType,
		Payload:   payload,
	}
	if badge > 0 {
		harmonyNotification.BadgeAddNum = badge
	}

	return &PushChannel{
		Android: &AndroidChannel{
			Ups: &AndroidUps{Notification: androidNotification},
		},
		Ios:     iosChannel,
		Harmony: &HarmonyChannel{Notification: harmonyNotification},
	}
}

// PushToListSimple 简化版批量推
// 同一内容推给多个 CID，内部先创建消息任务再批量推送；
// 适合"按档案推送"场景：一档案多账号多设备时一次调用完成
//
// 参数:
//   - cids: 目标用户的个推CID列表（≤200）
//   - title: 通知标题
//   - body: 通知内容
//   - payload: 自定义透传内容（JSON字符串）
//   - badge: 角标数字，大于0时生效
//   - isAsync: 是否异步推送
//   - groupName: 任务组名（可选）
//   - pushChannel: 厂商推送通道参数（可选）
//   - settings: 推送设置（可选）
//
// 返回:
//   - *PushListResponse: 批量推响应结果
//   - error: 推送失败时的错误信息
//
// 使用示例:
//
//	svc.PushToListSimple([]string{cid1, cid2}, "标题", "内容", payload, 0, false, "", nil, nil)
func (s *Service) PushToListSimple(cids []string, title, body, payload string, badge int, isAsync bool, groupName string, pushChannel *PushChannel, settings *PushSettings) (*PushListResponse, error) {
	if len(cids) == 0 {
		return nil, fmt.Errorf("cids 不能为空")
	}
	if len(cids) > 200 {
		return nil, fmt.Errorf("cids 列表长度不能超过200")
	}
	if err := validateGroupName(groupName); err != nil {
		return nil, err
	}
	if err := settings.Validate(); err != nil {
		return nil, err
	}

	notification := &PushNotification{
		Title:   title,
		Body:    body,
		Payload: payload,
	}
	if badge > 0 {
		notification.BadgeAddNum = badge
	}
	notification.InferClickType()

	message := &PushMessage{Notification: notification}

	// 先创建消息获取 taskId
	taskId, err := s.CreateMessage(message, groupName, pushChannel, settings)
	if err != nil {
		return nil, fmt.Errorf("创建批量推消息失败: %w", err)
	}

	// 执行批量推送
	return s.PushToList(&PushListAudience{Cid: cids}, taskId, isAsync)
}

// CreateMessage 创建消息（用于批量推）
// 创建批量推送的消息任务，返回任务ID
//
// 参数:
//   - message: 推送消息内容
//   - groupName: 任务组名（可选）
//   - pushChannel: 厂商推送通道参数（可选）
//   - settings: 推送设置（可选）
//
// 返回:
//   - string: 任务ID，用于后续批量推送
//   - error: 创建失败时的错误信息
func (s *Service) CreateMessage(message *PushMessage, groupName string, pushChannel *PushChannel, settings *PushSettings) (string, error) {
	if err := validateGroupName(groupName); err != nil {
		return "", err
	}
	if err := message.Validate(); err != nil {
		return "", err
	}
	if err := settings.Validate(); err != nil {
		return "", err
	}

	req := &CreateMessageRequest{
		GroupName:   groupName,
		PushMessage: message,
		PushChannel: pushChannel,
		Settings:    settings,
	}

	respBody, err := s.client.DoAuthRequest("POST", pushCreateMsgPath, req)
	if err != nil {
		return "", fmt.Errorf("创建消息请求失败: %w", err)
	}

	var resp CreateMessageResponse
	if err := json.Unmarshal(respBody, &resp); err != nil {
		return "", fmt.Errorf("解析创建消息响应失败: %w", err)
	}
	if resp.Code != 0 {
		return "", fmt.Errorf("创建消息失败: code=%d, msg=%s", resp.Code, resp.Msg)
	}
	return resp.Data.TaskId, nil
}

// PushToList 执行 CID 批量推
// 基于创建的消息任务ID，向多个用户批量推送
//
// 参数:
//   - audience: 推送目标（CID 列表等）
//   - taskId: 创建消息返回的任务ID
//   - isAsync: 是否异步推送
//
// 返回:
//   - *PushListResponse: 批量推响应结果
//   - error: 推送失败时的错误信息
func (s *Service) PushToList(audience *PushListAudience, taskId string, isAsync bool) (*PushListResponse, error) {
	if taskId == "" {
		return nil, fmt.Errorf("taskid 不能为空")
	}
	if err := audience.Validate(); err != nil {
		return nil, err
	}

	req := &PushListRequest{
		Audience: audience,
		TaskId:   taskId,
		IsAsync:  isAsync,
	}

	respBody, err := s.client.DoAuthRequest("POST", pushListPath, req)
	if err != nil {
		return nil, fmt.Errorf("批量推请求失败: %w", err)
	}

	var resp PushListResponse
	if err := json.Unmarshal(respBody, &resp); err != nil {
		return nil, fmt.Errorf("解析批量推响应失败: %w", err)
	}
	if resp.Code != 0 {
		return nil, fmt.Errorf("批量推失败: code=%d, msg=%s", resp.Code, resp.Msg)
	}
	return &resp, nil
}
