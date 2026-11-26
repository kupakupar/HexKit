package main

import (
	"os"
	"testing"
)

// TestMain 测试一律用临时数据目录: 不读用户下载的库(结果才可复现), 也不往用户的 captures/日志里写
// (10-18 测试把计分板截图写进了真实 captures, 只留最近 15 张的轮换挤掉了用户前一晚的实战截图)
func TestMain(m *testing.M) {
	if os.Getenv("HEXKIT_DATADIR") == "" {
		d, err := os.MkdirTemp("", "hexkit-test-")
		if err == nil {
			os.Setenv("HEXKIT_DATADIR", d)
			code := m.Run()
			os.RemoveAll(d)
			os.Exit(code)
		}
	}
	os.Exit(m.Run())
}
