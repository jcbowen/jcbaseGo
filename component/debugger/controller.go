package debugger

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/jcbowen/jcbaseGo/component/helper"
)

// Controller 调试器控制器结构
type Controller struct {
	debugger *Debugger
	config   *ControllerConfig
	router   *gin.Engine
	basePath string // 基础路径，默认为 "/jcbase/debug"
}

// ControllerConfig 控制器配置
type ControllerConfig struct {
	BasePath string `json:"base_path" default:"/jcbase/debug"` // 基础路径，默认为 "/jcbase/debug"
	// UseCDN 保留字段，控制器不再读取：页面鉴权统一走 ctx.ClientIP()（尊重 gin 可信代理），
	// 记录用的 client_ip 口径由 Debugger.Config.UseCDN 决定
	UseCDN   bool   `json:"use_cdn" default:"false"`
	Title    string `json:"title" default:"调试器"`    // 页面标题，默认为 "调试器"
	PageSize int    `json:"page_size" default:"20"` // 页面大小，默认为 20
}

// Pagination 分页信息
type Pagination struct {
	Page       int  // 当前页码
	PageSize   int  // 每页大小
	Total      int  // 总记录数
	TotalPages int  // 总页数
	HasPrev    bool // 是否有上一页
	HasNext    bool // 是否有下一页
	PrevPage   int  // 上一页页码
	NextPage   int  // 下一页页码
}

// TemplateData 模板数据
type TemplateData struct {
	Title      string
	BasePath   string
	Entries    []*LogEntry
	Entry      *LogEntry
	Pagination *Pagination
	Filters    map[string]string
	Keyword    string
	Stats      map[string]interface{}
}

// NewController 创建新的调试器控制器
func NewController(debugger *Debugger, router *gin.Engine, config *ControllerConfig) *Controller {
	if config == nil {
		config = &ControllerConfig{}
	}

	// 使用CheckAndSetDefault方法设置默认值，符合jcbaseGo规范
	if err := helper.CheckAndSetDefault(config); err != nil {
		// 记录错误但不中断程序执行
		fmt.Printf("设置控制器配置默认值失败: %v\n", err)
	}

	controller := &Controller{
		debugger: debugger,
		config:   config,
		router:   router,
		basePath: config.BasePath,
	}

	// 如果提供了路由引擎，自动注册路由
	if router != nil {
		controller.registerRoutes()
	}

	return controller
}

// registerRoutes 注册调试器页面的路由
// 白名单为空时默认不注册（fail-closed），详见 isWhitelistConfigured
// 鉴权不再依赖 use_cdn 取 IP，故此处无需传入该配置
func (c *Controller) registerRoutes() {
	if !c.isWhitelistConfigured() {
		log.Printf("debugger 页面路由未注册：allowed_ips 为空且 allow_empty_whitelist=false（fail-closed）。" +
			"调试页会展示全量请求日志，公网可达时等同凭据泄露；请配置 IP 白名单，" +
			"或确认环境可信后显式设置 allow_empty_whitelist=true 恢复旧行为")
		return
	}

	// 创建路由组，确保基础路径以 / 开头且不含重复斜杠
	basePath := c.basePath
	if !strings.HasPrefix(basePath, "/") {
		basePath = "/" + basePath
	}
	routerGroup := c.router.Group(basePath)

	// 添加IP访问控制中间件
	routerGroup.Use(c.ipAccessControlMiddleware())

	// 静态资源服务（JSON 查看器依赖的 js 库等）
	routerGroup.StaticFS("/static", getStaticFileSystem())

	// 根目录直接渲染日志列表页（不再 302 重定向）
	// 经反向代理部署在二级目录（如 /aaa）时，后端无法感知代理前缀，无法拼出正确的 Location；
	// 改为直接渲染列表页，由前端 <base> 与相对链接自动补全代理前缀，避免跳转丢失二级目录。
	routerGroup.GET("", c.indexHandler)

	// 调试器主页 - 显示日志列表
	routerGroup.GET("/list", c.indexHandler)

	// 日志详情页面
	routerGroup.GET("/detail/:id", c.detailHandler)

	// 获取日志列表API（JSON格式）
	routerGroup.GET("/api/logs", c.logsAPIHandler)

	// 获取日志详情API（JSON格式）
	routerGroup.GET("/api/logs/:id", c.logDetailAPIHandler)

	// 搜索日志API（JSON格式）
	routerGroup.GET("/api/search", c.searchAPIHandler)

	// 获取统计信息API
	routerGroup.GET("/api/stats", c.statsAPIHandler)

	// 获取服务标识列表API（供前端筛选下拉异步加载）
	routerGroup.GET("/api/services", c.servicesAPIHandler)

	// 清理过期日志API
	routerGroup.POST("/api/cleanup", c.cleanupAPIHandler)

	// 下载主进程日志API
	routerGroup.GET("/api/download-main-logs", c.downloadMainLogsHandler)
}

