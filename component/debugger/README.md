# 调试器组件 (Debugger Component)

## 概述

调试器组件是一个专为Gin框架设计的HTTP请求调试工具，用于解决Gin框架默认日志输出过多、并发请求下日志混杂的问题。该组件支持多种存储方式（文件、内存、数据库），提供完整的请求和响应信息记录、查询、搜索和详情查看功能。

## 功能特性

### 核心功能
- ✅ **请求拦截**: 自动拦截HTTP请求并记录完整的调试信息，支持请求体大小限制和二进制数据检测
- ✅ **多存储支持**: 支持内存、文件、数据库等多种存储方式，提供统一的Storage接口
- ✅ **日志查询**: 支持按时间、请求路径、状态码、记录类型、是否含错误等条件过滤，实现真正的分页查询
- ✅ **全文搜索**: 支持关键词搜索进程名称、URL、请求体、响应体、错误信息等内容
- ✅ **详情查看**: 显示完整的请求和响应信息，支持HTML和JSON格式，自动计算存储大小
- ✅ **增强型 JSON 查看器**: 详情页集成 VSCode 同款 `jsonc-parser`，支持 JSON 美化、层级折叠/展开、自动修复（注释/尾部逗号等）、原始/修复后切换、一键复制
- ✅ **统计信息**: 提供请求统计、错误率、响应时间、HTTP方法、状态码等分析数据
- ✅ **流式请求支持**: 自动检测和记录流式响应（SSE、分块传输等），支持分块记录、元数据统计和内存管理优化
- ✅ **进程级调试**: 支持非HTTP进程的调试记录，适用于后台任务、批处理作业等场景
- ✅ **内置Logger**: 提供多级别日志记录器，支持字段附加和日志收集
- ✅ **主进程日志**: 支持应用程序主进程日志记录，采用文件存储，支持按日期或大小分割

### 记录内容
- 请求方法、URL、查询参数
- 请求头和响应头
- 请求体和响应体（支持JSON格式化、二进制数据检测）
- 会话数据和错误信息
- 客户端IP、User Agent、请求ID
- 请求处理时间和状态码
- 流式响应元数据（分块数量、分块大小、流式状态、最大分块限制等）
- 进程记录信息（进程ID、进程名称、进程类型、开始时间、结束时间、状态）
- Logger日志信息（时间戳、级别、消息、附加字段、位置信息）
- 存储大小信息（自动计算和格式化显示）

## 反向代理 / 二级目录部署

调试器前端页面（日志列表、详情）默认基于后端内部 `basePath`（如 `/jcbase/debug`）拼装链接。
当服务经反向代理部署在二级目录（如 `/aaa`）下时，代理会**透明剥离前缀**后再转发给后端，
后端只认内部路径，但浏览器中的完整路径应为 `/aaa/jcbase/debug/...`。
若仍使用绝对路径，浏览器跳转与静态资源（如 `jsonc-parser.bundle.js`）都会丢失 `/aaa` 前缀导致 404。

本组件采用**纯前端自检测**方案，无需修改反向代理配置、也无需在后端额外配置代理前缀：

1. **自检测前缀**：页面注入脚本对比 `window.location.pathname`（含 `/aaa`）与后端下发的内部 `basePath`，
   计算出含代理前缀的外部 basePath（变量 `window.__basePath`）；未部署在二级目录时回退为内部路径，行为不变。
2. **注入 `<base>`**：以 `window.__basePath + "/"` 设置 `<base href>`，使页面内所有相对链接 / 资源
   （列表、详情、下载、API、静态 JS）自动基于完整 URL 解析，从而带上 `/aaa`。
3. **相对化链接**：模板中服务端渲染的 `<a href>` 与 `<script src>` 均使用相对路径（不再带 `{{.BasePath}}` 前缀）。
4. **根路径直渲**：根路由（`/jcbase/debug`）不再 302 重定向到 `/list`，而是直接渲染列表页，
   绕开"服务端无法感知代理前缀、无法拼出正确 `Location`"的问题（前端无法干预 302）。

### Nginx 部署示例（无需特殊头部）

```nginx
location /aaa/ {
    proxy_pass http://127.0.0.1:8080/;   # 注意结尾的 /，用于剥离 /aaa 前缀
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
}
```

按以上配置，访问 `https://your-domain/aaa/jcbase/debug/list` 即可正常使用，所有跳转与静态资源均自动包含 `/aaa`。

## 快速开始

### 安装

确保项目已安装Gin框架：

```bash
go get -u github.com/gin-gonic/gin
```

### 基本使用

#### 便捷构造函数（推荐）

我们提供了多种便捷构造函数，使用更加简单直观：

```go
package main

import (
	"github.com/gin-gonic/gin"
	"github.com/jcbowen/jcbaseGo/component/debugger"
)

func main() {
	// 方式1：使用简单调试器（默认配置）
	dbg, err := debugger.NewSimpleDebugger()
	if err != nil {
		panic(err)
	}

	// 方式2：使用内存存储器（开发环境）
	dbg, err := debugger.NewWithMemoryStorage(1000)
	if err != nil {
		panic(err)
	}

	// 方式3：使用文件存储器（生产环境）
	dbg, err := debugger.NewWithFileStorage("/var/log/debug_logs", 5000)
	if err != nil {
		panic(err)
	}

	// 方式4：使用自定义存储器
	customStorage, _ := debugger.NewMemoryStorage(150)
	dbg, err := debugger.NewWithCustomStorage(customStorage)
	if err != nil {
		panic(err)
	}

	// 方式5：生产环境调试器
	dbg, err := debugger.NewProductionDebugger("/var/log/debug_logs")
	if err != nil {
		panic(err)
	}

	// 创建Gin路由
	router := gin.New()

	// 使用调试器中间件（默认顺序）
	router.Use(dbg.Middleware())

	// 或者指定中间件执行顺序
	// router.Use(dbg.MiddlewareWithOrder("early"))  // 优先执行
	// router.Use(dbg.MiddlewareWithOrder("late"))   // 最后执行
	
	// 添加业务路由
	router.GET("/api/users", func(c *gin.Context) {
		c.JSON(200, gin.H{"message": "Hello World"})
	})
	
	router.Run(":8080")
}
```

### 详细使用指南

#### 配置选项

调试器支持丰富的配置选项，推荐使用便捷构造函数：

##### 便捷构造函数方式（推荐）

```go
// 方式1：使用简单调试器（默认配置）
dbg, err := debugger.NewSimpleDebugger()

// 方式2：使用内存存储器（开发环境）
dbg, err := debugger.NewWithMemoryStorage(1000)

// 方式3：使用文件存储器（生产环境）
dbg, err := debugger.NewWithFileStorage("/var/log/debug_logs", 5000)

// 方式4：使用自定义存储器
customStorage, _ := debugger.NewMemoryStorage(150)
dbg, err := debugger.NewWithCustomStorage(customStorage)

// 方式5：生产环境调试器
		dbg, err := debugger.NewProductionDebugger("/var/log/debug_logs")
		if err != nil {
			panic(err)
		}

		router.Use(dbg.Middleware())
		// 或指定中间件顺序: router.Use(dbg.MiddlewareWithOrder("early"))
```

##### 手动配置方式（高级使用）

```go
// 创建存储器实例
memoryStorage, _ := debugger.NewMemoryStorage(150)

// 创建调试器配置
autoSkipStatic := true // *bool 三态：nil（未配置）默认开启；显式 false 生效关闭
config := &debugger.Config{
	Enabled:         true,                    // 是否启用调试器
	Storage:         memoryStorage,           // 必须传入实例化的存储器
	MaxBodySize:     1024,                    // 最大请求/响应体大小（KB），默认1MB
	RetentionPeriod: 7 * 24 * time.Hour,      // 日志保留期限，默认7天
	Level:           debugger.LevelWarn,     // 日志级别：LevelInfo/LevelWarn/LevelError/LevelSilent（默认：LevelWarn）
	MaxRecords:      0,                       // 最大记录数量，默认0=不限制（只按时间过期；>0 时按条数硬裁剪，生产建议保持0）

	// 过滤配置
	SkipPaths:        []string{"/static", "/health"}, // 跳过的路径
	SkipMethods:      []string{"OPTIONS"},              // 跳过的HTTP方法
	AutoSkipStatic:   &autoSkipStatic,                   // 自动跳过静态资源请求（*bool：nil默认开启，显式false关闭）
	StaticExtensions: []string{".css", ".js", ".png"},   // 自定义静态资源扩展名

	// 采样配置
	SampleRate: 1.0,                            // 采样率（0-1之间），默认1.0（记录所有请求）

	// IP访问控制配置
	AllowedIPs: []string{"127.0.0.1"},          // 调试页面/API 的 IP 白名单（鉴权走 ctx.ClientIP()）
	AllowEmptyWhitelist: false,                 // 白名单为空时是否仍开放页面，默认 false（fail-closed，不注册路由）

	// 凭据掩码配置（默认开启，在写入日志条目时统一替换为 ***）
	BodyMaskEnabled:         nil,                       // *bool：nil=默认开启，显式 false 关闭
	HeaderMaskKeys:          []string{"x-custom-auth"}, // 追加需掩码的请求/响应头（内置含 authorization/cookie/set-cookie 等）
	BodyMaskKeys:            []string{"custom_secret"}, // 追加需掩码的请求/响应体字段名
	HeaderMaskKeyExclusions: nil,                       // 排除的请求/响应头键名（从「内置+追加」并集中减去，放行被误伤的字段）
	BodyMaskKeyExclusions:   []string{"phone"},         // 排除的正文/查询参数字段名（如放行内置的 phone 供业务排查）

	// Multipart请求配置
	EnableMultipartSupport: true,               // 启用multipart请求支持
	MultipartMaxPartSize:   64,                 // multipart单个部分最大大小（KB）
	MultipartSkipFiles:     nil,                // *bool：nil=默认只记文件元数据，显式 false 才记录文件内容
	MultipartPreserveState: nil,                // *bool：nil=默认复制请求体，保证后续 c.FormFile 可用

	// 中间件执行顺序配置
	MiddlewareOrder: "normal",                  // 中间件执行顺序：normal/early/late

	// 日志记录器配置（可选）
	Logger:  nil,                              // 日志记录器实例
}

// 使用自定义配置
dbg, err := debugger.New(config)
if err != nil {
	panic(err)
}

router.Use(dbg.Middleware())
```

