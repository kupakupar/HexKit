package main

import "testing"

// TestAugDiag 未识别原因每局只记一次(数字不同算同一种), 持续黑屏只提示一次
func TestAugDiag(t *testing.T) {
	seen := map[string]bool{}
	black, told := 0, false
	pendingNotes = nil
	augDiag("第 1 张卡没认出来(相似度 0.43 < 0.60)", seen, &black, &told)
	augDiag("第 2 张卡没认出来(相似度 0.51 < 0.60)", seen, &black, &told)
	if len(seen) != 1 {
		t.Fatalf("数字不同的同类原因应只记一次, got %v", seen)
	}
	for i := 0; i < 20; i++ {
		augDiag("截图是黑屏(游戏可能是独占全屏, 请改成无边框或窗口)", seen, &black, &told)
	}
	if !told || len(pendingNotes) != 1 {
		t.Fatalf("持续黑屏应提示且只提示一次, told=%v notes=%d", told, len(pendingNotes))
	}
	pendingNotes = nil
}
