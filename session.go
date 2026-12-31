// session.go — 运行时对局与选人会话状态唯一所有权（替代原分散在 21 个文件直接加锁读写的全局 reco）
//
// 锁顺序约定（严格单向，禁止逆向持锁）：
//   - dbUpd.mu -> session.mu（SwapDBIfIdle）
//   - session.variantSaveMu -> session.mu（SelectVariant / saveVariants；磁盘 IO 严格在 session.mu 之外执行）
//   - 所有读接口返回标量或深拷贝快照（sessionSnap），调用方不得直接持有或修改内部 slice/map。
package main

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"hexkit/internal/atomicfile"
)

type benchChamp struct {
	ID       int  `json:"id"`
	Priority bool `json:"priority,omitempty"`
}

type sessionState struct {
	phase     string // "" / Lobby / ChampSelect / InProgress / EndOfGame ...
	queueID   int
	gameMode  string // KIWI = 海克斯大乱斗
	myChamp   int
	ally      []int
	enemy     []int
	bench     []benchChamp
	benchOn   bool
	rerolls   int            // 剩余摇骰次数
	rerollOK  bool           // 当前模式可摇
	inGame    bool           // 在局内 = 客户端显示对局中 或 liveclientdata 可达
	liveOK    bool           // liveclientdata(2999) 可达
	lcuInGame bool           // LCU gameflow 处于 InProgress
	gameID    int64          // 当前对局 id(LCU)
	variant   map[int]string // 手动选的流派, key = variantKey(英雄, 是否海克斯大乱斗)
	lcuErr    string
	devHold   bool // -dev 注入的状态, 轮询不覆盖
	// 局内实时加权(live.go)
	liveBoost   map[string]float64
	liveReasons []recoReason
	liveDmg     bool        // 局内已按各人发育加权算了对面伤害类型(阵容分析里按英雄平均的那条不再用)
	myDeaths    int         // 本局自己的阵亡(出装风格用)
	liveThreat  *liveThreat // 局内威胁(live.go analyzeLive)
	avgDeaths   float64     // 本局全场平均阵亡
	// 自己的局内状态(liveclientdata): 装备、金币、等级 → 实时出装
	myItems   []int
	myItemsOK bool // 局内数据里认出了自己(否则 myItems 为空不代表没买装备)
	myGold    float64
	myLevel   int
	myAbil    [4]string // Q/W/E/R 的技能名(局内接口, 游戏语言)
	myDead    bool      // 自己阵亡中(局内接口 isDead)
	gameTime  float64
	mapNumber int // 局内接口给的地图编号(血包位置按 分辨率+地图 记)
	liveAt    time.Time
	augPicked []string // 本局已选的海克斯(按点击/计分板推断)
}

type matchSession struct {
	mu            sync.Mutex
	variantSaveMu sync.Mutex
	st            sessionState
}

var session matchSession

// sessionSnap 对局状态的只读深拷贝快照，供面板绘制、出装计算、推荐接口与覆盖层无锁消费。
type sessionSnap struct {
	Phase       string
	QueueID     int
	GameMode    string
	Mayhem      bool
	MyChamp     int
	Ally        []int
	Enemy       []int
	Bench       []benchChamp
	BenchOn     bool
	Rerolls     int
	RerollOK    bool
	InGame      bool
	LiveOK      bool
	LCUInGame   bool
	GameID      int64
	Variant     map[int]string
	LCUErr      string
	LiveBoost   map[string]float64
	LiveReasons []recoReason
	LiveDmg     bool
	MyDeaths    int
	LiveThreat  *liveThreat
	AvgDeaths   float64
	MyItems     []int
	MyItemsOK   bool
	MyGold      float64
	MyLevel     int
	MyAbil      [4]string
	MyDead      bool
	GameTime    float64
	MapNumber   int
	LiveAt      time.Time
	AugPicked   []string
}

func (sn sessionSnap) VariantOf(champID int, mayhem bool) string {
	return sn.Variant[variantKey(champID, mayhem)]
}

func (s *matchSession) mayhemLocked() bool {
	return s.st.gameMode == "KIWI" || isMayhemQueue(s.st.queueID)
}

func (s *matchSession) busyLocked() bool {
	switch s.st.phase {
	case "ReadyCheck", "ChampSelect", "GameStart", "InProgress", "Reconnect":
		return true
	}
	return s.st.inGame || s.st.liveOK
}

