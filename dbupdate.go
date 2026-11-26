// dbupdate.go — 推荐库自动更新
//
// 默认从 GitHub Releases / jsDelivr 下载签名发布的推荐库(dbremote.go); 数据目录里有 gen_local.txt 时改为本机生成
// (internal/dbgen, 和开发期 cmd/gendb 同一套代码, 调试用)。两种都在独立子进程里跑: HexKit.exe -gen-db,
// 低优先级、无窗口。子进程崩了不影响托盘程序; 一进选人/对局就结束子进程, 局内不占资源。
// 子进程只写数据目录(先写临时文件、回读比对再替换, 旧的留 .prev); 主进程读回、校验通过后,
// 等到空闲(不在选人/对局)时整份替换当前推荐库 —— 一局之内用的始终是同一份数据。
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"hexkit/internal/dbgen"
)

const dbTick = 5 * time.Second

// 子进程退出码
const (
	genOK     = 0 // 写了新库
	genFail   = 1
	genBusy   = 3 // 另一个更新在跑
	genLatest = 4 // 本机已是最新(只查了 manifest)
)

// dbLocalGen 数据目录里放了 gen_local.txt: 本机生成(作者调试用; 有 aramgg_key.txt 就走官方接口)
func dbLocalGen() bool {
	_, err := os.Stat(filepath.Join(dataDir(), "gen_local.txt"))
	return err == nil
}

// dbFreshFor 距上次成功多久再查: 服务器每天一早发布, 查一次只下 manifest, 隔 6 小时查; 本机生成很重, 一天一次。
// 推荐库落后游戏版本时(换版本头几天, 服务器随时可能发新库)每小时查一次
func dbFreshFor() time.Duration {
	if dbLocalGen() {
		return 20 * time.Hour
	}
	if n, _, _ := dbBehindGame(); n > 0 {
		return time.Hour
	}
	return 6 * time.Hour
}

type dbUpdStatus struct {
	LastOK  time.Time `json:"lastOK"`
	LastTry time.Time `json:"lastTry"`
	Fails   int       `json:"fails"`
	LastErr string    `json:"lastErr"`
}

var dbUpd struct {
	sync.Mutex
	st        dbUpdStatus
	cmd       *exec.Cmd
	running   bool
	killed    bool      // 因为进选人/对局被我们结束的(不算失败)
	manual    bool      // 托盘「立即更新」触发
	pending   *recoDB   // 已生成并校验, 等空闲时切换
	stopped   bool      // 程序在退出: 不再启动子进程
	idleSince time.Time // 连续空闲的起点
	note      string    // 托盘菜单里的状态
	newApp    string    // 服务器说有更新的 HexKit 版本
}

func dbUpdStatusFile() string { return filepath.Join(dataDir(), "dbupdate.json") }
func dbGenLogFile() string    { return filepath.Join(dataDir(), "dbupdate.log") }

func dbUpdSave() {
	b, _ := json.MarshalIndent(dbUpd.st, "", " ")
	_ = os.WriteFile(dbUpdStatusFile(), b, 0o644)
}

// runGenDBChild 子进程入口(main 里 -gen-db 时调用): 更新一次推荐库, 返回退出码 genOK/genFail/genBusy/genLatest
func runGenDBChild() int {
	// 同一时间只允许一个更新(自动/手动/多个程序副本共用一个数据目录)
	h, _, e := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(utf16p("Local\\HexKit_DBGen"))))
	if errno, ok := e.(syscall.Errno); h == 0 || (ok && errno == 183) {
		return genBusy
	}
	if lf, err := os.Create(dbGenLogFile()); err == nil {
		log.SetOutput(lf)
		defer lf.Close()
	}
	log.SetFlags(log.Ldate | log.Ltime)
	if !dbLocalGen() {
		urls := dbRemoteURLs()
		first := ""
		if len(urls) > 0 {
			first = urls[0]
		}
		log.Printf("推荐库更新: 从远程源下载(规则版本 %d, 共 %d 个源, 主源 %s)", dbgen.GenVersion, len(urls), first)
		code, err := remoteUpdateAny(urls, dataDir(), dbTrustedKeys(), log.Printf)
		if err != nil { // 验签/哈希/网络失败都保留现有数据, 不退回本机抓取(那样就绕过了签名)
			log.Printf("失败: %v", err)
			return genFail
		}
		return code
	}
	log.Printf("推荐库本机生成开始(规则版本 %d)", dbgen.GenVersion)
	key, _ := os.ReadFile(filepath.Join(dataDir(), "aramgg_key.txt")) // 可选: aramgg 官方接口 Key
	err := dbgen.Run(dbgen.Options{Out: dataDir(), Cache: filepath.Join(dataDir(), "gendb_cache"), Guard: true,
		AramggKey: strings.TrimSpace(string(key))})
	if err != nil {
		log.Printf("失败: %v", err)
		return genFail
	}
	log.Printf("完成")
	return genOK
}

// dbBusy 正在选人/对局(或马上要进): 不开始更新, 已经在跑的立刻结束
func dbBusy() bool {
	reco.Lock()
	defer reco.Unlock()
	return dbBusyLocked()
}

