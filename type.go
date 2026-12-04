package jcbaseGo

import (
	"time"
)

const (
	ConfigTypeJSON    = "json"    // 配置类型：json文件
	ConfigTypeINI     = "ini"     // 配置类型：ini文件
	ConfigTypeYAML    = "yaml"    // 配置类型：yaml文件
	ConfigTypeCommand = "command" // 配置类型：通过命令行传递的字符串json

	// ConfigTypeFile 文件类型，根据文件后缀自动识别是json、ini还是yaml文件
	// Deprecated: 推荐使用ConfigTypeJSON、ConfigTypeINI或ConfigTypeYAML，保留仅为了兼容旧版
	ConfigTypeFile = "file"
)

// ConfigReplaceRule 配置替换规则
type ConfigReplaceRule struct {
	NodePath  string      `json:"node_path"`           // 节点路径，如 "title" 或 "db.host"
	NewValue  interface{} `json:"new_value"`           // 新的配置值
	Condition interface{} `json:"condition,omitempty"` // 条件值，如果提供则只有当原节点值等于条件值时才替换
}

// Option jcbaseGo配置选项
type Option struct {
	ConfigType         string              `json:"config_type" ini:"config_type" default:"file"`                        // 配置类型，支持：json、ini、yaml、command、file
	ConfigSource       string              `json:"config_source" ini:"config_source" default:"./data/conf.ini"`         // 配置源（json文件/ini文件/命令行）
	ConfigData         interface{}         `json:"config_data" ini:"config_data"`                                       // 配置信息
	RuntimePath        string              `json:"runtime_path" ini:"runtime_path" default:"./data/runtime/"`           // 运行缓存目录，默认在data目录下
	ConfigReplaceRules []ConfigReplaceRule `json:"config_replace_rules,omitempty" ini:"config_replace_rules,omitempty"` // 配置替换规则
}

// SSLStruct ssl配置
type SSLStruct = WebServer

// WebServer web服务配置
type WebServer struct {
	Port      int    `json:"port" ini:"port" default:"8080"`              // web服务端口号
	EnableSSL bool   `json:"enable_ssl" ini:"enable_ssl" default:"false"` // 是否启用ssl
	CertPath  string `json:"cert_path" ini:"cert_path" default:""`        // ssl证书路径
	KeyPath   string `json:"key_path" ini:"key_path" default:""`          // ssl密钥路径
}

// DbStruct 数据库配置
type DbStruct struct {
	DriverName                               string `json:"driverName" ini:"driverName" yaml:"driverName" default:"mysql"`                                                                                           // 驱动类型（yaml tag 补齐：驼峰键此前不匹配 yaml.v3 默认全小写规则，导致该键静默失效）
	Protocol                                 string `json:"protocol" ini:"protocol" default:"tcp"`                                                                                                                   // 协议
	Host                                     string `json:"host" ini:"host" default:"localhost"`                                                                                                                     // 数据库地址
	Port                                     string `json:"port" ini:"port" default:"3306"`                                                                                                                          // 数据库端口号
	Dbname                                   string `json:"dbname" ini:"dbname" default:"dbname"`                                                                                                                    // 表名称
	Username                                 string `json:"username" ini:"username" default:"root"`                                                                                                                  // 用户名
	Password                                 string `json:"password" ini:"password" default:""`                                                                                                                      // 密码
	Charset                                  string `json:"charset" ini:"charset" default:"utf8mb4"`                                                                                                                 // 编码
	TablePrefix                              string `json:"tablePrefix,omitempty" ini:"tablePrefix,omitempty" yaml:"tablePrefix" default:""`                                                                         // 表前缀
	ParseTime                                string `json:"parseTime" ini:"parseTime" yaml:"parseTime" default:"False"`                                                                                              // 是否开启时间解析（yaml tag 补齐：驼峰键此前不匹配 yaml.v3 默认全小写规则，导致该键静默失效）
	Loc                                      string `json:"loc" ini:"loc" default:"Local"`                                                                                                                           // 时区：Local=服务器本地时区(默认)、UTC，或 IANA 时区名(如 Asia/Shanghai)；约定“库里存 UTC”的项目须显式配置为 UTC
	SingularTable                            bool   `json:"singularTable" ini:"singularTable" yaml:"singularTable" default:"true"`                                                                                   // 使用单数表名
	DisableForeignKeyConstraintWhenMigrating bool   `json:"disableForeignKeyConstraintWhenMigrating" ini:"disableForeignKeyConstraintWhenMigrating" yaml:"disableForeignKeyConstraintWhenMigrating" default:"false"` // 是否禁用外键约束

	// 连接池配置（可选）。不加 default tag：0 值即「使用库内默认」，未配置时行为与历史版本完全一致
	MaxOpenConns           int `json:"maxOpenConns" ini:"maxOpenConns" yaml:"maxOpenConns"`                               // 最大打开连接数，0=默认100
	MaxIdleConns           int `json:"maxIdleConns" ini:"maxIdleConns" yaml:"maxIdleConns"`                               // 最大空闲连接数，0=默认10
	ConnMaxLifetimeSeconds int `json:"connMaxLifetimeSeconds" ini:"connMaxLifetimeSeconds" yaml:"connMaxLifetimeSeconds"` // 连接最大生存时间（秒），0=默认300（5分钟）
	ConnMaxIdleTimeSeconds int `json:"connMaxIdleTimeSeconds" ini:"connMaxIdleTimeSeconds" yaml:"connMaxIdleTimeSeconds"` // 空闲连接最大生存时间（秒），0=默认180（3分钟）
}

