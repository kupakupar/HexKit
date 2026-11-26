// appupdate.go — 程序自动云更新
//
// 发布: 维护者本地用「程序更新专用私钥」签名(cmd/hexpub -publish-app, 私钥离线保存不进仓库), GitHub Releases 只放签好的文件
// (manifest.json + HexKit-<版本>.exe)。即使托管仓库或分发节点异常也无法推送未签名程序。
//
// 客户端: 启动 3~5 分钟后、之后每 6 小时检查一次; 有新版就下载到数据目录并校验(大小/sha256/签名)。
// 应用只在真正空闲时(游戏没开、客户端不在选人/对局、面板没打开), 由正在运行的旧版当「监督者」:
//  1. 新文件先复制到程序所在目录(.new-<编号>), 刷盘后核对哈希; 核对原 exe 没被换过
//  2. 原 exe 改名为 .old-<编号>(运行中的 exe 可以改名), 新文件改成原名
//  3. 放掉单实例锁、隐藏托盘, 启动新版(-after-update <编号>)
//  4. 等新版在界面消息循环跑起来后触发命名事件(最多 60 秒) → 成功: 旧版退出, 新版等旧进程退出后删掉备份
//  5. 新版没报到/提前退出(崩溃、被杀软拦、起不来): 杀掉它, 换回旧 exe, 恢复托盘和单实例锁;
//     这个版本记为坏版本, 不再自动装(作者发更高版本号修复)
package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"hexkit/internal/dbgen"
	"hexkit/internal/dbpub"
)

// appRemoteRepo 程序更新发布的 GitHub 仓库(编译期可用 -ldflags "-X main.appRemoteRepo=owner/repo" 替换)
var appRemoteRepo = "kupakupar/HexKit"

// appPubKeys 程序更新专用公钥(私钥仅作者离线保存)
var appPubKeys = []string{
	"L6BXnOX2G9k2SqvGqy8nDquOVlJRNZF9C5YhOcuGPUc=", // kid 481500cb, 2026-10-16
}

var appHTTP = &http.Client{Timeout: 5 * time.Minute} // 新版 exe 十几 MB, 慢网也要能下完

type appUpdState struct {
	Staged    string    `json:"staged,omitempty"` // 已下载校验的新版(数据目录 update\)
	Version   string    `json:"version,omitempty"`
	SHA256    string    `json:"sha256,omitempty"`
	Size      int64     `json:"size,omitempty"`
	Notes     string    `json:"notes,omitempty"`
	Bad       []string  `json:"bad,omitempty"` // 起不来的版本(版本@sha 前 16 位), 不再自动装
	LastCheck time.Time `json:"lastCheck"`
	Tx        string    `json:"tx,omitempty"`     // 进行中的更新编号
	Backup    string    `json:"backup,omitempty"` // 旧版备份(新版确认起来、旧进程退出后删)
	From      string    `json:"from,omitempty"`   // 更新前的版本
}

var appUpd struct {
	sync.Mutex
	st        appUpdState
	note      string    // 托盘状态
	working   bool      // 正在检查/下载/应用
	selfSHA   string    // 启动时本程序文件的哈希(应用前核对原 exe 没被换过)
	after     string    // 本进程是 -after-update 启动的: 更新编号
	signed    bool      // 已向旧版报到
	nextRetry time.Time // 失败退避时间(避免立刻重试也避免失败后等满 6 小时)
	fails     int
}

func appUpdFile() string { return filepath.Join(dataDir(), "appupdate.json") }

func appUpdSaveLocked() {
	b, _ := json.MarshalIndent(appUpd.st, "", " ")
	_ = dbgen.WriteFileAtomic(appUpdFile(), b)
}

func appTrustedKeys() []ed25519.PublicKey {
	var ks []ed25519.PublicKey
	for _, s := range appPubKeys {
		if k, err := dbpub.ParsePublic(s); err == nil {
			ks = append(ks, k)
		}
	}
	return ks
}

func appRemoteURL() string {
	if u := os.Getenv("HEXKIT_APP_URL"); u != "" { // 测试用, 仍然要验签
		return strings.TrimRight(u, "/") + "/"
	}
	return fmt.Sprintf("https://github.com/%s/releases/latest/download/", appRemoteRepo)
}

func badKey(ver, sha string) string { return ver + "@" + sha[:min(16, len(sha))] }

