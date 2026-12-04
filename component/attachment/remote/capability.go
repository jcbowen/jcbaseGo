package remote

import (
	"errors"
	"fmt"
)

// Capability 强类型能力标识。
// 使用字符串常量而非开放 map key，保证拼写错误在编译期/审阅期即可发现。
type Capability string

// 能力标识常量。命名与 README「各存储能力对照」表保持一致。
const (
	CapabilityUpload          Capability = "upload"           // 服务端直传（Client.Upload）
	CapabilityDownload        Capability = "download"         // 一次性下载（Client.Download）
	CapabilityDelete          Capability = "delete"           // 删除对象（Client.Delete）
	CapabilityList            Capability = "list"             // 列举对象（Client.List）
	CapabilityPresignUpload   Capability = "presign-upload"   // 生成客户端直传计划（UploadPlanner）
	CapabilityPresignDownload Capability = "presign-download" // 生成预签名下载 URL（PresignDownloader）
	CapabilityObjectExists    Capability = "object-exists"    // 对象存在性探测（ObjectExister）
	CapabilityObjectMeta      Capability = "object-meta"      // 对象元信息读取（ObjectMetaReader）
	CapabilityStreamDownload  Capability = "stream-download"  // 流式下载（StreamDownloader）
	CapabilitySeekDownload    Capability = "seek-download"    // 可 Seek 下载（SeekDownloader）
)

// CapabilityStatus 描述单个能力的状态。
//   - Supported=false：平台协议层面不具备该能力（如 FTP/SFTP 无预签名）；
//   - Supported=true 且 Available=false：平台支持但当前配置不完整（如七牛未配置 DownloadDomain）；
//   - Reason：不可用原因说明，可用时为空。
type CapabilityStatus struct {
	Supported bool   // 平台是否具备该能力
	Available bool   // 当前配置下是否可用
	Reason    string // 不可用原因；能力可用时为空
}

// CapabilitySet 强类型能力矩阵。
// 各存储客户端通过实现 CapabilityReporter 返回该结构，供启动期校验、
// 功能开关与前端能力展示使用；新增能力时在此追加字段，编译期即可发现未实现的客户端。
type CapabilitySet struct {
	Upload          CapabilityStatus // 服务端直传
	Download        CapabilityStatus // 一次性下载
	Delete          CapabilityStatus // 删除对象
	List            CapabilityStatus // 列举对象
	PresignUpload   CapabilityStatus // 客户端直传计划
	PresignDownload CapabilityStatus // 预签名下载 URL
	ObjectExists    CapabilityStatus // 对象存在性探测
	ObjectMeta      CapabilityStatus // 对象元信息读取
	StreamDownload  CapabilityStatus // 流式下载
	SeekDownload    CapabilityStatus // 可 Seek 下载（返回 io.ReadSeekCloser）
}

// status 按能力标识取出对应状态。
//
// 参数：
//   - c Capability: 能力标识
//
// 返回值：
//   - CapabilityStatus: 对应能力的状态
//   - bool: 能力标识已知时返回 true；未知标识返回 false
func (s CapabilitySet) status(c Capability) (CapabilityStatus, bool) {
	switch c {
	case CapabilityUpload:
		return s.Upload, true
	case CapabilityDownload:
		return s.Download, true
	case CapabilityDelete:
		return s.Delete, true
	case CapabilityList:
		return s.List, true
	case CapabilityPresignUpload:
		return s.PresignUpload, true
	case CapabilityPresignDownload:
		return s.PresignDownload, true
	case CapabilityObjectExists:
		return s.ObjectExists, true
	case CapabilityObjectMeta:
		return s.ObjectMeta, true
	case CapabilityStreamDownload:
		return s.StreamDownload, true
	case CapabilitySeekDownload:
		return s.SeekDownload, true
	default:
		return CapabilityStatus{}, false
	}
}

// CapabilityReporter 定义了支持能力自省的存储类型需要实现的接口。
// 项目内置的五种客户端均已实现；调用方可通过类型断言探测，
// 未实现时 RequireCapabilities 会返回明确错误。
type CapabilityReporter interface {
	// Capabilities 返回当前客户端的能力矩阵。
	// 返回值需反映实例的实时配置状态（如七牛 DownloadDomain 是否已配置）。
	Capabilities() CapabilitySet
}

// RequireCapabilities 校验客户端具备全部所需能力（Supported 且 Available）。
// 典型用法是应用启动期统一声明依赖，配置残缺时直接启动失败，避免上线后才发现：
//
//	if err := remote.RequireCapabilities(client,
//		remote.CapabilityDownload, remote.CapabilityPresignDownload); err != nil {
//		log.Fatalf("存储能力校验失败: %v", err)
//	}
//
// 参数：
//   - client Client: 远程存储客户端
//   - required ...Capability: 所需能力列表，为空时直接通过
//
// 返回值：
//   - error: 全部通过返回 nil；存在缺失能力时返回聚合错误，
//     可用 errors.Is 匹配 ErrCapabilityUnsupported / ErrCapabilityUnavailable 细分处理
func RequireCapabilities(client Client, required ...Capability) error {
	reporter, ok := client.(CapabilityReporter)
	if !ok {
		return fmt.Errorf("客户端 %T 未实现 CapabilityReporter，无法进行能力校验", client)
	}

	caps := reporter.Capabilities()
	var errs []error
	for _, c := range required {
		status, known := caps.status(c)
		switch {
		case !known:
			errs = append(errs, fmt.Errorf("%w: %s（未知能力标识）", ErrCapabilityUnsupported, c))
		case !status.Supported:
			errs = append(errs, fmt.Errorf("%w: %s（%s）", ErrCapabilityUnsupported, c, status.Reason))
		case !status.Available:
			errs = append(errs, fmt.Errorf("%w: %s（%s）", ErrCapabilityUnavailable, c, status.Reason))
		}
	}
	return errors.Join(errs...)
}

// capSupported 返回「支持且可用」的能力状态。
// 返回值：
//   - CapabilityStatus: Supported=true，Available=true
func capSupported() CapabilityStatus {
	return CapabilityStatus{Supported: true, Available: true}
}

// capUnsupported 返回「平台不支持」的能力状态。
//
// 参数：
//   - reason string: 不支持的原因说明
//
// 返回值：
//   - CapabilityStatus: Supported=false
func capUnsupported(reason string) CapabilityStatus {
	return CapabilityStatus{Reason: reason}
}

// capUnavailable 返回「平台支持但当前配置不可用」的能力状态。
//
// 参数：
//   - reason string: 不可用原因说明（通常指出缺失的配置项）
//
// 返回值：
//   - CapabilityStatus: Supported=true，Available=false
func capUnavailable(reason string) CapabilityStatus {
	return CapabilityStatus{Supported: true, Reason: reason}
}
