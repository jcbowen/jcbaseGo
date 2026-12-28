# Attachment 组件

附件管理组件提供统一的文件上传、存储和管理功能，支持本地存储和多种云存储服务。

## 概述

Attachment 组件是一个功能强大的文件附件管理工具，支持多种文件类型（图片、音频、视频、办公文件、压缩文件等）的上传、存储和访问。组件提供统一的 API 接口，支持本地存储、腾讯云 COS、阿里云 OSS、七牛云 Kodo、FTP 和 SFTP 等多种存储方式。

## 功能特性

- **多存储支持**：支持本地存储、自托管签名网关（selfhost）、腾讯云 COS、阿里云 OSS、七牛云 Kodo、FTP、SFTP
- **客户端直传**：OSS、COS、七牛云与 selfhost 支持客户端直传，按自描述上传计划（`UploadPlan`）统一执行，服务端不中转数据
- **预签名下载**：OSS、COS、七牛云与 selfhost 支持生成私有签名下载 URL
- **能力自省**：`Capabilities()` 强类型能力矩阵 + `RequireCapabilities` 启动期校验，配置残缺启动即暴露
- **多种文件类型**：支持图片、音频、视频、办公文件、压缩文件等
- **灵活配置**：可自定义文件大小限制、允许的文件扩展名
- **自动目录管理**：按年月自动创建目录结构
- **Base64 支持**：支持 Base64 编码的文件数据上传
- **图片处理**：自动获取图片尺寸信息
- **错误处理**：完善的错误处理和验证机制
- **回调函数**：支持保存前的自定义回调函数

## 快速开始

### 安装

```go
go get github.com/jcbowen/jcbaseGo/component/attachment
```

### 基本使用示例

```go
package main

import (
    "fmt"
    "github.com/gin-gonic/gin"
    "github.com/jcbowen/jcbaseGo"
    "github.com/jcbowen/jcbaseGo/component/attachment"
)

func main() {
    r := gin.Default()

    r.POST("/upload", func(c *gin.Context) {
        // 获取上传的文件
        file, err := c.FormFile("file")
        if err != nil {
            c.JSON(400, gin.H{"error": "文件上传失败"})
            return
        }

        // 配置附件存储
        config := &jcbaseGo.AttachmentStruct{
            StorageType: "local",
            LocalDir:    "uploads",
        }

        // 创建附件实例
        att := attachment.New(c, config)

        // 配置上传选项
        opt := &attachment.Options{
            FileData: file,
            FileType: "image",
            MaxSize:  5 * 1024 * 1024, // 5MB
            AllowExt: []string{".jpg", ".jpeg", ".png", ".gif"},
        }

        // 上传并保存文件
        result := att.Upload(opt).Save()

        if result.HasError() {
            c.JSON(400, gin.H{"error": result.Error().Error()})
            return
        }

        // 返回上传结果
        c.JSON(200, gin.H{
            "message": "文件上传成功",
            "data": gin.H{
                "filename": result.FileName,
                "filepath": result.FileAttachment,
                "filesize": result.FileSize,
                "width":    result.Width,
                "height":   result.Height,
                "md5":      result.FileMD5,
            },
        })
    })

    r.Run(":8080")
}
```

### URL / 域名转换示例

```go
config := &jcbaseGo.AttachmentStruct{
    StorageType: "local",
    LocalDir:    "uploads",
    VisitDomain: "https://cdn.example.com/",
    LocalVisitDomain: "https://localhost:8080/",
}

att := attachment.New(c, config)
fullURL := att.ToMedia("images/avatar.png")
source := att.ToSource(fullURL)
querySource := att.ToSource(fullURL+"?v=123", false)
// fullURL => https://localhost:8080/uploads/images/avatar.png
// source  => images/avatar.png
// querySource => images/avatar.png?v=123
```

`ToMedia` 负责补全访问域名，`ToSource` 负责去除访问域名并返回相对路径，按输入形态与存储模式分支：命中本地访问域名时从文件类型目录 `images/`、`videos/` 等处截取（本地 `/static/` 内部资源保留 `static` 起始路径；未命中类型目录时剥离 `LocalDir` 前缀，覆盖 `/uploads/seed/**` 等非类型目录路径）；命中远程访问域名时按对象 Key 语义处理，Key 中合法的 `uploads` 等目录段不会因 `LocalDir` 被误剥；未命中任何域名的 URL 在 local 存储模式下按 `/<LocalDir>/` 路径前缀剥离（可归一历史按任意请求域名拼出的存量附件 URL），其余视为外链原样返回且保留查询参数，带参数外链（如占位图服务）不会被破坏。`ToMedia` 同样对齐 PHP 端 `Util::toMedia`：相对路径含 `static/` 时从 `static/` 处拼接本地资源域名（不追加 `LocalDir`）；传入完整本地附件 URL 且命中类型目录时，会剥离域名与 `LocalDir` 前缀后重新拼装，远程存储开启时可借此切换到远程访问域名。附件 URL 默认会自动移除查询参数（如 `?v=123`），如需保留则调用 `att.ToSource(url, false)`，便于在服务端存储、展示和转发时保持统一的路径格式。

### Base64 图片上传示例

```go
package main

import (
    "fmt"
    "github.com/gin-gonic/gin"
    "github.com/jcbowen/jcbaseGo"
    "github.com/jcbowen/jcbaseGo/component/attachment"
)

func main() {
    r := gin.Default()

    r.POST("/upload-base64", func(c *gin.Context) {
        var req struct {
            ImageData string `json:"image_data"`
        }
        
        if err := c.BindJSON(&req); err != nil {
            c.JSON(400, gin.H{"error": "请求参数错误"})
            return
        }

        config := &jcbaseGo.AttachmentStruct{
            StorageType: "local",
            LocalDir:    "uploads",
        }

        att := attachment.New(c, config)

        opt := &attachment.Options{
            FileData: req.ImageData, // Base64 编码的图片数据
            FileType: "image",
            MaxSize:  2 * 1024 * 1024, // 2MB
            AllowExt: []string{".jpg", ".jpeg", ".png"},
        }

        result := att.Upload(opt).Save()

        if result.HasError() {
            c.JSON(400, gin.H{"error": result.Error().Error()})
            return
        }

        c.JSON(200, gin.H{
            "message": "Base64 图片上传成功",
            "data": gin.H{
                "filename": result.FileName,
                "filepath": result.FileAttachment,
                "full_url": att.ToMedia(result.FileAttachment),
            },
        })
    })

    r.Run(":8080")
}
```

### 使用回调函数示例

