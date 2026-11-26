package main

import (
	"os"
	"testing"
	"time"
	"unsafe"
)

// TestCaptureLive 真截一次屏(设 HEXKIT_CAPTEST=1 才跑, 只在内存里检查, 不存文件)
func TestCaptureLive(t *testing.T) {
	if os.Getenv("HEXKIT_CAPTEST") == "" {
		t.Skip("设 HEXKIT_CAPTEST=1")
	}
	withPhysicalPixels(func() {
		w, h := GetSystemMetrics(0), GetSystemMetrics(1)
		img, err := captureScreen(0, 0, w, h)
		if err != nil {
			t.Fatalf("屏幕截图失败: %v", err)
		}
		t.Logf("屏幕 %dx%d 黑屏=%v", img.Bounds().Dx(), img.Bounds().Dy(), blackFrame(img))
		tray, _, _ := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(utf16p("Shell_TrayWnd"))), 0)
		var rc struct{ L, T, R, B int32 }
		procGetClientRect.Call(tray, uintptr(unsafe.Pointer(&rc)))
		wi, err := captureWindow(tray, int(rc.R), int(rc.B))
		if err != nil {
			t.Fatalf("PrintWindow 失败: %v", err)
		}
		t.Logf("任务栏 PrintWindow %dx%d 黑屏=%v", wi.Bounds().Dx(), wi.Bounds().Dy(), blackFrame(wi))
		wt, err := captureWindowTimed(tray, int(rc.R), int(rc.B), 1500*time.Millisecond)
		if err != nil || wt == nil {
			t.Fatalf("带超时的窗口自画失败: %v", err)
		}
		if pwState.busy.Load() {
			t.Fatal("窗口自画返回后 busy 没清掉")
		}
	})
}
