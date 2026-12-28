package attachment

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"  // 导入 GIF 支持
	_ "image/jpeg" // 导入 JPEG 支持
	_ "image/png"  // 导入 PNG 支持
	"io"
	"log"
	"math"
	"mime"
	"mime/multipart"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/jcbowen/jcbaseGo"
	"github.com/jcbowen/jcbaseGo/component/attachment/remote"
	"github.com/jcbowen/jcbaseGo/component/helper"
)

// Attachment 附件结构体，包含文件头信息、扩展名、保存目录和错误列表
type Attachment struct {
	Opt *Options // 附件实例化时的参数选项

	GinContext   *gin.Context               // gin上下文
	BaseConfig   *jcbaseGo.AttachmentStruct // 附件配置信息
	RemoteConfig interface{}                // 远程附件配置

	FileType       string // 附件类型
	FileName       string // 附件名
	FileSize       int64  // 附件大小
	FileAttachment string // 附件相对路径
	FileMD5        string // 附件MD5
	FileExt        string // 文件扩展名
	Width          int    // 图片宽
	Height         int    // 图片高

	saveDir    string                   // 文件保存目录
	errors     []error                  // 错误信息列表
	beforeSave func(a *Attachment) bool // 保存前的回调函数，可选

	remoteClient       remote.Client // 已创建的远程客户端实例缓存，避免每次调用重复创建
	remoteClientConfig interface{}   // 创建缓存客户端时使用的远程配置快照，用于检测配置变化
	remoteClientMu     sync.Mutex    // 保护远程客户端懒加载过程的互斥锁
}

// Options 附件实例化时的参数选项
type Options struct {
	Group string // 附件组，默认不分组（分组会文件类型目录前多一级分组目录）

	FileData interface{} // 文件数据，支持 base64 字符串、*multipart.FileHeader、[]byte
	FileType string      // 文件类型，默认为 image
	MaxSize  int64       // 最大文件大小
	AllowExt []string    // 允许的文件扩展名
}

// typeInfo 附件类型信息
type typeInfo struct {
	TypeName string   // 类型名
	MaxSize  int64    // 最大文件大小
	AllowExt []string // 允许的文件扩展名
}

// Types 附件类型
// 注意：扩展名白名单需与 PHP 主体服务（jcbase-yii2，业务层经
// Yii::$app->params['upload']['{type}']['extensions'] 配置覆盖）保持对齐，
// 单侧新增格式可能导致跨系统附件通道读不通。
var Types = map[string]*typeInfo{
	"image": {
		TypeName: "图片",
		AllowExt: []string{".gif", ".jpg", ".jpeg", ".bmp", ".png", ".ico", ".webp", ".heic"},
		MaxSize:  5 * 1024 * 1024, // 5MB
	},
	"voice": {
		TypeName: "音频",
		AllowExt: []string{".mp3", ".wma", ".wav", ".amr", ".m4a", ".aac", ".ogg", ".flac"},
		MaxSize:  50 * 1024 * 1024, // 50MB
	},
	"video": {
		TypeName: "视频",
		AllowExt: []string{".rm", ".rmvb", ".wmv", ".avi", ".mpg", ".mpeg", ".mp4", ".mov", ".mkv", ".flv", ".webm", ".3gp", ".m4v"},
		MaxSize:  300 * 1024 * 1024, // 300MB
	},
	"office": {
		TypeName: "办公文件",
		AllowExt: []string{
			".wps", ".wpt", ".doc", ".dot", ".docx", ".docm", ".dotm",
			".et", ".ett", ".xls", ".xlt", ".xlsx", ".xlsm", ".xltx", ".xltm", ".xlsb",
			".dps", ".dpt", ".ppt", ".pps", ".pot", ".pptx", ".ppsx", ".potx",
			".txt", ".csv", ".prn", ".pdf", ".xml",
		},
		MaxSize: 50 * 1024 * 1024, // 50MB
	},
	"zip": {
		TypeName: "压缩文件",
		AllowExt: []string{".zip", ".rar", ".apk", ".7z", ".wgt", ".tar", ".gz", ".bz2"},
		MaxSize:  500 * 1024 * 1024, // 500MB
	},
}