// appUpdateInit 启动时(界面起来之前)调用: 读状态、算本程序哈希; after = -after-update 的编号
func appUpdateInit(after string) {
	exe, _ := os.Executable()
	sha := ""
	if b, err := os.ReadFile(exe); err == nil {
		sha = dbpub.SumHex(b)
	}
	appUpd.Lock()
	defer appUpd.Unlock()
	appUpd.selfSHA, appUpd.after = sha, after
	if b, err := os.ReadFile(appUpdFile()); err == nil {
		_ = json.Unmarshal(b, &appUpd.st)
	}
	if after == "" && appUpd.st.Tx != "" && appUpd.st.Backup != "" && appUpd.st.Version == appVersion {
		// 上次更新到一半(交接时断电/被杀): 我们已经是新版, 备份留到确认能跑之后再删
		go appCleanupBackup(0)
	}
}

// appSignalHealthy 界面消息循环跑满 2 秒后调用(gui 定时器第 8 个 tick, 覆盖层等都跑过了): 向等着的旧版报到; 之后清理备份
func appSignalHealthy() {
	appUpd.Lock()
	tx, done := appUpd.after, appUpd.signed
	appUpd.signed = true
	appUpd.Unlock()
	if tx == "" || done {
		return
	}
	h, _, _ := procOpenEventW.Call(0x0002 /*EVENT_MODIFY_STATE*/, 0, uintptr(unsafe.Pointer(utf16p(`Local\HexKit_UpdOK_`+tx))))
	if h != 0 {
		procSetEvent.Call(h)
		procCloseHandle.Call(h)
	}
	logf("appupdate: 新版 %s 已启动(更新 %s)", appVersion, tx)
	go appCleanupBackup(os.Getppid())
}

// appCleanupBackup 等旧进程退出(最多 90 秒)后删掉旧版备份, 清掉进行中的更新
func appCleanupBackup(parent int) {
	if parent > 0 {
		if h, _, _ := procOpenProcess.Call(0x00100000 /*SYNCHRONIZE*/, 0, uintptr(parent)); h != 0 {
			r, _, _ := procWaitForSingleObject.Call(h, 90_000)
			procCloseHandle.Call(h)
			if r != 0 { // 旧进程 90 秒还没退: 备份留着(下次启动再清)
				logf("appupdate: 旧版进程还没退出, 备份先留着")
				return
			}
		}
	} else {
		time.Sleep(60 * time.Second) // 断电后重启: 先确认新版能跑一会儿
	}
	appUpd.Lock()
	defer appUpd.Unlock()
	st := &appUpd.st
	if st.Backup != "" && st.Version == appVersion {
		for i := 0; i < 5; i++ {
			if err := os.Remove(st.Backup); err == nil || os.IsNotExist(err) {
				break
			}
			time.Sleep(2 * time.Second)
		}
	}
	from := st.From
	st.Tx, st.Backup, st.From = "", "", ""
	if st.Version == appVersion {
		_ = os.Remove(st.Staged)
		st.Staged = ""
	}
	appUpdSaveLocked()
	if parent > 0 {
		guiNotify("HexKit 已自动更新", fmt.Sprintf("%s → %s", from, appVersion))
	}
}

// appIdle 可以换程序了: 游戏没开、客户端不在选人/对局、面板没打开
func appIdle() bool {
	if dbBusy() || panelVisible() {
		return false
	}
	return !processRunning("League of Legends.exe")
}

// processRunning 有没有这个名字的进程(只看进程表, 不需要打开它: 管理员权限运行的游戏也能看到)
func processRunning(name string) bool {
	snap, _, _ := procCreateToolhelp32.Call(0x2 /*TH32CS_SNAPPROCESS*/, 0)
	if snap == ^uintptr(0) {
		return false
	}
	defer procCloseHandle.Call(snap)
	var pe processEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for r, _, _ := procProcess32First.Call(snap, uintptr(unsafe.Pointer(&pe))); r != 0; r, _, _ = procProcess32Next.Call(snap, uintptr(unsafe.Pointer(&pe))) {
		if strings.EqualFold(syscall.UTF16ToString(pe.ExeFile[:]), name) {
			return true
		}
	}
	return false
}

