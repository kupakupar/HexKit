// lcu.go — LCU 连接层: 进程扫描发现 lockfile + REST 客户端 + WSS 事件订阅
//
// 不依赖任何宿主 app: 直接扫描 LeagueClientUx.exe 进程拿安装目录读 lockfile;
// lockfile 读不到时(国服偶见)退回解析 LeagueClientUx 的命令行 --app-port / --remoting-auth-token。
// WSS 事件供自动化模块用(自动接受对局等), REST 供战绩/奖励/选人。
package main

import (
	"bufio"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// ---------- lockfile 发现(进程扫描) ----------

type processEntry32 struct {
	Size            uint32
	CntUsage        uint32
	ProcessID       uint32
	DefaultHeapID   uintptr
	ModuleID        uint32
	CntThreads      uint32
	ParentProcessID uint32
	PriClassBase    int32
	Flags           uint32
	ExeFile         [260]uint16
}

// findProcess 按进程名找 exe 全路径与 pid
func findProcess(names ...string) (string, uint32) {
	snap, _, _ := procCreateToolhelp32.Call(0x2 /*TH32CS_SNAPPROCESS*/, 0)
	if snap == ^uintptr(0) {
		return "", 0
	}
	defer procCloseHandle.Call(snap)
	var pe processEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for r, _, _ := procProcess32First.Call(snap, uintptr(unsafe.Pointer(&pe))); r != 0; r, _, _ = procProcess32Next.Call(snap, uintptr(unsafe.Pointer(&pe))) {
		exe := syscall.UTF16ToString(pe.ExeFile[:])
		want := false
		for _, n := range names {
			if strings.EqualFold(exe, n) {
				want = true
				break
			}
		}
		if !want {
			continue
		}
		h, _, _ := procOpenProcess.Call(0x1000 /*PROCESS_QUERY_LIMITED_INFORMATION*/, 0, uintptr(pe.ProcessID))
		if h == 0 {
			continue
		}
		var buf [1024]uint16
		n := uint32(len(buf))
		r2, _, _ := procQueryFullProcessImage.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
		procCloseHandle.Call(h)
		if r2 != 0 && n > 0 {
			return syscall.UTF16ToString(buf[:n]), pe.ProcessID
		}
	}
	return "", 0
}

func findProcessPath(names ...string) string {
	p, _ := findProcess(names...)
	return p
}

// processCommandLine 读进程命令行(ProcessCommandLineInformation=60, Win8.1+, 只需 QUERY_LIMITED 权限)
func processCommandLine(pid uint32) string {
	h, _, _ := procOpenProcess.Call(0x1000, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procCloseHandle.Call(h)
	buf := make([]byte, 64*1024)
	var need uint32
	st, _, _ := procNtQueryInfoProcess.Call(h, 60, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&need)))
	if st != 0 {
		return ""
	}
	type unicodeString struct {
		Length    uint16
		MaxLength uint16
		Buffer    *uint16
	}
	us := (*unicodeString)(unsafe.Pointer(&buf[0]))
	if us.Buffer == nil || us.Length == 0 {
		return ""
	}
	return syscall.UTF16ToString(unsafe.Slice(us.Buffer, int(us.Length/2)))
}

var (
	reAppPort = regexp.MustCompile(`--app-port=(\d+)`)
	reToken   = regexp.MustCompile(`--remoting-auth-token=([\w-]+)`)
)

// lcuLockfileDir 找 LoL 客户端目录(LeagueClientUx.exe 所在目录, lockfile 也在这)
func lcuLockfileDir() string {
	if p := findProcessPath("LeagueClientUx.exe"); p != "" {
		return filepath.Dir(p)
	}
	// 客户端刚启动时 Ux 可能还没起, 退而求其次找主进程
	if p := findProcessPath("LeagueClient.exe"); p != "" {
		return filepath.Dir(p)
	}
	return ""
}

// ---------- REST 客户端 ----------

var lcuHTTP = &http.Client{Timeout: 4 * time.Second,
	Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, MaxIdleConnsPerHost: 4}}