### 日志级别说明

- **LevelSilent**: 静默模式，不记录任何调试日志（生产环境/关闭调试）
- **LevelInfo**: 记录所有详细信息，包括请求体、响应体等（开发环境/最高调试级别）
- **LevelWarn**: 只记录警告级别的信息
- **LevelError**: 只记录错误级别的信息

### IP访问控制

调试器组件支持IP访问控制功能，可以限制只有特定IP地址或IP段的客户端才能访问调试器界面和API接口。

#### 配置说明

```go
config := &debugger.Config{
    // ... 其他配置
    
    // IP访问控制配置
    AllowedIPs: []string{
        "192.168.1.100",      // 允许单个IP
        "10.0.0.0/8",         // 允许10.0.0.0-10.255.255.255整个B类网络
        "172.16.0.0/12",      // 允许172.16.0.0-172.31.255.255
        "192.168.1.0/24",     // 允许192.168.1.0-192.168.1.255
    },
}
```

#### 使用规则

1. **默认拒绝（fail-closed）**：`AllowedIPs`为空且`AllowEmptyWhitelist=false`时，调试页面与API路由**不注册**，访问返回404，并打印一行提示；这是为了避免「配置漏填」变成「公网全开」
2. **显式开放**：确需无鉴权开放时，设置`AllowEmptyWhitelist: true`
3. **白名单限制**：配置了IP白名单时，只有名单内的地址可以访问，支持CIDR格式（如`192.168.1.0/24`）
4. **鉴权口径**：一律使用`ctx.ClientIP()`判定，与`UseCDN`（只影响日志里记录的客户端IP）无关。gin默认信任所有代理，因此反向代理场景下宿主必须调用`engine.SetTrustedProxies()`收紧可信代理，否则伪造`X-Forwarded-For`/`X-Real-IP`即可绕过白名单

#### 示例配置

```go
// 开发环境：允许本地和内部网络访问
config := &debugger.Config{
    Enabled: true,
    Storage: memoryStorage,
    AllowedIPs: []string{
        "127.0.0.1",           // 本地回环
        "::1",                 // IPv6本地回环
        "192.168.1.0/24",      // 内部网络
        "10.0.0.0/8",          // 私有网络A类
    },
}

// 生产环境：只允许管理员IP访问
config := &debugger.Config{
    Enabled: true,
    Storage: fileStorage,
    AllowedIPs: []string{
        "203.0.113.100",       // 管理员IP
        "203.0.113.101",       // 备用管理员IP
    },
}

// 受控开放：明确知道风险时才使用
config := &debugger.Config{
    Enabled:             true,
    Storage:             memoryStorage,
    AllowedIPs:          []string{}, // 名单为空
    AllowEmptyWhitelist: true,       // 显式开放
}
```

#### 错误响应

当IP不在白名单中时，调试器会返回HTTP 403状态码和JSON格式的错误信息：

```json
{
    "error": "禁止访问：IP地址 172.16.1.100 不在允许列表中",
    "client_ip": "172.16.1.100",
    "allowed_ips": ["192.168.1.100", "10.0.0.0/8"]
}
```

## 凭据掩码

调试日志默认会把请求/响应原文入库并渲染到页面，其中可能含密码、验证码、令牌等敏感值。组件在「写入日志条目」这一唯一出口统一做键名匹配替换，因此页面、导出、存储三条下游路径都拿不到原文。

- **开关**：`BodyMaskEnabled`为`*bool`三态，`nil`（不配置）= 开启，显式`false`才关闭；关闭后原文照记，仅建议在受控环境使用
- **头部**：默认掩码`authorization`、`proxy-authorization`、`cookie`、`set-cookie`、`x-api-key`、`x-access-token`、`x-auth-token`，可用`HeaderMaskKeys`追加
- **正文**：默认覆盖`password`/`pwd`/`old_password`一类凭据字段，以及`token`、`*_secret`、`api_key`、`session_id`、`captcha`、`sms_code`、`verify_code`、`id_card`、`phone`等；`code`这类业务状态码字段刻意不在名单内，避免把接口返回值掩成不可读
- **排除**：`HeaderMaskKeyExclusions`/`BodyMaskKeyExclusions`从「内置默认 + 追加」的并集中**减去**指定键，用于放行被误伤的业务字段（如内置的`phone`、`session_id`恰好是要排查的字段时）；排除优先级最高，同一键无论来自内置还是追加均不再掩码——这比整体关闭`BodyMaskEnabled`的暴露面小得多
- **排除的边界**：组件不对排除键做白名单校验，把`authorization`、`cookie`、`set-cookie`或`password`、`token`、`*_secret`一类内置凭据键排除后，其原文会照常入库、渲染到页面并进入导出。排除只应用于确认过的业务字段；生产环境不建议排除任何内置凭据键，需要临时排查时用`BodyMaskEnabled=false`并当场复原，避免配置长期留存
- **查询串**：URL 列与请求级 logger 的`url`字段走同一套键名匹配（与正文共用`BodyMaskKeys`与`BodyMaskKeyExclusions`），命中参数的值替换为`***`——GET 类凭据（如短信验证码接口）的敏感值只体现在查询串上，若只掩码 query_params 映射，同一份原文仍会留在 url 列，明文检索即可命中
- **形态**：正则替换、不解析重排，因此保留原始排版，且对被截断的非法JSON同样安全——正文被切成两半的凭据值，靠「尾部未闭合值」规则命中
- **顺序**：先掩码再追加`[Body truncated: ...]`截断说明。顺序颠倒会让说明行被当成字段值一起掩掉，也会让尾部规则匹配不到
- **二进制**：二进制正文只记摘要，不进入掩码流程
- **默认集合演进**：内置名单只减不增；确需新增默认键时视为破坏性变更（下游相关字段会悄然变为`***`），须在 changelog 显式标注

## 流式请求支持

### 概述

debugger组件现在支持流式请求的自动检测和记录功能，可以识别和记录Server-Sent Events (SSE)、分块传输编码等流式响应。流式请求支持允许您监控和分析实时数据流，同时保持对传统HTTP请求的完整兼容性。

### 功能特性

- ✅ **自动检测**: 自动识别流式响应类型（SSE、分块传输、二进制流等）
- ✅ **分块记录**: 支持流式响应的分块记录和元数据统计
- ✅ **配置控制**: 可配置分块大小限制和最大分块数量
- ✅ **统计信息**: 提供流式请求数量、平均分块数、最大分块数等统计
- ✅ **筛选查询**: 支持按流式请求状态和活跃状态进行筛选
- ✅ **Web界面支持**: 在调试器Web界面中可查看流式请求详情

### 配置说明

流式请求支持需要显式启用，相关配置选项如下：

```go
config := &debugger.Config{
    // ... 其他配置
    
    // 流式请求支持配置
    EnableStreamingSupport: true,                    // 启用流式请求支持
    StreamingChunkSize:     1024,                    // 流式响应分块大小（KB），默认1MB，0表示无限制
    MaxStreamingChunks:     10,                      // 最大流式响应分块数量，默认10个，0表示无限制
    MaxStreamingMemory:     10485760,                // 流式响应总内存限制（字节），默认10MB，0表示无限制
}
```

#### 配置选项说明

- **EnableStreamingSupport**: 是否启用流式请求支持，默认为false
- **StreamingChunkSize**: 单个流式响应分块的大小限制（KB），默认1024KB（1MB），设置为0表示无限制
- **MaxStreamingChunks**: 最大流式响应分块数量，默认10个，设置为0表示无限制
- **MaxStreamingMemory**: 流式响应总内存使用限制（字节），默认10485760字节（10MB），设置为0表示无限制

#### 无限制配置示例

如果您希望完全禁用流式请求的限制，可以这样配置：

```go
config := &debugger.Config{
    EnableStreamingSupport: true,
    StreamingChunkSize:     0,      // 无分块大小限制
    MaxStreamingChunks:     0,      // 无分块数量限制
    MaxStreamingMemory:     0,      // 无内存限制
}
```

### 支持的流式响应类型

- **Server-Sent Events (SSE)**: `Content-Type: text/event-stream`
- **分块传输编码**: `Transfer-Encoding: chunked`
- **流式JSON响应**: `Content-Type: application/x-ndjson` 或 `application/json-seq`
- **二进制流**: `Content-Type: application/octet-stream`
- **WebSocket升级响应**: `Upgrade: websocket`

### 使用示例

```go
package main

import (
	"github.com/gin-gonic/gin"
	"github.com/jcbowen/jcbaseGo/component/debugger"
)

func main() {
	// 创建调试器配置，启用流式请求支持
	memoryStorage, _ := debugger.NewMemoryStorage(100)
	config := &debugger.Config{
		Enabled:                true,
		Storage:                memoryStorage,
		EnableStreamingSupport: true,    // 启用流式请求支持
		StreamingChunkSize:     512,      // 分块大小限制为512KB
		MaxStreamingChunks:     5,        // 最多记录5个分块
	}
	
	dbg, err := debugger.New(config)
	if err != nil {
		panic(err)
	}

	router := gin.New()
	router.Use(dbg.Middleware())

	// SSE流式响应示例
	router.GET("/sse", func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		c.Header("Cache-Control", "no-cache")
		c.Header("Connection", "keep-alive")

		for i := 1; i <= 3; i++ {
			c.Writer.Write([]byte(fmt.Sprintf("data: 消息 %d\n\n", i)))
			c.Writer.(http.Flusher).Flush()
			time.Sleep(1 * time.Second)
		}
	})

	// 分块传输编码示例
	router.GET("/chunked", func(c *gin.Context) {
		c.Header("Transfer-Encoding", "chunked")
		
		for i := 1; i <= 4; i++ {
			chunk := fmt.Sprintf("分块 %d 内容\n", i)
			c.Writer.Write([]byte(chunk))
			c.Writer.(http.Flusher).Flush()
			time.Sleep(500 * time.Millisecond)
		}
	})

	router.Run(":8080")
}
```