// ipAccessControlMiddleware IP访问控制中间件
// 检查客户端IP是否在允许的白名单中，如果配置了白名单但IP不在其中，返回403禁止访问
func (c *Controller) ipAccessControlMiddleware() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		// 获取调试器配置
		config := c.debugger.GetConfig()

		// 没有配置IP白名单：仅在调用方显式 AllowEmptyWhitelist=true 时才可能走到这里，按旧行为放行
		if len(config.AllowedIPs) == 0 {
			ctx.Next()
			return
		}

		// 鉴权一律使用 ctx.ClientIP()：它只在 gin 的可信代理（SetTrustedProxies）范围内采信代理头，
		// 而 use_cdn 走的 GetRealIPWithFilter 会无条件读 X-Real-IP/X-Forwarded-For 等可伪造头，
		// 用它鉴权等于白名单形同虚设。useCDN 仅影响记录用的 entry.ClientIP，不参与鉴权判定。
		// 前提：宿主应用须正确配置 SetTrustedProxies（gin 默认为「信任所有代理」，
		// 直连公网且未设置时仍存在 XFF 伪造面，该责任在业务侧而非组件侧）
		clientIP := ctx.ClientIP()

		// 检查IP是否在白名单中
		if c.isIPAllowed(clientIP, config.AllowedIPs) {
			ctx.Next()
			return
		}

		// 仅记录来源与拒绝原因：原先此处会打印整份请求头，等于把 Authorization/Cookie 原文写进进程日志
		log.Printf("debugger 禁止访问：client_ip=%s path=%s", clientIP, ctx.Request.URL.Path)

		// IP不在白名单中，返回403禁止访问
		ctx.JSON(http.StatusForbidden, gin.H{
			"error":     "禁止访问：您的IP地址不在允许列表中",
			"client_ip": clientIP,
		})
		ctx.Abort()
	}
}

// isWhitelistConfigured 判断调试器页面是否允许注册路由
// 语义：配置了白名单即放行注册；白名单为空时由 AllowEmptyWhitelist 决定
// （default false = fail-closed，只记日志不暴露页面；显式 true = 沿用历史行为直接暴露）
// 绕过 New 直接构造的实例（config 为 nil）按 fail-closed 处理
func (c *Controller) isWhitelistConfigured() bool {
	config := c.debugger.GetConfig()
	if config == nil {
		return false
	}
	if len(config.AllowedIPs) > 0 {
		return true
	}
	return config.AllowEmptyWhitelist
}

// isIPAllowed 检查IP是否在允许的白名单中
// 支持IP地址和CIDR格式（如192.168.1.0/24）
func (c *Controller) isIPAllowed(clientIP string, allowedIPs []string) bool {
	// 如果客户端IP为空，拒绝访问
	if clientIP == "" {
		return false
	}

	// 解析客户端IP，用于标准化比较
	parsedClientIP := net.ParseIP(clientIP)

	// 检查每个允许的IP规则
	for _, allowedIP := range allowedIPs {
		// 如果是CIDR格式
		if strings.Contains(allowedIP, "/") {
			if c.isIPInCIDR(clientIP, allowedIP) {
				return true
			}
		} else {
			// 直接比较IP地址（支持IPv6标准化比较）
			if clientIP == allowedIP {
				return true
			}
			// 尝试标准化比较（处理IPv6的不同表示形式）
			if parsedClientIP != nil {
				parsedAllowedIP := net.ParseIP(allowedIP)
				if parsedAllowedIP != nil && parsedClientIP.Equal(parsedAllowedIP) {
					return true
				}
			}
		}
	}

	return false
}

// isIPInCIDR 检查IP是否在CIDR范围内
func (c *Controller) isIPInCIDR(ip, cidr string) bool {
	// 解析CIDR
	_, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return false
	}

	// 解析IP
	parsedIP := net.ParseIP(ip)
	if parsedIP == nil {
		return false
	}

	// 检查IP是否在CIDR范围内
	return ipNet.Contains(parsedIP)
}