func cloneReasons(rs []recoReason) []recoReason {
	if rs == nil {
		return nil
	}
	out := make([]recoReason, len(rs))
	for i, r := range rs {
		r.Tags = slices.Clone(r.Tags)
		out[i] = r
	}
	return out
}

// Snapshot 返回当前会话完整深拷贝快照。
func (s *matchSession) Snapshot() sessionSnap {
	s.mu.Lock()
	defer s.mu.Unlock()
	var threat *liveThreat
	if s.st.liveThreat != nil {
		t := *s.st.liveThreat
		threat = &t
	}
	return sessionSnap{
		Phase:       s.st.phase,
		QueueID:     s.st.queueID,
		GameMode:    s.st.gameMode,
		Mayhem:      s.mayhemLocked(),
		MyChamp:     s.st.myChamp,
		Ally:        slices.Clone(s.st.ally),
		Enemy:       slices.Clone(s.st.enemy),
		Bench:       slices.Clone(s.st.bench),
		BenchOn:     s.st.benchOn,
		Rerolls:     s.st.rerolls,
		RerollOK:    s.st.rerollOK,
		InGame:      s.st.inGame,
		LiveOK:      s.st.liveOK,
		LCUInGame:   s.st.lcuInGame,
		GameID:      s.st.gameID,
		Variant:     maps.Clone(s.st.variant),
		LCUErr:      s.st.lcuErr,
		LiveBoost:   maps.Clone(s.st.liveBoost),
		LiveReasons: cloneReasons(s.st.liveReasons),
		LiveDmg:     s.st.liveDmg,
		MyDeaths:    s.st.myDeaths,
		LiveThreat:  threat,
		AvgDeaths:   s.st.avgDeaths,
		MyItems:     slices.Clone(s.st.myItems),
		MyItemsOK:   s.st.myItemsOK,
		MyGold:      s.st.myGold,
		MyLevel:     s.st.myLevel,
		MyAbil:      s.st.myAbil,
		MyDead:      s.st.myDead,
		GameTime:    s.st.gameTime,
		MapNumber:   s.st.mapNumber,
		LiveAt:      s.st.liveAt,
		AugPicked:   slices.Clone(s.st.augPicked),
	}
}

func (s *matchSession) InitVariants() {
	v := map[int]string{}
	_ = atomicfile.ReadJSON(recoVariantFile(), &v)
	if v == nil {
		v = map[int]string{}
	}
	s.mu.Lock()
	s.st.variant = v
	s.mu.Unlock()
}

func (s *matchSession) saveVariants() {
	s.variantSaveMu.Lock()
	defer s.variantSaveMu.Unlock()
	s.mu.Lock()
	cp := maps.Clone(s.st.variant)
	s.mu.Unlock()
	if cp == nil {
		cp = map[int]string{}
	}
	_ = atomicfile.WriteJSON(recoVariantFile(), cp, "")
}

// SelectVariant 记录指定英雄与模式下的手选流派并原子落盘（锁外写盘）。
func (s *matchSession) SelectVariant(champID int, mayhem bool, vid string) {
	s.mu.Lock()
	if s.st.variant == nil {
		s.st.variant = map[int]string{}
	}
	s.st.variant[variantKey(champID, mayhem)] = vid
	s.mu.Unlock()
	s.saveVariants()
}

// SelectCurrentModeVariant 使用当前会话模式保存手选流派。
func (s *matchSession) SelectCurrentModeVariant(champID int, vid string) {
	s.mu.Lock()
	if s.st.variant == nil {
		s.st.variant = map[int]string{}
	}
	s.st.variant[variantKey(champID, s.mayhemLocked())] = vid
	s.mu.Unlock()
	s.saveVariants()
}

func (s *matchSession) Variant(champID int, mayhem bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.variant[variantKey(champID, mayhem)]
}

func (s *matchSession) VariantAndMayhem(champID int, explicitVID string) (vid string, mayhem bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mayhem = s.mayhemLocked()
	if explicitVID != "" {
		return explicitVID, mayhem
	}
	return s.st.variant[variantKey(champID, mayhem)], mayhem
}

func (s *matchSession) GameID() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.gameID
}

func (s *matchSession) MyChamp() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.myChamp
}

func (s *matchSession) InGame() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.inGame
}

func (s *matchSession) AugPicked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.st.augPicked)
}

func (s *matchSession) BusyForUpdate() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busyLocked()
}