```go
package main

import (
    "fmt"
    "github.com/gin-gonic/gin"
    "github.com/jcbowen/jcbaseGo"
    "github.com/jcbowen/jcbaseGo/component/attachment"
)

func main() {
    r := gin.Default()

    r.POST("/upload-with-callback", func(c *gin.Context) {
        file, err := c.FormFile("file")
        if err != nil {
            c.JSON(400, gin.H{"error": "文件上传失败"})
            return
        }

        config := &jcbaseGo.AttachmentStruct{
            StorageType: "local",
            LocalDir:    "uploads",
        }

        att := attachment.New(c, config)

        opt := &attachment.Options{
            FileData: file,
            FileType: "image",
            MaxSize:  5 * 1024 * 1024,
        }

        // 设置保存前的回调函数
        att.SetBeforeSave(func(a *attachment.Attachment) bool {
            // 检查文件大小是否超过 1MB
            if a.FileSize > 1*1024*1024 {
                a.addError(fmt.Errorf("文件大小不能超过 1MB"))
                return false
            }
            
            // 可以在这里添加其他自定义验证逻辑
            fmt.Printf("文件信息: %s, 大小: %d bytes\n", a.FileName, a.FileSize)
            return true
        })

        result := att.Upload(opt).Save()

        if result.HasError() {
            c.JSON(400, gin.H{"error": result.Error().Error()})
            return
        }

        c.JSON(200, gin.H{
            "message": "文件上传成功",
            "data": gin.H{
                "filename": result.FileName,
                "filepath": result.FileAttachment,
            },
        })
    })

    r.Run(":8080")
}
```

## 详细配置

### AttachmentStruct 配置

AttachmentStruct 是附件存储的基础配置结构体：

```go
type AttachmentStruct struct {
    StorageType      string `json:"storage_type" default:"local"` // 存储类型: local/cos/oss/qiniu/ftp/sftp
    LocalDir         string `json:"local_dir" default:"uploads"`  // 本地存储目录
    VisitDomain      string `json:"visit_domain" default:"/"`     // 访问域名
    LocalVisitDomain string `json:"local_visit_domain"`           // 本地访问域名
}
```

### Options 配置

Options 是文件上传的选项配置：

```go
type Options struct {
    Group    string      // 附件分组
    FileData interface{} // 文件数据: *multipart.FileHeader, string(base64), []byte
    FileType string      // 文件类型: image/voice/video/office/zip
    MaxSize  int64       // 最大文件大小（字节）
    AllowExt []string    // 允许的文件扩展名
}
```

### 预定义文件类型

组件预定义了多种文件类型的配置：

```go
// 图片类型
Types["image"] = &typeInfo{
    TypeName: "图片",
    AllowExt: []string{".gif", ".jpg", ".jpeg", ".bmp", ".png", ".ico"},
    MaxSize:  5 * 1024 * 1024, // 5MB
}

// 音频类型  
Types["voice"] = &typeInfo{
    TypeName: "音频",
    AllowExt: []string{".mp3", ".wma", ".wav", ".amr"},
    MaxSize:  50 * 1024 * 1024, // 50MB
}

// 视频类型
Types["video"] = &typeInfo{
    TypeName: "视频",
    AllowExt: []string{".rm", ".rmvb", ".wmv", ".avi", ".mpg", ".mpeg", ".mp4"},
    MaxSize:  300 * 1024 * 1024, // 300MB
}

// 办公文件类型
Types["office"] = &typeInfo{
    TypeName: "办公文件",
    AllowExt: []string{".wps", ".wpt", ".doc", ".dot", ".docx", ".docm", ".dotm", 
                      ".et", ".ett", ".xls", ".xlt", ".xlsx", ".xlsm", ".xltx", ".xltm", ".xlsb",
                      ".dps", ".dpt", ".ppt", ".pps", ".pot", ".pptx", ".ppsx", ".potx",
                      ".txt", ".csv", ".prn", ".pdf", ".xml"},
    MaxSize:  50 * 1024 * 1024, // 50MB
}

// 压缩文件类型
Types["zip"] = &typeInfo{
    TypeName: "压缩文件",
    AllowExt: []string{".zip", ".rar"},
    MaxSize:  500 * 1024 * 1024, // 500MB
}
```

## 高级功能

### 使用云存储（腾讯云 COS）

```go
package main

import (
    "fmt"
    "github.com/gin-gonic/gin"
    "github.com/jcbowen/jcbaseGo"
    "github.com/jcbowen/jcbaseGo/component/attachment"
)

func main() {
    r := gin.Default()

    r.POST("/upload-cos", func(c *gin.Context) {
        file, err := c.FormFile("file")
        if err != nil {
            c.JSON(400, gin.H{"error": "文件上传失败"})
            return
        }

        // 基础配置
        config := &jcbaseGo.AttachmentStruct{
            StorageType: "cos",
            LocalDir:    "uploads",
        }

        // 腾讯云 COS 配置
        cosConfig := jcbaseGo.COSStruct{
            SecretId:  "your-secret-id",
            SecretKey: "your-secret-key",
            Region:    "ap-beijing",
            BucketName: "your-bucket-name",
            CustomizeVisitDomain: "https://your-cdn-domain.com",
        }

        // 创建附件实例（传入 COS 配置）
        att := attachment.New(c, config, cosConfig)

        opt := &attachment.Options{
            FileData: file,
            FileType: "image",
            MaxSize:  10 * 1024 * 1024, // 10MB
        }

        result := att.Upload(opt).Save()

        if result.HasError() {
            c.JSON(400, gin.H{"error": result.Error().Error()})
            return
        }

        c.JSON(200, gin.H{
            "message": "文件上传到 COS 成功",
            "data": gin.H{
                "filename": result.FileName,
                "filepath": result.FileAttachment,
                "full_url": att.ToMedia(result.FileAttachment),
            },
        })
    })

    r.Run(":8080")
}
```

### 各存储能力对照

| 能力 | OSS | COS | 七牛云 | selfhost | FTP/SFTP |
| --- | --- | --- | --- | --- | --- |
| 上传 / 下载 / 删除 / 列表 | ✅ | ✅ | ✅ | ✅ | ✅ |
| 预签名上传（直传计划） | ✅（put-url + form-token） | ✅（put-url + form-token） | ✅（form-token） | ✅（put-url，签名网关） | ❌ |
| 预签名下载 | ✅ | ✅ | ✅（依赖 DownloadDomain） | ✅ | ❌ |
| 对象存在性探测 | ✅ | ✅ | ✅ | ✅ | ❌（按存在处理） |
| 元信息读取 | ✅ | ✅ | ✅ | ✅ | ❌ |
| 流式下载 | ✅ | ✅ | ✅（依赖 DownloadDomain） | ✅（支持 Range） | ❌ |
| 能力自省（Capabilities） | ✅ | ✅ | ✅ | ✅ | ✅ |

注意：七牛云的一次性下载（`Download`）、预签名下载与流式下载均依赖绑定到空间的 `DownloadDomain`。
未配置时客户端仍可正常创建（纯上传/管理场景合法），上述三项能力状态为「支持但暂不可用」，
调用时返回包装了 `remote.ErrCapabilityUnavailable` 的错误。

### 客户端直传（UploadPlan，推荐）

当需要由客户端直传文件到对象存储时，调用 `GetUploadPlan` 生成自描述上传计划，前端按
`plan.Mode` 分流执行，无需感知具体存储类型。目前 `oss`、`cos`、`qiniu` 与 `selfhost`
均支持该能力（selfhost 为 put-url 签名网关模式）。

显式 Mode 语义（`PresignOptions.Mode`）：
- 空值或 `put-url`：保持各存储默认行为（OSS/COS/selfhost 为 put-url，七牛为 form-token），旧调用方零改动；
- `form-token`：OSS/COS 走 PostObject 表单签名分支（服务端签名后直传），七牛为其唯一实现；
- 显式传入存储类型不支持的模式（如 selfhost 请求 form-token、未知模式值）返回包装
  `remote.ErrOptionUnsupported` 的错误，**不做静默降级**。

