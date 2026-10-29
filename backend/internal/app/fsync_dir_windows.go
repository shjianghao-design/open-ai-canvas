//go:build windows

package app

import "os"

// syncDirectory 在 Windows 上不生效：FlushFileBuffers 不接受目录句柄，
// os.File.Sync 对目录会返回 ERROR_ACCESS_DENIED。目录项的持久化由文件系统负责，
// 这里不能把「平台无法实现」当成写盘失败上报。
func syncDirectory(*os.File) error {
	return nil
}
