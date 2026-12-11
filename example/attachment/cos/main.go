package main

import (
	"fmt"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/jcbowen/jcbaseGo"
	"github.com/jcbowen/jcbaseGo/component/attachment"
	"github.com/jcbowen/jcbaseGo/component/attachment/remote"
)

// main 演示如何生成腾讯云 COS 预签名上传 URL，供客户端直传文件。
func main() {
	r := gin.Default()

	r.POST("/presign-cos", func(c *gin.Context) {
		// 基础配置，存储类型必须为 cos
		baseConfig := &jcbaseGo.AttachmentStruct{
			StorageType: "cos",
			LocalDir:    "uploads",
		}

		// COS 远程配置，请替换为真实配置
		// - Url 可省略，省略时通过 Bucket 与 Region 自动构造
		// - Token 使用 STS 临时密钥时填写，永久密钥可留空
		cosConfig := jcbaseGo.COSStruct{
			SecretId:  "your-secret-id",
			SecretKey: "your-secret-key",
			Token:     "your-session-token",
			Region:    "ap-guangzhou",
			Bucket:    "your-bucket-1250000000",
			Url:       "https://your-bucket-1250000000.cos.ap-guangzhou.myqcloud.com",
		}

		// 创建附件实例
		att := attachment.New(c, baseConfig, cosConfig)

		// 生成自描述直传计划，有效期 10 分钟
		opts := &remote.PresignOptions{
			Expires: 10 * time.Minute,
			// ContentType: "image/jpeg", // 如需限制文件类型可取消注释
			// Metadata:    map[string]string{"x-cos-meta-uid": "12345"}, // 自定义元数据建议使用 x-cos-meta- 前缀；未加前缀会自动补齐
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

	if err := r.Run(":8080"); err != nil {
		fmt.Printf("服务启动失败: %v\n", err)
	}
}