### 流式请求记录内容

流式请求记录包含以下额外信息：
- **流式响应标记**: `IsStreamingResponse: true`
- **分块数量**: `StreamingChunks: 3`
- **分块大小限制**: `StreamingChunkSize: 512`
- **最大分块数量**: `MaxStreamingChunks: 5`
- **内存使用限制**: `MaxStreamingMemory: 10485760`
- **流式数据摘要**: `StreamingData: "Streaming Response: 3 chunks, total size: 1024 bytes"`

### 内存管理机制

调试器组件实现了智能的内存管理机制，确保流式请求记录不会导致内存溢出：

1. **分块数量限制**: 当分块数量超过`MaxStreamingChunks`限制时，采用LRU策略移除最旧的分块
2. **分块大小限制**: 单个分块大小超过`StreamingChunkSize`限制时，数据会被截断并添加"[truncated]"标记
3. **总内存限制**: 当所有分块的总内存使用量超过`MaxStreamingMemory`限制时，持续移除最旧的分块直到满足限制
4. **无限制支持**: 所有限制都支持设置为0，表示无限制记录

### Web界面筛选

在调试器Web界面中，您可以使用以下筛选选项：
- **流式状态筛选**: 所有流式状态 / 流式请求 / 非流式请求
- **流式活跃状态**: 活跃流式请求 / 非流式请求
- **错误状态筛选**: 所有错误状态 / 仅看含error / 仅看无error（基于派生严重度，见下文）
- **服务筛选**: 所有服务 / 指定服务标识（多服务共享存储时区分日志来源，下拉选项异步加载自`api/services`接口并附带条目计数，未配置ServiceName的历史条目不进入选项）

### 派生严重度（列表error识别）

日志条目在保存时会自动统计派生严重度字段（`UpdateSeverity`），用于在列表中直观识别"虽然执行完成但含error日志"的记录：

- **`has_error`**: 是否存在错误。判定规则：含error级Logger日志、`error`字段非空、或HTTP状态码 >= 500
- **`error_count`**: Logger日志中error级别的数量
- **`warn_count`**: Logger日志中warn级别的数量

列表页展示效果：
- 进程记录：状态（如`completed`）旁显示橙色`⚠ N`徽标（N为error数量），warn数量以灰色徽标显示
- HTTP记录：状态码旁同样显示徽标（状态码200但含error日志时也会高亮）
- 含error的行整行浅红色背景高亮
- 筛选区提供"仅看含error"开关（对应`has_error`过滤参数，三种存储均支持）

统计时机：HTTP中间件保存前、`ProcessLogger.EndProcess`、`Debugger.EndProcess`。历史数据在列表/详情读取时会自动现算补全，无需迁移。

## Logger功能

### 概述

debugger组件提供了内置的Logger功能，支持多级别日志记录和结构化字段附加。Logger可以在HTTP请求处理过程中记录调试信息，也可以在进程级Debugger中使用，为应用程序提供统一的日志记录解决方案。

### 功能特性

- ✅ **多级别日志**: 支持Silent、Error、Warn、Info四种日志级别
- ✅ **结构化字段**: 支持添加自定义字段到日志记录
- ✅ **日志收集**: 自动收集Logger日志并与HTTP请求或进程记录关联
- ✅ **级别控制**: 支持根据配置的日志级别过滤日志记录

### 基本使用示例

```go
package main

import (
	"github.com/gin-gonic/gin"
	"github.com/jcbowen/jcbaseGo/component/debugger"
)

func main() {
	dbg, err := debugger.NewSimpleDebugger()
	if err != nil {
		panic(err)
	}

	router := gin.New()
	router.Use(dbg.Middleware())

	router.GET("/api/users", func(c *gin.Context) {
		// 获取当前请求的Logger实例
		logger := debugger.GetLoggerFromContext(c)
		
		// 记录不同级别的日志
		logger.Info("开始处理用户请求")
		logger.Info("用户ID", map[string]interface{}{"user_id": 123})
		logger.Warn("用户权限检查", map[string]interface{}{"permission": "read"})
		
		// 使用WithFields创建带字段的Logger
		userLogger := logger.WithFields(map[string]interface{}{
			"user_id": 123,
			"action": "get_user",
		})
		
		userLogger.Info("获取用户信息")
		
		// 记录错误信息
		if err := someBusinessLogic(); err != nil {
			logger.Error("业务逻辑错误", map[string]interface{}{
				"error": err.Error(),
				"stack": "调用堆栈信息",
			})
		}
		
		c.JSON(200, gin.H{"message": "Hello World"})
	})

	router.Run(":8080")
}
```

### Logger接口方法

```go
// LoggerInterface 日志记录器接口
type LoggerInterface interface {
	// Info 记录信息级别日志
	Info(msg any, fields ...map[string]interface{})

	// Warn 记录警告级别日志
	Warn(msg any, fields ...map[string]interface{})

	// Error 记录错误级别日志
	Error(msg any, fields ...map[string]interface{})

	// WithFields 创建带有字段的日志记录器
	WithFields(fields map[string]interface{}) LoggerInterface

	// GetLevel 获取当前日志记录器的日志级别
	GetLevel() LogLevel
}
```

### Context 辅助函数（请求级 Logger 与标准 context 桥接）

Debugger 中间件在处理请求时，除了把请求级 Logger 存入 `gin.Context`（键 `debugger_logger`）之外，
还会同步注入到 `c.Request.Context()` 中。这样业务代码中沿用 GORM 惯用的
`WithContext(c.Request.Context())` 写法，SQL 日志即可自动归属到当前请求的调试详情（需配合
ORM 组件的上下文感知 SQL 日志模式，见 `component/orm/README.md`）。

```go
import "github.com/jcbowen/jcbaseGo/component/debugger"

// 将 Logger 注入标准 context（中间件已自动完成，业务代码通常无需调用）
ctx = debugger.ContextWithLogger(ctx, logger)

// 从 context 中取 Logger，取不到时返回 NoopLogger（安全空实现）
logger := debugger.LoggerFromContext(ctx)

// 仅判断 context 中是否存在 Logger，不创建实例
exists := debugger.HasLoggerFromContext(ctx)

// 摘除 context 中的 Logger，供 WebSocket 等长连接场景使用，
// 避免长连接期间的日志累积写入早已归档的请求日志
ctx = debugger.ContextWithoutLogger(ctx)
```

注意事项：
- `ContextWithLogger` 使用私有 key 类型，不会与其他包的 context key 冲突；
- WebSocket 等长连接场景，握手完成后建议改用 `context.Background()` 或调用
  `ContextWithoutLogger` 摘除请求级 Logger。

### 位置信息记录功能

调试器组件现在支持自动记录日志打印的位置信息，包括文件名、行号和函数名。这个功能可以帮助开发者快速定位日志输出的具体位置，提高调试效率。

#### 功能特性

- ✅ **自动位置记录**: 每次日志调用自动记录调用位置
- ✅ **完整位置信息**: 包含文件名、行号、函数名
- ✅ **结构化存储**: 位置信息存储在LoggerLog结构体中
- ✅ **格式化输出**: 日志输出包含位置信息格式

#### 位置信息字段

```go
type LoggerLog struct {
	Timestamp time.Time              `json:"timestamp"` // 时间戳
	Level     string                 `json:"level"`     // 日志级别
	Message   string                 `json:"message"`   // 日志消息
	Fields    map[string]interface{} `json:"fields"`    // 附加字段
	FileName  string                 `json:"fileName"`  // 文件名（新增）
	Line      int                    `json:"line"`      // 行号（新增）
	Function  string                 `json:"function"`  // 函数名（新增）
}
```

#### 日志输出格式

日志输出现在包含位置信息，格式为：
```
[级别] 文件名:行号 函数名: 消息内容
```

**示例输出：**
```
[INFO] debugger_test.go:209 TestLoggerLocationInfo.func1: 测试位置信息记录
```

#### 使用示例

位置信息记录功能是自动启用的，无需额外配置。所有通过Logger接口记录的日志都会自动包含位置信息。

```go
// 获取调试器的Logger实例
logger := dbg.GetLogger()

// 记录日志（自动包含位置信息）
logger.Info("用户登录成功", map[string]interface{}{
	"user_id": 123,
	"username": "张三",
})

// 输出示例：
// [INFO] user_controller.go:45 handleUserLogin: 用户登录成功
```

#### 测试验证

可以通过测试用例验证位置信息记录功能：

```go
func TestLoggerLocationInfo(t *testing.T) {
	dbg, _ := debugger.NewSimpleDebugger()
	logger := dbg.GetLogger()
	
	// 记录测试日志
	logger.Info("测试位置信息记录")
	
	// 验证位置信息字段
	// FileName: 包含当前测试文件名
	// Line: 包含调用日志的行号
	// Function: 包含调用日志的函数名
}
```

### 日志级别说明

- **LevelSilent**: 静默模式，不记录任何调试日志（生产环境/关闭调试）
- **LevelError**: 只记录错误级别的信息
- **LevelWarn**: 记录错误和警告级别的信息（默认级别）
- **LevelInfo**: 记录所有详细信息，包括请求体、响应体等（开发环境/最高调试级别）

### 消息格式支持

Logger支持多种消息格式：
- **字符串**: `logger.Info("用户登录成功")`
- **结构体**: `logger.Info(User{ID: 123, Name: "张三"})`
- **Map**: `logger.Info(map[string]interface{}{"user_id": 123, "action": "login"})`
- **实现Stringer接口的类型**: `logger.Info(customStringer)`

## 进程级Debugger功能

### 概述

