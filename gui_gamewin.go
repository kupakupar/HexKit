// gui_gamewin.go — 游戏窗口定位短缓存、前台判定与覆盖层显隐基础辅助
package main

import (
	"sync"
	"sync/atomic"
	"time"
)

// ---------- 游戏窗口(带短缓存) ----------

var gameWinCache struct {
	sync.Mutex
	hwnd       uintptr
	x, y, w, h int
	at         time.Time
}

// gameWinNow 游戏窗口及客户区(屏幕物理坐标); ok=false 表示没有游戏窗口或已最小化
func gameWinNow() (hwnd uintptr, x, y, w, h int, ok bool) {
	if devFakeGame.Load() { // 开发模式: 用主屏模拟游戏窗口(没开游戏也能看覆盖层)
		return 1, 0, 0, GetSystemMetrics(0), GetSystemMetrics(1), true
	}
	gameWinCache.Lock()
	defer gameWinCache.Unlock()
	if gameWinCache.hwnd == 0 || time.Since(gameWinCache.at) > 3*time.Second {
		gameWinCache.hwnd = gameWindow()
		gameWinCache.at = time.Now()
	}
	hwnd = gameWinCache.hwnd
	if hwnd == 0 {
		return
	}
	x, y, w, h, ok = clientRect(hwnd)
	if !ok {
		gameWinCache.hwnd = 0
	}
	return
}

var devFakeGame atomic.Bool

func setDevFakeGame(on bool) { devFakeGame.Store(on) }

func gameIsForeground(hwnd uintptr) bool {
	if devFakeGame.Load() {
		return true
	}
	fg, _, _ := procGetForegroundWindow.Call()
	return fg == hwnd && hwnd != 0
}

func hideWin(hwnd uintptr, visible *bool) {
	if *visible {
		procShowWindow.Call(hwnd, swHide)
		*visible = false
	}
}