// indexHandler 调试器主页处理器（支持搜索功能）
func (c *Controller) indexHandler(ctx *gin.Context) {
	// 获取分页参数，使用配置中的默认值
	page, _ := strconv.Atoi(ctx.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(ctx.DefaultQuery("pageSize", strconv.Itoa(c.config.PageSize)))

	// 获取搜索关键词
	keyword := ctx.Query("q")

	// 获取过滤参数
	filters := c.parseFilters(ctx)

	var entries []*LogEntry
	var total int
	var err error

	// 根据是否有搜索关键词选择不同的查询方式
	if keyword != "" {
		// 关键词搜索默认限定时间窗：正文扫描不随日志总量线性变慢；
		// 调用方显式传了 start_time/end_time 时以传入范围为准
		c.applySearchDefaultWindow(filters)
		// 执行搜索，同时应用筛选条件
		entries, total, err = c.debugger.GetStorage().Search(keyword, page, pageSize, filters)
	} else {
		// 获取所有日志列表
		entries, total, err = c.debugger.GetStorage().FindAll(page, pageSize, filters)
	}

	if err != nil {
		c.renderError(ctx, "获取日志列表失败: "+err.Error())
		return
	}

	// 计算分页信息
	pagination := c.calculatePagination(page, pageSize, total)

	// 获取统计信息（缓存窗口内复用，不再每次全量聚合）
	stats, _, _ := c.debugger.CachedStats()

	// 列表不加载正文：条目大小优先取保存时统计的 StorageBytes，
	// 仅历史数据（无该字段）回退到按完整条目重算
	c.calculateEntriesStorageSize(entries)

	// 回填派生严重度字段（兼容历史数据）
	c.backfillEntriesSeverity(entries)

	// 获取调试器配置，用于判断是否启用主进程日志
	config := c.debugger.GetConfig()

	// 渲染页面
	c.renderTemplate(ctx, "index.html", gin.H{
		"Title":            c.config.Title + " - 日志列表",
		"Entries":          entries,
		"Pagination":       pagination,
		"Filters":          filters,
		"Stats":            stats,
		"Keyword":          keyword,
		"BasePath":         c.basePath,
		"EnableMainLogger": config.EnableMainLogger,
		"Page":             page,
		"PageSize":         pageSize,
	})
}

// detailHandler 日志详情处理器
func (c *Controller) detailHandler(ctx *gin.Context) {
	id := ctx.Param("id")

	// 获取日志详情
	entry, err := c.debugger.GetStorage().FindByID(id)
	if err != nil {
		// 检查是否是"未找到"的错误
		if strings.Contains(err.Error(), "未找到") {
			c.renderNotFound(ctx, id)
			return
		}
		// 其他错误
		c.renderError(ctx, "获取日志详情失败: "+err.Error())
		return
	}

	if entry == nil {
		c.renderNotFound(ctx, id)
		return
	}

	// 计算日志条目的存储大小
	entry.StorageSize = entry.CalculateStorageSize()

	// 回填派生严重度字段（兼容历史数据）
	entry.UpdateSeverity()

	// 渲染详情页面
	c.renderTemplate(ctx, "detail.html", gin.H{
		"Title":    "日志详情 - " + entry.ID,
		"Entry":    entry,
		"BasePath": c.basePath,
	})
}

// logsAPIHandler 日志列表API处理器
func (c *Controller) logsAPIHandler(ctx *gin.Context) {
	page, _ := strconv.Atoi(ctx.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(ctx.DefaultQuery("pageSize", strconv.Itoa(c.config.PageSize)))
	filters := c.parseFilters(ctx)

	entries, total, err := c.debugger.GetStorage().FindAll(page, pageSize, filters)
	if err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{
			"error": "获取日志列表失败: " + err.Error(),
		})
		return
	}

	// 回填派生严重度字段（兼容历史数据）
	c.backfillEntriesSeverity(entries)

	ctx.JSON(http.StatusOK, gin.H{
		"data": entries,
		"pagination": gin.H{
			"page":     page,
			"pageSize": pageSize,
			"total":    total,
			"pages":    (total + pageSize - 1) / pageSize,
		},
	})
}

// logDetailAPIHandler 日志详情API处理器
func (c *Controller) logDetailAPIHandler(ctx *gin.Context) {
	id := ctx.Param("id")

	entry, err := c.debugger.GetStorage().FindByID(id)
	if err != nil {
		// 如果错误消息包含"未找到"，则返回 404 状态码
		if strings.Contains(err.Error(), "未找到") {
			ctx.JSON(http.StatusNotFound, gin.H{
				"error": err.Error(),
			})
			return
		}
		// 其他错误返回 500 状态码
		ctx.JSON(http.StatusInternalServerError, gin.H{
			"error": "获取日志详情失败: " + err.Error(),
		})
		return
	}

	if entry == nil {
		ctx.JSON(http.StatusNotFound, gin.H{
			"error": "日志不存在",
		})
		return
	}

	// 回填派生严重度字段（兼容历史数据）
	entry.UpdateSeverity()

	ctx.JSON(http.StatusOK, gin.H{
		"data": entry,
	})
}