上传大小上限（`PresignOptions.MaxBytes`，可选，单位字节）：
- 零值或负数不限制，保持既有默认行为（沿用各客户端已配置的体积上限）；
- OSS/COS（form-token）：policy conditions 注入官方 `content-length-range` 条件，与客户端配置上限
  同时生效（服务端按更严者拒绝）；**put-url 模式无法通过预签名约束请求体大小，该字段被忽略**，
  需强约束时改用 form-token 模式；
- 七牛云：`PutPolicy.FsizeLimit` 收紧为调用方值与客户端配置上限中的较小值（仅收紧、不放宽）；
- selfhost：签进 token 的 `MaxBytes` 收紧为与网关 `MaxUploadSize` 配置中的较小值，
  `X-Upload-Max-Bytes` 响应头同步反映生效上限，网关侧二次强制。

```go
plan, err := att.GetUploadPlan(ctx, "images/2026/12/example.jpg", &remote.PresignOptions{
    Expires:     10 * time.Minute,
    ContentType: "image/jpeg",
})
if err != nil {
    c.JSON(400, gin.H{"error": err.Error()})
    return
}
// 将 plan 序列化为 JSON 下发给前端
c.JSON(200, gin.H{"data": plan})
```

前端按 `plan.Mode` 统一执行：

```js
if (plan.mode === "put-url") {
    // OSS / COS：PUT + 原样携带已签名请求头
    await fetch(plan.url, {
        method: plan.method,            // PUT
        headers: plan.headers,          // 签名头，键值都不能改
        body: file,
    });
} else if (plan.mode === "form-token") {
    // 七牛云 / OSS / COS：multipart/form-data 先写 plan.form_fields，最后写文件字段
    // （表单域由服务端签好：七牛为 token/key，OSS 为 policy/OSSAccessKeyId/Signature，
    //  COS 为 policy/q-sign-* 系列，客户端无需理解，原样透传即可）
    const form = new FormData();
    for (const [key, value] of Object.entries(plan.form_fields)) {
        form.append(key, value);        // 签名、key、元数据字段
    }
    form.append(plan.file_field, file); // "file"，必须为最后一个表单域（OSS/COS 官方协议要求）
    await fetch(plan.url, { method: plan.method, body: form }); // POST
}
```

`UploadPlan` 结构：

| 字段 | put-url 模式（OSS/COS/selfhost） | form-token 模式（七牛云/OSS/COS） |
| --- | --- | --- |
| `Mode` | `put-url` | `form-token` |
| `Method` | `PUT` | `POST` |
| `URL` | 预签名对象 URL | 表单提交地址（七牛默认 `https://upload.qiniup.com`；OSS/COS 为 bucket 域名根路径） |
| `Headers` | 已签名请求头，需原样携带 | 空 |
| `FormFields` | 空 | 表单字段（七牛：`token` / `key` / `x-qn-meta-*`；OSS：`key` / `policy` / `OSSAccessKeyId` / `Signature`；COS：`key` / `policy` / `q-sign-*` 系列） |
| `FileField` | 空 | `file` |
| `ExpiresAt` | 签名到期时间 | 凭证/policy 到期时间 |

#### 平台差异说明（仍需了解的行为差异）

- `opts.ContentType`：OSS/COS 签入请求头；七牛云转换为上传策略的 `mimeLimit` 限制，
  服务端校验文件真实 MimeType，不匹配时返回 403；
- 直传体积上限：七牛云由 `QiniuStruct.MaxUploadSize` 写入上传策略的 `fsizeLimit`
  （零表示不限制），超限上传由七牛服务端直接拒绝；OSS/COS 无对等配置，但可用
  `PresignOptions.MaxBytes` 在 form-token 模式下按次下发 `content-length-range` 条件（见上文）；
- 自定义元数据：COS 自动补齐 `x-cos-meta-` 前缀，七牛云自动补齐 `x-qn-meta-` 前缀
  （空值字段会被丢弃，七牛服务端拒绝空值元数据）；
- COS 预签名默认签入 Host，客户端必须使用返回的域名上传，不可改写；
- 预签名有效期最长不超过 7 天（604800 秒），超出会返回错误；`Expires` 为零时默认 10 分钟。

### 预签名上传完整示例（GetUploadPlan）

以下示例演示按存储类型分别调用 `GetUploadPlan` 生成自描述直传计划并下发前端；
协议无关的统一用法与前端执行方式见上文「客户端直传（UploadPlan，推荐）」。
旧三元组接口 `GetPresignURL` 的语义说明保留在本节末尾，供存量代码参考。

#### 阿里云 OSS 客户端直传

```go
package main

import (
    "context"
    "time"
    "github.com/gin-gonic/gin"
    "github.com/jcbowen/jcbaseGo"
    "github.com/jcbowen/jcbaseGo/component/attachment"
    "github.com/jcbowen/jcbaseGo/component/attachment/remote"
)

func main() {
    r := gin.Default()

    r.POST("/presign-oss", func(c *gin.Context) {
        // 基础配置，存储类型必须为 oss
        baseConfig := &jcbaseGo.AttachmentStruct{
            StorageType: "oss",
            LocalDir:    "uploads",
        }

        // OSS 远程配置
        ossConfig := jcbaseGo.OSSStruct{
            AccessKeyId:     "your-access-key-id",
            AccessKeySecret: "your-access-key-secret",
            Endpoint:        "oss-cn-hangzhou.aliyuncs.com",
            BucketName:      "your-bucket-name",
        }

        // 创建附件实例
        att := attachment.New(c, baseConfig, ossConfig)

        // 生成自描述直传计划，有效期 10 分钟
        opts := &remote.PresignOptions{
            Expires:     10 * time.Minute,
            ContentType: "image/jpeg", // 如需限制文件类型，可指定 Content-Type
        }
        plan, err := att.GetUploadPlan(c.Request.Context(), "images/2024/01/example.jpg", opts)
        if err != nil {
            c.JSON(400, gin.H{"error": err.Error()})
            return
        }

        // OSS 为 put-url 模式：客户端按 plan.Method 携带 plan.Headers，
        // 将文件体 PUT 至 plan.URL 即可直传
        c.JSON(200, gin.H{
            "message": "预签名上传计划生成成功",
            "data": gin.H{
                "mode":       plan.Mode,
                "method":     plan.Method,
                "url":        plan.URL,
                "headers":    plan.Headers,
                "expires_at": plan.ExpiresAt,
            },
        })
    })

    r.Run(":8080")
}
```

#### 腾讯云 COS 客户端直传