// dbBusyLocked 同 dbBusy, 调用方持 reco 锁(锁顺序: dbUpd → reco)
func dbBusyLocked() bool {
	switch reco.phase {
	case "ReadyCheck", "ChampSelect", "GameStart", "InProgress", "Reconnect":
		return true
	}
	return reco.inGame || reco.liveOK
}

func dbUpdateLoop() {
	dbUpd.Lock()
	if b, err := os.ReadFile(dbUpdStatusFile()); err == nil {
		_ = json.Unmarshal(b, &dbUpd.st)
	}
	if dbUpd.st.LastOK.After(time.Now().Add(time.Hour)) { // 时钟被调过: 当作没更新过
		dbUpd.st.LastOK = time.Time{}
	}
	if dbUpd.st.LastTry.After(time.Now().Add(time.Hour)) {
		dbUpd.st.LastTry = time.Time{}
	}
	dbUpd.newApp = dbReadNewApp()
	dbUpd.Unlock()
	time.Sleep(90*time.Second + time.Duration(rand.Intn(180))*time.Second) // 启动后错峰
	for {
		dbUpdateTick()
		time.Sleep(dbTick)
	}
}

func dbUpdateTick() {
	busy := dbBusy()
	dbUpd.Lock()
	defer dbUpd.Unlock()
	now := time.Now()
	if busy {
		dbUpd.idleSince = time.Time{}
	} else if dbUpd.idleSince.IsZero() {
		dbUpd.idleSince = now
	}
	// 跑到一半进选人/对局: 结束子进程(下次空闲重来, 缓存让重来很快)
	if dbUpd.running && busy && dbUpd.cmd != nil && dbUpd.cmd.Process != nil && !dbUpd.killed {
		dbUpd.killed = true
		_ = dbUpd.cmd.Process.Kill()
		logf("dbupdate: 进入选人/对局, 暂停推荐库更新")
	}
	// 新库等空闲再切换: 持 reco 锁再确认一次空闲并换库, 选人/对局开始的那一刻不会插进来
	if dbUpd.pending != nil && !busy {
		old := curDB()
		reco.Lock()
		if dbBusyLocked() {
			reco.Unlock()
			return
		}
		setDB(dbUpd.pending)
		reco.Unlock()
		logf("dbupdate: 已切换到新推荐库(生成 %s, 海克斯胜率 %s, 出装 %s)", dbUpd.pending.Generated, dbUpd.pending.AugWRPatch, metaPatch(dbUpd.pending, "mayhem"))
		if dbUpd.manual || old == nil || old.Patch != dbUpd.pending.Patch || old.AugWRPatch != dbUpd.pending.AugWRPatch {
			guiNotify("推荐数据已更新", fmt.Sprintf("统计 %s · 海克斯胜率 %s · 出装 %s", dbUpd.pending.Patch, dbUpd.pending.AugWRPatch, metaPatch(dbUpd.pending, "mayhem")))
		}
		dbUpd.pending, dbUpd.manual = nil, false
		dbUpd.note = ""
	}
	if dbUpd.running || busy || now.Sub(dbUpd.idleSince) < 2*time.Minute && !dbUpd.manual {
		return
	}
	if !dbUpd.manual {
		if lcuAutoGet().NoAutoUpdate || now.Sub(dbUpd.st.LastOK) < dbFreshFor() {
			return
		}
		backoff := 30 * time.Minute << min(dbUpd.st.Fails, 5) // 失败越多隔得越久(最长 16 小时)
		if now.Sub(dbUpd.st.LastTry) < backoff {
			return
		}
	}
	dbStartChildLocked()
}

// dbStartChildLocked 启动生成子进程(调用方持 dbUpd 锁)
func dbStartChildLocked() {
	if dbUpd.stopped {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, "-gen-db")
	cmd.Dir = dataDir()
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true,
		CreationFlags: 0x08000000 /*CREATE_NO_WINDOW*/ | 0x00004000 /*BELOW_NORMAL_PRIORITY_CLASS*/}
	if err := cmd.Start(); err != nil {
		dbUpd.manual = false
		logf("dbupdate: 启动生成进程失败: %v", err)
		dbUpd.st.LastTry, dbUpd.st.LastErr = time.Now(), err.Error()
		dbUpd.st.Fails++
		dbUpdSave()
		return
	}
	dbUpd.cmd, dbUpd.running, dbUpd.killed = cmd, true, false
	dbUpd.st.LastTry = time.Now()
	dbUpd.note = "正在更新推荐数据…"
	dbUpdSave()
	logf("dbupdate: 开始更新推荐库(子进程 %d)", cmd.Process.Pid)
	go dbWaitChild(cmd)
}