debugger组件现在支持进程级日志记录功能，可以在非HTTP请求场景下记录进程执行日志。进程级debugger允许您为后台任务、批处理作业、定时任务等非HTTP进程创建独立的日志记录器，并支持与HTTP请求日志共存于同一存储中。

### 功能特性

- ✅ **进程记录管理**: 支持创建、获取、结束进程记录
- ✅ **多级日志记录**: 支持Silent、Error、Warn、Info四种日志级别
- ✅ **结构化字段**: 支持添加自定义字段到日志记录
- ✅ **存储共存**: 进程记录与HTTP请求记录共存于同一存储
- ✅ **查询过滤**: 支持按进程名称、进程ID、记录类型等条件过滤
- ✅ **Web界面支持**: 在调试器Web界面中可查看进程记录

> 注：进程级Debugger继承了Logger的所有功能特性。

### 基本使用示例

```go
package main

import (
	"fmt"
	"time"

	"github.com/jcbowen/jcbaseGo/component/debugger"
)

func main() {
	// 创建调试器实例
	dbg, err := debugger.NewProductionDebugger("/var/log/debug_logs")
	if err != nil {
		panic(err)
	}
	// 进程正常退出前冲刷缓冲落盘（文件存储未冲刷的日志最多 31 条）
	defer dbg.Close()

	// 启动一个进程记录
	logger := dbg.StartProcess("数据同步任务", "batch")
	defer dbg.EndProcess(logger.GetProcessID(), debugger.ProcessStatusCompleted) // 确保进程结束时记录结束时间

	// 记录进程执行日志
	logger.Info("开始执行数据同步任务", map[string]interface{}{
		"source": "MySQL",
		"target": "Elasticsearch",
		"batch_size": 1000,
	})

	// 模拟数据处理
	for i := 0; i < 5; i++ {
		logger.Info("获取数据源信息", map[string]interface{}{
			"source": "MySQL",
			"table": "users",
		})
		time.Sleep(100 * time.Millisecond)

		if i == 2 {
			logger.Warn("遇到网络延迟", map[string]interface{}{
				"retry_count": 1,
				"delay_ms": 500,
			})
		}
	}

	// 记录任务完成
	logger.Info("数据同步任务完成", map[string]interface{}{
		"processed_records": 5000,
		"duration_seconds": 2.5,
		"status": "success",
	})
}
```

### 进程记录方法

#### 启动进程记录

```go
// 启动进程记录，返回进程级Logger实例
logger := dbg.StartProcess(processName string, processType string)
```

#### 获取进程Logger

```go
// 通过进程ID获取对应的Logger实例
logger, err := dbg.GetProcessLogger(processID string)
```

#### 结束进程记录

```go
// 结束进程记录，记录结束时间和状态
err := dbg.EndProcess(processID string, status string)
```

**进程状态常量**

为了更好的代码可维护性，建议使用预定义的进程状态常量。这些常量定义在`debugger`包中：

```go
// 进程状态常量定义（位于debugger包中）
const (
	ProcessStatusCompleted = "completed" // 进程正常完成
	ProcessStatusFailed    = "failed"    // 进程执行失败
	ProcessStatusCancelled = "cancelled" // 进程被取消
)
```

**使用示例：**

```go
// 推荐使用常量
dbg.EndProcess(logger.GetProcessID(), debugger.ProcessStatusCompleted)

// 不推荐使用字符串字面量
dbg.EndProcess(logger.GetProcessID(), "completed")
```

> **注意**: `StartProcess` 返回的记录器会登记到调试器内部注册表，因此无论调用 `logger.EndProcess(status)` 还是 `dbg.EndProcess(processID, status)`，Logger收集的日志都会随记录一并落库，并在保存前自动统计派生严重度字段（`has_error`/`error_count`/`warn_count`）。即使进程状态为`completed`，只要Logger中记录过error级日志，列表中也会显示error徽标并高亮该行，便于快速定位问题进程。`GetProcessLogger` 对运行中的进程返回注册表中的同一记录器实例，保证日志汇聚。

#### 获取进程记录列表

```go
// 获取进程记录列表，支持分页和过滤
records, total, err := dbg.GetProcessRecords(page int, pageSize int, filters map[string]interface{})
```

### 高级使用示例

#### 并发进程管理

```go
package main

import (
	"sync"
	"time"

	"github.com/jcbowen/jcbaseGo/component/debugger"
)

func processWorker(dbg *debugger.Debugger, wg *sync.WaitGroup, workerID int) {
	defer wg.Done()

	// 为每个工作进程创建独立的记录
	logger := dbg.StartProcess(fmt.Sprintf("工作进程-%d", workerID), "worker")
	defer dbg.EndProcess(logger.GetProcessID(), debugger.ProcessStatusCompleted)

	logger.Info("工作进程启动", map[string]interface{}{
		"worker_id": workerID,
		"start_time": time.Now().Format(time.RFC3339),
	})

	// 模拟工作负载
	for i := 0; i < 3; i++ {
		logger.Info(fmt.Sprintf("处理任务批次 %d", i+1), map[string]interface{}{
			"batch": i + 1,
			"worker": workerID,
		})
		time.Sleep(200 * time.Millisecond)
	}

	logger.Info("工作进程完成", map[string]interface{}{
		"worker_id": workerID,
		"end_time": time.Now().Format(time.RFC3339),
		"tasks_processed": 3,
	})
}

func main() {
	dbg, _ := debugger.NewWithMemoryStorage(1000)
	
	var wg sync.WaitGroup
	
	// 启动3个并发工作进程
	for i := 1; i <= 3; i++ {
		wg.Add(1)
		go processWorker(dbg, &wg, i)
	}
	
	wg.Wait()
	
	// 获取所有进程记录
	records, total, err := dbg.GetProcessRecords(1, 20, nil)
	if err != nil {
		fmt.Printf("获取进程记录失败: %v\n", err)
	} else {
		fmt.Printf("共完成 %d 个进程记录，总计 %d 条记录\n", len(records), total)
	}
}
```

#### 批处理任务监控

```go
package main

import (
	"time"

	"github.com/jcbowen/jcbaseGo/component/debugger"
)

func batchProcessor(dbg *debugger.Debugger) {
	// 创建批处理任务记录
	logger := dbg.StartProcess("夜间批处理任务", "batch")
	defer dbg.EndProcess(logger.GetProcessID(), debugger.ProcessStatusCompleted)

	logger.Info("开始夜间批处理", map[string]interface{}{
		"scheduled_time": "02:00",
		"estimated_duration": "2小时",
	})

	// 模拟多个处理步骤
	steps := []string{"数据备份", "统计计算", "报告生成", "清理临时文件"}
	
	for i, step := range steps {
		stepLogger := logger.WithFields(map[string]interface{}{
			"step_number": i + 1,
			"step_name": step,
		})
		
		stepLogger.Info("开始处理步骤")
		time.Sleep(500 * time.Millisecond) // 模拟处理时间
		
		if i == 1 {
			stepLogger.Warn("统计计算耗时较长", map[string]interface{}{
				"actual_duration": "45分钟",
				"expected_duration": "30分钟",
			})
		}
		
		stepLogger.Info("步骤处理完成")
	}

	logger.Info("夜间批处理任务完成", map[string]interface{}{
		"total_steps": len(steps),
		"completion_time": time.Now().Format(time.RFC3339),
		"status": "success",
	})
}

func main() {
	dbg, _ := debugger.NewWithFileStorage("/var/log/batch_logs", 5000)
	batchProcessor(dbg)
}
```

### 查询和过滤进程记录

进程记录支持与HTTP请求记录相同的查询和过滤功能：

```go
// 查询所有进程记录
filters := map[string]interface{}{
	"record_type": "process", // 按记录类型过滤
}
logs, total, err := storage.FindAll(1, 20, filters)

// 按进程名称过滤
filters = map[string]interface{}{
	"process_name": "数据同步任务",
}
logs, total, err := storage.FindAll(1, 10, filters)

// 按进程ID过滤
filters = map[string]interface{}{
	"process_id": "process-123456",
}
logs, total, err := storage.FindAll(1, 10, filters)

// 搜索进程记录
result, total, err := storage.Search("同步", 1, 10)
```

### Web界面查看

在调试器Web界面中，您可以：

1. 在日志列表页面使用"记录类型"过滤器查看进程记录
2. 通过"进程名称"或"进程ID"进行精确过滤
3. 在详情页面查看进程的完整执行日志和时间线
4. 使用关键词搜索功能查找特定进程记录

访问调试器界面：`http://localhost:8080/jcbase/debug/list`

### 查看完整示例

更多详细的使用示例，请查看：
- `example/debugger/process_usage.go` - 完整的进程级debugger使用示例

## Logger功能使用

### 在控制器中使用Logger

debugger组件提供了Logger接口，可以在业务控制器中记录调试日志。通过`GetLoggerFromContext`函数可以从Gin上下文中获取Logger实例。

#### 基本使用示例

```go
package main

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jcbowen/jcbaseGo/component/debugger"
)

func main() {
	r := gin.Default()

	// 创建调试器实例
	dbg, err := debugger.NewWithMemoryStorage(100)
	if err != nil {
		panic(err)
	}

	// 添加调试器中间件
	r.Use(dbg.Middleware())

	// 在控制器中使用Logger
	r.GET("/api/users", func(c *gin.Context) {
		// 从上下文中获取Logger实例
		logger := debugger.GetLoggerFromContext(c)

		// 记录不同级别的日志
		logger.Info("开始处理用户列表请求", map[string]interface{}{
			"query_params": c.Request.URL.Query(),
			"page":         c.Query("page"),
			"limit":        c.Query("limit"),
		})

		// 模拟数据库查询
		time.Sleep(50 * time.Millisecond)

		logger.Info("用户列表查询成功", map[string]interface{}{
			"user_count": 3,
			"status_code": http.StatusOK,
		})

		c.JSON(http.StatusOK, gin.H{
			"users": []gin.H{
				{"id": 1, "name": "张三"},
				{"id": 2, "name": "李四"},
				{"id": 3, "name": "王五"},
			},
		})
	})

	r.Run(":8080")
}
```