// New 创建一个新的附件实例
// args:
//   - GinContext *gin.Context Gin 上下文
//   - BaseConfig *jcbaseGo.AttachmentStruct 附件配置
//   - RemoteConfig interface{} 远程附件配置
func New(args ...interface{}) *Attachment {

	a := &Attachment{}

	// 第一个参数为 gin 上下文
	if ginCtx, ok := args[0].(*gin.Context); ok {
		a.GinContext = ginCtx
	} else {
		a.addError(fmt.Errorf("无效的参数，gin 上下文类型为 %T", args[0]))
	}

	// 第二个参数为基础附件配置
	if len(args) > 1 && args[1] != nil {
		if baseCfg, ok := args[1].(*jcbaseGo.AttachmentStruct); ok {
			a.BaseConfig = baseCfg
		} else {
			a.addError(fmt.Errorf("无效的参数，基础附件配置类型为 %T", args[1]))
		}
	} else {
		a.BaseConfig = &jcbaseGo.AttachmentStruct{}
	}
	if err := helper.CheckAndSetDefault(a.BaseConfig); err != nil {
		a.addError(err)
	}

	// 第三个参数为远程附件配置
	if len(args) > 2 && args[2] != nil {
		a.RemoteConfig = args[2]
	}

	// 初始化配置
	a.initConfig()

	return a
}

func (a *Attachment) initConfig() {
	// 自定义访问域名情况下不进行处理
	if a.BaseConfig.VisitDomain != "/" && a.BaseConfig.VisitDomain != "" {
		return
	}

	if a.GinContext != nil {
		a.BaseConfig.LocalVisitDomain = helper.GetHostInfo(a.GinContext.Request) + "/"
	} else {
		log.Println("gin上下文为空，无法获取域名信息")
	}

	switch a.BaseConfig.StorageType {
	case "local":
		if a.GinContext == nil {
			return
		}
		// 从gin上下文中获取域名信息
		a.BaseConfig.VisitDomain = a.BaseConfig.LocalVisitDomain
	case "cos":
		remoteConf, ok := a.RemoteConfig.(jcbaseGo.COSStruct)
		if !ok || remoteConf.SecretId == "" {
			log.Println("cos配置错误")
			return
		}
		a.BaseConfig.VisitDomain = remoteConf.CustomizeVisitDomain
	case "oss":
		remoteConf, ok := a.RemoteConfig.(jcbaseGo.OSSStruct)
		if !ok || remoteConf.AccessKeyId == "" {
			log.Println("oss配置错误")
			return
		}
		if remoteConf.CustomizeVisitDomain != "" {
			a.BaseConfig.VisitDomain = remoteConf.CustomizeVisitDomain
		} else {
			a.BaseConfig.VisitDomain = fmt.Sprintf("https://%s.%s/", remoteConf.BucketName, remoteConf.Endpoint)
		}
	case "sftp":
		remoteConf, ok := a.RemoteConfig.(jcbaseGo.SFTPStruct)
		if !ok || remoteConf.Address == "" {
			log.Println("sftp配置错误")
			return
		}
		a.BaseConfig.VisitDomain = remoteConf.CustomizeVisitDomain
	case "selfhost":
		remoteConf, ok := a.RemoteConfig.(jcbaseGo.SelfHostedStruct)
		if !ok || remoteConf.BaseURL == "" {
			log.Println("selfhost配置错误")
			return
		}
		a.BaseConfig.VisitDomain = remoteConf.CustomizeVisitDomain
		if a.BaseConfig.VisitDomain == "" {
			a.BaseConfig.VisitDomain = remoteConf.BaseURL
		}
	case "ftp":
		remoteConf, ok := a.RemoteConfig.(jcbaseGo.FTPStruct)
		if !ok || remoteConf.Address == "" {
			log.Println("ftp配置错误")
			return
		}
		a.BaseConfig.VisitDomain = remoteConf.CustomizeVisitDomain
	}
}

