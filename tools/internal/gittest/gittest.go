// Package gittest 供测试里创建的 git 仓库使用：让它们的行为不随开发者本机的 git 版本和配置变化。
package gittest

import (
	"os"
	"strconv"
)

// DisableAutoMaintenance 给当前进程和它启动的全部子进程（git、make、升级工具）关掉 git 的自动维护。在 TestMain 里、
// m.Run 之前调用。
//
// 较新的 git 在 commit 之后会起一个脱离的后台进程（git maintenance run --auto --detach）把松散对象打包并删除。测试紧接着
// 用 git clone --no-hardlinks 逐个复制对象文件、或在清理时删除临时目录，会和它竞争：复制到一半文件消失
// （"failed to copy file"、"unable to read tree"），清理时目录又被写入（"directory not empty"）。机器越忙越容易撞上。
// 用 GIT_CONFIG_COUNT 追加配置，不覆盖调用方已经设置的项。
func DisableAutoMaintenance() {
	n, _ := strconv.Atoi(os.Getenv("GIT_CONFIG_COUNT"))
	for _, kv := range [][2]string{{"maintenance.auto", "false"}, {"gc.auto", "0"}} {
		i := strconv.Itoa(n)
		_ = os.Setenv("GIT_CONFIG_KEY_"+i, kv[0])
		_ = os.Setenv("GIT_CONFIG_VALUE_"+i, kv[1])
		n++
	}
	_ = os.Setenv("GIT_CONFIG_COUNT", strconv.Itoa(n))
}