```go
package main

import (
    "context"
    "time"
    "github.com/gin-gonic/gin"
    "github.com/jcbowen/jcbaseGo"
    "github.com/jcbowen/jcbaseGo/component/attachment"
    "github.com/jcbowen/jcbaseGo/component/attachment/remote"
)

func main() {
    r := gin.Default()

    r.POST("/presign-cos", func(c *gin.Context) {
        // 基础配置，存储类型必须为 cos
        baseConfig := &jcbaseGo.AttachmentStruct{
            StorageType: "cos",
            LocalDir:    "uploads",
        }

        // COS 远程配置
        // - Url 为存储桶访问域名，可省略；省略时使用 Bucket 与 Region 自动构造
        //   https://{Bucket}.cos.{Region}.myqcloud.com
        // - Token 为可选字段，使用 STS 临时密钥时填写
        cosConfig := jcbaseGo.COSStruct{
            SecretId:  "your-secret-id",
            SecretKey: "your-secret-key",
            Token:     "your-session-token", // 使用临时密钥时填写，永久密钥可留空
            Region:    "ap-guangzhou",
            Bucket:    "your-bucket-1250000000",
            Url:       "https://your-bucket-1250000000.cos.ap-guangzhou.myqcloud.com",
        }

        att := attachment.New(c, baseConfig, cosConfig)

        opts := &remote.PresignOptions{
            Expires:     10 * time.Minute,
            ContentType: "image/jpeg",
            // COS 自定义元数据需使用 x-cos-meta- 前缀才会参与签名；
            // 未加前缀的 key 会自动补齐为 x-cos-meta-{key}
            Metadata: map[string]string{
                "x-cos-meta-uid": "12345",
            },
        }
        plan, err := att.GetUploadPlan(c.Request.Context(), "images/2024/01/example.jpg", opts)
        if err != nil {
            c.JSON(400, gin.H{"error": err.Error()})
            return
        }

        // COS 为 put-url 模式：客户端按 plan.Method 携带 plan.Headers，
        // 将文件体 PUT 至 plan.URL 即可直传
        c.JSON(200, gin.H{
            "message": "预签名上传计划生成成功",
            "data": gin.H{
                "mode":       plan.Mode,
                "method":     plan.Method,
                "url":        plan.URL,
                "headers":    plan.Headers,
                "expires_at": plan.ExpiresAt,
            },
        })
    })

    r.Run(":8080")
}
```

**注意事项：**
- 当前 `StorageType` 为 `oss`、`cos`、`qiniu` 与 `selfhost` 时支持客户端直传；
  其余存储类型下 `GetUploadPlan` 返回包装了 `remote.ErrCapabilityUnsupported` 的错误。
  新增存储类型只需实现 `remote.UploadPlanner` 接口即可接入，无需修改上层方法。
- OSS/COS 默认为 put-url 模式（客户端使用 `PUT` 将文件内容上传至 `plan.URL`），
  显式指定 `Mode: remote.UploadModeFormToken` 时走 form-token 表单直传。
- 如果生成时指定了 `ContentType` 或 `Metadata`，`plan.Headers` 会包含对应签名头，客户端必须原样携带，否则签名校验会失败。
- COS 仅对 `Content-Type` 等特定请求头以及 `x-cos-` 前缀的请求头参与签名。自定义元数据建议使用 `x-cos-meta-` 前缀；若未使用，组件会自动补齐为 `x-cos-meta-{key}`。
- COS 预签名默认签入 Host，客户端必须使用返回的域名上传，不可改写为其他域名。
- COS 支持使用永久密钥或 STS 临时密钥生成预签名 URL；使用临时密钥时需在 `COSStruct.Token` 中传入 SessionToken，生成的 URL 会自动携带 `x-cos-security-token`。
- 预签名有效期最长不超过 7 天（604800 秒），超出会返回错误；`Expires` 为零时默认使用 10 分钟。
- 远程客户端实例在首次调用时创建并缓存在 `Attachment` 实例中，同一实例重复调用时直接复用，无需重复创建；若运行期间修改了 `RemoteConfig`，会自动重建客户端。

COS 也支持 form-token 模式（PostObject 表单签名，服务端签名后直传）：在 `opts` 中显式指定
`Mode: remote.UploadModeFormToken` 即可，适用于 `uni.uploadFile` 等仅支持 multipart/form-data
的客户端。签名流程（腾讯云官方规范，与 OSS 同构但密钥推导为两层）：
KeyTime（`start;end` 时间戳）→ SignKey = hex(HMAC-SHA1(SecretKey, KeyTime)) →
StringToSign = hex(SHA1(policy JSON 明文))（官方步骤 5「策略（Policy）文本」即 Marshal 出的
JSON 原文；Base64 串仅用于 policy 表单域提交，二者不可混用）→
Signature = hex(HMAC-SHA1(SignKey, StringToSign))。
前端拿到 plan 后与七牛 form-token 同样处理（multipart POST plan.url，逐个写入 form_fields，
文件字段固定 `file` 且必须为最后一个表单域）。注意：

- 自定义元数据后缀 OSS/COS 官方限制逐字一致：仅支持减号、数字与小写字母
  （大写自动转小写、不支持下划线在内的其他字符），非法键（含空后缀）在生成计划时
  返回包装 `ErrOptionUnsupported` 的错误而非静默生效/下发；
- 使用 STS 临时密钥时，`x-cos-security-token` 表单域会自动下发；
- `Content-Type` 以表单域显式下发（COS 表单上传不使用客户端自动携带的 MIME）；
- OSS/COS 的 policy conditions 除锁定 bucket（桶名可识别时）与 key 外，将 Content-Type
  （OSS 为 `x-oss-content-type`）及自定义元数据与表单域成对声明，确保签名覆盖这些字段；
  COS 仅配置自定义域名且未填写 `Bucket` 时无法可靠推断桶名，此时不下发 bucket 条件；
  如需锁定，在 `COSStruct` 中显式填写 `Bucket` 即可（与 CNAME `Url` 不冲突）。

#### 七牛云客户端直传（form-token 模式）

七牛云的认证模型与 OSS/COS 不同：没有「预签名 PUT URL」，服务端只需生成上传凭证（upToken）。
`GetUploadPlan` 对七牛云返回 `form-token` 模式的计划：`plan.URL` 为上传域名（默认
`https://upload.qiniup.com`，可通过 `QiniuStruct.UploadHost` 指定区域域名），`plan.FormFields`
为需要随 multipart/form-data 携带的表单字段（`token`、`key`、`x-qn-meta-*`），文件字段固定为
`plan.FileField`（`file`）：

```js
const form = new FormData();
for (const [key, value] of Object.entries(plan.form_fields)) {
    form.append(key, value);        // token、key、元数据字段
}
form.append(plan.file_field, file); // 文件字段
await fetch(plan.url, { method: plan.method, body: form }); // POST
```

七牛云差异说明：
- `opts.ContentType` 无法签入请求头，组件会将其转换为上传策略的 `mimeLimit` 限制，服务端校验文件真实 MimeType，不匹配时返回 403；
- 自定义元数据未使用 `x-qn-meta-` 前缀时会自动补齐；
- 配置使用 `jcbaseGo.QiniuStruct`（AccessKey / SecretKey / Bucket / UploadHost / DownloadDomain / MaxUploadSize），区域无需配置，SDK 会自动探测。

#### 旧三元组接口（Deprecated）

`GetPresignURL` 返回 `(url, headers, error)` 三元组：OSS/COS 的 `headers` 为已签名请求头
（PUT 上传），七牛云的 `headers` 实为表单字段（POST 表单上传）。该返回值无法自描述协议，
**已标记 Deprecated，新代码请使用 `GetUploadPlan`**；语义说明保留供存量代码参考。

### 预签名下载（OSS / COS / 七牛云）

`GetPresignDownloadURL` 生成私有签名下载 URL，客户端直接 GET 即可下载，支持覆盖响应头（下载文件名、Content-Type 等）：