// Upload 初始化文件上传参数
func (a *Attachment) Upload(opt *Options) *Attachment {
	a.Opt = opt

	if a.Opt.FileType == "" {
		a.Opt.FileType = "image"
	}
	a.FileType = a.Opt.FileType

	// 整理存储目录
	a.saveDir = fmt.Sprintf("./%s/%ss/%s/", a.BaseConfig.LocalDir, a.Opt.FileType, time.Now().Format("2006/01"))
	if a.Opt.Group != "" {
		a.saveDir = fmt.Sprintf("./%s/%s/%ss/%s/", a.BaseConfig.LocalDir, a.Opt.Group, a.Opt.FileType, time.Now().Format("2006/01"))
	}
	a.saveDir, _ = filepath.Abs(a.saveDir)

	// 判断是否为文件限制补充默认配置
	typeDefaultInfo, ok := Types[a.Opt.FileType]
	if ok {
		if a.Opt.MaxSize == 0 && typeDefaultInfo.MaxSize > 0 {
			a.Opt.MaxSize = typeDefaultInfo.MaxSize
		}
		if len(a.Opt.AllowExt) == 0 && len(typeDefaultInfo.AllowExt) > 0 {
			a.Opt.AllowExt = typeDefaultInfo.AllowExt
		}
	}

	return a
}

// SetBeforeSave 设置保存文件前的回调函数
// - 回调函数返回 true 则继续保存，回调函数返回 false 则跳过
func (a *Attachment) SetBeforeSave(fn func(a *Attachment) bool) *Attachment {
	a.beforeSave = fn
	return a
}

