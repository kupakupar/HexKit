// borderless.go — 强制无边框: 游戏以窗口模式运行, HexKit 去掉标题栏/边框并铺满所在显示器
//
// 游戏自带的「无边框」在部分机器上走独立翻转(接近独占全屏), 覆盖层和截图都不稳定;
// 真正的无边框窗口 = 窗口模式 + 去边框铺满, 画面经过 DWM 合成。
// 只改游戏窗口的样式与位置(标准 Win32), 不注入、不读内存; 游戏显示模式通过客户端设置接口切换。
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
	"unsafe"
)

var borderlessMu sync.Mutex // 开关切换串行处理

// borderlessLoop 独立线程: 改游戏窗口样式/位置会向游戏线程发消息, 游戏卡住时只卡这里, 不拖住界面
func borderlessLoop() {
	for {
		time.Sleep(2 * time.Second)
		borderlessTick()
	}
}

var borderlessState struct {
	done      uintptr // 已处理过的游戏窗口
	warned    bool
	lastTryAt time.Time
}

// borderlessToggled 托盘开关切换后: 开 → 把游戏设为窗口模式(记下原模式); 关 → 恢复原模式
func borderlessToggled(_ bool) {
	borderlessMu.Lock()
	defer borderlessMu.Unlock()
	on := lcuAutoGet().ForceBorderless // 以最新的开关状态为准(快速连点只执行最终状态)
	cli, port, token, err := lcuClient()
	if err != nil {
		if on {
			guiNotify("强制无边框已开启", "客户端未连接: 请在游戏设置里把显示模式改成「窗口」, 进游戏后会自动铺满全屏。")
		}
		return
	}
	cur, err := gameWindowMode(cli, port, token)
	if err != nil {
		guiNotify("强制无边框", "读取游戏设置失败: 请手动把显示模式改成「窗口」。")
		return
	}
	if on {
		if cur == 1 {
			guiNotify("强制无边框已开启", "游戏已是窗口模式, 进游戏后会自动去边框铺满全屏。")
			return
		}
		lcuAuto.Lock()
		if !lcuAuto.HavePrevMode { // 只记第一次开启前的模式
			lcuAuto.PrevWindowMode, lcuAuto.HavePrevMode = cur, true
		}
		lcuAuto.Unlock()
		lcuAutoSave()
		if setGameWindowMode(cli, port, token, 1) {
			logf("borderless: 游戏显示模式 %d → 1(窗口)", cur)
			guiNotify("强制无边框已开启", "已把游戏改成窗口模式(下一局生效), 进游戏后会自动去边框铺满全屏。")
		} else {
			guiNotify("强制无边框已开启", "没能自动切换, 请在游戏设置里把显示模式改成「窗口」。")
		}
		return
	}
	f := lcuAutoGet()
	if f.HavePrevMode && cur == 1 && f.PrevWindowMode != 1 {
		if setGameWindowMode(cli, port, token, f.PrevWindowMode) {
			logf("borderless: 恢复游戏显示模式 → %d", f.PrevWindowMode)
			guiNotify("强制无边框已关闭", "已恢复原来的游戏显示模式(下一局生效)。")
			lcuAuto.Lock()
			lcuAuto.HavePrevMode = false
			lcuAuto.Unlock()
			lcuAutoSave()
		}
	}
}

func gameWindowMode(cli *http.Client, port, token string) (int, error) {
	b, err := lcuGet(cli, port, token, "/lol-game-settings/v1/game-settings")
	if err != nil {
		return 0, err
	}
	var gs struct {
		General struct {
			WindowMode *int `json:"WindowMode"`
		} `json:"General"`
	}
	if err := json.Unmarshal(b, &gs); err != nil {
		return 0, err
	}
	m := gs.General.WindowMode
	if m == nil || *m < 0 || *m > 2 {
		return 0, fmt.Errorf("游戏设置里没有有效的 WindowMode")
	}
	return *m, nil
}

// setGameWindowMode 改游戏显示模式(0 全屏 / 1 窗口 / 2 无边框)并回读确认
func setGameWindowMode(cli *http.Client, port, token string, mode int) bool {
	body, _ := json.Marshal(map[string]any{"General": map[string]any{"WindowMode": mode}})
	if _, err := lcuRequest(cli, http.MethodPatch, port, token, "/lol-game-settings/v1/game-settings", body); err != nil {
		logf("borderless: 修改游戏设置失败: %v", err)
		return false
	}
	_, _ = lcuPost(cli, port, token, "/lol-game-settings/v1/save", []byte("{}"))
	got, err := gameWindowMode(cli, port, token)
	return err == nil && got == mode
}

// borderlessTick 游戏窗口带边框时去掉边框并铺满所在显示器(每个窗口处理一次, 被游戏改回来会再处理)
func borderlessTick() {
	if !lcuAutoGet().ForceBorderless {
		return
	}
	hwnd, _, _, _, _, ok := gameWinNow()
	if !ok {
		borderlessState.done = 0
		return
	}
	style, _, _ := procGetWindowLongPtrW.Call(hwnd, gwlStyle)
	mon, _ := monitorRect(hwnd)
	var wr winRect
	procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
	framed := style&(wsCaption|wsThickFrame) != 0
	fits := wr == mon
	if !framed && fits {
		return
	}
	if time.Since(borderlessState.lastTryAt) < 3*time.Second {
		return
	}
	borderlessState.lastTryAt = time.Now()
	if framed {
		ns := style &^ (wsCaption | wsThickFrame | wsSysMenu | wsMinimizeBox | wsMaximizeBox)
		r, _, e := procSetWindowLongPtrW.Call(hwnd, gwlStyle, ns)
		if r == 0 && e != nil && e.Error() != "The operation completed successfully." {
			if !borderlessState.warned {
				borderlessState.warned = true
				logf("borderless: 修改游戏窗口样式失败: %v", e)
				guiNotify("强制无边框没生效", "游戏以管理员权限运行, 需要右键 HexKit.exe → 以管理员身份运行。")
			}
			return
		}
	}
	procSetWindowPos.Call(hwnd, 0, uintptr(mon.L), uintptr(mon.T), uintptr(mon.R-mon.L), uintptr(mon.B-mon.T),
		swpFrameChanged|swpNoZOrder|swpNoOwnerZOrder|swpNoActivate|0x4000 /*SWP_ASYNCWINDOWPOS*/)
	if borderlessState.done != hwnd {
		borderlessState.done = hwnd
		logf("borderless: 已把游戏窗口改成无边框并铺满 %dx%d", mon.R-mon.L, mon.B-mon.T)
	}
	gameWinCache.Lock()
	gameWinCache.at = time.Time{} // 窗口变了, 下次重新取
	gameWinCache.Unlock()
}
