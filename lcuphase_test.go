package main

import (
	"os"
	"testing"
)

// TestLCUPhase 只读查客户端当前阶段(设 HEXKIT_LCUPHASE=1 才跑; 替换 exe 前确认不在选人/对局)
func TestLCUPhase(t *testing.T) {
	if os.Getenv("HEXKIT_LCUPHASE") == "" {
		t.Skip("设 HEXKIT_LCUPHASE=1")
	}
	cli, port, token, err := lcuClient()
	if err != nil {
		t.Logf("客户端: %v", err)
		return
	}
	b, err := lcuGet(cli, port, token, "/lol-gameflow/v1/gameflow-phase")
	if err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	t.Logf("阶段 %s", b)
}