// Save 保存文件到指定的附件目录
func (a *Attachment) Save() *Attachment {
	if a.HasError() {
		return a
	}

	// 如果没有初始化opt参数，应当返回错误
	if a.Opt == nil {
		a.addError(fmt.Errorf("无效的参数，opt 不能为空"))
		return a
	}

	var srcFile io.ReadSeeker
	var err error

	switch v := a.Opt.FileData.(type) {
	case *multipart.FileHeader:
		// 处理 *multipart.FileHeader 类型
		if v.Size == 0 {
			a.addError(fmt.Errorf("无效的参数，文件为空"))
			return a
		}
		a.FileSize = v.Size
		a.FileExt = strings.ToLower(filepath.Ext(v.Filename))
		srcFile, err = v.Open()
		if err != nil {
			a.addError(fmt.Errorf("打开源文件失败: %v", err))
			return a
		}
		defer func() {
			if c, ok := srcFile.(io.Closer); ok {
				_ = c.Close()
			}
		}()
	case multipart.FileHeader:
		// 处理 multipart.FileHeader 值类型
		if v.Size == 0 {
			a.addError(fmt.Errorf("无效的参数，文件为空"))
			return a
		}
		a.FileSize = v.Size
		a.FileExt = strings.ToLower(filepath.Ext(v.Filename))
		srcFile, err = v.Open()
		if err != nil {
			a.addError(fmt.Errorf("打开源文件失败: %v", err))
			return a
		}
		defer func() {
			if c, ok := srcFile.(io.Closer); ok {
				_ = c.Close()
			}
		}()
	case string:
		// 处理 Base64 编码的文件数据
		decodedData, err := a.parseBase64Data(v)
		if err != nil {
			a.addError(fmt.Errorf("解析 Base64 失败：%v", err))
			return a
		}
		srcFile = bytes.NewReader(decodedData)
		a.FileSize = int64(len(decodedData))
		// FileExt 已在 parseBase64Data 中获取
	case []byte:
		// 处理 []byte 数据
		srcFile = bytes.NewReader(v)
		a.FileSize = int64(len(v))
		// 需要确定文件扩展名
		if len(a.Opt.AllowExt) == 1 {
			a.FileExt = a.Opt.AllowExt[0]
		} else {
			a.addError(fmt.Errorf("无法确定文件扩展名，请在 Options 中指定 AllowExt"))
			return a
		}
	default:
		a.addError(fmt.Errorf("不支持的文件数据类型: %T", v))
		return a
	}

	// 计算文件 MD5
	if _, err := srcFile.Seek(0, io.SeekStart); err != nil {
		a.addError(fmt.Errorf("无法重置文件指针: %v", err))
		return a
	}
	hash := md5.New()
	if _, err := io.Copy(hash, srcFile); err != nil {
		a.addError(fmt.Errorf("计算文件 MD5 失败：%v", err))
		return a
	}
	a.FileMD5 = hex.EncodeToString(hash.Sum(nil))

	// 重置文件指针到文件开头
	if _, err = srcFile.Seek(0, io.SeekStart); err != nil {
		a.addError(fmt.Errorf("无法重置文件指针: %v", err))
		return a
	}

	// 如果设置了 beforeSave 回调函数，调用它
	if a.beforeSave != nil {
		if !a.beforeSave(a) {
			// 回调函数返回 false，不继续保存
			return a
		}
	}

	// 校验文件扩展名
	if len(a.Opt.AllowExt) > 0 && !helper.InArray(a.FileExt, a.Opt.AllowExt) {
		a.addError(fmt.Errorf("不支持的文件【%s】", a.FileExt))
		return a
	}

	// 判断文件大小是否超出限制
	if a.Opt.MaxSize > 0 && a.FileSize > a.Opt.MaxSize {
		a.addError(fmt.Errorf("文件大小不能超出[%s]", a.formatFileSize(a.Opt.MaxSize)))
		return a
	}

	// 如果是图片，应当获取宽高
	if a.FileType == "image" {
		img, _, err := image.Decode(srcFile)
		if err != nil {
			log.Println("解码图片失败: ", err)
			a.addError(err)
			return a
		}
		// 获取图片尺寸
		bounds := img.Bounds()
		a.Width = bounds.Dx()
		a.Height = bounds.Dy()
		// 重置文件指针到文件开头
		if _, err = srcFile.Seek(0, io.SeekStart); err != nil {
			a.addError(fmt.Errorf("无法重置文件指针: %v", err))
			return a
		}
	}

	// 提前创建文件目录，避免后续操作报错
	err = os.MkdirAll(a.saveDir, os.ModePerm)
	if err != nil {
		a.addError(fmt.Errorf("创建目录失败：%v", err))
		return a
	}

	// 生成随机文件名，如果目录不存在将会自动创建目录
	var fullDstFilePath string
	a.FileName, fullDstFilePath, err = a.fileRandomName(a.saveDir)
	if err != nil {
		a.addError(fmt.Errorf("生成随机文件名失败：%v", err))
		return a
	}

	// 创建目标文件
	dstFile, err := os.Create(fullDstFilePath)
	if err != nil {
		a.addError(fmt.Errorf("创建目标文件失败：%v", err))
		return a
	}
	defer func() {
		if err = dstFile.Close(); err != nil {
			log.Println("关闭文件失败: ", err)
		}
	}()

	// 复制文件内容
	if _, err = io.Copy(dstFile, srcFile); err != nil {
		a.addError(fmt.Errorf("拷贝文件内容失败：%v", err))
		return a
	}

	// 获取附件相对路径
	index := strings.Index(fullDstFilePath, a.BaseConfig.LocalDir+"/")
	if index == -1 {
		log.Println("未在路径中找到" + a.BaseConfig.LocalDir)
		a.addError(fmt.Errorf("未在路径中找到%s", a.BaseConfig.LocalDir))
	} else {
		a.FileAttachment = fullDstFilePath[index+len(a.BaseConfig.LocalDir+"/"):]
	}

	return a
}

// parseBase64Data 解析 Base64 字符串，返回解码后的数据，并设置文件扩展名
func (a *Attachment) parseBase64Data(base64Data string) ([]byte, error) {
	parts := strings.SplitN(base64Data, ",", 2)
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "data:") {
		return nil, fmt.Errorf("invalid base64 data")
	}

	mediaTypeSpec := strings.SplitN(parts[0][5:], ";", 2)
	mediaType := mediaTypeSpec[0]

	decodedData, err := base64.StdEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}

	// 自定义 MIME 类型到文件扩展名的映射表
	var extMap = map[string]string{
		"application/x-jpg": ".jpg",
		"image/jpg":         ".jpg",
		"image/jpeg":        ".jpg",
		"image/png":         ".png",
		"image/gif":         ".gif",
		"video/mp4":         ".mp4",
		"video/mpeg4":       ".mp4",
		"video/x-ms-wmv":    ".wmv",
		"audio/mpeg":        ".mp3",
		"audio/mp4":         ".mp4",
		"audio/x-ms-wma":    ".wma",
	}

	var ok bool
	a.FileExt, ok = extMap[mediaType]
	if !ok {
		// 使用 MIME 类型解析库提供的扩展名作为后备选项
		exts, err := mime.ExtensionsByType(mediaType)
		if err != nil || len(exts) == 0 {
			return nil, fmt.Errorf("无法获取 MIME 类型的扩展名: %s", mediaType)
		}
		a.FileExt = exts[0] // 使用 mime 提供的第一个扩展名
	}

	return decodedData, nil
}