```go
url, headers, err := att.GetPresignDownloadURL(ctx, "releases/pkg.zip", &remote.PresignDownloadOptions{
    Expires:                    30 * time.Minute,
    ResponseContentDisposition: "attachment;filename=pkg.zip", // oss/cos 原样覆盖；qiniu 取 filename 通过 attname 实现
    ResponseContentType:        "application/octet-stream",   // qiniu 不支持，显式传入会返回 ErrOptionUnsupported（不再静默忽略）
})
```

- OSS 返回的 `headers` 为 V4 签名请求头，客户端请求时需原样携带；COS 与七牛云签名全部在 URL 查询参数中，`headers` 为空 map。
- 七牛云预签名下载与流式下载依赖 `QiniuStruct.DownloadDomain`（需在七牛控制台绑定到 Bucket），
  未配置时返回包装了 `remote.ErrCapabilityUnavailable` 的错误。
- 七牛云普通下载不支持 `ResponseContentType` 与 `ResponseCacheControl`：显式传入时返回
  包装了 `remote.ErrOptionUnsupported` 的错误，不做静默降级。调用方可先查询能力矩阵
  （见下节）确认平台差异，再决定是否设置这些选项。

### 对象元信息与流式下载

```go
// 读取对象元信息（大小、Content-Type、ETag、自定义元数据），对象不存在时返回 remote.ErrObjectNotFound
meta, err := att.HeadObjectMeta(ctx, "images/2024/01/example.jpg")

// 打开流式下载，适合大文件边读边处理（如分块校验哈希），调用方负责关闭
reader, err := att.OpenDownload(ctx, "releases/pkg.zip", &remote.OpenDownloadOptions{
    Range: "bytes=0-1023", // 可选，HTTP Range
})
if err == nil {
    defer reader.Close()
    _, _ = io.Copy(file, reader)
}
```

`oss`、`cos` 与 `qiniu` 支持上述能力；其余存储类型返回包装了 `remote.ErrCapabilityUnsupported` 的错误。

### 能力自省与启动校验

每个存储客户端都实现了 `remote.CapabilityReporter` 接口，返回强类型能力矩阵
`remote.CapabilitySet`（含 `Supported` / `Available` / `Reason` 三态），供启动检查、
功能开关与前端能力展示使用：

```go
client, _ := remote.NewClient(remote.TypeQiniu, qiniuConfig)
caps := client.(remote.CapabilityReporter).Capabilities()

// 七牛未配置 DownloadDomain 时：
// caps.Download = {Supported: true, Available: false, Reason: "七牛云下载依赖 DownloadDomain..."}
```

推荐在应用启动期按实际依赖显式声明所需能力，配置残缺时启动即失败，
避免「上线后首次下载才发现 DownloadDomain 未配置」：

```go
att := attachment.New(c, baseConfig, remoteConfig)
if err := att.CheckRemoteCapabilities(
    remote.CapabilityDownload,
    remote.CapabilityPresignDownload,
); err != nil {
    log.Fatalf("存储能力校验失败: %v", err)
}
```

校验规则：

- 全部通过返回 `nil`；存在缺失时返回聚合错误（多个缺失能力合并为一个错误）；
- 平台不支持 → `errors.Is(err, remote.ErrCapabilityUnsupported)`；
- 平台支持但当前配置不可用 → `errors.Is(err, remote.ErrCapabilityUnavailable)`；
- 构造期只校验 AccessKey/Bucket 等基础配置，**不因能力缺失拒绝创建客户端**——
  纯上传/管理场景可以合法使用只配置了部分能力的客户端。

### 错误语义

能力缺失统一使用三件套哨兵错误，调用方通过 `errors.Is` 细分处理：

| 错误 | 含义 | 典型场景 |
| --- | --- | --- |
| `remote.ErrCapabilityUnsupported` | 平台协议层面不支持该能力 | FTP/SFTP 调用 `HeadObjectMeta` |
| `remote.ErrCapabilityUnavailable` | 平台支持但当前配置不完整 | 七牛未配置 `DownloadDomain` 时调用下载 |
| `remote.ErrOptionUnsupported` | 支持该操作但不支持显式传入的选项 | 七牛下载传入 `ResponseContentType` |

- `remote.ErrPresignNotSupported` 已标记 **Deprecated**，仅为旧 `GetPresignURL` 三元组路径保留。
- 「选项不支持」不做静默降级：调用方显式传入平台不支持且无法等价实现的选项时直接报错，
  杜绝「以为生效了实际被忽略」的隐性 bug。

### 逃生舱：平台特有行为

统一接口覆盖共性能力；需要平台特有行为（如七牛分片/断点续传、COS 数据万象、
OSS 图片处理）时，**直接使用导出的构造函数创建具体客户端使用，不经 `NewClient`/`Attachment`**：

```go
qiniuClient, err := remote.NewQiniuClient(remote.QiniuConfig(qiniuConfig))
// 直接使用 storage.FormUploader / BucketManager 等平台原生能力
```

构造函数均已导出（`NewOSSClient` / `NewCOSClient` / `NewQiniuClient` / `NewFTPClient` /
`NewSFTPClient` / `NewSelfHostClient`），
具体客户端类型同时实现了统一 `Client` 接口与各可选能力接口，可与统一入口混用。

#### 可选能力接口总表

统一 `Client` 接口覆盖基础 CRUD；其余能力以「可选接口 + 类型断言」的方式按需探测。
`Attachment` 层方法（`att.GetUploadPlan` 等）内部已完成断言分流，业务端通常无需直接断言；
需要脱离统一入口单独使用某项能力时，按下表取用：

| 可选接口 | 核心方法 | 实现方 | 探测 / 调用方式 | 文档章节 |
| --- | --- | --- | --- | --- |
| `CapabilityReporter` | `Capabilities()` | 全部存储客户端 | 类型断言；配合 `RequireCapabilities` 做启动期校验 | 能力自省与启动校验 |
| `UploadPlanner` | `GetUploadPlan` | oss / cos / qiniu / selfhost | `att.GetUploadPlan` 或类型断言 | 客户端直传（UploadPlan，推荐） |
| `PresignUploader`（Deprecated） | `PresignUpload` | oss / cos / qiniu / selfhost | 仅旧代码兼容，新代码改用 `UploadPlanner` | 预签名上传（旧三元组接口） |
| `PresignDownloader` | `PresignGet` | oss / cos / qiniu / selfhost | `att.GetPresignDownloadURL` 或类型断言 | 预签名下载 |
| `ObjectExister` | `Exists` | oss / cos / qiniu / selfhost | `att.ObjectExists` 或类型断言 | 对象存在性检测 |
| `ObjectMetaReader` | `HeadObjectMeta` | oss / cos / qiniu / selfhost | `att.HeadObjectMeta` 或类型断言 | 对象元信息与流式下载 |
| `StreamDownloader` | `OpenDownload` | oss / cos / qiniu / selfhost（FTP/SFTP 不支持） | `att.OpenDownload` 或类型断言 | 对象元信息与流式下载 |
| `SeekDownloader`（逃生舱能力，不进能力矩阵） | `OpenSeekDownload` | 仅 selfhost | 仅类型断言探测 | 上文 SeekDownloader 小节 |
| `PublicDownloadReporter`（部署配置语义，不进能力矩阵） | `PublicDownloadEnabled()` | 仅 selfhost（透出 `Public` 配置） | 仅类型断言探测（网关内部即此方式） | 公有/私有双模式（Public） |