#### Logger接口方法

Logger接口支持的方法与[Logger功能](#logger功能)章节中定义的`LoggerInterface`接口一致，包括Info、Warn、Error三种日志级别记录方法，以及WithFields和GetLevel方法。

#### 使用WithFields添加结构化字段

```go
// 在控制器中使用WithFields
r.GET("/api/users/:id", func(c *gin.Context) {
	userID := c.Param("id")

	// 使用WithFields创建带有用户ID的logger
	logger := debugger.GetLoggerFromContext(c).WithFields(map[string]interface{}{
		"user_id": userID,
		"endpoint": "/api/users/:id",
	})

	logger.Info("开始查询用户详情")

	// 模拟用户不存在的情况
	if userID == "999" {
		logger.Warn("用户不存在", map[string]interface{}{
			"reason": "数据库中未找到该用户",
		})
		c.JSON(http.StatusNotFound, gin.H{"error": "用户不存在"})
		return
	}

	logger.Info("用户详情查询成功")
	c.JSON(http.StatusOK, gin.H{"id": userID, "name": "示例用户"})
})
```

#### 错误处理示例

```go
r.GET("/api/error", func(c *gin.Context) {
	logger := debugger.GetLoggerFromContext(c)

	logger.Info("开始处理错误示例请求")

	// 模拟业务逻辑错误
	err := fmt.Errorf("数据库连接失败: 连接超时")

	logger.Error("业务处理失败", map[string]interface{}{
		"error":         err.Error(),
		"error_type":    "database_connection_timeout",
		"retry_count":   3,
		"last_attempt":  time.Now().Format(time.RFC3339),
	})

	c.JSON(http.StatusInternalServerError, gin.H{
		"error": "服务器内部错误",
		"details": "请稍后重试",
	})
})
```

### 查看完整示例

更多详细的使用示例，请查看：
- `example/debugger/logger_usage.go` - 完整的Logger使用示例
- `example/debugger/basic_usage.go` - 基础使用示例

## 主进程日志功能

### 概述

debugger组件提供了主进程日志功能，用于记录应用程序主进程的日志，采用文件存储方式，支持按日期或大小分割日志文件，有效避免日志文件过大。

### 功能特性

- ✅ **文件存储**: 主进程日志采用文件存储，路径可配置
- ✅ **日志分割**: 支持按日期或大小两种分割模式
- ✅ **配置简单**: 复用debugger的日志级别和调用位置信息配置
- ✅ **易于使用**: 提供便捷的API接口
- ✅ **与现有系统集成**: 与debugger组件无缝集成

### 配置说明

主进程日志功能需要在调试器配置中显式启用，相关配置选项如下：

```go
config := &debugger.Config{
    // ... 其他配置
    
    // 主进程日志配置
    EnableMainLogger:   true,                  // 启用主进程日志
    MainLogPath:        "./runtime/logs/",   // 日志文件路径（默认：./runtime/logs/）
    MainLogSplitMode:   "size",              // 日志分割模式：size（按大小）、date（按日期）
    MainLogMaxSize:     100,                  // 日志文件最大大小（MB），按大小分割时有效
    MainLogMaxBackups:  7,                    // 最大备份文件数量
    MainLogCompress:    false,                // 是否压缩备份日志
    
    // 主进程日志复用以下配置项
    Level:            debugger.LevelInfo,    // 日志级别（与主进程日志共享）
    EnableCallerInfo: &callerInfo,            // 是否启用调用位置信息（*bool：nil默认开启，显式false关闭）
}
```

### 存储方式和日志分割

#### 存储方式
- **文件存储**: 主进程日志采用文件存储，存储路径可通过`MainLogPath`配置
- **默认路径**: `./runtime/logs/`
- **文件名格式**:
  - 按日期分割: `process.log.2024-01-01`
  - 按大小分割: `process.log.1`, `process.log.2`

#### 日志分割机制

1. **按日期分割** (`date`):
   - 每天0点自动创建新的日志文件
   - 文件名格式: `process.log.YYYY-MM-DD`
   - 例如: `process.log.2024-01-01`, `process.log.2024-01-02`

2. **按大小分割** (`size`):
   - 当日志文件大小达到`MainLogMaxSize`指定的大小（MB）时，创建新的日志文件
   - 文件名格式: `process.log.N`（N从1开始递增）
   - 例如: `process.log.1`, `process.log.2`, `process.log.3`

3. **日志备份和清理**:
   - 最多保留`MainLogMaxBackups`个备份文件
   - 超过最大备份数量时，自动删除最旧的日志文件
   - 支持配置是否压缩备份日志

### 基本使用示例

#### 1. 启用主进程日志

```go
package main

import (
	"github.com/gin-gonic/gin"
	"github.com/jcbowen/jcbaseGo/component/debugger"
)

func main() {
	// 创建调试器配置
	callerInfo := true // *bool 三态：nil（未配置）默认开启；显式 false 生效关闭
	config := &debugger.Config{
		Enabled:            true,
		EnableMainLogger:   true,                  // 启用主进程日志
		MainLogPath:        "./runtime/logs/",   // 日志文件路径
		MainLogSplitMode:   "date",              // 按日期分割
		MainLogMaxSize:     100,                  // 单个文件最大100MB
		MainLogMaxBackups:  7,                    // 保留7个备份文件
		Level:             debugger.LevelInfo,   // 日志级别
		EnableCallerInfo:  &callerInfo,          // 启用调用位置信息（*bool：nil默认开启，显式false关闭）
	}

	// 创建调试器实例
	dbg, err := debugger.New(config)
	if err != nil {
		panic(err)
	}

	// 获取主进程日志记录器
	mainLogger := dbg.GetMainLogger()

	// 记录主进程日志
	mainLogger.Info("应用程序启动")
	mainLogger.Info("初始化配置", map[string]interface{}{"config_path": "./config.yml"})
	mainLogger.Warn("使用默认配置，建议在生产环境中指定自定义配置")

	router := gin.New()
	router.Use(dbg.Middleware())

	router.GET("/api/users", func(c *gin.Context) {
		c.JSON(200, gin.H{"message": "Hello World"})
	})

	mainLogger.Info("服务器启动成功", map[string]interface{}{"port": 8080})
	router.Run(":8080")
}
```

#### 2. 记录不同级别的日志

```go
// 获取主进程日志记录器
mainLogger := dbg.GetMainLogger()

// 记录信息级别日志
mainLogger.Info("应用程序启动")
mainLogger.Info("处理请求", map[string]interface{}{
    "method": "GET",
    "url":    "/api/users",
})

// 记录警告级别日志
mainLogger.Warn("配置文件不存在，使用默认配置", map[string]interface{}{
    "config_path": "./config.yml",
})

// 记录错误级别日志
mainLogger.Error("数据库连接失败", map[string]interface{}{
    "error": "connection refused",
    "host":  "localhost",
    "port":  3306,
})
```

## 高级功能

### 采样率配置

采样率可以控制记录日志的频率，避免在高并发场景下产生过多日志：

```go
memoryStorage, _ := debugger.NewMemoryStorage(10000)
config := &debugger.Config{
    Enabled:    true,
    Storage:    memoryStorage,
    MaxRecords: 10000,
    Level:      debugger.LevelInfo,
    
    // 采样率配置：每10个请求记录1个（10%采样率）
    SampleRate: 0.1,
}

dbg, err := debugger.New(config)
if err != nil {
    panic(err)
}
```

### 过滤配置

可以配置请求过滤规则，避免记录某些不需要的请求：

```go
memoryStorage, _ := debugger.NewMemoryStorage(10000)
config := &debugger.Config{
    Enabled:    true,
    Storage:    memoryStorage,
    MaxRecords: 10000,
    Level:      debugger.LevelInfo,
    
    // 过滤配置
    SkipPaths: []string{
        "/static/*",
        "/favicon.ico",
        "/robots.txt",
    },
    
    // 忽略特定HTTP方法
    SkipMethods: []string{"OPTIONS"},
    
    // 最大请求体大小（字节）
    MaxBodySize:     1024,        // 1MB（单位：KB）
}

dbg, err := debugger.New(config)
if err != nil {
    panic(err)
}
```

### 自定义存储

您可以实现自己的存储后端：

```go
type CustomStorage struct {
    // 实现 Storage 接口
}

func (s *CustomStorage) Save(entry *LogEntry) error {
    // 自定义保存逻辑
}

func (s *CustomStorage) FindByID(id string) (*LogEntry, error) {
    // 自定义查询逻辑
}

// 实现其他接口方法...
```

> **破坏性变更提醒**：`Storage`接口已新增`GetServices() (map[string]int, error)`方法（服务标识统计，参照GetMethods实现即可），自定义存储实现升级后需补齐该方法才能通过编译。

### 进程级调试器支持

调试器组件支持进程级日志记录，适用于后台任务、批处理作业、定时任务等非HTTP进程场景。

#### 基本使用

```go
// 开始进程记录
logger := dbg.StartProcess("数据同步任务", "batch")
defer dbg.EndProcess(logger.GetProcessID(), "completed")

// 记录进程日志
logger.Info("开始处理数据同步")
logger.Info("获取数据源信息", map[string]interface{}{
    "source": "MySQL",
    "table": "users",
})

// 更新进度
logger.UpdateProgress(25.0)

// 记录警告和错误
logger.Warn("发现重复数据", map[string]interface{}{
    "duplicate_count": 5,
})

// 完成进程
logger.Info("数据同步完成", map[string]interface{}{
    "processed_count": 1000,
    "success_count": 995,
    "error_count": 5,
})
```

#### 进程记录器接口

```go
type ProcessLoggerInterface interface {
    LoggerInterface

    // GetProcessID 获取进程ID
    GetProcessID() string

    // GetProcessName 获取进程名称
    GetProcessName() string

    // GetProcessType 获取进程类型
    GetProcessType() string

    // GetStartTime 获取进程开始时间
    GetStartTime() time.Time

    // SetProcessInfo 设置进程信息
    SetProcessInfo(info map[string]interface{})

    // EndProcess 结束进程记录
    EndProcess(status string) error
}
```

### 流式请求支持

调试器组件支持流式请求的完整记录，包括流式响应的元数据和状态跟踪。

#### 启用流式支持

```go
config := &debugger.Config{
    Enabled:               true,
    EnableStreamingSupport: true,  // 启用流式请求支持
    MaxRecords:            1000,
}

dbg, err := debugger.New(config)
```

#### 流式请求记录

流式请求会自动记录以下信息：
- 流式请求标识
- 流式状态（started/processing/completed）
- 响应块数量
- 流式响应相关元数据

### 查询和搜索功能

#### 基本查询

```go
// 通过调试器实例获取存储
storage := dbg.GetStorage()

// 查询最近的日志
logs, total, err := storage.FindAll(1, 10, nil)

// 按时间范围查询
startTime := time.Now().AddDate(0, 0, -7) // 一周前
endTime := time.Now()
filters := map[string]interface{}{
    "start_time": startTime,
    "end_time":   endTime,
}
result, total, err := storage.FindAll(1, 20, filters)

// 按方法查询
filters = map[string]interface{}{
    "method": "POST",
}
result, total, err := storage.FindAll(1, 10, filters)

// 按状态码查询
filters = map[string]interface{}{
    "status_code": 404,
}
result, total, err := storage.FindAll(1, 10, filters)

// 按服务标识查询（多服务共享存储时区分日志来源，三种存储均支持）
filters = map[string]interface{}{
    "service_name": "gateway",
}
result, total, err := storage.FindAll(1, 10, filters)

// 查询错误日志（has_error基于派生严重度：含error级日志/error字段非空/状态码>=500）
filters = map[string]interface{}{
    "has_error": true,
}
result, total, err := storage.FindAll(1, 10, filters)
```

#### 高级查询

```go
// 使用查询选项
options := debugger.QueryOptions{
	Page:     1,
	PageSize: 20,
	Filters: map[string]interface{}{
		"method":      "POST",
		"status_code": 200,
		"url_contains": "/api",
		"has_error":   false,
	},
	SortBy:    "timestamp",
	SortOrder: "desc",
}

result, err := queryManager.Query(options)
```

#### 全文搜索

```go
// 搜索包含关键词的日志
result, total, err := storage.Search("用户", 1, 10)
```

### Logger日志显示功能

debugger组件现在支持在详情页面中显示业务控制器中记录的logger日志。当您在控制器中使用`GetLoggerFromContext`记录日志时，这些日志会自动收集并在日志详情页面中显示。

#### 功能特性

- ✅ **自动收集**: 在请求处理过程中自动收集logger日志
- ✅ **级别区分**: 支持Silent、Error、Warn、Info四种日志级别
- ✅ **结构化字段**: 显示日志的附加字段信息
- ✅ **时间戳**: 记录每条日志的精确时间戳
- ✅ **响应式布局**: 适配不同屏幕尺寸的显示

#### 在详情页中查看Logger日志

1. 访问调试器列表页面：`http://localhost:8080/jcbase/debug/list`
2. 点击任意日志条目的"详情"按钮
3. 在详情页面中查看"Logger日志"区域

#### 示例效果

当您在控制器中记录如下日志：

```go
logger := debugger.GetLoggerFromContext(c)
logger.Info("开始处理请求", map[string]interface{}{
    "user_id": 123,
    "action": "create_user",
})
logger.Info("用户创建成功")
logger.Warn("密码强度较弱")
logger.Error("数据库连接失败", map[string]interface{}{
    "error": "connection timeout",
    "retry_count": 3,
})
```

在详情页面中，您将看到格式化的logger日志显示：

- **DEBUG** 开始处理请求 (user_id: 123, action: create_user)
- **INFO** 用户创建成功
- **WARN** 密码强度较弱
- **ERROR** 数据库连接失败 (error: connection timeout, retry_count: 3)

### 详情查看功能

```go
// 创建详情查看器
detailViewer := debugger.NewDetailViewer(queryManager)

// 获取日志详情
detail, err := detailViewer.GetDetail("log_id")

// 获取HTML格式的详情
html, err := detailViewer.GetDetailHTML("log_id")

// 获取JSON格式的详情
jsonData, err := detailViewer.GetDetailJSON("log_id")

// 比较两个日志条目
comparison, err := detailViewer.CompareEntries("id1", "id2")
```

#### 增强型 JSON 查看器

详情页对 JSON 内容（请求体、响应体、流式响应数据、Logger 日志、会话数据）提供了类 VSCode 的查看体验：

- **JSON 美化**：自动缩进格式化并语法高亮
- **层级折叠/展开**：对象 `{}` 与数组 `[]` 支持点击箭头折叠，提供「全部展开」「全部折叠」按钮
- **自动修复**：基于 VSCode 同款 `jsonc-parser` 库，自动处理注释、尾部逗号等常见非标准 JSON
- **原始/修复后切换**：当 JSON 存在格式问题时，可在原始内容与修复后内容之间切换查看
- **一键复制**：支持复制原始或修复后的 JSON 内容

JSON 查看器依赖的 `jsonc-parser` 静态资源已内嵌到组件中（`component/debugger/static/jsonc-parser.bundle.js`），无需依赖外部 CDN。

### 统计信息

```go
// 获取统计信息
stats, err := queryManager.GetStats()

// 统计信息包含：
// - 存储统计（总数、错误率等）
// - 方法统计（各HTTP方法的请求数量）
// - 状态码统计（各状态码的分布）
// - 时间统计（今天、本周、本月的请求数量）
```

### 数据导出

```go
// 导出为JSON格式
jsonData, err := queryManager.Export("json", options)

// 导出为CSV格式
csvData, err := queryManager.Export("csv", options)
```

## Gin控制器使用指南

调试器组件提供了完整的Gin控制器，可以快速集成到现有的Gin应用中，提供Web管理界面。

### 基本使用

#### 1. 使用默认路由配置

```go
package main

import (
	"github.com/gin-gonic/gin"
	"github.com/jcbowen/jcbaseGo/component/debugger"
)

func main() {
	// 创建Gin引擎
	router := gin.Default()
	
	// 创建调试器实例（推荐使用便捷构造函数）
	dbg, err := debugger.NewWithMemoryStorage(1000)
	if err != nil {
		panic(err)
	}
	
	// 注册调试器路由（使用默认路径：/jcbase/debug）
	dbg.RegisterRoutes(router)
	
	// 添加业务路由
	router.GET("/api/users", func(c *gin.Context) {
		c.JSON(200, gin.H{"message": "Hello World"})
	})
	
	router.Run(":8080")
}
```

#### 2. 使用自定义路由组

```go
package main

import (
	"github.com/gin-gonic/gin"
	"github.com/jcbowen/jcbaseGo/component/debugger"
)

func main() {
	router := gin.Default()
	
	// 创建调试器实例
	dbg, err := debugger.NewWithMemoryStorage(1000)
	if err != nil {
		panic(err)
	}
	
	// 创建自定义路由组
	adminGroup := router.Group("/admin")
	adminGroup.Use(authMiddleware()) // 添加认证中间件
	
	// 注册调试器路由到自定义路由组
	dbg.RegisterRoutes(adminGroup)
	
	router.Run(":8080")
}
```

#### 3. 高级配置

```go
package main

import (
	"github.com/gin-gonic/gin"
	"github.com/jcbowen/jcbaseGo/component/debugger"
)

func main() {
	router := gin.Default()
	
	// 创建调试器实例
	dbg, err := debugger.NewWithMemoryStorage(1000)
	if err != nil {
		panic(err)
	}
	
	// 创建自定义控制器配置
	controllerConfig := &debugger.ControllerConfig{
		BasePath: "/custom/debug", // 自定义基础路径
		Title:    "调试管理界面",     // 自定义页面标题
		PageSize: 50,               // 自定义每页显示数量
	}
	
	// 创建自定义路由组
	adminGroup := router.Group("/admin")
	
	// 创建控制器实例
	controller := debugger.NewController(dbg, adminGroup, controllerConfig)
	
	// 控制器会自动注册路由到指定的路由组
	
	router.Run(":8080")
}
```

### 控制器功能

Gin控制器提供以下功能：

#### 1. 日志列表页面
- 路径：`GET /jcbase/debug/`
- 功能：显示所有调试日志的列表，支持分页和搜索

#### 2. 日志详情页面
- 路径：`GET /jcbase/debug/detail/:id`
- 功能：显示单个日志的详细信息，包括请求头、响应头、请求体等

#### 3. 搜索功能
- 路径：`GET /jcbase/debug/list?q=关键词`
- 功能：在日志列表页面顶部提供搜索框，支持关键词搜索请求头、响应头、请求体等内容，搜索结果直接在列表页显示

#### 4. API接口
控制器还提供对应的API接口，方便前端集成：
- `GET /jcbase/debug/api/logs` - 获取日志列表（JSON格式）
- `GET /jcbase/debug/api/logs/:id` - 获取日志详情（JSON格式）
- `GET /jcbase/debug/api/search` - 搜索日志（JSON格式）
- `GET /jcbase/debug/api/services` - 获取服务标识列表及条目计数（JSON格式，供前端筛选下拉异步加载）

### 示例代码

项目提供了完整的示例代码，位于 `example/debugger/` 目录下：

- **`basic_usage.go`** - 基础使用示例，包含GIN框架集成和基本路由
- **`file_storage.go`** - 文件存储使用示例，支持日志文件管理
- **`controller_usage.go`** - 控制器使用示例，提供调试器Web界面
- **`config_examples.go`** - 配置示例，包含6种不同的配置方式
- **`process_usage.go`** - 进程级debugger使用示例，演示进程级日志记录功能

运行示例代码：
```bash
cd example/debugger/
go run basic_usage.go
```

## Web管理界面

调试器组件可以轻松集成到Web管理界面中：

### 日志列表接口

```go
router.GET("/admin/debug/logs", func(c *gin.Context) {
	page := getIntParam(c, "page", 1)
	pageSize := getIntParam(c, "page_size", 20)
	
	options := debugger.QueryOptions{
		Page:     page,
		PageSize: pageSize,
		Filters:  buildFilters(c),
		SortBy:   c.DefaultQuery("sort_by", "timestamp"),
		SortOrder: c.DefaultQuery("sort_order", "desc"),
	}
	
	result, err := queryManager.Query(options)
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	
	c.JSON(200, result)
})
```

### 日志详情接口

```go
router.GET("/admin/debug/logs/:id", func(c *gin.Context) {
	id := c.Param("id")
	
	detail, err := detailViewer.GetDetail(id)
	if err != nil {
		c.JSON(404, gin.H{"error": "日志不存在"})
		return
	}
	
	c.JSON(200, detail)
})
```

### 统计信息接口

```go
router.GET("/admin/debug/stats", func(c *gin.Context) {
	stats, err := queryManager.GetStats()
	if err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	
	c.JSON(200, stats)
})
```

## 存储方式比较

| 存储方式 | 创建方式 | 优点 | 缺点 | 适用场景 |
|---------|----------|------|------|----------|
| 内存存储器 | `NewMemoryStorage(maxSize)` | 速度快，零配置，统计O(1) | 数据易丢失，重启后清空 | 开发环境，临时调试 |
| 文件存储器 | `NewFileStorage(path, maxSize)` | 数据持久化，分段追加写，查询不随总量退化 | 正文搜索需扫描候选段 | 生产环境，中小规模应用 |
| 数据库存储器 | `NewDatabaseStorage(db, maxSize, tableName...)` | 查询性能好，支持复杂查询，异步批量写入 | 需要数据库依赖 | 生产环境，大规模应用 |

### 存储创建示例

```go
// 内存存储器（maxSize=0 表示无限制，按需扩容；>0 表示条数上限）
memoryStorage, err := debugger.NewMemoryStorage()
memoryStorage, err := debugger.NewMemoryStorage(5000)

// 文件存储器（maxSize=0 表示不限制条数，只按 retention_period 过期；>0 有 O(n) 裁剪成本，生产建议 0）
fileStorage, err := debugger.NewFileStorage("/var/log/debug_logs", 0)
fileStorage, err := debugger.NewFileStorage("/var/log/debug_logs", 20000)

// 数据库存储器（需要GORM连接；独立创建默认同步写入，经 Debugger.New 构造默认异步批量）
databaseStorage, err := debugger.NewDatabaseStorage(db, 0, "debug_logs")

// 推荐使用便捷构造函数直接创建调试器
dbg, err := debugger.NewWithMemoryStorage(1000)  // 内存存储
dbg, err := debugger.NewWithFileStorage("/var/log/debug_logs", 0)  // 文件存储
dbg, err := debugger.NewProductionDebugger("/var/log/debug_logs")  // 生产环境配置（文件存储，条数不限制）
```

### 存储实现说明（2026-12 存储优化）

**内存存储器**：动态扩容的环形缓冲区，`maxSize=0` 表示真正无限制；`GetStats` 为 O(1)（统计在保存路径增量维护）；
列表查询倒序扫描无拷贝无排序；正文关键词匹配全程零内存分配。可通过 `Config.MaxMemoryMB` 设置内存预算，
超出预算按时间淘汰最旧记录。

**文件存储器**：分段追加写架构——正文按天/大小切分为 `logs-*.ndjson`（一条日志一行），配套 `logs-*.idx` 索引；
列表、统计只读内存索引（零磁盘 I/O），详情按偏移量 seek 读一行，关键词搜索先按索引过滤候选行再扫描正文。
保存后立即可查（索引同步更新），进程被强杀最多丢失缓冲内未冲刷的少量日志——**正常退出前应调用 `dbg.Close()`** 冲刷缓冲落盘并停止周期清理。
同 ID 更新（进程记录补全）与条数裁剪/过期清理总是以重写旧段索引剔除废弃行（当前段索引在缓冲中除外，由恢复兜底），
引用归零的段文件立即回收（当前段除外：其废弃行不进内存索引，段文件由后续 rotate 或重启恢复回收）；
Windows 下删除/重命名对实时扫描软件的瞬时文件锁自动重试；磁盘预算不会删除正在写入的当前段；
重启恢复按 ID 去重（段名升序即时间序，后写胜），崩溃在任何中间态都不会产生重复条目或过期状态复活。
旧格式（一条日志一个 `.json`）文件在创建时一次性迁入 `_legacy` 子目录并导入索引。
`Config.MaxDiskSizeMB` 提供磁盘总量兜底（超出按段删除最旧日志）。

**数据库存储器**：经 `Debugger.New` 构造时默认异步批量写入（100 条或 500ms 批量 upsert，`sync_write: true` 关闭），
请求线程不再等待 INSERT；读路径（列表/搜索/统计/清理）返回前自动冲刷队列，保证刚保存的记录立即可查；
异步写入使用条目值拷贝（Save 时刻快照），调用方 Save 后修改原对象（如 EndProcess 补全字段）不构成数据竞争，
进程退出前调用 `dbg.Close()` 冲刷队列；
列表查询投影排除正文大字段；搜索不再用 `LOWER()` 包裹列（MySQL 默认排序规则本身不区分大小写）；
`method` / `is_streaming_response` / `url_hash` 的单列索引已移除（区分度低或无查询使用），
新增 `(record_type, timestamp)` 复合索引，旧索引在启动迁移时自动清理。

### 多服务共享存储（ServiceName）

多个服务（如1个Gin网关 + 多个gRPC服务）可共享同一个存储（典型场景：共用MySQL同一张`debug_logs`表），日志汇聚后通过`ServiceName`区分来源：

```go
// 各服务配置各自的标识，指向同一存储
config := &debugger.Config{
    Enabled:     true,
    ServiceName: "gateway", // 各服务分别配置: gateway / order-service / ...
    Storage:     sharedDatabaseStorage, // 各服务共享同一存储实例
}
dbg, err := debugger.New(config)
```

- HTTP中间件记录与进程记录（`StartProcess`/`NewProcessLogger`）都会自动携带配置的`ServiceName`，默认空 = 不标识，完全向后兼容
- Web界面的"服务筛选"下拉与`GET /api/services`接口可按服务区分和过滤；JSON/CSV导出同步包含`service_name`字段
- 注意：共享表场景下`MaxSize`（按全表count删最旧）与`RetentionPeriod`（全表Cleanup）按全表语义生效，接入方需按汇聚后的总量配置
- 已有存量表时，`service_name`列由`AutoMigrate`自动补充，无需手工迁移脚本

## 性能优化建议

### 生产环境配置

1. **使用LevelInfo级别**: 避免记录请求体和响应体，减少存储空间
2. **保持 MaxRecords 默认 0（不限制）**: 日志只按 `RetentionPeriod` 时间过期，所有日志一视同仁——按条数硬裁剪是「忙天日志被挤掉」的根源
3. **定期清理旧日志**: 设置 `RetentionPeriod`（默认 7 天），`New()` 会自动启动周期清理，无需手工 ticker
4. **文件存储磁盘兜底**: 磁盘紧张时配置 `MaxDiskSizeMB`，超出后按段删除最旧的日志文件
5. **数据库存储保持异步写入**: 默认异步批量 upsert（100 条或 500ms 一批），请求线程不再等待 INSERT；仅当要求每条保存立即可查时设置 `SyncWrite: true`

### 清理策略示例

```go
// RetentionPeriod 已内置周期清理（New() 自动启动），通常无需额外代码。
// 需要自定义节奏时也可以手动调用：
func cleanupOldLogs() {
	ticker := time.NewTicker(24 * time.Hour) // 每天执行一次
	defer ticker.Stop()

	for range ticker.C {
		sevenDaysAgo := time.Now().AddDate(0, 0, -7)
		err := queryManager.Cleanup(sevenDaysAgo)
		if err != nil {
			log.Printf("清理旧日志失败: %v", err)
		} else {
			log.Println("旧日志清理完成")
		}
	}
}
```

## 安全考虑

### 敏感数据处理

1. **避免记录敏感信息**: 在生产环境中使用LevelInfo级别
2. **加密存储**: 对敏感日志内容进行加密
3. **访问控制**: 对调试接口进行身份验证

### 生产环境安全配置

```go
// 生产环境配置
config := debugger.Config{
	Enabled: true,
	Level:   debugger.LevelInfo, // 不记录请求体和响应体
}

// 保护调试接口
admin := router.Group("/admin")
admin.Use(authMiddleware()) // 添加认证中间件
admin.GET("/debug/logs", debugLogsHandler)
```

## 故障排除

### 常见问题

1. **内存使用过高**
   - 使用文件或数据库存储器替代内存存储器
   - 设置日志数量上限
   - 定期清理旧日志

2. **存储性能问题**
   - 对数据库字段添加索引
   - 使用更快的存储介质（SSD）
   - 考虑日志分片存储

3. **日志丢失**
   - 检查存储路径权限
   - 验证数据库连接
   - 添加错误重试机制

## API参考

### 主要结构体

#### LogEntry
```go
type LogEntry struct {
	ID              string            `json:"id"`          // 日志唯一标识
	Timestamp       time.Time         `json:"timestamp"`   // 请求时间戳
	Method          string            `json:"method"`      // HTTP方法
	URL             string            `json:"url"`         // 请求URL
	StatusCode      int               `json:"status_code"` // HTTP状态码
	Duration        time.Duration     `json:"duration"`    // 处理耗时
	ClientIP        string            `json:"client_ip"`   // 客户端IP
	UserAgent       string            `json:"user_agent"`  // 用户代理
	RequestID       string            `json:"request_id"`  // 请求ID（用于追踪）
	ServiceName     string            `json:"service_name,omitempty"` // 服务标识（多服务共享存储时区分日志来源）

	// 请求信息
	RequestHeaders map[string]string `json:"request_headers"` // 请求头
	QueryParams    map[string]string `json:"query_params"`    // 查询参数
	RequestBody    string            `json:"request_body"`    // 请求体内容

	// 响应信息
	ResponseHeaders map[string]string `json:"response_headers"` // 响应头
	ResponseBody    string            `json:"response_body"`    // 响应体内容

	// 会话数据（可选）
	SessionData map[string]interface{} `json:"session_data,omitempty"` // 会话数据

	// 错误信息
	Error string `json:"error,omitempty"` // 错误信息

	// 进程记录字段（用于非HTTP进程场景）
	RecordType      string            `json:"record_type,omitempty"`    // 记录类型："http" 或 "process"
	ProcessID       string            `json:"process_id,omitempty"`     // 进程ID
	ProcessName     string            `json:"process_name,omitempty"`   // 进程名称
	ProcessType     string            `json:"process_type,omitempty"`   // 进程类型：background/worker/cron/batch等
	Status          string            `json:"status,omitempty"`         // 进程状态：running/completed/failed
	Progress        float64           `json:"progress,omitempty"`       // 进度百分比（0-100）
	ProcessData     map[string]interface{} `json:"process_data,omitempty"` // 进程相关数据

	// 流式响应元数据
	IsStreaming     bool              `json:"is_streaming,omitempty"`    // 是否为流式请求
	StreamingStatus string            `json:"streaming_status,omitempty"` // 流式状态：started/processing/completed
	ChunkCount      int               `json:"chunk_count,omitempty"`     // 流式响应块数量
	StreamingData   map[string]interface{} `json:"streaming_data,omitempty"` // 流式响应相关数据

	// 主机信息
	Host            string            `json:"host,omitempty"`            // 请求主机信息

	// 时间信息
	EndTime         time.Time         `json:"end_time,omitempty"`        // 请求结束时间

	// Logger日志
	LoggerLogs      []LoggerLog       `json:"logger_logs,omitempty"`     // 关联的Logger日志列表

	// 派生严重度（保存时由UpdateSeverity自动统计）
	HasError        bool              `json:"has_error,omitempty"`       // 是否存在错误：含error级日志/error字段非空/状态码>=500
	ErrorCount      int               `json:"error_count,omitempty"`     // Logger日志中error级别数量
	WarnCount       int               `json:"warn_count,omitempty"`      // Logger日志中warn级别数量
}
```

#### Config
```go
type Config struct {
	Enabled                 bool            // 是否启用调试器
	Storage                 Storage         // 存储器实例
	MaxBodySize             int64           // 最大请求/响应体大小（KB）
	RetentionPeriod         time.Duration   // 日志保留期限（默认 7 天，日志按时间过期的主要手段）
	Level                   LogLevel        // 日志级别
	MaxRecords              int             // 最大记录数量，默认 0 = 不限制（日志只按时间过期；>0 时按条数硬裁剪，忙天挤掉日志的根源，生产建议保持 0）
	StatsCacheTTL           time.Duration   // 统计缓存时长（GetStats 等），默认 5s；<0 关闭缓存（每次直查），0 归一化为默认值
	SearchDefaultWindow     time.Duration   // 关键词搜索默认时间窗，默认 24h；<0 不限定，0 归一化为默认值
	MaxDiskSizeMB           int64           // 文件存储磁盘总量上限（MB），0 = 不限制，超出按段删最旧
	SegmentMaxSizeMB        int64           // 文件存储单分段大小上限（MB），默认 64
	MaxMemoryMB             int64           // 内存存储内存预算（MB），0 = 不限制，超出按时间淘汰最旧
	SyncWrite               bool            // 数据库存储关闭异步批量写入（默认异步：100 条或 500ms 批量 upsert），要求立即可查时置 true
	SkipPaths               []string        // 跳过的路径
	SkipMethods             []string        // 跳过的HTTP方法
	AutoSkipStatic          *bool           // 是否自动跳过静态资源请求（*bool 三态：nil=默认开启，显式false关闭）
	StaticExtensions        []string        // 静态资源扩展名列表
	SampleRate              float64         // 采样率（0-1之间）
	Logger                  LoggerInterface // 日志记录器实例
	AllowedIPs              []string        // 调试页面/API 的 IP 白名单（鉴权走 ctx.ClientIP()）
	AllowEmptyWhitelist     bool            // 白名单为空时是否仍开放，默认 false（fail-closed 不注册路由）
	UseCDN                  bool            // 仅影响日志中记录的客户端IP，不参与鉴权
	BodyMaskEnabled         *bool           // 凭据掩码开关（*bool 三态：nil=默认开启，显式false关闭）
	HeaderMaskKeys          []string        // 追加需掩码的请求/响应头键名
	BodyMaskKeys            []string        // 追加需掩码的请求/响应体字段名
	HeaderMaskKeyExclusions []string        // 排除的请求/响应头键名（从「内置+追加」并集中减去）
	BodyMaskKeyExclusions   []string        // 排除的正文/查询参数字段名（从「内置+追加」并集中减去）
	EnableStreamingSupport  bool            // 启用流式请求支持
	EnableMultipartSupport  bool            // 启用multipart请求支持
	MultipartMaxPartSize    int64           // multipart单个部分最大大小（KB）
	MultipartSkipFiles      *bool           // 文件部件是否只记元数据（*bool 三态：nil=默认只记元数据，显式false记录内容）
	MultipartPreserveState  *bool           // 是否复制请求体以保持Gin上下文（*bool 三态：nil=默认开启）
	MiddlewareOrder         string          // 中间件执行顺序：normal/early/late
	ServiceName             string          // 服务标识，多服务共享同一存储时区分日志来源，默认空 = 不标识
}
```

#### 时长字段的配置写法

4 个时长字段 `retention_period` / `cleanup_interval` / `stats_cache_ttl` / `search_default_window`
在 JSON 配置中支持两种写法（经 `Config.UnmarshalJSON` 统一解析）：

- **字符串（推荐）**：`"168h"`、`"300ms"` 等 `time.ParseDuration` 可解析写法，可读性好
- **数字**：按纳秒解释（与 `time.Duration` 的 JSON 序列化口径一致），旧配置零迁移成本
- `null` 或缺失：跳过赋值，交由 `default` 标签与 `CheckAndSetDefault` 兜底为默认值
- 解析到非法值（如 `"abc"`）返回错误，不做静默降级

```json
{
    "retention_period": "168h",
    "cleanup_interval": "24h"
}
```

等价于旧写法 `"retention_period": 604800000000000`。经 `MapToStruct`（map→结构体）加载的
链路同样支持字符串写法。

**Marshal 侧对称输出**：`json.Marshal(Config)` 经 `Config.MarshalJSON` 将 4 个时长字段序列化为
紧凑分解式字符串——逐级分解并省略零项（`"168h"` 而非 `"168h0m0s"`）、混合单位 `"12h32m"`、
亚秒组合 `"1s500ms"`、零值 `"0s"`，不再是纳秒整数。
该格式与 `time.ParseDuration` 严格互逆，Marshal→Unmarshal round-trip 无损（含零值与负值）。
注意：下游若把导出的 JSON 喂给不支持字符串时长的外部解析器（旧版 jcbaseGo、其他语言），
这 4 个字段将不可读。

### 主要接口

#### Storage接口
```go
type Storage interface {
	Save(entry *LogEntry) error
	FindByID(id string) (*LogEntry, error)
	FindAll(page, pageSize int, filters map[string]interface{}) ([]*LogEntry, int, error)
	Search(keyword string, page, pageSize int) ([]*LogEntry, int, error)
	Cleanup(before time.Time) error
	GetStats() (map[string]interface{}, error)
	GetMethods() (map[string]int, error)
	GetStatusCodes() (map[int]int, error)
	GetServices() (map[string]int, error) // 服务标识统计（多服务共享存储时用于区分日志来源）
	Close() error
}
```

#### LoggerInterface接口
```go
type LoggerInterface interface {
	// Info 记录信息级别日志
	Info(msg any, fields ...map[string]interface{})

	// Warn 记录警告级别日志
	Warn(msg any, fields ...map[string]interface{})

	// Error 记录错误级别日志
	Error(msg any, fields ...map[string]interface{})

	// WithFields 创建带有字段的日志记录器
	WithFields(fields map[string]interface{}) LoggerInterface

	// GetLevel 获取当前日志记录器的日志级别
	GetLevel() LogLevel
}
```

### 便捷构造函数

```go
// 便捷构造函数
func NewSimpleDebugger() (*Debugger, error)                    // 创建简单调试器，使用默认内存存储（150条记录）
func NewWithMemoryStorage(maxRecords int) (*Debugger, error)   // 创建使用内存存储的调试器，指定最大记录数
func NewWithFileStorage(path string, maxRecords int) (*Debugger, error) // 创建使用文件存储的调试器，指定存储路径和最大记录数
func NewWithCustomStorage(customStorage Storage) (*Debugger, error)      // 创建使用自定义存储器的调试器
func NewProductionDebugger(storagePath string) (*Debugger, error)        // 创建生产环境调试器，使用文件存储（条数不限制，只按时间与磁盘预算过期）

// 生命周期管理：进程正常退出前调用，冲刷文件存储缓冲 / 数据库异步写入队列，并停止周期清理
func (d *Debugger) Close() error

// 存储器构造函数
func NewMemoryStorage(maxRecords int) (Storage, error)                  // 创建内存存储器
func NewFileStorage(path string, maxRecords int) (*FileStorage, error)  // 创建文件存储器
func NewDatabaseStorage(db *gorm.DB, maxSize int, tableName ...string) (*DatabaseStorage, error) // 创建数据库存储器

// DatabaseStorage 可选链式配置：裁剪等内部操作的错误经实例 logger 记录（未设置时退回标准输出）
func (ds *DatabaseStorage) SetLogger(logger LoggerInterface) *DatabaseStorage
```

## 贡献指南

欢迎提交Issue和Pull Request来改进这个组件。

## 许可证

MIT License