// fileRandomName 生成随机文件名，确保文件名在指定目录下是唯一的
func (a *Attachment) fileRandomName(dir string) (string, string, error) {
	var filename, fullDstFile string
	for {
		dateStr := time.Now().Format("02150405")
		randomStr := helper.Random(22)
		filename = fmt.Sprintf("%s%s%s", dateStr, randomStr, a.FileExt)
		fullDstFile = filepath.Join(dir, filename)
		_, err := os.Stat(fullDstFile)
		if err == nil {
			// 文件已存在，继续生成新的文件名
			continue
		}
		if os.IsNotExist(err) {
			// 文件不存在，可以使用该文件名
			break
		} else {
			// 其他错误，返回错误信息
			return "", "", fmt.Errorf("检查文件状态时出错: %v", err)
		}
	}
	return filename, fullDstFile, nil
}

// formatFileSize 格式化文件大小，将字节单位转换为适当的单位（KB, MB, GB 等）并保留两位小数
func (a *Attachment) formatFileSize(size int64) string {
	const (
		KB = 1024
		MB = 1024 * KB
		GB = 1024 * MB
		TB = 1024 * GB
	)

	ceilToTwoDecimals := func(num float64) float64 {
		return math.Ceil(num*100) / 100
	}

	switch {
	case size >= TB:
		return fmt.Sprintf("%.2f TB", ceilToTwoDecimals(float64(size)/float64(TB)))
	case size >= GB:
		return fmt.Sprintf("%.2f GB", ceilToTwoDecimals(float64(size)/float64(GB)))
	case size >= MB:
		return fmt.Sprintf("%.2f MB", ceilToTwoDecimals(float64(size)/float64(MB)))
	case size >= KB:
		return fmt.Sprintf("%.2f KB", ceilToTwoDecimals(float64(size)/float64(KB)))
	default:
		return fmt.Sprintf("%d Bytes", size)
	}
}

// GetPresignURL 生成预签名上传 URL。
// - ctx: 请求上下文。
// - remotePath: 对象在存储桶中的路径（Key）。
// - opts: 预签名选项，nil 时表示使用默认选项。
// 返回值：
//   - string: 预签名 URL，客户端可通过 PUT 请求将文件上传至此 URL。
//   - map[string]string: 需要在上传请求中携带的已签名请求头。
//   - error: 当存储类型不受支持、远程配置错误或客户端不支持预签名时返回错误。
//
// 说明：
//   - 是否支持预签名由远程客户端是否实现 remote.PresignUploader 接口决定，
//     新增存储类型实现该接口后无需修改本方法。
//   - 远程客户端实例在首次调用时创建并缓存在 Attachment 实例中，重复调用时直接复用。
//
// Deprecated: 返回的三元组无法自描述上传协议（OSS/COS 为 PUT+请求头，
// 七牛云为 POST+表单字段），调用方需按存储类型分别解释。请改用 GetUploadPlan，
// 按返回的 remote.UploadPlan.Mode 统一执行客户端直传。
func (a *Attachment) GetPresignURL(ctx context.Context, remotePath string, opts *remote.PresignOptions) (string, map[string]string, error) {
	client, err := a.getRemoteClient()
	if err != nil {
		return "", nil, err
	}

	presigner, ok := client.(remote.PresignUploader)
	if !ok {
		return "", nil, remote.ErrPresignNotSupported
	}

	return presigner.PresignUpload(ctx, remotePath, opts)
}