说明：

- 「不进能力矩阵」的两类接口与平台/配置强绑定（SeekDownloader 仅本地文件天然满足；
  PublicDownloadReporter 是部署期配置开关），不存在「配置残缺导致不可用」的中间态，
  故不参与 `CapabilitySet` 与 `RequireCapabilities` 校验；其余接口在能力矩阵中均有对应能力项。
- 类型断言失败（`ok == false`）表示当前存储平台不具备该能力，调用方应走统一入口的
  降级或错误路径（统一入口返回包装 `remote.ErrCapabilityUnsupported` 的错误），不应强行调用。

`SeekDownloader` 同样属于逃生舱类能力：仅本地文件类存储（selfhost）天然满足 `io.ReadSeekCloser`
语义（HTTP 响应流不可回退），因此**不在 `Capabilities()` 能力矩阵中登记**，调用方通过类型断言探测：

```go
if seeker, ok := client.(remote.SeekDownloader); ok {
    reader, err := seeker.OpenSeekDownload(ctx, "videos/a.mp4")
    // 可随机定位的流：可直接交给 http.ServeContent、媒体解析器等需要 ReadSeeker 的 API
}
```

签名网关内部正是这样使用该能力：selfhost 走 `SeekDownloader + http.ServeContent`
（完整处理 Range/206/条件请求），不可 Seek 的平台自动降级到 StreamDownloader / 全量下载路径。

### 对象存在性检测

预签名上传存在「客户端拿到 URL 却未真正上传」的情况，因此秒传命中时需要校验对象是否真实存在：

```go
ok, err := att.ObjectExists(ctx, "images/2024/01/example.jpg")
```

- `oss` 与 `cos` 通过 HEAD Object 低成本探测，`qiniu` 通过 Stat 接口探测（612 视为不存在），对象不存在时均返回 `(false, nil)`。
- 不支持探测的存储类型（如 FTP/SFTP）按「存在」处理，返回 `(true, nil)`，以保持既有秒传行为。

### 使用分组管理

```go
package main

import (
    "fmt"
    "github.com/gin-gonic/gin"
    "github.com/jcbowen/jcbaseGo"
    "github.com/jcbowen/jcbaseGo/component/attachment"
)

func main() {
    r := gin.Default()

    r.POST("/upload-group", func(c *gin.Context) {
        file, err := c.FormFile("file")
        if err != nil {
            c.JSON(400, gin.H{"error": "文件上传失败"})
            return
        }

        config := &jcbaseGo.AttachmentStruct{
            StorageType: "local",
            LocalDir:    "uploads",
        }

        att := attachment.New(c, config)

        // 使用分组管理
        opt := &attachment.Options{
            Group:    "user_avatar", // 分组名称
            FileData: file,
            FileType: "image",
            MaxSize:  2 * 1024 * 1024,
        }

        result := att.Upload(opt).Save()

        if result.HasError() {
            c.JSON(400, gin.H{"error": result.Error().Error()})
            return
        }

        c.JSON(200, gin.H{
            "message": "分组文件上传成功",
            "data": gin.H{
                "filename": result.FileName,
                "filepath": result.FileAttachment,
                "group":   "user_avatar",
            },
        })
    })

    r.Run(":8080")
}
```

### 生成访问 URL

```go
package main

import (
    "fmt"
    "github.com/jcbowen/jcbaseGo/component/attachment"
)

func main() {
    // 创建附件实例（不需要 gin 上下文）
    att := attachment.New(nil, nil)

    // 生成完整的访问 URL
    filePath := "images/2023/10/0112345678901234567890.jpg"
    
    // 本地访问 URL（不追加时间戳）
    localURL := att.ToMedia(filePath, true, true)
    fmt.Printf("本地访问 URL: %s\n", localURL)
    
    // 远程访问 URL（第二个参数传 false 会追加 ?v= 时间戳以绕过缓存）
    remoteURL := att.ToMedia(filePath, false, false)
    fmt.Printf("远程访问 URL（带缓存时间戳）: %s\n", remoteURL)
    
    // 不带时间戳的远程访问 URL
    remoteURLNoCache := att.ToMedia(filePath, false, true)
    fmt.Printf("不带缓存时间戳的远程访问 URL: %s\n", remoteURLNoCache)
}
```

## 自托管签名网关（selfhost）

`selfhost` 存储类型用于把自建服务器上的文件以 OSS 式签名 URL 暴露给客户端：文件仍落在本地目录，但访问与上传都由 HMAC 签名控制，服务端不中转文件数据。

### 与 local 模式的边界（务必遵守）

| 模式 | 文件访问方式 | 适用场景 |
|---|---|---|
| `local` | 应用自行静态挂载 `LocalDir` 目录 | 公开文件，无需访问控制 |
| `selfhost` | 签名网关 `/attachments/{key}?token=...` | 私有文件、客户端直传 |

- **不要对同一目录同时启用两种访问方式**：静态挂载会绕过签名，使 token 形同虚设。使用 selfhost 时应关闭静态目录挂载，或将 `LocalDir` 与 `RootDir` 指向不同目录。
- **`RootDir` 必须是绝对路径**（POSIX 以 `/` 开头，Windows 以盘符或 UNC 开头），避免相对 `./` 随工作目录漂移造成越权读取。
- `jcbaseGo` 只提供可嵌入组件：不监听端口、不绑定 Web 框架、不读应用配置。应用负责挂载路由、叠加鉴权、注入密钥。

### 服务端配置

```go
import (
    "github.com/jcbowen/jcbaseGo"
    "github.com/jcbowen/jcbaseGo/component/attachment/remote"
)

config := jcbaseGo.SelfHostedStruct{
    RootDir:       "/data/attachments",            // 必须绝对路径
    BaseURL:       "https://cdn.example.com/",     // 对外签名 URL 基地址，以 / 结尾
    Secret:        "replace-with-random-32-bytes", // HMAC 密钥，至少 32 字节随机值
    MaxExpires:    time.Hour,                      // 签名最大有效期，零为 24 小时
    MaxUploadSize: 10 << 20,                       // 上传上限 10MB，零表示不限制
    PathPrefix:    "/attachments/",                // 网关挂载前缀
    Public:        false,                          // 公有下载模式，默认 false（私有）
}
client, err := remote.NewSelfHostClient(remote.SelfHostConfig(config))
```

**ini 配置注意**：`MaxExpires` 的类型是 `time.Duration`，ini 文件里必须写成带单位的字符串（如 `max_expires = 24h`）。
写纯数字（如 `max_expires = 3600`）会被 ini.v1 解析为 **3600 纳秒**，而非 3600 秒；留空则保持零值并使用默认 24 小时。

### 应用挂载网关（标准库 net/http 示例）

```go
import "github.com/jcbowen/jcbaseGo/component/attachment/gateway"

handler, err := gateway.NewHandler(client, client.Signer())
if err != nil { panic(err) }
http.Handle("/attachments/", handler) // 可在此路由外层叠加应用自己的 Auth 中间件
```

`client.Signer()` 与签发 URL 使用**同一个签名器实例**，确保密钥与 TTL 不漂移。Gin 等框架可通过 `gin.WrapH(handler)` 挂载。

