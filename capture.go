// capture.go — 游戏窗口定位与屏幕/窗口自画捕获（GDI32 / User32，零外部依赖）
package main

import (
	"fmt"
	"image"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// ---------- 屏幕捕获(gdi32, 零依赖) ----------

// withPhysicalPixels 在当前 OS 线程上临时切到 per-monitor DPI 感知, 保证坐标/截图都是物理像素
func withPhysicalPixels(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if procSetThreadDpiAwareC.Find() == nil {
		old, _, _ := procSetThreadDpiAwareC.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
		if old != 0 {
			defer procSetThreadDpiAwareC.Call(old)
		}
	}
	fn()
}

// 按进程枚举窗口的回调只创建一次(NewCallback 槽位不释放, 每次扫描都新建会在约 40 分钟后让进程崩溃)
var (
	gwEnumMu   sync.Mutex
	gwEnumPID  uint32
	gwEnumBest uintptr
	gwEnumArea int32
	gwEnumCB   = syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		var wp uint32
		procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&wp)))
		if wp != gwEnumPID {
			return 1
		}
		if v, _, _ := procIsVisible.Call(hwnd); v == 0 {
			return 1
		}
		var rc struct{ L, T, R, B int32 }
		procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		if a := rc.R * rc.B; a > gwEnumArea {
			gwEnumBest, gwEnumArea = hwnd, a
		}
		return 1
	})
)

// largestWindow 某进程最大的可见顶层窗口
func largestWindow(pid uint32) uintptr {
	gwEnumMu.Lock()
	defer gwEnumMu.Unlock()
	gwEnumPID, gwEnumBest, gwEnumArea = pid, 0, 0
	procEnumWindows.Call(gwEnumCB, 0)
	return gwEnumBest
}

// gameWindow 找游戏窗口: 先按进程 "League of Legends.exe" 找它最大的可见顶层窗口(国服窗口标题可能本地化),
// 再退回类名/标题
func gameWindow() uintptr {
	if _, pid := findProcess("League of Legends.exe"); pid != 0 {
		if best := largestWindow(pid); best != 0 {
			return best
		}
	}
	title, _ := syscall.UTF16PtrFromString("League of Legends (TM) Client")
	cls, _ := syscall.UTF16PtrFromString("RiotWindowClass")
	hwnd, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)))
	if hwnd == 0 {
		hwnd, _, _ = procFindWindowW.Call(uintptr(unsafe.Pointer(cls)), 0)
	}
	return hwnd
}

// clientRect 窗口客户区的屏幕坐标(调用方需在物理像素上下文)
func clientRect(hwnd uintptr) (x, y, w, h int, ok bool) {
	if hwnd == 0 {
		return
	}
	if ic, _, _ := procIsIconic.Call(hwnd); ic != 0 {
		return
	}
	var rc struct{ L, T, R, B int32 }
	if r, _, _ := procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc))); r == 0 {
		return
	}
	pt := struct{ X, Y int32 }{0, 0}
	procClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
	return int(pt.X), int(pt.Y), int(rc.R), int(rc.B), rc.R > 320 && rc.B > 240
}

func gameRectH() (x, y, w, h int, src string, hwnd uintptr) {
	hwnd = gameWindow()
	if hwnd != 0 {
		if ic, _, _ := procIsIconic.Call(hwnd); ic == 0 {
			var rc struct{ L, T, R, B int32 }
			procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
			pt := struct{ X, Y int32 }{0, 0}
			procClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
			if rc.R > 320 && rc.B > 240 {
				return int(pt.X), int(pt.Y), int(rc.R), int(rc.B), "game", hwnd
			}
		}
	}
	return 0, 0, GetSystemMetrics(0), GetSystemMetrics(1), "screen", 0
}

// captureScreen 截取屏幕区域(调用方须在 withPhysicalPixels 内)。
// 直接 BitBlt 进 32 位 DIB 读像素: 不经过 CreateCompatibleBitmap + GetDIBits 的格式转换
// (别人电脑上实测每局都报「GetDIBits 失败」, HDR/10 位色深的屏幕上兼容位图转不了 32 位)
func captureScreen(x, y, w, h int) (*image.RGBA, error) {
	return captureDIB(w, h, func(hdc, memdc uintptr) bool {
		r, _, _ := procBitBlt.Call(memdc, 0, 0, uintptr(w), uintptr(h), hdc, uintptr(x), uintptr(y), 0x00CC0020)
		return r != 0
	}, "截图失败(游戏可能是全屏独占模式, 请改成无边框)")
}

// captureWindow 让游戏窗口自己把客户区画出来(PW_CLIENTONLY|PW_RENDERFULLCONTENT): 屏幕截图失败/黑屏/认不出时的退路,
// DirectX 窗口也能取到画面(Windows 8.1+)。会等游戏窗口线程处理, 只能经 captureWindowTimed 调用
func captureWindow(hwnd uintptr, w, h int) (*image.RGBA, error) {
	if hwnd == 0 || procPrintWindow.Find() != nil {
		return nil, fmt.Errorf("没有游戏窗口")
	}
	return captureDIB(w, h, func(_, memdc uintptr) bool {
		r, _, _ := procPrintWindow.Call(hwnd, memdc, 0x1|0x2)
		return r != 0
	}, "PrintWindow 失败")
}