func dbWaitChild(cmd *exec.Cmd) {
	_ = cmd.Wait()
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	var err error
	if code != genOK && code != genLatest {
		err = fmt.Errorf("退出码 %d", code)
	}
	// 成功或「已是最新」都看一眼磁盘上的库: 比内存里的新就等空闲切换
	// (上次写好库后被对局打断没切换、或另一个程序副本更新了同一目录, 都会出现磁盘比内存新)
	var cand *recoDB
	if err == nil {
		path := filepath.Join(dataDir(), "reco_db.json")
		x := loadDBFile(path)
		switch {
		case x != nil && x.GenVer == dbgen.GenVersion:
			if cur := curDB(); cur == nil || x.Generated > cur.Generated {
				finishDB(x, path)
				cand = x
			}
		case code == genOK:
			err = fmt.Errorf("更新成功但读回失败")
		}
	}
	newApp := dbReadNewApp()
	dbUpd.Lock()
	defer dbUpd.Unlock()
	dbUpd.running, dbUpd.cmd = false, nil
	dbUpd.newApp = newApp
	switch {
	case dbUpd.killed:
		dbUpd.st.LastTry = time.Time{} // 被对局打断不算失败, 空闲后重来
		dbUpd.note = "进对局了, 推荐数据更新已暂停"
		dbUpd.manual = false
	case code == genBusy:
		dbUpd.note = "另一个更新正在进行"
		dbUpd.manual = false
	case err != nil:
		dbUpd.st.Fails++
		dbUpd.st.LastErr = lastLogLine(dbGenLogFile())
		dbUpd.note = "推荐数据更新失败(已保留现有数据)"
		logf("dbupdate: 更新失败(第 %d 次): %v / %s", dbUpd.st.Fails, err, dbUpd.st.LastErr)
		if (dbUpd.st.Fails == 3 || dbUpd.manual) && !dbBusy() {
			guiNotify("推荐数据更新失败", "已保留现有数据。原因: "+dbUpd.st.LastErr)
		}
		dbUpd.manual = false
	case cand != nil:
		dbUpd.st.LastOK, dbUpd.st.Fails, dbUpd.st.LastErr = time.Now(), 0, ""
		dbUpd.pending = cand
		dbUpd.note = "新推荐数据已就绪, 空闲时切换"
		logf("dbupdate: 新推荐库就绪(生成 %s), 等空闲切换", cand.Generated)
	default: // 已是最新
		dbUpd.st.LastOK, dbUpd.st.Fails, dbUpd.st.LastErr = time.Now(), 0, ""
		dbUpd.note = ""
		logf("dbupdate: 推荐数据已是最新")
		if dbUpd.manual {
			dbUpd.manual = false
			guiNotify("推荐数据", "已是最新")
		}
	}
	dbUpdSave()
}

// dbReadNewApp 子进程记下的服务器发布信息里, 有没有比本程序新的版本
func dbReadNewApp() string {
	b, err := os.ReadFile(remoteInfoFile(dataDir()))
	if err != nil {
		return ""
	}
	var ri remoteInfo
	if json.Unmarshal(b, &ri) != nil {
		return ""
	}
	return newerApp(ri.AppLatest)
}

// dbUpdateStop 程序退出: 结束正在跑的生成子进程(它只在最后一步提交文件, 中途结束不会留下半份库)
func dbUpdateStop() {
	dbUpd.Lock()
	defer dbUpd.Unlock()
	dbUpd.stopped = true
	if dbUpd.running && dbUpd.cmd != nil && dbUpd.cmd.Process != nil {
		dbUpd.killed = true
		_ = dbUpd.cmd.Process.Kill()
	}
}

// dbUpdateNow 托盘「立即更新推荐数据」
func dbUpdateNow() {
	if dbBusy() {
		guiNotify("推荐数据", "选人/对局中不更新, 结束后再试")
		return
	}
	dbUpd.Lock()
	defer dbUpd.Unlock()
	if dbUpd.running {
		guiNotify("推荐数据", "正在更新中")
		return
	}
	dbUpd.manual = true
	dbStartChildLocked()
	guiNotify("推荐数据", "正在检查更新")
}

// dbUpdateStatusLine 托盘菜单里的一行状态
func dbUpdateStatusLine() string {
	db := curDB()
	dbUpd.Lock()
	note, newApp := dbUpd.note, dbUpd.newApp
	dbUpd.Unlock()
	if note != "" {
		return note
	}
	if db == nil {
		return "推荐数据未加载"
	}
	src := "内置"
	if db.from != "内置" {
		src = "已更新"
	}
	gen := db.Generated
	if len(gen) >= 16 {
		gen = strings.Replace(gen[5:16], "T", " ", 1)
	}
	app := "HexKit " + appVersion
	if newApp != "" {
		app += "(有新版 " + newApp + ")"
	}
	return fmt.Sprintf("%s · 推荐数据 %s(%s) · 海克斯胜率 %s", app, gen, src, db.AugWRPatch)
}

func metaPatch(db *recoDB, k string) string {
	if m := db.Meta[k]; m != nil && m.Patch != "" {
		return m.Patch
	}
	return "?"
}

func lastLogLine(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "子进程异常退出"
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			if r := []rune(l); len(r) > 120 {
				l = string(r[:120])
			}
			return l
		}
	}
	return "子进程异常退出"
}
