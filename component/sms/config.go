package sms

// Config 短信组件配置。使用方把它嵌入自己的配置结构体，JSON、YAML、INI 三种配置文件都可以使用
type Config struct {
	DefaultChain string           `json:"default_chain" yaml:"default_chain" ini:"default_chain" default:"default"` // 默认发送链的名称；允许为空，为空时用 default
	Chains       []Chain          `json:"chains" yaml:"chains" ini:"chains"`                                        // 发送链；允许为空，为空时发送报"未配置发送链"
	Providers    []ProviderConfig `json:"providers" yaml:"providers" ini:"providers"`                               // 运营商账号；允许为空
	Templates    []TemplateConfig `json:"templates" yaml:"templates" ini:"templates"`                               // 模板映射；允许为空
	Failover     FailoverConfig   `json:"failover" yaml:"failover" ini:"failover"`                                  // 故障转移参数
}

// Chain 发送链：按顺序尝试的运营商账号
type Chain struct {
	Name  string   `json:"name" yaml:"name" ini:"name"`    // 链的名称；必填
	Nodes []string `json:"nodes" yaml:"nodes" ini:"nodes"` // 运营商账号的名称，按顺序尝试；允许为空
}

// ProviderConfig 运营商账号
type ProviderConfig struct {
	Name            string `json:"name" yaml:"name" ini:"name"`                                        // 账号名称，发送链和模板通过它引用；必填
	Driver          string `json:"driver" yaml:"driver" ini:"driver"`                                  // aliyun 或 tencent；必填
	AccessKeyId     string `json:"access_key_id" yaml:"access_key_id" ini:"access_key_id"`             // 阿里云 AccessKey ID；使用阿里云时必填，否则允许为空
	AccessKeySecret string `json:"access_key_secret" yaml:"access_key_secret" ini:"access_key_secret"` // 阿里云 AccessKey Secret；使用阿里云时必填，否则允许为空
	SecretId        string `json:"secret_id" yaml:"secret_id" ini:"secret_id"`                         // 腾讯云 SecretId；使用腾讯云时必填，否则允许为空
	SecretKey       string `json:"secret_key" yaml:"secret_key" ini:"secret_key"`                      // 腾讯云 SecretKey；使用腾讯云时必填，否则允许为空
	SdkAppId        string `json:"sdk_app_id" yaml:"sdk_app_id" ini:"sdk_app_id"`                      // 腾讯云短信应用 SdkAppId；使用腾讯云时必填，否则允许为空
	Region          string `json:"region" yaml:"region" ini:"region" default:"ap-guangzhou"`           // 腾讯云地域；允许为空，为空时用默认值
}

// TemplateConfig 模板映射：一个模板别名在一个运营商驱动下的签名与模板
// 业务代码只写别名，切换运营商不改代码
type TemplateConfig struct {
	Alias        string `json:"alias" yaml:"alias" ini:"alias"`                         // 模板别名，业务代码使用；必填
	Driver       string `json:"driver" yaml:"driver" ini:"driver"`                      // aliyun 或 tencent；必填
	SignName     string `json:"sign_name" yaml:"sign_name" ini:"sign_name"`             // 签名名称；必填
	TemplateCode string `json:"template_code" yaml:"template_code" ini:"template_code"` // 运营商侧模板 ID；必填
}

// FailoverConfig 故障转移参数
type FailoverConfig struct {
	TimeoutMs     int `json:"timeout_ms" yaml:"timeout_ms" ini:"timeout_ms" default:"5000"`           // 单次调用超时（毫秒）；不允许为空，为空时用默认值
	OpenThreshold int `json:"open_threshold" yaml:"open_threshold" ini:"open_threshold" default:"10"` // 连续失败多少次后暂停该账号；不允许为空
	OpenSeconds   int `json:"open_seconds" yaml:"open_seconds" ini:"open_seconds" default:"60"`       // 暂停时长（秒）；不允许为空
	MaxAttempts   int `json:"max_attempts" yaml:"max_attempts" ini:"max_attempts" default:"2"`        // 单次发送最多尝试几个账号；不允许为空
}