// 窗口自画要等游戏窗口线程处理, 游戏加载/卡住时可能迟迟不返回: 放在独立 goroutine, 同一时间只有一个,
// 等不到就先放弃(那个 goroutine 返回后自己释放资源); 失败/超时后冷却 10 秒
var pwState struct {
	busy  atomic.Bool
	until atomic.Int64 // 冷却到(unix 纳秒)
}

func captureWindowTimed(hwnd uintptr, w, h int, timeout time.Duration) (*image.RGBA, error) {
	if time.Now().UnixNano() < pwState.until.Load() {
		return nil, fmt.Errorf("窗口自画冷却中")
	}
	if !pwState.busy.CompareAndSwap(false, true) {
		return nil, fmt.Errorf("上一次窗口自画还没返回")
	}
	type result struct {
		img *image.RGBA
		err error
	}
	ch := make(chan result, 1)
	go func() {
		defer pwState.busy.Store(false)
		var r result
		withPhysicalPixels(func() { r.img, r.err = captureWindow(hwnd, w, h) })
		if r.err != nil || blackFrame(r.img) {
			pwState.until.Store(time.Now().Add(10 * time.Second).UnixNano())
		}
		ch <- r
	}()
	select {
	case r := <-ch:
		return r.img, r.err
	case <-time.After(timeout):
		pwState.until.Store(time.Now().Add(10 * time.Second).UnixNano())
		return nil, fmt.Errorf("窗口自画超时")
	}
}

func captureDIB(w, h int, fill func(hdc, memdc uintptr) bool, failMsg string) (img *image.RGBA, err error) {
	if w <= 0 || h <= 0 || w > 16384 || h > 16384 {
		return nil, fmt.Errorf("截图区域无效")
	}
	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return nil, fmt.Errorf("GetDC 失败")
	}
	defer procReleaseDC.Call(0, hdc)
	memdc, _, _ := procCreateCompDC.Call(hdc)
	if memdc == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC 失败")
	}
	var bi bitmapInfoHeader
	bi.Size = int32(unsafe.Sizeof(bi))
	bi.Width, bi.Height, bi.Planes, bi.BitCount = int32(w), int32(-h), 1, 32
	var bits unsafe.Pointer
	bm, _, _ := procCreateDIBSection.Call(hdc, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bm == 0 || bits == nil {
		procDeleteDC.Call(memdc)
		return nil, fmt.Errorf("CreateDIBSection 失败")
	}
	old, _, _ := procSelectObject.Call(memdc, bm)
	if old == 0 || old == ^uintptr(0) { // NULL / HGDI_ERROR
		procDeleteDC.Call(memdc)
		procDeleteObject.Call(bm)
		return nil, fmt.Errorf("SelectObject 失败")
	}
	ok := fill(hdc, memdc)
	flushed, _, _ := procGdiFlush.Call() // 批处理里的绘制真正执行完; 失败也算截图失败
	procSelectObject.Call(memdc, old)
	procDeleteDC.Call(memdc) // 先删 DC(就算没选出来, 位图也随之解除), 再删位图
	defer procDeleteObject.Call(bm)
	if !ok || flushed == 0 {
		return nil, fmt.Errorf("%s", failMsg)
	}
	raw := unsafe.Slice((*byte)(bits), w*h*4)
	img = image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(raw); i += 4 {
		img.Pix[i] = raw[i+2]
		img.Pix[i+1] = raw[i+1]
		img.Pix[i+2] = raw[i]
		img.Pix[i+3] = 255
	}
	return img, nil
}

// grabGame 截游戏画面(物理像素), 同时返回画面左上角的屏幕坐标(给覆盖层定位)
func grabGame() (*image.RGBA, string, error) {
	img, src, _, _, _, err := grabGameAt()
	return img, src, err
}

// 本局屏幕截图认不出、窗口自画认出过三选一: 本局一直先用窗口自画(局外清掉)
var capPrefWindow atomic.Bool

func grabGameAt() (img *image.RGBA, src string, ox, oy int, hwnd uintptr, err error) {
	withPhysicalPixels(func() {
		var w, h int
		ox, oy, w, h, src, hwnd = gameRectH()
		if hwnd != 0 && capPrefWindow.Load() {
			if wi, werr := captureWindowTimed(hwnd, w, h, 1500*time.Millisecond); werr == nil && !blackFrame(wi) {
				img, src = wi, src+"/printwindow"
				return
			}
		}
		img, err = captureScreen(ox, oy, w, h)
		// 屏幕截图失败或整张黑: 让游戏窗口自己画一张(独立翻转/全屏优化时屏幕 DC 可能拿不到游戏画面)
		if hwnd != 0 && (err != nil || blackFrame(img)) {
			if wi, werr := captureWindowTimed(hwnd, w, h, 1500*time.Millisecond); werr == nil && !blackFrame(wi) {
				img, err, src = wi, nil, src+"/printwindow"
			}
		}
	})
	return
}

// grabWindowAt 只用窗口自画截一张(屏幕截图一直认不出三选一时试试)
func grabWindowAt() (img *image.RGBA, src string, ox, oy int, hwnd uintptr, err error) {
	withPhysicalPixels(func() {
		var w, h int
		ox, oy, w, h, src, hwnd = gameRectH()
		src += "/printwindow"
		if hwnd == 0 {
			err = fmt.Errorf("没有游戏窗口")
			return
		}
		img, err = captureWindowTimed(hwnd, w, h, 1500*time.Millisecond)
		if err == nil && blackFrame(img) {
			img, err = nil, fmt.Errorf("窗口自画是黑的")
		}
	})
	return
}