// searchAPIHandler 搜索日志API处理器
func (c *Controller) searchAPIHandler(ctx *gin.Context) {
	keyword := ctx.Query("q")
	page, _ := strconv.Atoi(ctx.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(ctx.DefaultQuery("pageSize", strconv.Itoa(c.config.PageSize)))

	if keyword == "" {
		ctx.JSON(http.StatusBadRequest, gin.H{
			"error": "搜索关键词不能为空",
		})
		return
	}

	// 获取过滤参数
	filters := c.parseFilters(ctx)

	// 关键词搜索默认限定时间窗（与列表页搜索口径一致）
	c.applySearchDefaultWindow(filters)

	entries, total, err := c.debugger.GetStorage().Search(keyword, page, pageSize, filters)
	if err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{
			"error": "搜索日志失败: " + err.Error(),
		})
		return
	}

	// 回填派生严重度字段（兼容历史数据）
	c.backfillEntriesSeverity(entries)

	ctx.JSON(http.StatusOK, gin.H{
		"data": entries,
		"pagination": gin.H{
			"page":     page,
			"pageSize": pageSize,
			"total":    total,
			"pages":    (total + pageSize - 1) / pageSize,
		},
	})
}

// downloadMainLogsHandler 主进程日志下载API处理器
// 支持压缩下载所有主进程日志文件
func (c *Controller) downloadMainLogsHandler(ctx *gin.Context) {
	// 获取调试器配置
	config := c.debugger.GetConfig()

	// 检查主进程日志是否启用
	if config.MainLogPath == "" {
		ctx.JSON(http.StatusBadRequest, gin.H{
			"error": "主进程日志未启用，无法下载",
		})
		return
	}

	// 检查日志路径是否存在，如果不存在则尝试创建
	logPathInfo, err := os.Stat(config.MainLogPath)
	if err != nil {
		if os.IsNotExist(err) {
			// 尝试创建日志目录
			if err := os.MkdirAll(config.MainLogPath, 0755); err != nil {
				ctx.JSON(http.StatusInternalServerError, gin.H{
					"error": "创建日志目录失败: " + err.Error(),
				})
				return
			}
			// 目录创建成功，继续执行
		} else {
			// 其他错误
			ctx.JSON(http.StatusInternalServerError, gin.H{
				"error": "检查日志路径失败: " + err.Error(),
			})
			return
		}
	} else if !logPathInfo.IsDir() {
		// 路径存在但不是目录
		ctx.JSON(http.StatusBadRequest, gin.H{
			"error": "主进程日志路径不是目录: " + config.MainLogPath,
		})
		return
	}

	// 创建临时zip文件
	tempFile, err := os.CreateTemp("", "main-logs-*.zip")
	if err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{
			"error": "创建临时文件失败: " + err.Error(),
		})
		return
	}
	defer os.Remove(tempFile.Name())
	defer tempFile.Close()

	// 创建zip写入器
	zipWriter := zip.NewWriter(tempFile)
	defer zipWriter.Close()

	// 查找所有主进程日志文件
	logFiles, err := findMainLogFiles(config.MainLogPath)
	if err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{
			"error": "查找日志文件失败: " + err.Error(),
		})
		return
	}

	if len(logFiles) == 0 {
		ctx.JSON(http.StatusNotFound, gin.H{
			"error": "没有找到主进程日志文件",
		})
		return
	}

	// 将所有日志文件添加到zip中
	for _, logFile := range logFiles {
		// 打开日志文件
		srcFile, err := os.Open(logFile)
		if err != nil {
			ctx.JSON(http.StatusInternalServerError, gin.H{
				"error": "打开日志文件失败: " + err.Error(),
			})
			return
		}
		defer srcFile.Close()

		// 在zip中创建文件
		zipFile, err := zipWriter.Create(filepath.Base(logFile))
		if err != nil {
			ctx.JSON(http.StatusInternalServerError, gin.H{
				"error": "在zip中创建文件失败: " + err.Error(),
			})
			return
		}

		// 将日志文件内容复制到zip中
		if _, err := io.Copy(zipFile, srcFile); err != nil {
			ctx.JSON(http.StatusInternalServerError, gin.H{
				"error": "复制日志文件到zip失败: " + err.Error(),
			})
			return
		}
	}

	// 关闭zip写入器，确保所有数据写入完成
	if err := zipWriter.Close(); err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{
			"error": "关闭zip写入器失败: " + err.Error(),
		})
		return
	}

	// 重置临时文件指针到开始位置
	if _, err := tempFile.Seek(0, io.SeekStart); err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{
			"error": "重置文件指针失败: " + err.Error(),
		})
		return
	}

	// 设置响应头
	ctx.Header("Content-Type", "application/zip")
	ctx.Header("Content-Disposition", fmt.Sprintf("attachment; filename=main-logs-%s.zip", time.Now().Format("20060102150405")))

	// 将zip文件发送给客户端
	if _, err := io.Copy(ctx.Writer, tempFile); err != nil {
		log.Printf("发送zip文件失败: %v", err)
		ctx.JSON(http.StatusInternalServerError, gin.H{
			"error": "发送日志文件失败: " + err.Error(),
		})
		return
	}
}