func lcuClient() (*http.Client, string, string, error) {
	path, pid := findProcess("LeagueClientUx.exe")
	dir := ""
	if path != "" {
		dir = filepath.Dir(path)
	} else {
		dir = lcuLockfileDir()
	}
	if dir == "" {
		return nil, "", "", fmt.Errorf("客户端未运行")
	}
	if lb, err := os.ReadFile(filepath.Join(dir, "lockfile")); err == nil {
		parts := strings.Split(strings.TrimSpace(string(lb)), ":")
		if len(parts) >= 4 && parts[2] != "" && parts[3] != "" {
			return lcuHTTP, parts[2], parts[3], nil
		}
	}
	// lockfile 不可用 → 命令行兜底
	if pid != 0 {
		cl := processCommandLine(pid)
		mp, mt := reAppPort.FindStringSubmatch(cl), reToken.FindStringSubmatch(cl)
		if mp != nil && mt != nil {
			return lcuHTTP, mp[1], mt[1], nil
		}
	}
	return nil, "", "", fmt.Errorf("lockfile 不可用(客户端还在启动?)")
}

func lcuRequest(cli *http.Client, method, port, token, path string, body []byte) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		rd = strings.NewReader(string(body))
	}
	req, err := http.NewRequest(method, "https://127.0.0.1:"+port+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("riot:"+token)))
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("%s %s -> %d: %.200s", method, path, resp.StatusCode, b)
	}
	return b, nil
}

func lcuGet(cli *http.Client, port, token, path string) ([]byte, error) {
	return lcuRequest(cli, http.MethodGet, port, token, path, nil)
}

func lcuPost(cli *http.Client, port, token, path string, body []byte) ([]byte, error) {
	return lcuRequest(cli, http.MethodPost, port, token, path, body)
}

// ---------- 选人/对局监听(驱动 reco 状态) ----------

func lcuWatchLoop() {
	for {
		err := lcuPollOnce()
		reco.Lock()
		if !reco.devHold {
			if err != nil {
				reco.lcuErr = err.Error()
				reco.lcuInGame = false
				reco.inGame = reco.liveOK
				// 客户端没连上但游戏在跑(比如只开了游戏/国服权限问题), 局内功能照常
				if !reco.inGame {
					reco.phase = ""
				}
			} else {
				reco.lcuErr = ""
			}
			if reco.phase != "InProgress" && !reco.inGame {
				reco.liveBoost, reco.liveReasons, reco.liveDmg, reco.liveThreat = nil, nil, false, nil // 离开对局清掉局内加权
			}
		}
		reco.Unlock()
		time.Sleep(2 * time.Second)
	}
}

type csSession struct {
	GameID            int64 `json:"gameId"`
	LocalPlayerCellID int   `json:"localPlayerCellId"`
	BenchEnabled      bool  `json:"benchEnabled"`
	BenchChampions    []struct {
		ChampionID int  `json:"championId"`
		IsPriority bool `json:"isPriority"`
	} `json:"benchChampions"`
	BenchChampionIDs []int `json:"benchChampionIds"` // 老客户端字段
	AllowRerolling   bool  `json:"allowRerolling"`
	RerollsRemaining int   `json:"rerollsRemaining"`
	MyTeam           []struct {
		CellID     int `json:"cellId"`
		ChampionID int `json:"championId"`
		PickIntent int `json:"championPickIntent"`
	} `json:"myTeam"`
	TheirTeam []struct {
		ChampionID int `json:"championId"`
	} `json:"theirTeam"`
	Actions [][]struct {
		ActorCellID int  `json:"actorCellId"`
		ChampionID  int  `json:"championId"`
		Completed   bool `json:"completed"`
	} `json:"actions"`
}

func (s *csSession) myChampion() int {
	for _, m := range s.MyTeam {
		if m.CellID == s.LocalPlayerCellID {
			return m.ChampionID
		}
	}
	return 0
}

var lastQueuePhase string

var lastVerTry time.Time // 上次取游戏版本的时间(只在 lcuWatchLoop 里用)