// SwapDBIfIdle 若会话当前处于空闲，在持 session.mu 期间执行 swapFn 并返回 true。
func (s *matchSession) SwapDBIfIdle(swapFn func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busyLocked() {
		return false
	}
	swapFn()
	return true
}

func (s *matchSession) IsBusyInStyle() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.inGame || s.st.phase == "ChampSelect" || s.st.phase == "InProgress"
}

func (s *matchSession) IsDevHold() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.devHold
}

func (s *matchSession) LivePollPrecheck() (devHold, lcuInGame, liveOK bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.devHold, s.st.lcuInGame, s.st.liveOK
}

func (s *matchSession) AugWatchContext() (inGame, mayhem, liveOK bool, myChamp int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mode := s.st.gameMode
	return s.st.inGame, isMayhemQueue(s.st.queueID) || mode == "KIWI" || mode == "" || mode == "ARAM", s.st.liveOK, s.st.myChamp
}

func (s *matchSession) AugHTTPState() (inGame bool, mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.inGame, s.st.gameMode
}

func (s *matchSession) HeadlinerContext() (gameID int64, gameMode string, inGame bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.gameID, s.st.gameMode, s.st.inGame
}

func (s *matchSession) RelicTime() (liveAt time.Time, gameTime float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.liveAt, s.st.gameTime
}

func (s *matchSession) RelicObserveContext() (gameID int64, gameMode string, mapNumber int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.gameID, s.st.gameMode, s.st.mapNumber
}

func (s *matchSession) RelicLabelsContext() (gameID int64, gameMode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.gameID, s.st.gameMode
}

func (s *matchSession) RoundContext() (gameID int64, gameTime float64, myLevel int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.gameID, s.st.gameTime, s.st.myLevel
}

func (s *matchSession) DeadStatus() (fresh, dead bool, gameID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fresh = s.st.liveOK && s.st.myItemsOK && time.Since(s.st.liveAt) < 6*time.Second
	return fresh, s.st.myDead, s.st.gameID
}

func (s *matchSession) AugContentInputs(champ int) (game int64, picked string, items []int, itemsOK bool, nAlly, nEnemy int, vid string, mayhem bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mayhem = s.mayhemLocked()
	return s.st.gameID, strings.Join(s.st.augPicked, ","), slices.Clone(s.st.myItems), s.st.myItemsOK, len(s.st.ally), len(s.st.enemy), s.st.variant[variantKey(champ, mayhem)], mayhem
}

func (s *matchSession) AugOfferContext(champID int) (resolvedChamp int, picked []string, ally, enemy []int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if champID == 0 {
		champID = s.st.myChamp
	}
	return champID, slices.Clone(s.st.augPicked), slices.Clone(s.st.ally), slices.Clone(s.st.enemy)
}

func (s *matchSession) PentaOverlayContext() (game int64, myChamp int, vid string, abil [4]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.gameID, s.st.myChamp, s.st.variant[variantKey(s.st.myChamp, true)], s.st.myAbil
}

func (s *matchSession) LiveBonusCopy() (map[string]float64, []recoReason) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.st.liveBoost), cloneReasons(s.st.liveReasons)
}

// LiveBonusAndDmgCopy 返回局内动态加权、理由与是否已按局内出装计算敌方伤害占比的深拷贝快照。
func (s *matchSession) LiveBonusAndDmgCopy() (map[string]float64, []recoReason, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.st.liveBoost), cloneReasons(s.st.liveReasons), s.st.liveDmg
}

// LiveThreatSnap 返回新鲜局内威胁快照的深拷贝；无数据或数据过期(>=6s)返回 nil。
func (s *matchSession) LiveThreatSnap() *liveThreat {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.liveThreat == nil || !s.st.liveOK || time.Since(s.st.liveAt) >= 6*time.Second {
		return nil
	}
	t := *s.st.liveThreat
	return &t
}

func (s *matchSession) BuildQueryState(champID int, explicitVID string, overrideAlly, overrideEnemy []int, hasAlly, hasEnemy bool) (vid string, ally, enemy []int, live, mayhem bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mayhem = s.mayhemLocked()
	vid = explicitVID
	if vid == "" {
		vid = s.st.variant[variantKey(champID, mayhem)]
	}
	ally, enemy = overrideAlly, overrideEnemy
	if !hasEnemy && s.st.myChamp == champID {
		enemy = slices.Clone(s.st.enemy)
	}
	if !hasAlly && s.st.myChamp == champID {
		ally = slices.Clone(s.st.ally)
	}
	live = s.st.myChamp == champID && s.st.inGame
	return vid, ally, enemy, live, mayhem
}