func appUpdateLoop() {
	delay := 3*time.Minute + time.Duration(rand.Intn(120))*time.Second
	if s := os.Getenv("HEXKIT_APP_CHECK_DELAY"); s != "" { // 测试用: 首次检查提前
		if d, err := time.ParseDuration(s); err == nil {
			delay = d
		}
	}
	time.Sleep(delay)
	for {
		if !lcuAutoGet().NoAppUpdate {
			appUpd.Lock()
			now := time.Now()
			due := (now.Sub(appUpd.st.LastCheck) >= 6*time.Hour || appUpd.st.LastCheck.After(now.Add(time.Hour))) &&
				!now.Before(appUpd.nextRetry)
			appUpd.Unlock()
			if due && !dbBusy() {
				if err := appCheck(false); err != nil {
					logf("appupdate: 检查失败: %v", err)
				}
			}
			appUpd.Lock()
			ready := appUpd.st.Staged != "" && verLess(appVersion, appUpd.st.Version) && !appUpd.working &&
				!appIsBadLocked(appUpd.st.Version, appUpd.st.SHA256)
			appUpd.Unlock()
			if ready && appIdle() {
				appApply()
			}
		}
		time.Sleep(30 * time.Second)
	}
}

// appUpdateNow 托盘「检查程序更新」
func appUpdateNow() {
	go func() {
		if err := appCheck(true); err != nil {
			guiNotify("程序更新", "检查失败: "+err.Error())
			return
		}
		appUpd.Lock()
		ready := appUpd.st.Staged != "" && verLess(appVersion, appUpd.st.Version)
		ver := appUpd.st.Version
		appUpd.Unlock()
		switch {
		case !ready:
			guiNotify("程序更新", "已是最新版 "+appVersion)
		case appIdle():
			appApply()
		default:
			guiNotify("程序更新", "新版 "+ver+" 已下载, 不在选人/对局时自动换上")
		}
	}()
}

// appFetchManifest 下载程序更新 manifest 并固定住重定向后的同版本目录(防止 releases/latest 在两次请求之间切版本)
func appFetchManifest(base string) ([]byte, string, error) {
	resolved := base
	baseURL, _ := url.Parse(base)
	cli := *manifestHTTP
	cli.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("too many redirects")
		}
		if baseURL != nil && req.URL.Host == baseURL.Host && strings.HasSuffix(req.URL.Path, "/manifest.json") {
			resolved = req.URL.Scheme + "://" + req.URL.Host + strings.TrimSuffix(req.URL.Path, "manifest.json")
		}
		return nil
	}
	man, err := remoteGetWith(&cli, base+"manifest.json", dbpub.MaxManifest)
	return man, resolved, err
}

func appMarkChecked() {
	appUpd.Lock()
	appUpd.st.LastCheck = time.Now()
	appUpd.nextRetry = time.Time{}
	appUpd.fails = 0
	appUpdSaveLocked()
	appUpd.Unlock()
}

func appMarkCheckFailed() {
	appUpd.Lock()
	appUpd.fails++
	appUpd.nextRetry = time.Now().Add(5 * time.Minute << min(appUpd.fails-1, 4)) // 5/10/20/40/80 分钟退避
	appUpd.Unlock()
}