func lcuPollOnce() error {
	cli, port, token, err := lcuClient()
	if err != nil {
		return err
	}
	phB, err := lcuGet(cli, port, token, "/lol-gameflow/v1/gameflow-phase")
	if err != nil {
		return err
	}
	phase := strings.Trim(string(phB), `"`)
	// 游戏版本(推荐库落后时提醒, dbfresh.go): 阶段切换时取; 还不知道就 30 秒重试, 知道了也每 10 分钟再取(客户端更新后重开)
	gp, _ := gamePatch.Load().(string)
	if phase != lastQueuePhase || time.Since(lastVerTry) > 10*time.Minute || (gp == "" && time.Since(lastVerTry) > 30*time.Second) {
		lastVerTry = time.Now()
		if b, err := lcuGet(cli, port, token, "/lol-patch/v1/game-version"); err == nil {
			noteGameVersion(string(b))
		}
	}

	// 队列/模式: 进入选人或对局时取一次
	if phase != lastQueuePhase && (phase == "ChampSelect" || phase == "InProgress" || phase == "GameStart") {
		if b, err := lcuGet(cli, port, token, "/lol-gameflow/v1/session"); err == nil {
			var gs struct {
				GameData struct {
					Queue struct {
						ID       int    `json:"id"`
						GameMode string `json:"gameMode"`
					} `json:"queue"`
				} `json:"gameData"`
			}
			if json.Unmarshal(b, &gs) == nil {
				reco.Lock()
				if !reco.devHold {
					reco.queueID, reco.gameMode = gs.GameData.Queue.ID, gs.GameData.Queue.GameMode
				}
				reco.Unlock()
			}
		}
	}
	lastQueuePhase = phase

	reco.Lock()
	hold := reco.devHold
	reco.Unlock()
	if hold {
		return nil
	}

	switch phase {
	case "ChampSelect":
		seq := csSeq.Load() // 请求期间来了更新的事件推送, 这次轮询的结果就是旧的
		b, err := lcuGet(cli, port, token, "/lol-champ-select/v1/session")
		if err != nil {
			return err
		}
		var sess csSession
		if json.Unmarshal(b, &sess) != nil {
			return fmt.Errorf("session 解析失败")
		}
		applyChampSelect(&sess, false, seq)

	case "InProgress", "GameStart", "Reconnect":
		// 游戏内: 以客户端为准判定在局内; 阵容优先取 LCU gameflow session(国服也有), liveclientdata 只作补充
		reco.Lock()
		reco.phase = "InProgress"
		reco.lcuInGame = true
		reco.inGame = true
		reco.bench, reco.benchOn, reco.rerolls, reco.rerollOK = nil, false, 0, false
		reco.Unlock()
		lcuGameTeams(cli, port, token)

	default:
		reco.Lock()
		reco.phase = phase
		reco.lcuInGame = false
		reco.inGame = reco.liveOK
		reco.bench, reco.benchOn, reco.rerolls, reco.rerollOK = nil, false, 0, false
		reco.Unlock()
	}
	return nil
}

// csSeq 选人状态被事件推送(或板凳换英雄)更新的次数: 轮询结果按它判断是不是过时了
var csSeq atomic.Int64