// findMainLogFiles 查找所有主进程日志文件
// 支持不同的分割模式（按大小、按日期）
func findMainLogFiles(logPath string) ([]string, error) {
	var logFiles []string

	// 定义日志文件名模式
	patterns := []string{
		filepath.Join(logPath, "process.log"),                                               // 当前日志文件
		filepath.Join(logPath, "process.log.[0-9]*"),                                        // 按大小分割的日志文件（仅数字后缀）
		filepath.Join(logPath, "process.log.[0-9]*.gz"),                                     // 压缩的按大小分割日志文件
		filepath.Join(logPath, "process.log.[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]"),    // 按日期分割的日志文件（YYYY-MM-DD格式）
		filepath.Join(logPath, "process.log.[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9].gz"), // 压缩的按日期分割日志文件
	}

	// 遍历所有模式，查找匹配的文件
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return nil, fmt.Errorf("查找日志文件失败: %w", err)
		}
		logFiles = append(logFiles, matches...)
	}

	// 如果Glob模式没有匹配到文件，尝试遍历目录作为备选方案
	// 这样能确保发现所有以process.log开头的文件
	if len(logFiles) == 0 {
		entries, err := os.ReadDir(logPath)
		if err != nil {
			return nil, fmt.Errorf("读取日志目录失败: %w", err)
		}
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasPrefix(entry.Name(), "process.log") {
				logFiles = append(logFiles, filepath.Join(logPath, entry.Name()))
			}
		}
	}

	// 去重，避免重复添加同一文件
	uniqueFiles := make(map[string]bool)
	var uniqueLogFiles []string
	for _, file := range logFiles {
		// 检查文件是否存在
		if _, err := os.Stat(file); err == nil {
			if !uniqueFiles[file] {
				uniqueFiles[file] = true
				uniqueLogFiles = append(uniqueLogFiles, file)
			}
		}
	}

	// 按修改时间排序，最新的日志文件在前
	sort.Slice(uniqueLogFiles, func(i, j int) bool {
		// 获取文件i的信息
		infoI, errI := os.Stat(uniqueLogFiles[i])
		// 获取文件j的信息
		infoJ, errJ := os.Stat(uniqueLogFiles[j])

		// 如果有错误，将错误的文件放在后面
		if errI != nil {
			return false
		}
		if errJ != nil {
			return true
		}

		// 按修改时间降序排序
		if !infoI.ModTime().Equal(infoJ.ModTime()) {
			return infoI.ModTime().After(infoJ.ModTime())
		}

		// 如果修改时间相同，按文件名降序排序
		return uniqueLogFiles[i] > uniqueLogFiles[j]
	})

	return uniqueLogFiles, nil
}

// applySearchDefaultWindow 关键词搜索未显式传时间范围时，按 SearchDefaultWindow 限定起点。
// 窗口配置 <0（不限定）或已传 start_time/end_time 时不做任何修改；
// 经 New 构造的实例 0 已归一化为默认 24h，本分支的 <=0 判断仅用于防御绕过 New 的直接构造
// 参数：
//   - filters: parseFilters 的产物，可能被追加 start_time 键
//
// 返回值：无
// 异常：不触发 panic
func (c *Controller) applySearchDefaultWindow(filters map[string]interface{}) {
	if _, ok := filters["start_time"]; ok {
		return
	}
	if _, ok := filters["end_time"]; ok {
		return
	}
	window := c.debugger.GetConfig().SearchDefaultWindow
	if window <= 0 {
		return
	}
	filters["start_time"] = time.Now().Add(-window)
}

// statsAPIHandler 统计信息API处理器
func (c *Controller) statsAPIHandler(ctx *gin.Context) {
	// 统计走缓存窗口，避免前端轮询时每次都对存储做全量聚合
	stats, methods, statusCodes := c.debugger.CachedStats()

	ctx.JSON(http.StatusOK, gin.H{
		"stats":       stats,
		"methods":     methods,
		"statusCodes": statusCodes,
	})
}

