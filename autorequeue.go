// autorequeue.go — 对局结束自动回房间并开始下一局(托盘开关, 默认关)
//
// 借鉴 League Akari 的「自动返回房间 / 自动开始匹配」。只在都满足时才动:
//   - 刚结束的是匹配来的海克斯大乱斗, 开局前(找到对局那一刻)房间里只有你一个人(组排/自定义都不动);
//   - 本机三选一记录已经读完结算(最多等 15 秒), 结算界面至少停 8 秒(右下角先弹一条提示, 想看数据就点别处/关开关);
//   - 等待中开关一直开着、阶段一直是结算; 回到房间后再读一次房间: 只有你一人、你是房主、队列还是海克斯大乱斗;
//   - 最近 5 分钟有过键盘/鼠标操作(人不在电脑前时不连着开局 —— 和「自动接受」一起开会变成挂机连打)。
package main

import (
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

var requeueBusy atomic.Bool

// 找到对局时的房间情况(就绪确认那一刻记下)
var requeueLobby struct {
	sync.Mutex
	at     time.Time
	solo   bool
	queue  int
	custom bool
}

var (
	procGetLastInputInfo = user32.NewProc("GetLastInputInfo")
	procGetTickCount     = kernel32.NewProc("GetTickCount")
)

// idleFor 距离最后一次键盘/鼠标操作多久(整个桌面会话)
func idleFor() time.Duration {
	var li struct {
		cbSize uint32
		dwTime uint32
	}
	li.cbSize = uint32(unsafe.Sizeof(li))
	if r, _, _ := procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&li))); r == 0 {
		return 0
	}
	t, _, _ := procGetTickCount.Call()
	return time.Duration(uint32(t)-li.dwTime) * time.Millisecond
}

// requeueNoteLobby 就绪确认时记下房间人数/队列(之后结算时用)
func requeueNoteLobby() {
	cli, port, token, err := lcuClient()
	if err != nil {
		return
	}
	b, err := lcuGet(cli, port, token, "/lol-lobby/v2/lobby")
	if err != nil {
		return
	}
	var lobby lcuLobby
	if json.Unmarshal(b, &lobby) != nil {
		return
	}
	requeueLobby.Lock()
	requeueLobby.at = time.Now()
	requeueLobby.solo = len(lobby.Members) == 1
	requeueLobby.queue = lobby.GameConfig.QueueID
	requeueLobby.custom = lobby.GameConfig.IsCustom
	requeueLobby.Unlock()
}

type lcuLobby struct {
	Members []struct {
		IsLeader bool   `json:"isLeader"`
		Puuid    string `json:"puuid"`
	} `json:"members"`
	LocalMember struct {
		IsLeader bool `json:"isLeader"`
	} `json:"localMember"`
	GameConfig struct {
		QueueID  int  `json:"queueId"`
		IsCustom bool `json:"isCustom"`
	} `json:"gameConfig"`
}

// isRequeueAllowedQueue 判断队列是否允许自动续局(海克斯大乱斗走 AutoRequeue，普通极地大乱斗 450 走 AutoRequeueARAM)。
func isRequeueAllowedQueue(queue int, f lcuAutoFlags) bool {
	if f.AutoRequeue && isMayhemQueue(queue) {
		return true
	}
	if f.AutoRequeueARAM && queue == 450 {
		return true
	}
	return false
}

// requeueEligible 纯逻辑资格校验(便于单测覆盖单排、自定义、队列开关与防挂机保护)。
func requeueEligible(solo, custom bool, queue int, at, now time.Time, idle time.Duration, f lcuAutoFlags) (bool, string) {
	if !f.AutoRequeue && !f.AutoRequeueARAM {
		return false, "开关未开启"
	}
	if at.IsZero() || now.Sub(at) > 2*time.Hour || !solo || custom || !isRequeueAllowedQueue(queue, f) {
		return false, "不是已开启续局的单排匹配队列"
	}
	if idle > 5*time.Minute {
		return false, "5 分钟没有键盘鼠标操作"
	}
	return true, ""
}

func autoRequeue() {
	f := lcuAutoGet()
	if (!f.AutoRequeue && !f.AutoRequeueARAM) || !requeueBusy.CompareAndSwap(false, true) {
		return
	}
	defer requeueBusy.Store(false)
	game := session.GameID()
	requeueLobby.Lock()
	solo, queue, custom, at := requeueLobby.solo, requeueLobby.queue, requeueLobby.custom, requeueLobby.at
	requeueLobby.Unlock()
	if ok, why := requeueEligible(solo, custom, queue, at, time.Now(), idleFor(), f); !ok {
		logf("requeue: 不自动回房间(%s; 单排=%v 队列=%d 自定义=%v)", why, solo, queue, custom)
		return
	}
	cli, port, token, err := lcuClient()
	if err != nil {
		return
	}
	phase := func() string {
		b, err := lcuGet(cli, port, token, "/lol-gameflow/v1/gameflow-phase")
		if err != nil {
			return ""
		}
		var p string
		_ = json.Unmarshal(b, &p)
		return p
	}
	stillOK := func() bool {
		p := phase()
		return isRequeueAllowedQueue(queue, lcuAutoGet()) && (p == "EndOfGame" || p == "PreEndOfGame" || p == "WaitingForStats")
	}
	guiNotify("8 秒后自动回房间并开始下一局", "不想要就点别处离开结算界面, 或在托盘里关掉「对局结束自动回房间」")
	// 等结算记录写完(decisions.go), 最多 15 秒; 结算界面至少停 8 秒
	start := time.Now()
	for time.Since(start) < 15*time.Second {
		done := isDecisionResultDone(game)
		if done && time.Since(start) >= 8*time.Second {
			break
		}
		if !stillOK() {
			logf("requeue: 等待中离开了结算界面或关了开关, 不自动回房间")
			return
		}
		time.Sleep(time.Second)
	}
	if !stillOK() {
		return
	}
	if _, err := lcuPost(cli, port, token, "/lol-lobby/v2/play-again", nil); err != nil {
		logf("requeue: 回房间失败: %v", err)
		return
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) && phase() != "Lobby" {
		time.Sleep(500 * time.Millisecond)
	}
	if phase() != "Lobby" {
		logf("requeue: 15 秒内没回到房间, 不开始匹配")
		return
	}
	time.Sleep(1500 * time.Millisecond)
	// 开匹配前再读一次房间: 期间有人进房间/换了队列/关了开关就不动
	b, err := lcuGet(cli, port, token, "/lol-lobby/v2/lobby")
	if err != nil {
		return
	}
	var lobby lcuLobby
	if json.Unmarshal(b, &lobby) != nil {
		return
	}
	fNow := lcuAutoGet()
	switch {
	case !fNow.AutoRequeue && !fNow.AutoRequeueARAM:
		return
	case len(lobby.Members) != 1 || !lobby.LocalMember.IsLeader:
		logf("requeue: 已回房间; 房间里有 %d 人, 不替大家开匹配", len(lobby.Members))
		return
	case !isRequeueAllowedQueue(lobby.GameConfig.QueueID, fNow) || lobby.GameConfig.IsCustom:
		logf("requeue: 已回房间; 房间队列 %d 未开启自动续局或为自定义, 不开始匹配", lobby.GameConfig.QueueID)
		return
	case phase() != "Lobby":
		return
	}
	if _, err := lcuPost(cli, port, token, "/lol-lobby/v2/lobby/matchmaking/search", nil); err != nil {
		logf("requeue: 开始匹配失败: %v", err)
		return
	}
	logf("requeue: 已自动回房间并开始下一局匹配(队列 %d)", lobby.GameConfig.QueueID)
}