// applyChampSelect 选人 session → 推荐状态。轮询每 2 秒一次; 事件推送来了立刻更新(换英雄后面板不用等轮询)。
// fromEvent: 事件推送(在 WSS 接收循环里按顺序处理); 否则是轮询, pollSeq 是发请求前的 csSeq
func applyChampSelect(sess *csSession, fromEvent bool, pollSeq int64) {
	pending := map[int]int{} // cellId -> 正在亮出的英雄
	for _, grp := range sess.Actions {
		for _, a := range grp {
			if !a.Completed && a.ChampionID > 0 {
				pending[a.ActorCellID] = a.ChampionID
			}
		}
	}
	var ally, enemy []int
	mine := 0
	for _, m := range sess.MyTeam {
		id := m.ChampionID
		if id == 0 {
			id = pending[m.CellID]
		}
		if id == 0 {
			id = m.PickIntent
		}
		if m.CellID == sess.LocalPlayerCellID {
			mine = id
		} else if id > 0 {
			ally = append(ally, id)
		}
	}
	for _, t := range sess.TheirTeam { // 大乱斗选人阶段对面不可见, 这里通常为空
		if t.ChampionID > 0 {
			enemy = append(enemy, t.ChampionID)
		}
	}
	var bench []benchChamp
	for _, bc := range sess.BenchChampions {
		if bc.ChampionID > 0 {
			bench = append(bench, benchChamp{ID: bc.ChampionID, Priority: bc.IsPriority})
		}
	}
	if len(bench) == 0 {
		for _, id := range sess.BenchChampionIDs {
			bench = append(bench, benchChamp{ID: id})
		}
	}
	reco.Lock()
	defer reco.Unlock()
	switch {
	case reco.devHold:
		return
	case fromEvent && (reco.phase == "InProgress" || reco.phase == "GameStart" || reco.phase == "Reconnect"):
		return // 对局开始后迟到的选人事件不回写(判断和写入在同一把锁里)
	case !fromEvent && csSeq.Load() != pollSeq:
		return // 轮询期间已经有更新的事件推送
	}
	if fromEvent {
		csSeq.Add(1)
	}
	{
		reco.phase, reco.myChamp, reco.ally, reco.enemy = "ChampSelect", mine, ally, enemy
		reco.bench, reco.benchOn = bench, sess.BenchEnabled
		reco.rerolls, reco.rerollOK = sess.RerollsRemaining, sess.AllowRerolling
		reco.inGame = false
	}
}

var (
	meCache     *lcuSummoner
	teamsLogged int64
	teamsAt     time.Time
)

// lcuGameTeams 对局中从 /lol-gameflow/v1/session 的 gameData.teamOne/teamTwo 取双方英雄(每 10 秒一次)
func lcuGameTeams(cli *http.Client, port, token string) {
	if time.Since(teamsAt) < 10*time.Second {
		return
	}
	teamsAt = time.Now()
	if meCache == nil {
		if s, err := getCurrentSummoner(cli, port, token); err == nil {
			meCache = s
		}
	}
	b, err := lcuGet(cli, port, token, "/lol-gameflow/v1/session")
	if err != nil {
		logf("lcu: 读对局阵容失败: %v", err)
		return
	}
	type member struct {
		ChampionID int    `json:"championId"`
		Puuid      string `json:"puuid"`
		SummonerID int64  `json:"summonerId"`
	}
	var gs struct {
		GameData struct {
			GameID  int64    `json:"gameId"`
			TeamOne []member `json:"teamOne"`
			TeamTwo []member `json:"teamTwo"`
			Sel     []member `json:"playerChampionSelections"`
			Queue   struct {
				ID       int    `json:"id"`
				GameMode string `json:"gameMode"`
			} `json:"queue"`
		} `json:"gameData"`
	}
	if err := json.Unmarshal(b, &gs); err != nil {
		logf("lcu: 对局阵容解析失败: %v", err)
		return
	}
	gd := gs.GameData
	isMe := func(m member) bool {
		return meCache != nil && ((m.Puuid != "" && m.Puuid == meCache.Puuid) || (m.SummonerID != 0 && m.SummonerID == meCache.SummonerID))
	}
	var mine int
	var ally, enemy []int
	pick := func(my, other []member) {
		for _, m := range my {
			if isMe(m) {
				mine = m.ChampionID
			} else if m.ChampionID > 0 {
				ally = append(ally, m.ChampionID)
			}
		}
		for _, m := range other {
			if m.ChampionID > 0 {
				enemy = append(enemy, m.ChampionID)
			}
		}
	}
	inOne, inTwo := false, false
	for _, m := range gd.TeamOne {
		inOne = inOne || isMe(m)
	}
	for _, m := range gd.TeamTwo {
		inTwo = inTwo || isMe(m)
	}
	switch {
	case inOne:
		pick(gd.TeamOne, gd.TeamTwo)
	case inTwo:
		pick(gd.TeamTwo, gd.TeamOne)
	}
	if mine == 0 {
		for _, m := range gd.Sel {
			if isMe(m) {
				mine = m.ChampionID
			}
		}
	}
	if teamsLogged != gd.GameID {
		teamsLogged = gd.GameID
		logf("lcu: 对局 %d 队列 %d(%s) 我=%s(%d) 我方=%v 敌方=%v teamOne=%d teamTwo=%d",
			gd.GameID, gd.Queue.ID, gd.Queue.GameMode, champDisplay(mine), mine, ally, enemy, len(gd.TeamOne), len(gd.TeamTwo))
	}
	reco.Lock()
	defer reco.Unlock()
	if reco.devHold {
		return
	}
	if reco.gameID != gd.GameID { // 新对局: 清掉上一局的海克斯和装备/金币
		reco.augPicked = nil
		reco.myItems, reco.myItemsOK, reco.myGold = nil, false, 0
	}
	reco.gameID = gd.GameID
	if gd.Queue.ID != 0 {
		reco.queueID, reco.gameMode = gd.Queue.ID, gd.Queue.GameMode
	}
	if mine > 0 {
		reco.myChamp = mine
	}
	if len(ally)+len(enemy) > 0 && (!reco.liveOK || len(reco.ally)+len(reco.enemy) == 0) { // liveclientdata 可用且认出阵容时以它为准
		reco.ally, reco.enemy = ally, enemy
	}
}