// SqlLiteStruct sqlite配置
type SqlLiteStruct struct {
	DbFile                                   string `json:"dbFile" ini:"dbFile" default:"./data/db/jcbaseGo.db"`                                                     // 数据库文件，默认在data目录下
	TablePrefix                              string `json:"tablePrefix" ini:"tablePrefix" default:""`                                                                // 表前缀（默认无前缀；需要前缀的项目显式配置）
	SingularTable                            bool   `json:"singularTable" ini:"singularTable" default:"true"`                                                        // 使用单数表名
	DisableForeignKeyConstraintWhenMigrating bool   `json:"disableForeignKeyConstraintWhenMigrating" ini:"disableForeignKeyConstraintWhenMigrating" default:"false"` // 是否禁用外键约束
}

// RedisStruct redis配置
type RedisStruct struct {
	Host     string `json:"host" ini:"host" default:"localhost"`                    // redis地址
	Port     string `json:"port" ini:"port" default:"6379"`                         // redis端口号
	Password string `json:"password,omitempty" ini:"password,omitempty" default:""` // redis密码
	Db       string `json:"db,omitempty" ini:"db,omitempty" default:"0"`            // redis数据库
}

// MailerStruct 发送邮箱配置
type MailerStruct struct {
	Host     string `json:"host" ini:"host" default:"smtp.qq.com"`            // 邮箱地址
	Port     string `json:"port" ini:"port" default:"465"`                    // 邮箱端口号
	Username string `json:"username" ini:"username" default:"example@qq.com"` // 邮箱用户名
	Password string `json:"password" ini:"password" default:"123456"`         // 邮箱密码
	From     string `json:"from" ini:"from" default:"example@qq.com"`         // 发件邮箱
	UseTLS   bool   `json:"useTls" ini:"useTls" default:"true"`               // 是否使用TLS
	CertPath string `json:"cert_path" ini:"cert_path" default:""`             // 证书文件路径
	KeyPath  string `json:"key_path" ini:"key_path" default:""`               // 私钥文件路径
	CAPath   string `json:"ca_path" ini:"ca_path" default:""`                 // CA证书文件路径
}

// PushPlusStruct PushPlus 推送配置
type PushPlusStruct struct {
	Token    string        `json:"token" ini:"token" default:""`                                                         // 用户令牌，必填
	Topic    string        `json:"topic,omitempty" ini:"topic,omitempty" default:""`                                     // 默认群组编码，可选
	Channel  string        `json:"channel,omitempty" ini:"channel,omitempty" default:"wechat"`                           // 默认发送渠道：wechat/webhook/cp/mail/sms/voice
	Template string        `json:"template,omitempty" ini:"template,omitempty" default:"html"`                           // 默认消息模板：html/json/markdown/txt
	Timeout  time.Duration `json:"timeout,omitempty" ini:"timeout,omitempty" default:""`                                 // 请求超时时间，默认 10s
	BaseURL  string        `json:"base_url,omitempty" ini:"base_url,omitempty" default:"https://www.pushplus.plus/send"` // 发送接口地址
}

// AttachmentStruct 附件配置
type AttachmentStruct struct {
	StorageType string `json:"storage_type" ini:"storage_type" default:"local"` // 存储类型 local/selfhost/ftp/sftp/cos/oss/qiniu
	LocalDir    string `json:"local_dir" ini:"local_dir" default:"attachment"`  // 本地附件目录，默认为 attachment

	// 附件访问域名
	// 配置后以配置为准，不配置则初始化中自动赋值，一定以"/"结尾
	// 如果配置了远程附件，则此处为远程附件访问域名，否则为本地附件访问域名
	VisitDomain string `json:"visit_domain" ini:"visit_domain" default:"/"`
	// 本地附件访问域名，不管是否配置远程附件
	// 配置后以配置为准，不配置则初始化中自动赋值，一定以"/"结尾
	LocalVisitDomain string `json:"local_visit_domain" ini:"local_visit_domain" default:"/"`
}