// servicesAPIHandler 服务标识列表API处理器
// 返回存储中已有的服务标识及条目计数（过滤空标识），供前端筛选下拉异步加载
func (c *Controller) servicesAPIHandler(ctx *gin.Context) {
	services, err := c.debugger.GetStorage().GetServices()
	if err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{
			"error": "获取服务标识列表失败: " + err.Error(),
		})
		return
	}

	// 过滤空标识（未配置ServiceName的条目不进入筛选选项）
	result := make(map[string]int)
	for name, count := range services {
		if name != "" {
			result[name] = count
		}
	}

	ctx.JSON(http.StatusOK, gin.H{
		"services": result,
	})
}

// cleanupAPIHandler 清理过期日志API处理器
// 保留期为非正值时拒绝执行：删除条件是 timestamp < now-RetentionPeriod，
// 保留期为 0 会退化成「删除全表」，该接口不提供清空日志的语义
func (c *Controller) cleanupAPIHandler(ctx *gin.Context) {
	retentionPeriod := c.debugger.GetConfig().RetentionPeriod
	if retentionPeriod <= 0 {
		ctx.JSON(http.StatusBadRequest, gin.H{
			"error": "未配置有效的日志保留期限（retention_period <= 0），已拒绝清理",
		})
		return
	}

	// 计算过期时间（保留期限前的日志）
	before := time.Now().Add(-retentionPeriod)

	err := c.debugger.GetStorage().Cleanup(before)
	if err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{
			"error": "清理过期日志失败: " + err.Error(),
		})
		return
	}

	ctx.JSON(http.StatusOK, gin.H{
		"message": "清理过期日志成功",
		"before":  before.Format(time.RFC3339),
	})
}

// parseFilters 解析过滤参数
// 从HTTP请求中解析查询参数，构建用于日志查询的过滤条件
// 支持HTTP记录和进程记录的多种过滤条件，包括记录类型、方法、状态码、IP地址、进程名称、进程ID、时间范围和URL路径
//
// 参数:
//
//	ctx: Gin上下文，包含HTTP请求信息
//
// 返回值:
//
//	map[string]interface{}: 过滤条件映射，键为字段名，值为过滤值
//
// 支持的查询参数:
//   - record_type: 记录类型（http/process）
//   - method: HTTP方法（GET/POST/PUT/DELETE等）
//   - status_code: HTTP状态码（200/404/500等）
//   - client_ip: 客户端IP地址
//   - host: 域名（支持模糊匹配）
//   - process_name: 进程名称
//   - process_id: 进程ID
//   - process_status: 进程状态（running/completed/failed/error）
//   - has_error: 是否含错误（true/false，含error级日志/error字段非空/状态码>=500）
//   - start_time: 开始时间（ISO格式）
//   - end_time: 结束时间（ISO格式）
//   - url: URL路径（支持模糊匹配）
//   - service_name: 服务标识（精确匹配）
//
// 示例:
//
//	GET /logs?record_type=process&process_name=数据同步任务&start_time=2024-01-01T00:00:00Z
func (c *Controller) parseFilters(ctx *gin.Context) map[string]interface{} {
	filters := make(map[string]interface{})

	// 记录类型过滤
	if recordType := ctx.Query("record_type"); recordType != "" {
		filters["record_type"] = recordType
	}

	// 方法过滤
	if method := ctx.Query("method"); method != "" {
		filters["method"] = method
	}

	// 状态码过滤（保持字符串类型，便于模板回显）
	if statusCode := ctx.Query("status_code"); statusCode != "" {
		filters["status_code"] = statusCode
	}

	// IP地址过滤
	if ip := ctx.Query("client_ip"); ip != "" {
		filters["client_ip"] = ip
	}

	// 域名过滤
	if host := ctx.Query("host"); host != "" {
		filters["host"] = host
	}

	// 进程名称过滤
	if processName := ctx.Query("process_name"); processName != "" {
		filters["process_name"] = processName
	}

	// 进程ID过滤
	if processID := ctx.Query("process_id"); processID != "" {
		filters["process_id"] = processID
	}

	// 进程状态过滤
	if processStatus := ctx.Query("process_status"); processStatus != "" {
		filters["process_status"] = processStatus
	}

	// 服务标识过滤（多服务共享存储时区分日志来源）
	if serviceName := ctx.Query("service_name"); serviceName != "" {
		filters["service_name"] = serviceName
	}

	// 时间范围过滤
	// 支持两种格式：RFC3339 (2024-01-01T00:00:00Z) 和 datetime-local (2024-01-01T00:00)
	if startTime := ctx.Query("start_time"); startTime != "" {
		if t, err := parseTimeFilter(startTime); err == nil {
			filters["start_time"] = t
		}
	}

	if endTime := ctx.Query("end_time"); endTime != "" {
		if t, err := parseTimeFilter(endTime); err == nil {
			filters["end_time"] = t
		}
	}

	// URL路径过滤
	if url := ctx.Query("url"); url != "" {
		filters["url"] = url
	}

	// 流式请求过滤（保持字符串类型，便于模板回显）
	if isStreaming := ctx.Query("is_streaming"); isStreaming != "" {
		filters["is_streaming"] = strings.ToLower(isStreaming)
	}

	// 流式状态过滤
	if streamingStatus := ctx.Query("streaming_status"); streamingStatus != "" {
		filters["streaming_status"] = streamingStatus
	}

	// 含错误过滤（转换为布尔值，存储层按bool匹配派生严重度）
	if hasError := ctx.Query("has_error"); hasError != "" {
		filters["has_error"] = strings.ToLower(hasError) == "true"
	}

	return filters
}