func (s *matchSession) GameAndChamp() (game int64, champ int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.gameID, s.st.myChamp
}

// AppendAugPicked 记录本局点击选中的海克斯，返回追加前的列表与是否新增。
func (s *matchSession) AppendAugPicked(id string) (prior []string, added bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.st.augPicked)
	prior = slices.Clone(s.st.augPicked)
	added = n == 0 || s.st.augPicked[n-1] != id
	if added {
		s.st.augPicked = append(s.st.augPicked, id)
	}
	return prior, added
}

// MergeTabPicked 用计分板确认的海克斯格合并点击推断记录（若对局已切换则放弃写入）。
func (s *matchSession) MergeTabPicked(game int64, picks [sbSlots]string, filled int) (merged []string, changed bool) {
	used := map[string]bool{}
	for k := 0; k < filled; k++ {
		if picks[k] != "" {
			used[picks[k]] = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.gameID != game { // 换局了: 不把上一局的卡写进新局
		return nil, false
	}
	old := slices.Clone(s.st.augPicked)
	for k := 0; k < filled; k++ {
		switch {
		case picks[k] != "":
			merged = append(merged, picks[k])
		case k < len(old) && !used[old[k]]:
			merged = append(merged, old[k])
			used[old[k]] = true
		}
	}
	if slices.Equal(old, merged) {
		return nil, false
	}
	s.st.augPicked = merged
	return slices.Clone(merged), true
}

func (s *matchSession) ApplyBenchSwap(champID int, bench []benchChamp) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.phase == "ChampSelect" && !s.st.devHold {
		s.st.myChamp, s.st.bench = champID, slices.Clone(bench)
		csSeq.Add(1) // 在途的轮询结果作废
	}
}

func (s *matchSession) SetLCUStatus(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.devHold {
		return
	}
	if err != nil {
		s.st.lcuErr = err.Error()
		s.st.lcuInGame = false
		s.st.inGame = s.st.liveOK
		// 客户端没连上但游戏在跑(比如只开了游戏/国服权限问题), 局内功能照常
		if !s.st.inGame {
			s.st.phase = ""
		}
	} else {
		s.st.lcuErr = ""
	}
	if s.st.phase != "InProgress" && !s.st.inGame {
		s.st.liveBoost, s.st.liveReasons, s.st.liveDmg, s.st.liveThreat = nil, nil, false, nil // 离开对局清掉局内加权
	}
}

func (s *matchSession) SetLCUQueue(queueID int, mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.st.devHold {
		s.st.queueID, s.st.gameMode = queueID, mode
	}
}

func (s *matchSession) SetLCUGameflow(inGame bool, phase string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if inGame {
		s.st.phase = "InProgress"
		s.st.lcuInGame = true
		s.st.inGame = true
	} else {
		s.st.phase = phase
		s.st.lcuInGame = false
		s.st.inGame = s.st.liveOK
	}
	s.st.bench, s.st.benchOn, s.st.rerolls, s.st.rerollOK = nil, false, 0, false
}

func (s *matchSession) ApplyLCUChampSelect(mine int, ally, enemy []int, bench []benchChamp, benchOn bool, rerolls int, rerollOK, fromEvent bool, pollSeq int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.st.devHold:
		return
	case fromEvent && (s.st.phase == "InProgress" || s.st.phase == "GameStart" || s.st.phase == "Reconnect"):
		return // 对局开始后迟到的选人事件不回写(判断和写入在同一把锁里)
	case !fromEvent && csSeq.Load() != pollSeq:
		return // 轮询期间已经有更新的事件推送
	}
	if fromEvent {
		csSeq.Add(1)
	}
	s.st.phase, s.st.myChamp = "ChampSelect", mine
	s.st.ally, s.st.enemy = slices.Clone(ally), slices.Clone(enemy)
	s.st.bench, s.st.benchOn = slices.Clone(bench), benchOn
	s.st.rerolls, s.st.rerollOK = rerolls, rerollOK
	s.st.inGame = false
}