// GetUploadPlan 生成客户端直传的自描述上传计划，前端按 remote.UploadPlan.Mode
// 统一执行，无需感知具体存储类型：
//   - put-url 模式：按 plan.Method（PUT）携带 plan.Headers 将文件体请求至 plan.URL；
//   - form-token 模式：以 multipart/form-data 将 plan.FormFields 与文件字段
//     plan.FileField 一并 POST 至 plan.URL。
//
// oss、cos、qiniu 与 selfhost 支持该能力（selfhost 为 put-url 签名网关模式）；
// 其余存储类型返回包装了 remote.ErrCapabilityUnsupported 的错误。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象在存储桶中的路径（Key）
//   - opts *remote.PresignOptions: 预签名选项，nil 时表示使用默认选项
//
// 返回值：
//   - *remote.UploadPlan: 自描述上传计划，恒为非 nil（出错时为 nil）
//   - error: 存储类型不支持（remote.ErrCapabilityUnsupported）或生成过程出错时返回错误
//
// 使用示例：
//
//	plan, err := att.GetUploadPlan(ctx, "images/2026/08/xxx.png", &remote.PresignOptions{
//		Expires:     10 * time.Minute,
//		ContentType: "image/jpeg",
//	})
//	// 将 plan 序列化为 JSON 下发给前端，前端按 plan.Mode 分流执行直传
func (a *Attachment) GetUploadPlan(ctx context.Context, remotePath string, opts *remote.PresignOptions) (*remote.UploadPlan, error) {
	client, err := a.getRemoteClient()
	if err != nil {
		return nil, err
	}

	planner, ok := client.(remote.UploadPlanner)
	if !ok {
		return nil, fmt.Errorf("%w: 存储类型 %s 不支持客户端直传（GetUploadPlan）", remote.ErrCapabilityUnsupported, a.BaseConfig.StorageType)
	}

	return planner.GetUploadPlan(ctx, remotePath, opts)
}

// CheckRemoteCapabilities 立即创建远程客户端并校验其具备全部所需能力
// （Supported 且 Available）。建议在应用启动期按实际依赖显式声明，
// 配置残缺时启动即失败，避免「上线后首次下载才发现 DownloadDomain 未配置」：
//
//	att := attachment.New(c, baseConfig, remoteConfig)
//	if err := att.CheckRemoteCapabilities(remote.CapabilityDownload, remote.CapabilityPresignDownload); err != nil {
//		log.Fatalf("存储能力校验失败: %v", err)
//	}
//
// 注意：仅依赖上传/管理能力的场景无需调用本方法，客户端可正常创建；
// 能力缺失时返回的错误可用 errors.Is 匹配 remote.ErrCapabilityUnsupported /
// remote.ErrCapabilityUnavailable 细分处理。
//
// 参数：
//   - required ...remote.Capability: 所需能力列表，为空时仅验证客户端可创建
//
// 返回值：
//   - error: 客户端创建失败或能力缺失时返回错误；全部通过返回 nil
func (a *Attachment) CheckRemoteCapabilities(required ...remote.Capability) error {
	client, err := a.getRemoteClient()
	if err != nil {
		return err
	}
	return remote.RequireCapabilities(client, required...)
}

// ObjectExists 判断指定路径的对象是否已存在于远端存储。
// 参数：
//   - ctx context.Context: 上下文，可用于控制探测超时
//   - remotePath string: 对象在存储中的相对路径
//
// 返回值：
//   - bool: 对象存在返回 true；存储类型不支持探测时同样返回 true
//   - error: 远程客户端创建失败或探测过程异常时返回错误
//
// 说明：
//   - 是否支持探测由远程客户端是否实现 remote.ObjectExister 接口决定。
//   - 不支持探测时按「存在」处理，以保持 FTP/SFTP 等存储类型的既有秒传行为。
//
// 使用示例：
//
//	ok, err := att.ObjectExists(ctx, "images/2026/08/xxx.png")
func (a *Attachment) ObjectExists(ctx context.Context, remotePath string) (bool, error) {
	client, err := a.getRemoteClient()
	if err != nil {
		return false, err
	}

	exister, ok := client.(remote.ObjectExister)
	if !ok {
		return true, nil
	}

	return exister.Exists(ctx, remotePath)
}