// parseTimeFilter 解析时间筛选参数
// 支持多种时间格式：RFC3339、datetime-local、日期格式
// 对于不带时区信息的格式，按服务器本地时间解析，与日志存储时间保持一致
// 解析失败时返回零值时间和错误信息
func parseTimeFilter(timeStr string) (time.Time, error) {
	if timeStr == "" {
		return time.Time{}, fmt.Errorf("时间字符串为空")
	}

	// RFC3339 等带有时区信息的格式直接解析
	if t, err := time.Parse(time.RFC3339, timeStr); err == nil {
		return t, nil
	}

	// 不带时区信息的格式按服务器本地时间解析
	localFormats := []string{
		"2006-01-02T15:04",
		"2006-01-02T15:04:05",
		"2006-01-02",
	}

	for _, format := range localFormats {
		if t, err := time.ParseInLocation(format, timeStr, time.Local); err == nil {
			return t, nil
		}
	}

	return time.Time{}, fmt.Errorf("无法解析时间格式: %s", timeStr)
}

// calculatePagination 计算分页信息
func (c *Controller) calculatePagination(page, pageSize, total int) Pagination {
	// 处理pageSize为0、负数或过大的情况
	if pageSize <= 0 {
		pageSize = c.config.PageSize
		if pageSize <= 0 {
			pageSize = 20
		}
	}
	// 限制最大分页大小，防止内存问题
	const maxPageSize = 1000
	if pageSize > maxPageSize {
		pageSize = maxPageSize
	}

	// 处理page为负数或0的情况
	if page <= 0 {
		page = 1
	}

	totalPages := (total + pageSize - 1) / pageSize
	if totalPages == 0 {
		totalPages = 1
	}

	// 如果当前页超过总页数，调整为最后一页
	if page > totalPages && total > 0 {
		page = totalPages
	}

	return Pagination{
		Page:       page,
		PageSize:   pageSize,
		Total:      total,
		TotalPages: totalPages,
		HasPrev:    page > 1,
		HasNext:    page < totalPages,
		PrevPage:   page - 1,
		NextPage:   page + 1,
	}
}