> **CORS 提示**：网关自身不处理 CORS（OPTIONS 预检会得到 405/401，且响应不带
> `Access-Control-*` 头）。若前端需要**跨域**直传（浏览器 PUT/POST 到非同源网关地址），
> 应用必须在网关外层自行包裹 CORS 中间件（如 Gin 的 `cors` 中间件或标准库自写预处理），
> 放行 `PUT/POST/OPTIONS` 与 `Content-Type` 等请求头；同源直传不受影响。
> OSS/COS 可在云控制台配置 CORS，网关路径没有对等出口，需应用层自理。

### 客户端直传与下载

服务端签发后，前端仍按 `UploadPlan.Mode` 统一处理，无需感知存储类型：

```go
plan, err := att.GetUploadPlan(ctx, "images/a.png", nil)
// plan.Mode == "put-url"，plan.Method == "PUT"
// plan.Headers["X-Upload-Max-Bytes"] 为上传体积上限，前端应在发起请求前检查
```

前端：`fetch(plan.URL, { method: plan.Method, headers: plan.Headers, body: file })`。
网关侧用 `http.MaxBytesReader` 二次强制上限，超限返回 413。

预签名下载：`att.GetPresignDownloadURL(ctx, key, opts)` 返回带签名的 GET URL；`ResponseContentDisposition` / `ResponseContentType` / `ResponseCacheControl` 会签进 token，由网关设置响应头。公有模式不影响签名链接，两者可并存使用。

### 公有/私有双模式（Public）

selfhost 对齐 OSS 的访问模型，支持公有/私有两种模式，由 `SelfHostedStruct.Public` 配置决定：

| 模式 | 下载访问 | 上传/删除 | ToMedia |
| --- | --- | --- | --- |
| 私有（默认，`Public: false`） | 必须携带签名 token，匿名请求 401 | 强制验签 | ❌ 不可用，降级返回原始路径并记日志 |
| 公有（`Public: true`） | GET/HEAD 免 token 匿名访问 | **仍强制验签**，不受 Public 影响 | ✅ 拼接 `BaseURL + PathPrefix + key`（免 token） |

```go
config := jcbaseGo.SelfHostedStruct{
    RootDir: "/data/attachments", BaseURL: "https://cdn.example.com/",
    Secret: "replace-with-random-32-bytes", Public: true, // 开启公有下载
}
att.ToMedia("images/a.png") // => https://cdn.example.com/attachments/images/a.png
```

注意：

- 公有只放宽「读」（GET/HEAD），写操作（PUT/DELETE）始终要求签名，网关据此探测客户端的
  `remote.PublicDownloadReporter` 接口；
- 需要覆盖下载响应头（文件名、Content-Type）或更强控制时，公有模式下仍应使用签名链接；
- 私有模式下获取访问链接**只能用 `GetPresignDownloadURL`**（或 `GetUploadPlan`）。

**⚠️ selfhost 下 `ToMedia` 的行为按 Public 分支**：

- `Public: true`：正常拼接免签名的公有访问 URL（域名取 `VisitDomain`，默认回退 `BaseURL`；
  前缀取 `PathPrefix`，默认 `/attachments/`）；
- `Public: false` 或未传 `SelfHostedStruct` 形态的 `RemoteConfig`：**降级返回原始 `src` 并记录日志**——
  此时拼出的 URL 既不含网关前缀也不携带 token，必然被网关以 401 拒绝；组件不 panic
  （`ToMedia` 常在模板渲染期调用，fail-fast 会打崩整页请求），配置问题通过日志暴露，
  私有模式获取访问链接请改用 `GetPresignDownloadURL`。

### 安全说明

- 签名覆盖 `op / key / exp / maxBytes / 下载响应头`，使用 HMAC-SHA256 与常量时间比较；篡改任意字段或换密钥均无法通过校验。
- 过期前同一 URL **可重复使用**：无状态 HMAC 不记录已消费 token，`nonce` 字段仅为协议预留，**不提供防重放能力**。需要一次性链接须在应用层另外实现消费记录。
- 对象键拒绝绝对路径、反斜杠与 `..` 段，防止路径穿越；网关还要求 URL 路径中的 key 与签名载荷中的 key 完全一致。
- 上传体积分两层：`MaxUploadSize` 是**业务侧**限制（写进签名 token 与 `UploadPlan.Headers`），
  网关侧另有 `WithMaxRequestBodyBytes` **硬上限**（默认 100MB），取两者较小值生效。
  即使业务配置为「不限制」，网关硬上限仍防止持有效签名的请求耗尽内存；可用
  `gateway.NewHandler(client, signer, gateway.WithMaxRequestBodyBytes(10<<20))` 调整。
- 下载优先走可 Seek 客户端 + `http.ServeContent`，标准库完整处理 Range/206/条件请求；
  不可 Seek 的云存储降级路径会补齐 `Content-Range` / `Content-Length`，
  无法产出完整 `Content-Range`（Range 语法不识别或总大小未知）时忽略 Range 按 200 全量返回。
- `plan.ExpiresAt` 与 token 内 `exp` 由同一个 `ClampExpires` 计算，前端按 `ExpiresAt` 续期判断不会误判。

**已知限制（后续演进方向）**：网关上传目前用 `io.ReadAll` 把请求体整块读入内存
（受硬上限约束，默认 100MB）。根因是统一接口 `Client.Upload` 只接受 `[]byte`；
若未来出现大文件自托管上传场景，应为 `remote.Client` 增加 `UploadStream` 类可选接口，
网关改为流式落盘，避免全量驻留内存。

## 错误处理

### 错误检查方法

```go
result := att.Upload(opt).Save()

// 检查是否有错误
if result.HasError() {
    // 获取第一个错误
    fmt.Printf("错误: %v\n", result.Error())
    
    // 获取所有错误
    errors := result.Errors()
    for _, err := range errors {
        fmt.Printf("详细错误: %v\n", err)
    }
}
```

### 常见错误类型

- **文件类型不支持**：文件扩展名不在允许的列表中
- **文件大小超限**：文件大小超过配置的最大限制
- **目录创建失败**：无法创建文件存储目录
- **文件保存失败**：无法将文件保存到目标位置
- **Base64 解析失败**：Base64 数据格式不正确

## 测试

组件测试全部可以在本地完成，运行 `go test` 时不需要连接任何外部服务器，也不依赖网络环境。

```bash
# 运行组件全部测试
go test ./component/attachment/...

# 带竞态检测运行
go test ./component/attachment/... -race
```

### 本地测试服务器

FTP 与 SFTP 的用例在测试进程内启动本地服务器，测试结束自动关闭，文件只保存在进程内存中：

| 文件 | 说明 |
| --- | --- |
| `remote/ftpserver_test.go` | 内存 FTP 服务器，监听 `127.0.0.1` 随机端口，实现 `USER / PASS / FEAT / TYPE / EPSV / PASV / STOR / RETR / MLSD / MKD / CWD / DELE / SIZE / MDTM / NOOP / QUIT` 等命令 |
| `remote/sftpserver_test.go` | 内存 SFTP 服务器，基于 SSH 服务端（测试期生成 ed25519 主机密钥）与内存文件系统实现 |

设计要点：