// appCheck 查远程有没有新版, 有就下载到数据目录并校验
func appCheck(manual bool) error {
	appUpd.Lock()
	if appUpd.working {
		appUpd.Unlock()
		return nil
	}
	appUpd.working = true
	appUpd.Unlock()
	defer func() {
		appUpd.Lock()
		appUpd.working = false
		appUpd.Unlock()
	}()
	base := appRemoteURL()
	man, resolved, err := appFetchManifest(base)
	if err != nil {
		appMarkCheckFailed()
		return err
	}
	p, err := dbpub.VerifyApp(man, appTrustedKeys())
	if err != nil {
		appMarkCheckFailed()
		return err
	}
	if !verLess(appVersion, p.Version) {
		appMarkChecked()
		return nil
	}
	appUpd.Lock()
	if appIsBadLocked(p.Version, p.SHA256) && !manual {
		appUpd.st.LastCheck = time.Now()
		appUpd.nextRetry = time.Time{}
		appUpd.fails = 0
		appUpdSaveLocked()
		appUpd.Unlock()
		return nil // 这个版本在本机起不来过, 等作者发更高版本
	}
	if appUpd.st.Version == p.Version && appUpd.st.SHA256 == p.SHA256 && appUpd.st.Staged != "" {
		if b, err := os.ReadFile(appUpd.st.Staged); err == nil && dbpub.SumHex(b) == p.SHA256 {
			appUpd.st.LastCheck = time.Now()
			appUpd.nextRetry = time.Time{}
			appUpd.fails = 0
			appUpdSaveLocked()
			appUpd.Unlock()
			return nil // 已下载好
		}
	}
	appUpd.Unlock()
	exe, err := remoteGetWith(appHTTP, resolved+p.File, dbpub.MaxAppExe)
	if err != nil {
		appMarkCheckFailed()
		return err
	}
	if int64(len(exe)) != p.Size || dbpub.SumHex(exe) != p.SHA256 || !bytes.HasPrefix(exe, []byte("MZ")) {
		appMarkCheckFailed()
		return fmt.Errorf("新版程序大小/哈希不符")
	}
	dir := filepath.Join(dataDir(), "update")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		appMarkCheckFailed()
		return err
	}
	if ents, err := os.ReadDir(dir); err == nil { // 只留这一个
		for _, e := range ents {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	path := filepath.Join(dir, p.File)
	if err := dbgen.WriteFileAtomic(path, exe); err != nil {
		appMarkCheckFailed()
		return err
	}
	appUpd.Lock()
	appUpd.st.Staged, appUpd.st.Version, appUpd.st.SHA256, appUpd.st.Size, appUpd.st.Notes = path, p.Version, p.SHA256, p.Size, p.Notes
	appUpd.st.LastCheck = time.Now()
	appUpd.nextRetry = time.Time{}
	appUpd.fails = 0
	appUpd.note = "新版 " + p.Version + " 已下载, 空闲时自动更新"
	appUpdSaveLocked()
	appUpd.Unlock()
	logf("appupdate: 新版 %s 已下载(%d KB)", p.Version, p.Size/1024)
	return nil
}

// appApply 当监督者换上新版(见文件头)。成功时让界面退出; 失败时恢复旧版继续运行
func appApply() {
	appUpd.Lock()
	if appUpd.working {
		appUpd.Unlock()
		return
	}
	appUpd.working = true
	st := appUpd.st
	selfSHA := appUpd.selfSHA
	appUpd.Unlock()
	fail := func(stage string, err error) {
		logf("appupdate: 更新到 %s 失败(%s): %v", st.Version, stage, err)
		appUpd.Lock()
		appUpd.note = "更新失败: " + stage
		appUpd.working = false
		appUpd.Unlock()
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		fail("找不到程序文件", err)
		return
	}
	if strings.HasPrefix(exe, `\\`) {
		fail("网络路径不自动更新", fmt.Errorf("%s", exe))
		return
	}
	if cur, err := os.ReadFile(exe); err != nil || selfSHA == "" || dbpub.SumHex(cur) != selfSHA {
		fail("程序文件被换过", err) // 运行期间有人替换/移动了 exe: 不动它
		return
	}
	nb, err := os.ReadFile(st.Staged)
	if err != nil || dbpub.SumHex(nb) != st.SHA256 {
		fail("下载的新版校验不通过", err)
		return
	}
	tx := time.Now().Format("0102150405")
	newTmp, backup := exe+".new-"+tx, exe+".old-"+tx
	if err := dbgen.WriteFileAtomic(newTmp, nb); err != nil {
		_ = os.Remove(newTmp)
		fail("程序目录写不进去(权限/空间)", err)
		return
	}
	if b, err := os.ReadFile(newTmp); err != nil || dbpub.SumHex(b) != st.SHA256 { // 落盘后再核对一次
		_ = os.Remove(newTmp)
		fail("新文件落盘校验不通过", err)
		return
	}
	appUpd.Lock() // 事务先落盘再动文件(中途断电时下次启动知道备份在哪)
	appUpd.st.Tx, appUpd.st.Backup, appUpd.st.From = tx, backup, appVersion
	appUpdSaveLocked()
	appUpd.Unlock()
	clearTx := func() {
		appUpd.Lock()
		appUpd.st.Tx, appUpd.st.Backup, appUpd.st.From = "", "", ""
		appUpdSaveLocked()
		appUpd.Unlock()
	}
	if err := os.Rename(exe, backup); err != nil {
		_ = os.Remove(newTmp)
		clearTx()
		fail("旧程序改名失败(可能被占用)", err)
		return
	}
	if err := os.Rename(newTmp, exe); err != nil {
		if rerr := os.Rename(backup, exe); rerr != nil {
			logf("appupdate: 严重: 换回旧程序也失败, 旧程序在 %s: %v", backup, rerr)
			fail("新程序放不到原位置, 换回也失败(旧程序在 "+filepath.Base(backup)+")", err)
			return // 事务留着, 下次启动能看到
		}
		_ = os.Remove(newTmp)
		clearTx()
		fail("新程序放不到原位置", err)
		return
	}
	logf("appupdate: 开始更新 %s → %s(编号 %s)", appVersion, st.Version, tx)

	// 交接: 旧版隐藏托盘、放掉单实例锁, 启动新版, 等它报到
	ev, _, _ := procCreateEventW.Call(0, 1, 0, uintptr(unsafe.Pointer(utf16p(`Local\HexKit_UpdOK_`+tx))))
	if ev == 0 {
		appRollback(exe, backup, st, "建不了交接信号", nil)
		return
	}
	defer procCloseHandle.Call(ev)
	trayDelete()
	singletonRelease()
	cmd := exec.Command(exe, "-after-update", tx)
	cmd.Dir = filepath.Dir(exe)
	if err := cmd.Start(); err != nil {
		appRollback(exe, backup, st, "新版启动不了(可能被安全软件拦截)", nil)
		return
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if r, _, _ := procWaitForSingleObject.Call(ev, 500); r == 0 /*WAIT_OBJECT_0*/ {
			select { // 报到后再看 2 秒: 报到之后马上崩溃的也算失败
			case <-exited:
				appRollback(exe, backup, st, "新版报到后退出了", nil)
				return
			case <-time.After(2 * time.Second):
			}
			logf("appupdate: 新版已报到, 旧版退出")
			procPostMessageW.Call(gui.tray, wmAppExit, 0, 0)
			go func() { // 界面线程卡住没处理退出消息: 5 秒后直接退出(托盘已隐藏, 新版已在跑)
				time.Sleep(5 * time.Second)
				dbUpdateStop()
				os.Exit(0)
			}()
			return
		}
		select {
		case <-exited:
			appRollback(exe, backup, st, "新版启动后退出了", nil)
			return
		default:
		}
	}
	appRollback(exe, backup, st, "新版 60 秒内没起来", cmd)
	<-exited
}

// appRollback 新版起不来: 结束它、换回旧 exe、恢复托盘和单实例锁, 记为坏版本
func appRollback(exe, backup string, st appUpdState, why string, cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		time.Sleep(time.Second)
	}
	if cmd == nil && singletonTaken() { // 交接那一下用户又双击了: 别的实例(就是新版)已经在跑, 算更新成功
		logf("appupdate: 新版已由另一个实例运行(%s), 旧版退出", why)
		procPostMessageW.Call(gui.tray, wmAppExit, 0, 0)
		go func() {
			time.Sleep(5 * time.Second)
			dbUpdateStop()
			os.Exit(0)
		}()
		return
	}
	bad := exe + ".bad"
	_ = os.Remove(bad)
	ok := false
	for i := 0; i < 10 && !ok; i++ { // 新版进程刚退出时文件可能还被占用一下
		if err := os.Rename(exe, bad); err == nil || os.IsNotExist(err) {
			ok = os.Rename(backup, exe) == nil
		}
		if !ok {
			time.Sleep(time.Second)
		}
	}
	if ok {
		_ = os.Remove(bad)
	}
	singletonAcquire()
	trayAdd()
	appUpd.Lock()
	if !appIsBadLocked(st.Version, st.SHA256) {
		appUpd.st.Bad = append(appUpd.st.Bad, badKey(st.Version, st.SHA256))
	}
	appUpd.working = false
	if !ok { // 换不回去: 事务和备份路径留着(旧版还在运行, 退出前请用户手动处理)
		appUpd.note = "更新失败且没能换回旧程序, 旧程序在 " + filepath.Base(backup)
		appUpdSaveLocked()
		appUpd.Unlock()
		logf("appupdate: 严重: 更新到 %s 失败(%s), 换回旧程序也失败, 旧程序在 %s", st.Version, why, backup)
		guiNotify("程序更新失败", "没能自动换回旧程序。请把程序目录里的 "+filepath.Base(backup)+" 改名为 "+filepath.Base(exe))
		return
	}
	_ = os.Remove(appUpd.st.Staged) // 坏版本不留着(不会再装; 作者发更高版本号时重新下载)
	appUpd.st.Staged, appUpd.st.Version, appUpd.st.SHA256 = "", "", ""
	appUpd.st.Tx, appUpd.st.Backup, appUpd.st.From = "", "", ""
	appUpd.note = "新版 " + st.Version + " 在这台电脑上起不来, 已恢复"
	appUpdSaveLocked()
	appUpd.Unlock()
	logf("appupdate: 更新到 %s 失败(%s), 已恢复旧版 %s", st.Version, why, appVersion)
	guiNotify("程序更新失败, 已恢复", why)
}

func appIsBadLocked(ver, sha string) bool {
	if sha == "" {
		return false
	}
	for _, b := range appUpd.st.Bad {
		if b == badKey(ver, sha) {
			return true
		}
	}
	return false
}

// appUpdateStatus 托盘里的一行(没有就空)
func appUpdateStatus() string {
	appUpd.Lock()
	defer appUpd.Unlock()
	return appUpd.note
}