// GetPresignDownloadURL 生成用于下载指定对象的预签名 URL，客户端直接 GET 该 URL 即可下载，
// 无需服务端中转文件数据。oss、cos 与 qiniu 支持该能力。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象在存储中的相对路径（Key）
//   - opts *remote.PresignDownloadOptions: 下载选项，nil 时表示使用默认选项
//
// 返回值：
//   - string: 预签名下载 URL
//   - map[string]string: 请求该 URL 时需携带的请求头；oss 为已签名请求头（需原样携带），
//     cos 与 qiniu 签名全部在 URL 中，返回空 map
//   - error: 存储类型不支持（remote.ErrCapabilityUnsupported）或生成过程出错时返回错误
//
// 使用示例：
//
//	url, headers, err := att.GetPresignDownloadURL(ctx, "releases/pkg.zip", &remote.PresignDownloadOptions{
//		Expires:                    30 * time.Minute,
//		ResponseContentDisposition: "attachment;filename=pkg.zip",
//	})
func (a *Attachment) GetPresignDownloadURL(ctx context.Context, remotePath string, opts *remote.PresignDownloadOptions) (string, map[string]string, error) {
	client, err := a.getRemoteClient()
	if err != nil {
		return "", nil, err
	}

	downloader, ok := client.(remote.PresignDownloader)
	if !ok {
		return "", nil, fmt.Errorf("%w: 存储类型 %s 不支持预签名下载", remote.ErrCapabilityUnsupported, a.BaseConfig.StorageType)
	}

	return downloader.PresignGet(ctx, remotePath, opts)
}

// HeadObjectMeta 读取指定对象在远端存储中的元信息，不下载对象内容。
// oss、cos 与 qiniu 支持该能力。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象在存储中的相对路径（Key）
//
// 返回值：
//   - *remote.ObjectMeta: 对象元信息（大小、Content-Type、ETag、最后修改时间与自定义元数据）
//   - error: 对象不存在时返回包装了 remote.ErrObjectNotFound 的错误；存储类型不支持或请求异常时返回错误
//
// 使用示例：
//
//	meta, err := att.HeadObjectMeta(ctx, "images/2026/08/xxx.png")
//	if errors.Is(err, remote.ErrObjectNotFound) { /* 对象不存在 */ }
func (a *Attachment) HeadObjectMeta(ctx context.Context, remotePath string) (*remote.ObjectMeta, error) {
	client, err := a.getRemoteClient()
	if err != nil {
		return nil, err
	}

	reader, ok := client.(remote.ObjectMetaReader)
	if !ok {
		return nil, fmt.Errorf("%w: 存储类型 %s 不支持读取对象元信息", remote.ErrCapabilityUnsupported, a.BaseConfig.StorageType)
	}

	return reader.HeadObjectMeta(ctx, remotePath)
}

// OpenDownload 打开指定对象的下载流，适合大文件边读边处理的场景（如分块校验哈希）。
// oss、cos 与 qiniu 支持该能力，返回的 io.ReadCloser 由调用方负责关闭。
//
// 参数：
//   - ctx context.Context: 上下文
//   - remotePath string: 对象在存储中的相对路径（Key）
//   - opts *remote.OpenDownloadOptions: 下载选项，nil 时表示下载完整对象；设置 Range 时只读取指定范围
//
// 返回值：
//   - io.ReadCloser: 流式读取器；读取过程中的错误会在 Read 时返回
//   - error: 对象不存在时返回包装了 remote.ErrObjectNotFound 的错误；存储类型不支持或请求异常时返回错误
//
// 使用示例：
//
//	reader, err := att.OpenDownload(ctx, "releases/pkg.zip", nil)
//	if err != nil { return err }
//	defer reader.Close()
//	_, _ = io.Copy(file, reader)
func (a *Attachment) OpenDownload(ctx context.Context, remotePath string, opts *remote.OpenDownloadOptions) (io.ReadCloser, error) {
	client, err := a.getRemoteClient()
	if err != nil {
		return nil, err
	}

	downloader, ok := client.(remote.StreamDownloader)
	if !ok {
		return nil, fmt.Errorf("%w: 存储类型 %s 不支持流式下载", remote.ErrCapabilityUnsupported, a.BaseConfig.StorageType)
	}

	return downloader.OpenDownload(ctx, remotePath, opts)
}