// ---------- LCU WSS 事件订阅(自动化模块用) ----------

// lcuEventHandler 收到 LCU 事件。uri 如 "/lol-matchmaking/v1/ready-check"
type lcuEventHandler func(uri string, data json.RawMessage)

var (
	lcuSubMu sync.Mutex
	lcuSubs  = map[string][]lcuEventHandler{}
	lcuWssOK atomic.Bool
)

func lcuSubscribe(uriPrefix string, h lcuEventHandler) {
	lcuSubMu.Lock()
	lcuSubs[uriPrefix] = append(lcuSubs[uriPrefix], h)
	lcuSubMu.Unlock()
}

// lcuWssLoop 保持 WSS 长连, 断线自动重连
func lcuWssLoop() {
	for {
		err := lcuWssOnce()
		lcuWssOK.Store(false)
		if err != nil {
			time.Sleep(4 * time.Second)
		}
	}
}

func lcuWssOnce() error {
	_, port, token, err := lcuClient()
	if err != nil {
		return err
	}
	ws, err := wssDial("127.0.0.1:"+port, "/", "riot", token)
	if err != nil {
		return err
	}
	defer ws.Close()
	// WSS 协议: [5, "OnJsonApiEvent_<路径, / 换成 _>"]。只订阅要用的(订阅全部时选人阶段每秒几十条, 大多用不上)
	for _, ev := range []string{"OnJsonApiEvent_lol-champ-select_v1_session", "OnJsonApiEvent_lol-matchmaking_v1_ready-check",
		"OnJsonApiEvent_lol-gameflow_v1_gameflow-phase"} {
		if err := ws.send(0x1, []byte(`[5,"`+ev+`"]`)); err != nil {
			return err
		}
	}
	lcuWssOK.Store(true)
	logf("lcu: WSS 事件流已连接")
	for {
		// 客户端空闲时也会有事件, 长时间没消息多半是连接卡死了 → 断开重连
		_ = ws.c.SetReadDeadline(time.Now().Add(15 * time.Minute)) // 只订阅了少数事件, 空闲时可能很久没消息
		msg, err := ws.readMsg()
		if err != nil {
			return err
		}
		var frame []json.RawMessage
		if json.Unmarshal(msg, &frame) != nil || len(frame) < 3 {
			continue
		}
		var ev struct {
			URI  string          `json:"uri"`
			Data json.RawMessage `json:"data"`
		}
		if json.Unmarshal(frame[2], &ev) != nil {
			continue
		}
		if strings.HasPrefix(ev.URI, "/lol-champ-select/v1/session") {
			var sess csSession
			if json.Unmarshal(ev.Data, &sess) == nil && len(sess.MyTeam) > 0 {
				applyChampSelect(&sess, true, 0)
			}
		}
		lcuSubMu.Lock()
		var hs []lcuEventHandler
		for prefix, list := range lcuSubs {
			if strings.HasPrefix(ev.URI, prefix) {
				hs = append(hs, list...)
			}
		}
		lcuSubMu.Unlock()
		for _, h := range hs {
			go h(ev.URI, ev.Data)
		}
	}
}

// ---------- 最小 WS/WSS 客户端(零依赖) ----------

