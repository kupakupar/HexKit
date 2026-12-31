// win32.go — 所有 Win32 DLL / 函数 / 结构体声明集中在这里(零依赖, 直接 syscall)
package main

import (
	"runtime"
	"syscall"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	ntdll    = syscall.NewLazyDLL("ntdll.dll")

	// kernel32 / ntdll
	procCreateToolhelp32      = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32First        = kernel32.NewProc("Process32FirstW")
	procProcess32Next         = kernel32.NewProc("Process32NextW")
	procOpenProcess           = kernel32.NewProc("OpenProcess")
	procQueryFullProcessImage = kernel32.NewProc("QueryFullProcessImageNameW")
	procCloseHandle           = kernel32.NewProc("CloseHandle")
	procGetModuleHandleW      = kernel32.NewProc("GetModuleHandleW")
	procCreateMutexW          = kernel32.NewProc("CreateMutexW")
	procCreateEventW          = kernel32.NewProc("CreateEventW")
	procOpenEventW            = kernel32.NewProc("OpenEventW")
	procSetEvent              = kernel32.NewProc("SetEvent")
	procWaitForSingleObject   = kernel32.NewProc("WaitForSingleObject")
	procNtQueryInfoProcess    = ntdll.NewProc("NtQueryInformationProcess")

	// user32: 窗口
	procRegisterClassExW     = user32.NewProc("RegisterClassExW")
	procCreateWindowExW      = user32.NewProc("CreateWindowExW")
	procDefWindowProcW       = user32.NewProc("DefWindowProcW")
	procDestroyWindow        = user32.NewProc("DestroyWindow")
	procShowWindow           = user32.NewProc("ShowWindow")
	procUpdateLayeredWindow  = user32.NewProc("UpdateLayeredWindow")
	procSetWindowPos         = user32.NewProc("SetWindowPos")
	procGetWindowRect        = user32.NewProc("GetWindowRect")
	procGetClientRect        = user32.NewProc("GetClientRect")
	procClientToScreen       = user32.NewProc("ClientToScreen")
	procIsIconic             = user32.NewProc("IsIconic")
	procIsVisible            = user32.NewProc("IsWindowVisible")
	procEnumWindows          = user32.NewProc("EnumWindows")
	procFindWindowW          = user32.NewProc("FindWindowW")
	procGetWindowThreadPID   = user32.NewProc("GetWindowThreadProcessId")
	procGetForegroundWindow  = user32.NewProc("GetForegroundWindow")
	procSetForegroundWindow  = user32.NewProc("SetForegroundWindow")
	procGetWindowLongPtrW    = user32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtrW    = user32.NewProc("SetWindowLongPtrW")
	procMonitorFromWindow    = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW      = user32.NewProc("GetMonitorInfoW")
	procSetWindowDisplayAff  = user32.NewProc("SetWindowDisplayAffinity")
	procGetDpiForWindow      = user32.NewProc("GetDpiForWindow")
	procSetProcessDpiAwareC  = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware   = user32.NewProc("SetProcessDPIAware")
	procSetThreadDpiAwareC   = user32.NewProc("SetThreadDpiAwarenessContext")
	procGetSysMet            = user32.NewProc("GetSystemMetrics")
	procSystemParametersInfo = user32.NewProc("SystemParametersInfoW")
	procPostMessageW         = user32.NewProc("PostMessageW")
	procTrackMouseEvent      = user32.NewProc("TrackMouseEvent")
	procLoadCursorW          = user32.NewProc("LoadCursorW")
	procSetCursor            = user32.NewProc("SetCursor")
	procGetCursorPos         = user32.NewProc("GetCursorPos")
	procGetAsyncKeyState     = user32.NewProc("GetAsyncKeyState")
	procCreateIconIndirect   = user32.NewProc("CreateIconIndirect")
	procCreatePopupMenu      = user32.NewProc("CreatePopupMenu")
	procAppendMenuW          = user32.NewProc("AppendMenuW")
	procTrackPopupMenu       = user32.NewProc("TrackPopupMenu")
	procDestroyMenu          = user32.NewProc("DestroyMenu")

	// user32: 消息 / 热键 / 定时器
	procGetMessage       = user32.NewProc("GetMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
	procSetTimer         = user32.NewProc("SetTimer")
	procRegHotKey        = user32.NewProc("RegisterHotKey")

	// gdi
	procGetDC            = user32.NewProc("GetDC")
	procReleaseDC        = user32.NewProc("ReleaseDC")
	procCreateCompDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompBM     = gdi32.NewProc("CreateCompatibleBitmap")
	procCreateBitmap     = gdi32.NewProc("CreateBitmap")
	procSelectObject     = gdi32.NewProc("SelectObject")
	procBitBlt           = gdi32.NewProc("BitBlt")
	procGetDIBits        = gdi32.NewProc("GetDIBits")
	procDeleteObject     = gdi32.NewProc("DeleteObject")
	procDeleteDC         = gdi32.NewProc("DeleteDC")
	procCreateDIBSection = gdi32.NewProc("CreateDIBSection")
	procCreateFontW      = gdi32.NewProc("CreateFontW")
	procSetTextColor     = gdi32.NewProc("SetTextColor")
	procSetBkMode        = gdi32.NewProc("SetBkMode")
	procGetTextExtent    = gdi32.NewProc("GetTextExtentPoint32W")
	procTextOutW         = gdi32.NewProc("TextOutW")
	procGdiFlush         = gdi32.NewProc("GdiFlush")
	procPrintWindow      = user32.NewProc("PrintWindow")

	// shell
	procShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
	procShellExecuteW    = shell32.NewProc("ShellExecuteW")
)

const (
	wmDestroy     = 0x0002
	wmSetCursor   = 0x0020
	wmNcHitTest   = 0x0084
	wmTimer       = 0x0113
	wmCommand     = 0x0111
	wmMouseMove   = 0x0200
	wmLButtonDown = 0x0201
	wmLButtonUp   = 0x0202
	wmLButtonDbl  = 0x0203
	wmRButtonUp   = 0x0205
	wmMouseWheel  = 0x020A
	wmMouseLeave  = 0x02A3
	wmHotkey      = 0x0312
	wmApp         = 0x8000

	wsPopup          = 0x80000000
	wsCaption        = 0x00C00000
	wsThickFrame     = 0x00040000
	wsSysMenu        = 0x00080000
	wsMinimizeBox    = 0x00020000
	wsMaximizeBox    = 0x00010000
	wsExTopmost      = 0x00000008
	wsExTransparent  = 0x00000020
	wsExToolWindow   = 0x00000080
	wsExLayered      = 0x00080000
	wsExNoActivate   = 0x08000000
	gwlStyle         = ^uintptr(15) // -16
	gwlExStyle       = ^uintptr(19) // -20
	swpNoSize        = 0x0001
	swpNoMove        = 0x0002
	swpNoZOrder      = 0x0004
	swpNoActivate    = 0x0010
	swpFrameChanged  = 0x0020
	swpNoOwnerZOrder = 0x0200
	hwndTopmost      = ^uintptr(0) // -1
	hwndNoTopmost    = ^uintptr(1) // -2
	swHide           = 0
	swShowNoActivate = 4
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type winMsg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
	Private uint32
}

type winRect struct{ L, T, R, B int32 }

type winPoint struct{ X, Y int32 }

type bitmapInfoHeader struct {
	Size, Width, Height int32
	Planes, BitCount    uint16
	Compression         uint32
	SizeImage           int32
	XPels, YPels        int32
	ClrUsed, ClrImport  uint32
}

type monitorInfo struct {
	Size    uint32
	Monitor winRect
	Work    winRect
	Flags   uint32
}

type notifyIconData struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

type iconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

type trackMouseEvent struct {
	Size      uint32
	Flags     uint32
	HwndTrack uintptr
	HoverTime uint32
}

func GetSystemMetrics(idx int) int {
	r, _, _ := procGetSysMet.Call(uintptr(idx))
	return int(int32(r))
}

func utf16p(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func copyUTF16(dst []uint16, s string) {
	u, _ := syscall.UTF16FromString(s)
	if len(u) > len(dst) {
		u = u[:len(dst)]
		u[len(u)-1] = 0
	}
	copy(dst, u)
}

// enableDPIAwareness 整个进程按物理像素工作(截图、覆盖层、面板坐标统一)
func enableDPIAwareness() {
	if procSetProcessDpiAwareC.Find() == nil {
		if r, _, _ := procSetProcessDpiAwareC.Call(^uintptr(3)); r != 0 { // PER_MONITOR_AWARE_V2
			return
		}
	}
	if procSetProcessDPIAware.Find() == nil {
		procSetProcessDPIAware.Call()
	}
}

// dpiScale 窗口所在显示器的缩放(1.0 = 96dpi)
func dpiScale(hwnd uintptr) float64 {
	if hwnd != 0 && procGetDpiForWindow.Find() == nil {
		if d, _, _ := procGetDpiForWindow.Call(hwnd); d > 0 {
			return float64(d) / 96
		}
	}
	return 1
}

// monitorRect 窗口所在显示器的整块区域与工作区
func monitorRect(hwnd uintptr) (mon, work winRect) {
	h, _, _ := procMonitorFromWindow.Call(hwnd, 2 /*MONITOR_DEFAULTTONEAREST*/)
	mi := monitorInfo{}
	mi.Size = uint32(unsafe.Sizeof(mi))
	procGetMonitorInfoW.Call(h, uintptr(unsafe.Pointer(&mi)))
	return mi.Monitor, mi.Work
}

// excludeFromCapture 让窗口不出现在截图里(Win10 2004+), 免得 OCR 读到我们自己的标签
func excludeFromCapture(hwnd uintptr) {
	if procSetWindowDisplayAff.Find() == nil {
		procSetWindowDisplayAff.Call(hwnd, 0x11 /*WDA_EXCLUDEFROMCAPTURE*/)
	}
}

// hotkeyBinding 描述一个全局热键绑定（全部复用同一消息循环，零新增 syscall.NewCallback）。
type hotkeyBinding struct {
	ID           int
	Mod          uintptr
	VK           uintptr
	OnRegistered func()
	OnFailed     func()
	OnTrigger    func()
}

func dispatchHotkey(handlers map[int]func(), id int) bool {
	if fn := handlers[id]; fn != nil {
		fn()
		return true
	}
	return false
}

// watchGlobalHotkeys 在独占 OS 线程上注册多个系统级热键并阻塞运行消息循环；返回成功注册的热键数。
func watchGlobalHotkeys(bindings []hotkeyBinding) int {
	if len(bindings) == 0 {
		return 0
	}
	runtime.LockOSThread()
	handlers := make(map[int]func(), len(bindings))
	registered := 0
	for _, b := range bindings {
		if b.ID <= 0 || b.VK == 0 {
			continue
		}
		if r, _, _ := procRegHotKey.Call(0, uintptr(b.ID), b.Mod, b.VK); r == 0 {
			if b.OnFailed != nil {
				b.OnFailed()
			}
			continue
		}
		registered++
		if b.OnTrigger != nil {
			handlers[b.ID] = b.OnTrigger
		}
		if b.OnRegistered != nil {
			b.OnRegistered()
		}
	}
	if registered == 0 {
		return 0
	}
	var msg struct {
		HWnd    uintptr
		Message uint32
		WParam  uintptr
		LParam  uintptr
		Time    uint32
		Pt      struct{ X, Y int32 }
		Private uint32
	}
	for {
		r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if v := int32(r); v == 0 || v == -1 { // BOOL 是 32 位, -1 = 出错
			return registered
		}
		if msg.Message == wmHotkey { // WM_HOTKEY
			dispatchHotkey(handlers, int(msg.WParam))
		}
	}
}

// watchGlobalHotkey 在独占 OS 线程上注册单个系统级热键并阻塞运行消息循环。
func watchGlobalHotkey(id int, mod, vk uintptr, onRegistered, onTrigger func()) bool {
	return watchGlobalHotkeys([]hotkeyBinding{{
		ID:           id,
		Mod:          mod,
		VK:           vk,
		OnRegistered: onRegistered,
		OnTrigger:    onTrigger,
	}}) > 0
}