// SelfHostedStruct 自托管附件（本地文件 + 签名网关）配置。
// 与 local 模式的区别：local 依赖应用自行静态挂载 LocalDir；selfhost 通过签名 URL
// 控制访问，应用需挂载 component/attachment/gateway.Handler 或自行验签后转发。
// 二者可共存，但同一目录不应同时被静态挂载与签名网关暴露，否则签名可被绕过。
type SelfHostedStruct struct {
	// 文件根目录，必须是绝对路径（跨平台：POSIX 以 / 开头，Windows 以盘符或 UNC 开头）。
	// 使用绝对路径避免相对 ./ 随工作目录漂移导致的越权读取。
	RootDir string `json:"root_dir" ini:"root_dir" default:""`
	// 对外访问域名（签名 URL 的基地址），如 https://cdn.example.com；必须以 / 结尾。
	BaseURL string `json:"base_url" ini:"base_url" default:""`
	// HMAC 签名密钥，建议使用至少 32 字节随机值；为空时客户端构造失败。
	Secret string `json:"secret" ini:"secret" default:""`
	// 签名 URL 最大有效期，为零时使用 24 小时；实际签发时还会受客户端上限约束。
	MaxExpires time.Duration `json:"max_expires,omitempty" ini:"max_expires,omitempty" default:""`
	// 上传体积上限（字节），零表示不限制；会同时写入签名载荷与 UploadPlan.Headers。
	MaxUploadSize int64 `json:"max_upload_size,omitempty" ini:"max_upload_size,omitempty" default:"0"`
	// 网关挂载路径前缀，默认 /attachments/；用于拼接签名 URL 与校验请求路径。
	PathPrefix string `json:"path_prefix,omitempty" ini:"path_prefix,omitempty" default:"/attachments/"`
	// 公有下载模式：开启后网关允许 GET/HEAD 免 token 匿名下载（对齐 OSS 公有桶语义），
	// PUT/DELETE 仍强制验签；ToMedia 可据此拼接免签名的公有访问 URL。
	// 默认 false（完全私有，所有下载必须携带签名 token，ToMedia 不可用）。
	Public bool `json:"public,omitempty" ini:"public,omitempty" default:"false"`

	// 自定义附件访问域名(非平台配置，供程序调用，非必填，一定以"/"结尾)
	CustomizeVisitDomain string `json:"customize_visit_domain,omitempty" ini:"customize_visit_domain,omitempty" default:""`
}

// OSSStruct oss配置
type OSSStruct struct {
	AccessKeyId     string `json:"AccessKeyId" ini:"AccessKeyId" default:""`         // 阿里云访问密钥ID
	AccessKeySecret string `json:"AccessKeySecret" ini:"AccessKeySecret" default:""` // 阿里云访问密钥Secret
	Endpoint        string `json:"endpoint" ini:"endpoint" default:""`               // 阿里云OSS的Endpoint
	BucketName      string `json:"bucketName" ini:"bucketName" default:""`           // 阿里云OSS存储桶名称

	// 自定义附件访问域名(非平台配置，供程序调用，非必填，一定以"/"结尾)
	CustomizeVisitDomain string `json:"customize_visit_domain,omitempty" ini:"customize_visit_domain,omitempty" default:""`
}

// COSStruct cos配置
type COSStruct struct {
	SecretId  string `json:"secretId" ini:"secretId" default:""`               // 腾讯云Cos SecretId
	SecretKey string `json:"secretKey" ini:"secretKey" default:""`             // 腾讯云Cos SecretKey
	Token     string `json:"token,omitempty" ini:"token,omitempty" default:""` // 腾讯云Cos临时密钥Token（可选，使用STS临时凭证时填写）
	Bucket    string `json:"bucket" ini:"bucket" default:""`                   // 腾讯云Cos Bucket
	Region    string `json:"region" ini:"region" default:""`                   // 腾讯云Cos Region
	Url       string `json:"url" ini:"url" default:""`                         // 腾讯云Cos Url

	// 自定义附件访问域名(非平台配置，供程序调用，非必填，一定以"/"结尾)
	CustomizeVisitDomain string `json:"customize_visit_domain,omitempty" ini:"customize_visit_domain,omitempty" default:""`
}