// getRemoteClient 获取远程存储客户端实例（懒加载 + 实例级缓存）。
// - 首次调用时根据 StorageType 与 RemoteConfig 创建对应客户端并缓存到 Attachment 实例中
// - 后续调用若缓存存在且 RemoteConfig 未变化，则直接复用缓存实例
// - 若 RemoteConfig 在运行期间被外部修改，则重新创建客户端并更新缓存
// 使用示例：
//
//	client, err := a.getRemoteClient()
//	if err != nil {
//	    return err
//	}
//	_ = client.Upload(ctx, "path/to/file.txt", data)
//
// 返回值：
//   - remote.Client: 远程存储客户端实例
//   - error: 存储类型不支持、远程配置类型错误或客户端创建失败时返回错误
func (a *Attachment) getRemoteClient() (remote.Client, error) {
	a.remoteClientMu.Lock()
	defer a.remoteClientMu.Unlock()

	// 缓存命中：客户端已创建且远程配置未变化
	if a.remoteClient != nil && reflect.DeepEqual(a.remoteClientConfig, a.RemoteConfig) {
		return a.remoteClient, nil
	}

	var client remote.Client
	var err error

	switch a.BaseConfig.StorageType {
	case remote.TypeOSS:
		config, ok := a.RemoteConfig.(jcbaseGo.OSSStruct)
		if !ok {
			return nil, fmt.Errorf("oss 远程配置类型错误，当前类型为 %T", a.RemoteConfig)
		}
		client, err = remote.NewClient(remote.TypeOSS, remote.OSSConfig(config))
	case remote.TypeCOS:
		config, ok := a.RemoteConfig.(jcbaseGo.COSStruct)
		if !ok {
			return nil, fmt.Errorf("cos 远程配置类型错误，当前类型为 %T", a.RemoteConfig)
		}
		client, err = remote.NewClient(remote.TypeCOS, remote.COSConfig(config))
	case remote.TypeQiniu:
		config, ok := a.RemoteConfig.(jcbaseGo.QiniuStruct)
		if !ok {
			return nil, fmt.Errorf("qiniu 远程配置类型错误，当前类型为 %T", a.RemoteConfig)
		}
		client, err = remote.NewClient(remote.TypeQiniu, remote.QiniuConfig(config))
	case remote.TypeFTP:
		config, ok := a.RemoteConfig.(jcbaseGo.FTPStruct)
		if !ok {
			return nil, fmt.Errorf("ftp 远程配置类型错误，当前类型为 %T", a.RemoteConfig)
		}
		client, err = remote.NewClient(remote.TypeFTP, remote.FTPConfig(config))
	case remote.TypeSFTP:
		config, ok := a.RemoteConfig.(jcbaseGo.SFTPStruct)
		if !ok {
			return nil, fmt.Errorf("sftp 远程配置类型错误，当前类型为 %T", a.RemoteConfig)
		}
		client, err = remote.NewClient(remote.TypeSFTP, remote.SFTPConfig(config))
	case remote.TypeSelfHost:
		config, ok := a.RemoteConfig.(jcbaseGo.SelfHostedStruct)
		if !ok {
			return nil, fmt.Errorf("selfhost 远程配置类型错误，当前类型为 %T", a.RemoteConfig)
		}
		client, err = remote.NewClient(remote.TypeSelfHost, remote.SelfHostConfig(config))
	default:
		return nil, fmt.Errorf("不支持的远程存储类型: %s", a.BaseConfig.StorageType)
	}

	if err != nil {
		return nil, fmt.Errorf("创建 %s 客户端失败: %w", a.BaseConfig.StorageType, err)
	}

	a.remoteClient = client
	a.remoteClientConfig = a.RemoteConfig
	return client, nil
}

// addError 添加错误到错误列表
func (a *Attachment) addError(err error) {
	if err != nil {
		a.errors = append(a.errors, err)
	}
}

// HasError 是否有错误
func (a *Attachment) HasError() bool {
	return len(a.errors) > 0
}

// Error 返回第一个捕获的错误
func (a *Attachment) Error() error {
	if len(a.errors) == 0 {
		return nil
	} else {
		return a.errors[0]
	}
}

// Errors 返回所有捕获的错误
func (a *Attachment) Errors() []error {
	return a.errors
}