// renderTemplate 渲染HTML模板
func (c *Controller) renderTemplate(ctx *gin.Context, templateName string, data gin.H) {
	// 设置默认数据
	if data == nil {
		data = gin.H{}
	}

	// 添加基础路径和标题
	data["BasePath"] = c.basePath
	if _, exists := data["Title"]; !exists {
		data["Title"] = c.config.Title
	}

	// 获取模板内容
	templateContent := getTemplateContent(templateName)
	if templateContent == "" {
		c.renderError(ctx, "模板不存在: "+templateName)
		return
	}

	// 创建模板函数映射
	funcMap := template.FuncMap{
		"lower": strings.ToLower,
		"seq": func(start, end int) []int {
			var result []int
			for i := start; i <= end; i++ {
				result = append(result, i)
			}
			return result
		},
		"sub": func(a, b int) int {
			return a - b
		},
		"add": func(a, b int) int {
			return a + b
		},
		"div": func(a, b int64) float64 {
			if b == 0 {
				return 0
			}
			return float64(a) / float64(b)
		},
		"mul": func(a float64, b float64) float64 {
			return a * b
		},
		"safeURL": func(s string) template.URL {
			return template.URL(s)
		},
		"jsString": func(s string) string {
			// 将字符串转义为安全的 JavaScript 字符串字面量
			b, _ := json.Marshal(s)
			return string(b)
		},
		"isJSON": func(s string) bool {
			// 检查字符串是否为空
			if s == "" {
				return false
			}

			// 去除首尾空白字符
			trimmed := strings.TrimSpace(s)

			// 检查是否以{或[开头，以}或]结尾
			if (strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}")) ||
				(strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]")) {

				// 尝试解析JSON验证有效性
				var js interface{}
				return json.Unmarshal([]byte(trimmed), &js) == nil
			}

			return false
		},
		"json": func(v interface{}) string {
			// 将值转换为JSON字符串，用于前端JS初始化
			if v == nil {
				return "null"
			}
			switch val := v.(type) {
			case string:
				// 对字符串进行JSON转义
				b, _ := json.Marshal(val)
				return string(b)
			case int, int64, float64:
				return fmt.Sprintf("%v", val)
			default:
				b, _ := json.Marshal(val)
				return string(b)
			}
		},
		"len": func(s string) int {
			return len(s)
		},
		"formatDuration": func(d time.Duration) string {
			// 格式化持续时间为易读的字符串
			if d < time.Microsecond {
				return fmt.Sprintf("%dns", d.Nanoseconds())
			} else if d < time.Millisecond {
				return fmt.Sprintf("%.2fµs", float64(d.Nanoseconds())/1000)
			} else if d < time.Second {
				return fmt.Sprintf("%.2fms", float64(d.Nanoseconds())/1000000)
			} else {
				return fmt.Sprintf("%.2fs", d.Seconds())
			}
		},
	}

	// 解析模板
	tmpl, err := template.New(templateName).Funcs(funcMap).Parse(templateContent)
	if err != nil {
		c.renderError(ctx, "模板解析失败: "+err.Error())
		return
	}

	// 渲染模板
	ctx.Header("Content-Type", "text/html; charset=utf-8")
	err = tmpl.Execute(ctx.Writer, data)
	if err != nil {
		c.renderError(ctx, "模板渲染失败: "+err.Error())
		return
	}
}

// renderError 渲染错误页面
func (c *Controller) renderError(ctx *gin.Context, message string) {
	// 使用自定义模板渲染逻辑
	c.renderTemplate(ctx, "error.html", gin.H{
		"Title":    "错误",
		"Message":  message,
		"BasePath": c.basePath,
	})
}

// renderNotFound 渲染404页面
func (c *Controller) renderNotFound(ctx *gin.Context, id string) {
	ctx.Status(http.StatusNotFound)
	c.renderTemplate(ctx, "error.html", gin.H{
		"Title":    "404 - 页面未找到",
		"Message":  "未找到ID为 " + id + " 的日志条目",
		"BasePath": c.basePath,
	})
}

// getTemplateContent 获取模板内容（内联模板）
func getTemplateContent(templateName string) string {
	switch templateName {
	case "index.html":
		return indexTemplate
	case "detail.html":
		return detailTemplate
	case "error.html":
		return errorTemplate
	default:
		return errorTemplate
	}
}

// RegisterRoutes 手动注册路由到指定的Gin引擎
// 用于在初始化时没有传入路由组的情况
func (c *Controller) RegisterRoutes(router *gin.Engine) {
	c.router = router
	c.registerRoutes()
}

// GetBasePath 获取基础路径
func (c *Controller) GetBasePath() string {
	return c.basePath
}

// SetBasePath 设置基础路径
func (c *Controller) SetBasePath(path string) {
	c.basePath = path
}

// GetDebugger 获取调试器实例
func (c *Controller) GetDebugger() *Debugger {
	return c.debugger
}

// calculateEntriesStorageSize 计算日志条目列表的存储大小
// 列表不加载正文（文件/数据库存储的列表条目不含 body），条目大小优先取
// 保存时统计的 StorageBytes；历史数据无该字段时回退到按完整条目重算
func (c *Controller) calculateEntriesStorageSize(entries []*LogEntry) {
	for _, entry := range entries {
		if entry.StorageBytes > 0 {
			entry.StorageSize = formatStorageSize(entry.StorageBytes)
			continue
		}
		entry.StorageSize = entry.CalculateStorageSize()
	}
}

// backfillEntriesSeverity 回填日志条目列表的派生严重度字段
// 历史数据保存时未统计严重度字段，读取时统一重算，
// 保证列表徽标、行高亮对新旧数据均生效（重算结果与写入时统计一致，操作幂等）
func (c *Controller) backfillEntriesSeverity(entries []*LogEntry) {
	for _, entry := range entries {
		entry.UpdateSeverity()
	}
}
