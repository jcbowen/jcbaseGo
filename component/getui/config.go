// Package getui 个推 V2 REST API 客户端组件
//
// 封装个推服务端推送的鉴权、token 缓存与推送请求，供业务项目直接使用。
// 依赖通过构造函数注入（缓存、日志），不绑定任何项目的全局变量：
//
//	cfg := getui.GetuiStruct{AppID: "...", AppKey: "...", MasterSecret: "..."}
//	// 进程内 token 缓存（单实例部署足够）
//	client := getui.NewClient(cfg, nil, nil)
//	// 或注入 Redis 缓存（多实例部署共享 token）
//	client := getui.NewClient(cfg, getui.NewRedisTokenCache(redisCache), logger)
//
// 日常使用建议通过 Service 封装：
//
//	svc := getui.NewService(client)
//	svc.PushToSingleSimple(cid, "标题", "内容", `{"jump":...}`, 0, nil, nil)
package getui

// GetuiStruct 个推 V2 配置
//
// BaseURL 官方默认 https://restapi.getui.com/v2，一般无需修改。
type GetuiStruct struct {
	AppID        string `ini:"app_id" json:"app_id" comment:"个推 AppID"`
	AppKey       string `ini:"app_key" json:"app_key" comment:"个推 AppKey"`
	AppSecret    string `ini:"app_secret" json:"app_secret" comment:"个推 AppSecret"`
	MasterSecret string `ini:"master_secret" json:"master_secret" comment:"个推 MasterSecret"`
	BaseURL      string `ini:"base_url" json:"base_url" default:"https://restapi.getui.com/v2" comment:"个推 API 基础地址"`
}

// Ready 判断配置是否可用
//
// 返回:
//   - bool: AppID/AppKey/MasterSecret 均非空时为 true
func (c GetuiStruct) Ready() bool {
	return c.AppID != "" && c.AppKey != "" && c.MasterSecret != ""
}