func (s *matchSession) ApplyLCUGameTeams(gameID int64, queueID int, mode string, mine int, ally, enemy []int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.devHold {
		return
	}
	if s.st.gameID != gameID { // 新对局: 清掉上一局的海克斯和装备/金币
		s.st.augPicked = nil
		s.st.myItems, s.st.myItemsOK, s.st.myGold = nil, false, 0
	}
	s.st.gameID = gameID
	if queueID != 0 {
		s.st.queueID, s.st.gameMode = queueID, mode
	}
	if mine > 0 {
		s.st.myChamp = mine
	}
	if len(ally)+len(enemy) > 0 && (!s.st.liveOK || len(s.st.ally)+len(s.st.enemy) == 0) { // liveclientdata 可用且认出阵容时以它为准
		s.st.ally, s.st.enemy = slices.Clone(ally), slices.Clone(enemy)
	}
}

func (s *matchSession) ClearLive() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.devHold { // 睡眠期间可能刚注入了开发状态
		return
	}
	s.st.liveOK = false
	s.st.inGame = s.st.lcuInGame
	s.st.liveBoost, s.st.liveReasons, s.st.liveDmg, s.st.liveThreat = nil, nil, false, nil
}

type liveSessionUpdate struct {
	gameMode    string
	teamOK      bool
	mine        int
	ally        []int
	enemy       []int
	boost       map[string]float64
	reasons     []recoReason
	dmgDone     bool
	threat      *liveThreat
	myDeaths    int
	avgDeaths   float64
	hasAvgDeath bool
	myItems     []int
	myItemsOK   bool
	myDead      bool
	myGold      float64
	myLevel     int
	myAbil      [4]string
	gameTime    float64
	mapNumber   int
}

func (s *matchSession) ApplyLive(u liveSessionUpdate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.devHold {
		return
	}
	s.st.liveOK = true
	s.st.inGame = true
	s.st.phase = "InProgress"
	if s.st.gameMode == "" || s.st.queueID == 0 { // LCU 给的队列/模式更可靠, 只在没有时用局内的
		s.st.gameMode = u.gameMode
	}
	if u.teamOK && len(u.ally)+len(u.enemy) > 0 { // 认不出自己/英雄时不乱写阵容(保留 LCU 给的)
		if u.mine > 0 {
			s.st.myChamp = u.mine
		}
		s.st.ally, s.st.enemy = slices.Clone(u.ally), slices.Clone(u.enemy)
	}
	var threat *liveThreat
	if u.threat != nil {
		t := *u.threat
		threat = &t
	}
	s.st.liveBoost = maps.Clone(u.boost)
	s.st.liveReasons = cloneReasons(u.reasons)
	s.st.liveDmg = u.dmgDone
	s.st.liveThreat = threat
	s.st.myDeaths = u.myDeaths
	if u.hasAvgDeath {
		s.st.avgDeaths = u.avgDeaths
	}
	s.st.myItems, s.st.myItemsOK, s.st.myDead = slices.Clone(u.myItems), u.myItemsOK, u.myDead
	s.st.myGold, s.st.myLevel = u.myGold, u.myLevel
	s.st.myAbil = u.myAbil
	s.st.gameTime, s.st.liveAt, s.st.mapNumber = u.gameTime, time.Now(), u.mapNumber
}

type devSessionUpdate struct {
	devHold   bool
	phase     string
	gameMode  string
	myChamp   int
	ally      []int
	enemy     []int
	bench     []benchChamp
	rerolls   int
	myItems   []int
	myGold    float64
	liveOK    bool
	augPicked []string
}

func (s *matchSession) SetDevState(u devSessionUpdate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.st.devHold = u.devHold
	s.st.phase = u.phase
	s.st.gameMode = u.gameMode
	s.st.myChamp = u.myChamp
	s.st.ally = slices.Clone(u.ally)
	s.st.enemy = slices.Clone(u.enemy)
	s.st.bench = slices.Clone(u.bench)
	s.st.benchOn = len(s.st.bench) > 0
	s.st.rerolls = u.rerolls
	s.st.rerollOK = u.rerolls > 0
	s.st.inGame = u.phase == "InProgress"
	s.st.lcuErr = ""
	s.st.myItems = slices.Clone(u.myItems)
	s.st.myGold = u.myGold
	s.st.liveOK = u.liveOK
	s.st.myItemsOK = u.liveOK
	s.st.liveAt = time.Now().Add(time.Hour) // 开发注入的局内数据不过期
	s.st.augPicked = slices.Clone(u.augPicked)
	s.st.liveBoost, s.st.liveReasons, s.st.liveDmg, s.st.liveThreat = nil, nil, false, nil
}

// setForTest 仅用于测试初始化/清理会话字段（由 arch_test 限制只能在 *_test.go 中调用）。
func (s *matchSession) setForTest(fn func(*sessionState)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.st)
}
