// main.go — HexKit 海克斯助手: 国服海克斯大乱斗助手(原生 Windows 程序, 单 exe, 零依赖)
//
// 界面: 托盘图标 + 选人阶段的原生推荐面板 + 局内贴边透明覆盖层(左侧实时出装、三选一卡片标注)。
// 数据: 内嵌推荐库(reco.go) · LCU 选人/自动化(lcu.go, lcufeat.go, actions.go) ·
//
//	局内实时数据(live.go) · 三选一截图+系统 OCR 识别(augocr.go, augrec.go, ocr.go)
//
// 开发模式(-dev)额外开放本地 HTTP 接口, 用于测试工具注入状态。
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// appVersion 程序版本(发给别人时用来对版本; 改了功能就改它)
const appVersion = "2026.11.27.1"

var (
	flagNoWindow = flag.Bool("no-window", false, "不开界面(只跑引擎, 调试用)")
	flagPort     = flag.Int("port", 17653, "开发模式 HTTP 端口")
	flagDev      = flag.Bool("dev", false, "开发模式: 开放本地 HTTP 接口(/reco /aug /feat), 允许 /reco/dev 注入状态")
	flagGenDB    = flag.Bool("gen-db", false, "(内部) 推荐库自更新子进程: 生成一次推荐库后退出")
	flagAfterUpd = flag.String("after-update", "", "(内部) 程序自动更新后由旧版启动: 更新编号")
)

func dataDir() string {
	d := filepath.Join(os.Getenv("LOCALAPPDATA"), "HexKit")
	if t := os.Getenv("HEXKIT_DATADIR"); t != "" { // 测试用: 不碰真实数据目录
		d = t
	}
	_ = os.MkdirAll(d, 0o755)
	return d
}

func logPath() string {
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), "HexKit.log")
	}
	return filepath.Join(dataDir(), "HexKit.log")
}

func logf(format string, args ...any) { log.Printf(format, args...) }

// guard 开发模式 HTTP 的访问守卫: Host/Origin 校验 + 自定义头(防网页 CSRF / DNS 重绑定)
func guard(port int, next http.Handler) http.Handler {
	hosts := map[string]bool{
		fmt.Sprintf("127.0.0.1:%d", port): true,
		fmt.Sprintf("localhost:%d", port): true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hosts[r.Host] {
			http.Error(w, "forbidden host", 403)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
			http.Error(w, "forbidden origin", 403)
			return
		}
		p := r.URL.Path
		open := strings.HasPrefix(p, "/img/") || p == "/aug/icon" || p == "/aug/calibrate.jpg" || p == "/reco/health"
		if !open && r.Header.Get("X-HexKit") != "1" {
			http.Error(w, "missing X-HexKit header", 403)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// singleInstance 已经在运行就让那个实例显示面板, 本进程退出
var singletonHandle uintptr

func singleInstance() bool {
	h, _, e := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(utf16p(singletonName))))
	singletonHandle = h // 保持到进程退出
	if errno, ok := e.(syscall.Errno); h == 0 || (ok && errno == 183) /*ERROR_ALREADY_EXISTS*/ {
		if h, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(utf16p("HexKitTray"))), 0); h != 0 {
			procPostMessageW.Call(h, wmShowPanel, 0, 0)
		}
		return false
	}
	return true
}

const singletonName = `Local\HexKit_Singleton`

// singletonRelease 程序更新交接: 关掉单实例互斥量(对象随之消失, 新版才能拿到)
func singletonRelease() {
	if singletonHandle != 0 {
		procCloseHandle.Call(singletonHandle)
		singletonHandle = 0
	}
}

// singletonTaken 单实例互斥量是不是已经被别的实例拿着(本进程没拿时)
func singletonTaken() bool {
	h, _, e := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(utf16p(singletonName))))
	taken := false
	if errno, ok := e.(syscall.Errno); h != 0 && ok && errno == 183 {
		taken = true
	}
	if h != 0 && (taken || singletonHandle != 0) {
		procCloseHandle.Call(h)
	} else if h != 0 {
		singletonHandle = h // 没人拿着: 顺手拿上
	}
	return taken
}

// singletonAcquire 更新失败恢复后重新拿单实例锁(拿不到也继续运行)
func singletonAcquire() {
	if singletonHandle == 0 {
		h, _, _ := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(utf16p(singletonName))))
		singletonHandle = h
	}
}

// singletonWait 等单实例互斥量空出来再拿(更新后由旧版启动时用)
func singletonWait(d time.Duration) bool {
	end := time.Now().Add(d)
	for {
		h, _, e := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(utf16p(singletonName))))
		if errno, ok := e.(syscall.Errno); h != 0 && !(ok && errno == 183) {
			singletonHandle = h
			return true
		}
		if h != 0 {
			procCloseHandle.Call(h)
		}
		if time.Now().After(end) {
			return false
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func main() {
	flag.Parse()
	if *flagGenDB { // 自更新子进程: 不开界面、不占单实例
		os.Exit(runGenDBChild())
	}
	enableDPIAwareness()
	if *flagAfterUpd != "" { // 旧版刚放掉单实例锁: 等它没了再拿(不去唤醒别的实例)
		if !*flagDev && !singletonWait(20*time.Second) {
			return
		}
	} else if !*flagDev && !*flagNoWindow && !singleInstance() {
		return
	}

	// 日志: exe 旁 HexKit.log(超过 2MB 截断重来)
	lp := logPath()
	if st, err := os.Stat(lp); err == nil && st.Size() > 2<<20 {
		_ = os.Remove(lp)
	}
	lf, err := os.OpenFile(lp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil { // exe 放在没有写权限的目录(如 Program Files): 日志改写到数据目录
		lp = filepath.Join(dataDir(), "HexKit.log")
		lf, err = os.OpenFile(lp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	}
	if err == nil {
		log.SetOutput(io.MultiWriter(lf, os.Stderr))
	}
	logf("hexkit: 启动 %s 版本 %s", time.Now().Format("2006-01-02 15:04:05"), appVersion)

	appUpdateInit(*flagAfterUpd)
	recoInit()
	augInit()
	go lcuWssLoop()
	go liveWatchLoop()
	go augWatchLoop()
	go styleLoop()
	go augHotkeyLoop()
	if !*flagDev {
		go dbUpdateLoop()
		go appUpdateLoop()
	}

	if *flagDev {
		mux := http.NewServeMux()
		mux.HandleFunc("/reco/", handleReco)
		mux.HandleFunc("/aug/", handleAug)
		mux.HandleFunc("/img/", handleImg)
		registerLCUFeatures(mux)
		addr := fmt.Sprintf("127.0.0.1:%d", *flagPort)
		srv := &http.Server{Addr: addr, Handler: guard(*flagPort, mux), ReadHeaderTimeout: 5 * time.Second}
		go func() {
			logf("hexkit: 开发模式接口 http://%s", addr)
			if err := srv.ListenAndServe(); err != nil {
				logf("hexkit: 开发接口退出: %v", err)
			}
		}()
	} else {
		registerLCUEvents()
	}

	if *flagNoWindow {
		select {}
	}
	guiMain() // 托盘菜单「退出」后返回
	logf("hexkit: 退出")
}