type wsConn struct {
	c  net.Conn
	br *bufio.Reader
	id int64
}

// wssDial 拨 TLS websocket(LCU 用), user/pass 为空则不带 auth
func wssDial(host, path, user, pass string) (*wsConn, error) {
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", host,
		&tls.Config{InsecureSkipVerify: true})
	if err != nil {
		return nil, err
	}
	return wsHandshake(c, host, path, user, pass)
}

func wsDial(rawurl string) (*wsConn, error) {
	u := strings.TrimPrefix(rawurl, "ws://")
	host, path, _ := strings.Cut(u, "/")
	c, err := net.DialTimeout("tcp", host, 3*time.Second)
	if err != nil {
		return nil, err
	}
	return wsHandshake(c, host, "/"+path, "", "")
}

func wsHandshake(c net.Conn, host, path, user, pass string) (*wsConn, error) {
	_ = c.SetDeadline(time.Now().Add(5 * time.Second)) // 握手限时
	defer c.SetDeadline(time.Time{})
	key := make([]byte, 16)
	rand.Read(key)
	auth := ""
	if user != "" {
		auth = "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass)) + "\r\n"
	}
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n%sSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		path, host, auth, base64.StdEncoding.EncodeToString(key))
	br := bufio.NewReader(c)
	status, _ := br.ReadString('\n')
	if !strings.Contains(status, "101") {
		c.Close()
		return nil, fmt.Errorf("WS 握手失败: %s", strings.TrimSpace(status))
	}
	for { // 吃掉响应头
		line, err := br.ReadString('\n')
		if err != nil || line == "\r\n" {
			break
		}
	}
	return &wsConn{c: c, br: br}, nil
}

func (w *wsConn) Close() error { return w.c.Close() }

func (w *wsConn) send(op byte, payload []byte) error {
	var hdr []byte
	hdr = append(hdr, 0x80|op)
	l := len(payload)
	switch {
	case l < 126:
		hdr = append(hdr, 0x80|byte(l))
	case l < 65536:
		hdr = append(hdr, 0x80|126, byte(l>>8), byte(l))
	default:
		hdr = append(hdr, 0x80|127)
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(l))
		hdr = append(hdr, b[:]...)
	}
	var mask [4]byte
	rand.Read(mask[:])
	hdr = append(hdr, mask[:]...)
	_ = w.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := w.c.Write(hdr); err != nil {
		return err
	}
	masked := make([]byte, l)
	for i, b := range payload {
		masked[i] = b ^ mask[i%4]
	}
	_, err := w.c.Write(masked)
	return err
}

func (w *wsConn) readMsg() ([]byte, error) {
	var msg []byte
	for {
		b0, err := w.br.ReadByte()
		if err != nil {
			return nil, err
		}
		b1, err := w.br.ReadByte()
		if err != nil {
			return nil, err
		}
		fin, op := b0&0x80 != 0, b0&0x0f
		l := uint64(b1 & 0x7f)
		if l == 126 {
			var b [2]byte
			if _, err := io.ReadFull(w.br, b[:]); err != nil {
				return nil, err
			}
			l = uint64(binary.BigEndian.Uint16(b[:]))
		} else if l == 127 {
			var b [8]byte
			if _, err := io.ReadFull(w.br, b[:]); err != nil {
				return nil, err
			}
			l = uint64(binary.BigEndian.Uint64(b[:]))
		}
		if l > 16<<20 || uint64(len(msg))+l > 32<<20 { // 帧/消息长度上限, 防异常数据撑爆内存
			return nil, fmt.Errorf("WS 帧过大")
		}
		if b1&0x80 != 0 { // 服务端不应带 mask
			var m [4]byte
			io.ReadFull(w.br, m[:])
		}
		payload := make([]byte, l)
		if _, err := io.ReadFull(w.br, payload); err != nil {
			return nil, err
		}
		switch op {
		case 0x9: // ping → pong
			w.send(0xA, payload)
			continue
		case 0x8:
			return nil, fmt.Errorf("WS 关闭")
		case 0x1, 0x2, 0x0:
			msg = append(msg, payload...)
			if fin {
				return msg, nil
			}
		}
	}
}
