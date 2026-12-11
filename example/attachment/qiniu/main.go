package main

import (
	"fmt"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/jcbowen/jcbaseGo"
	"github.com/jcbowen/jcbaseGo/component/attachment"
	"github.com/jcbowen/jcbaseGo/component/attachment/remote"
)

// main 演示七牛云 kodo 的预签名上传授权、预签名下载与对象元信息读取。
//
// 七牛云上传模型与 OSS/COS 不同：没有预签名 PUT URL，服务端生成上传凭证（upToken），
// 客户端以 multipart/form-data 携带返回的表单字段 POST 至上传域名直传。
func main() {
	r := gin.Default()

	// 预签名上传授权：返回上传域名 + 需随表单携带的字段（token、key、元数据）
	r.POST("/presign-qiniu-upload", func(c *gin.Context) {
		// 基础配置，存储类型必须为 qiniu
		baseConfig := &jcbaseGo.AttachmentStruct{
			StorageType: "qiniu",
			LocalDir:    "uploads",
		}

		// 七牛云远程配置，请替换为真实配置
		// - UploadHost 可省略，省略时使用 https://upload.qiniup.com（自动就近调度）
		// - DownloadDomain 预签名下载与流式下载必填，需在七牛控制台绑定到 Bucket
		qiniuConfig := jcbaseGo.QiniuStruct{
			AccessKey:      "your-access-key",
			SecretKey:      "your-secret-key",
			Bucket:         "your-bucket",
			DownloadDomain: "https://dl.example.com",
		}

		att := attachment.New(c, baseConfig, qiniuConfig)

		// 生成自描述直传计划，有效期 10 分钟
		opts := &remote.PresignOptions{
			Expires: 10 * time.Minute,
			// ContentType 会转换为上传策略的 MimeLimit，服务端校验文件真实类型
			// ContentType: "image/jpeg",
			// Metadata: map[string]string{"uid": "12345"}, // 未加前缀会自动补齐为 x-qn-meta-uid
		}
		plan, err := att.GetUploadPlan(c.Request.Context(), "images/2024/01/example.jpg", opts)
		if err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}

		// 七牛为 form-token 模式：客户端以 multipart/form-data 将 plan.FormFields
		// 与文件字段 plan.FileField 一并 POST 至 plan.URL 即可直传
		c.JSON(200, gin.H{
			"message": "七牛云上传授权生成成功",
			"data": gin.H{
				"mode":   plan.Mode,
				"method": plan.Method,
				"url":    plan.URL,
				// 前端以 multipart/form-data 携带这些表单字段，再附加 file 字段即可直传
				"form_fields": plan.FormFields,
				"file_field":  plan.FileField,
				"expires_at":  plan.ExpiresAt,
			},
		})
	})

	// 预签名下载：生成私有空间签名下载 URL
	r.GET("/presign-qiniu-download", func(c *gin.Context) {
		baseConfig := &jcbaseGo.AttachmentStruct{StorageType: "qiniu", LocalDir: "uploads"}
		qiniuConfig := jcbaseGo.QiniuStruct{
			AccessKey:      "your-access-key",
			SecretKey:      "your-secret-key",
			Bucket:         "your-bucket",
			DownloadDomain: "https://dl.example.com",
		}
		att := attachment.New(c, baseConfig, qiniuConfig)

		url, _, err := att.GetPresignDownloadURL(c.Request.Context(), "releases/pkg.zip", &remote.PresignDownloadOptions{
			Expires:                    30 * time.Minute,
			ResponseContentDisposition: "attachment;filename=pkg.zip",
		})
		if err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}

		c.JSON(200, gin.H{"message": "预签名下载 URL 生成成功", "data": gin.H{"url": url}})
	})

	if err := r.Run(":8080"); err != nil {
		fmt.Printf("服务启动失败: %v\n", err)
	}
}