// QiniuStruct 七牛云 kodo 配置
type QiniuStruct struct {
	AccessKey string `json:"access_key" ini:"access_key" default:""` // 七牛云 AccessKey
	SecretKey string `json:"secret_key" ini:"secret_key" default:""` // 七牛云 SecretKey
	Bucket    string `json:"bucket" ini:"bucket" default:""`         // 七牛云 Bucket 名称
	// 上传域名（可选），为空时使用 https://upload.qiniup.com（自动就近调度）
	// 也可指定区域域名，如 https://upload-z1.qiniup.com（华北-北京）
	UploadHost string `json:"upload_host" ini:"upload_host" default:""` // 上传域名
	// 下载域名（预签名下载与流式下载必填），需在七牛控制台绑定到 Bucket，如 https://dl.example.com
	DownloadDomain string `json:"download_domain" ini:"download_domain" default:""` // 下载域名

	// 直传体积上限（字节），零表示不限制；写入上传策略 FsizeLimit 后由七牛服务端强校验，
	// 超限上传直接被拒绝（对齐 selfhost MaxUploadSize 语义）
	MaxUploadSize int64 `json:"max_upload_size,omitempty" ini:"max_upload_size,omitempty" default:"0"` // 直传体积上限（字节），0 不限制

	// 自定义附件访问域名(非平台配置，供程序调用，非必填，一定以"/"结尾)
	CustomizeVisitDomain string `json:"customize_visit_domain,omitempty" ini:"customize_visit_domain,omitempty" default:""`
}

type FTPStruct struct {
	Address  string        `json:"address" ini:"address" default:""`                     // FTP服务器地址
	Username string        `json:"username" ini:"username" default:""`                   // FTP登录用户名
	Password string        `json:"password" ini:"password" default:""`                   // FTP登录密码
	Timeout  time.Duration `json:"timeout,omitempty" ini:"timeout,omitempty" default:""` // 连接超时时间，可选

	// 自定义附件访问域名(非平台配置，供程序调用，非必填，一定以"/"结尾)
	CustomizeVisitDomain string `json:"customize_visit_domain,omitempty" ini:"customize_visit_domain,omitempty" default:""`
}

// SFTPStruct sftp配置
type SFTPStruct struct {
	Address    string        `json:"address" ini:"address" default:""`                     // SFTP服务器地址
	Username   string        `json:"username" ini:"username" default:""`                   // SFTP登录用户名
	Password   string        `json:"password" ini:"password" default:""`                   // SFTP登录密码
	PrivateKey []byte        `json:"private_key" ini:"private_key" default:""`             // SFTP登录私钥
	Timeout    time.Duration `json:"timeout,omitempty" ini:"timeout,omitempty" default:""` // 连接超时时间，可选

	// 自定义附件访问域名(非平台配置，供程序调用，非必填，一定以"/"结尾)
	CustomizeVisitDomain string `json:"customize_visit_domain,omitempty" ini:"customize_visit_domain,omitempty" default:""`
}

// ProjectStruct 项目配置
type ProjectStruct struct {
	Name string `json:"name" ini:"name" default:"jcbaseGo"` // 项目名称
}

// RepositoryStruct 仓库配置
type RepositoryStruct struct {
	Dir        string `json:"dir" ini:"dir" default:"./project/app/"`                                  // 本地仓库目录
	Branch     string `json:"branch" ini:"branch" default:"master"`                                    // 远程仓库分支
	RemoteName string `json:"remoteName" ini:"remoteName" default:"origin"`                            // 远程仓库名称
	RemoteURL  string `json:"remoteURL" ini:"remoteURL" default:"git@github.com:jcbowen/jcbaseGo.git"` // 远程仓库地址
}

// DefaultConfigStruct 默认配置信息结构
// 一般情况下推荐自定义，不想自定义的情况下可以采用默认结构
// 注意：刻意未纳入 SelfHostedStruct——其 Secret（HMAC 签名密钥）不应落盘到 ini 配置文件，
// selfhost 配置请通过 Attachment 的 RemoteConfig 字段显式注入
type DefaultConfigStruct struct {
	Db         DbStruct         `json:"db" ini:"db"`                 // 数据库配置信息
	Redis      RedisStruct      `json:"redis" ini:"redis"`           // redis配置信息
	Attachment AttachmentStruct `json:"attachment" ini:"attachment"` // 附件配置信息
	Oss        OSSStruct        `json:"oss" ini:"oss"`               // oss配置信息
	Cos        COSStruct        `json:"cos" ini:"cos"`               // cos配置信息
	Qiniu      QiniuStruct      `json:"qiniu" ini:"qiniu"`           // 七牛云kodo配置信息
	Project    ProjectStruct    `json:"project" ini:"project"`       // 项目配置信息
	Repository RepositoryStruct `json:"repository" ini:"repository"` // 仓库配置信息
	PushPlus   PushPlusStruct   `json:"pushplus" ini:"pushplus"`     // PushPlus 推送配置
}

// ListData 分页查询数据输出
type ListData struct {
	List     interface{} `json:"list"`
	Total    int         `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"page_size"`
}

// Result 响应结构
type Result struct {
	Code    int         `json:"code" default:"200"`
	Message string      `json:"message" default:"success"`
	Data    interface{} `json:"data,omitempty"`
	Total   *int        `json:"total,omitempty"`
}