1. **零外部依赖**：服务器绑定回环地址的随机端口，不占用固定端口，不产生端口冲突。
2. **不落磁盘**：FTP 使用内存目录树，SFTP 使用内存文件系统，测试结束后数据随进程释放。
3. **不新增依赖**：实现全部基于项目已有依赖（标准库、`jlaffaye/ftp`、`pkg/sftp`、`golang.org/x/crypto/ssh`）。
4. **COS / OSS / 七牛云用例**：仅做预签名 URL 的本地签名计算、能力矩阵断言、直传计划形状校验与客户端构造，不发起任何网络请求。

### 真实云集成测试（`-tags=integration`）

对象存储的 SDK 交互存在本地单测无法覆盖的盲区（如七牛 SDK 在客户端本地强校验 `limit`、
签名被服务端拒绝等），因此提供真实云端到端契约测试：`remote/integration_test.go`，
以 `//go:build integration` 门控，凭证通过环境变量注入，普通 CI（无凭证）自动跳过。

```bash
# 七牛云
export QINIU_TEST_ACCESS_KEY=xxx QINIU_TEST_SECRET_KEY=xxx
export QINIU_TEST_BUCKET=xxx QINIU_TEST_DOWNLOAD_DOMAIN=https://dl.example.com
# 腾讯云 COS
export COS_TEST_SECRET_ID=xxx COS_TEST_SECRET_KEY=xxx
export COS_TEST_REGION=ap-guangzhou COS_TEST_BUCKET=demo-1250000000
# 阿里云 OSS
export OSS_TEST_ACCESS_KEY_ID=xxx OSS_TEST_ACCESS_KEY_SECRET=xxx
export OSS_TEST_ENDPOINT=oss-cn-hangzhou.aliyuncs.com OSS_TEST_BUCKET_NAME=demo

go test -tags=integration ./component/attachment/remote/ -run TestIntegration -v
```

三个平台执行同一套契约用例，防止各适配器语义分叉：

1. CRUD：上传/下载内容一致、删除后 Exists 为 false；
2. List 语义：默认参数（MaxKeys=0）、超限参数（MaxKeys=5000，七牛由客户端钳制）、单页 + Marker 分页闭环；
3. 直传：按 `UploadPlan.Mode` 真实执行（PUT+签名头 / multipart+表单字段）；
4. 元信息：尺寸与 Content-Type；
5. 预签名下载：真实 GET 校验内容与 `ResponseContentDisposition`；
6. 流式下载：Range 请求；
7. 不存在语义：`Download` / `HeadObjectMeta` → `ErrObjectNotFound`，`Exists` → false；
8. 清理：测试对象全部删除，不残留（含失败路径的 `t.Cleanup`）。

建议凭证使用独立的测试 Bucket（或独立前缀），并授予最小权限。

首次使用 OSS form-token（`PresignOptions.ContentType` 非空）联调时，需额外验证 policy 中的
`x-oss-content-type` 条件键：正常 POST 应返回 200 且对象 MIME 正确，篡改该表单域应被服务端拒绝。
该键按官方「表单域对应条件」通用规则推断可用，但官方条件字段表未逐项列举，故以真实服务端结果为准；
若返回 403，可改用官方列举的 `content-type` 条件或仅下发表单域。

### 已移除的真实测试服依赖

早期 FTP / SFTP 用例需要连接测试服才能执行，相关环境变量（`FTP_TEST_ADDRESS`、`FTP_TEST_USERNAME`、`FTP_TEST_PASSWORD`、`FTP_TEST_SKIP`、`SFTP_TEST_RUN`、`SFTP_TEST_ADDRESS` 等）已全部废弃并移除，源码中不再保留任何指向测试服的地址。

## 性能优化建议

1. **文件大小限制**：根据实际需求设置合理的文件大小限制
2. **存储类型选择**：根据访问频率选择合适的存储类型
3. **CDN 加速**：对于图片等静态资源，建议使用 CDN 加速
4. **异步上传**：对于大文件上传，可以考虑使用异步处理

## 安全考虑

- 严格验证文件类型，防止恶意文件上传
- 设置合理的文件大小限制
- 对上传的文件进行病毒扫描（如果适用）
- 使用安全的存储服务，配置适当的访问权限

## API 参考

### 主要结构体

#### Attachment
附件管理的主要结构体

**字段：**
- `Opt *Options` - 上传选项配置
- `GinContext *gin.Context` - Gin 上下文
- `BaseConfig *jcbaseGo.AttachmentStruct` - 基础配置
- `RemoteConfig interface{}` - 远程存储配置
- `FileType string` - 文件类型
- `FileName string` - 文件名
- `FileSize int64` - 文件大小
- `FileAttachment string` - 文件相对路径
- `FileMD5 string` - 文件 MD5 值
- `FileExt string` - 文件扩展名
- `Width int` - 图片宽度
- `Height int` - 图片高度

**方法：**
- `New(args ...interface{}) *Attachment` - 创建附件实例
- `Upload(opt *Options) *Attachment` - 配置上传选项
- `SetBeforeSave(fn func(a *Attachment) bool) *Attachment` - 设置保存前回调
- `Save() *Attachment` - 保存文件
- `ToMedia(src string, args ...interface{}) string` - 生成访问 URL
- `ToSource(src string, args ...bool) string` - 将访问 URL 还原为相对路径（对齐 PHP 端 `Util::removeMediaDomain`）
- `GetUploadPlan(ctx context.Context, remotePath string, opts *remote.PresignOptions) (*remote.UploadPlan, error)` - 生成自描述客户端直传计划（推荐），按 `plan.Mode` 统一执行，支持 oss、cos 与 qiniu
- `CheckRemoteCapabilities(required ...remote.Capability) error` - 立即创建远程客户端并校验所需能力，建议应用启动期调用
- `GetPresignURL(ctx context.Context, remotePath string, opts *remote.PresignOptions) (string, map[string]string, error)` - 生成预签名上传 URL / 上传授权（**Deprecated**，请改用 GetUploadPlan），支持 oss、cos 与 qiniu
- `GetPresignDownloadURL(ctx context.Context, remotePath string, opts *remote.PresignDownloadOptions) (string, map[string]string, error)` - 生成预签名下载 URL，支持 oss、cos 与 qiniu
- `ObjectExists(ctx context.Context, remotePath string) (bool, error)` - 判断远端对象是否存在，支持 oss、cos 与 qiniu
- `HeadObjectMeta(ctx context.Context, remotePath string) (*remote.ObjectMeta, error)` - 读取远端对象元信息，支持 oss、cos 与 qiniu
- `OpenDownload(ctx context.Context, remotePath string, opts *remote.OpenDownloadOptions) (io.ReadCloser, error)` - 打开流式下载，支持 oss、cos 与 qiniu
- `HasError() bool` - 检查是否有错误
- `Error() error` - 获取第一个错误
- `Errors() []error` - 获取所有错误

#### Options
上传选项配置结构体

**字段：**
- `Group string` - 附件分组
- `FileData interface{}` - 文件数据
- `FileType string` - 文件类型
- `MaxSize int64` - 最大文件大小
- `AllowExt []string` - 允许的文件扩展名

## 贡献指南

欢迎提交 Issue 和 Pull Request 来改进 Attachment 组件。

## 许可证

Attachment 组件遵循 MIT 许可证。