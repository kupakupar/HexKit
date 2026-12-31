// heartsteel.go — 心之钢乐队(海克斯大乱斗 4.0)的贴纸
//
// 带贴纸的卡, 卡面描述下面多一行「成员名：加成」(游戏文字 kiwi_goh_heartsteelaugmentmodifier_*_name_append;
// 实战画面: 2026-10-31 B 站视频里「小小的额外帮助」那张写着「凯隐：5%全能吸血」, 卡顶还探出凯隐的立绘)。
// 识别: 认出卡名后, 对这张卡的描述区再做一次文字识别, 找成员名; 名字紧跟冒号读到一次就算, 否则同一成员读到两次才算
// (每屏每个卡位上的每张卡最多试 4 次, 确认了这一屏内就记住, 收起时清掉)。
// 估值: 贴纸是实打实的属性, 不受「吃不到收益」影响, 加在这张卡的估值上(augthink.go adjParts.sticker)。
// 贴纸跟着卡位走: 刷新后新卡也带着(实战画面: 鼓声暴起 低音轰鸣 刷成 急急小子, 都是瑟提贴纸),
// 所以刷新期望值里刷出来的卡也加上这个卡位的贴纸(auground.go rerollEVSlots)。
// 数值是先验(没有统计能校准), 按加成的量级排: 每级成长的两项最大, 一次性的小加成最小; 生命/攻速/吸血三种按英雄定位调(stickerValue)。
package main

import (
	"image"
	"strings"
	"sync"
	"time"
)

type stickerInfo struct {
	key, name, desc string
	value           float64 // 加在估值上的胜率点数
}

// heartsteelStickers 加成数值取自 16.22 测试服中文文字(正式服 16.21 的贴纸说明同一套)
var heartsteelStickers = []stickerInfo{
	{"ezreal", "伊泽瑞尔", "每级 +4 攻击力和 +4 法强", 0.012},
	{"sett", "瑟提", "每级 +30 生命值", 0.008},
	{"yone", "永恩", "+40% 攻速和 +20 技能急速", 0.008},
	{"ksante", "奎桑提", "立刻 +1 级, 等级上限 +1", 0.008},
	{"aphelios", "厄斐琉斯", "2 个属性锻造器", 0.006},
	{"kayn", "凯隐", "+5% 全能吸血", 0.003},
}

// stickerValue 这张贴纸对这个英雄在当前轮次值几个点(augThink 与刷新卡位 bonus 共用同一口径):
// 伊泽瑞尔双修英雄吃满、单系略低; 生命贴纸前排更值; 攻速贴纸射手更值; 全能吸血贴纸战士/刺客更值;
// 成长型贴纸(伊泽瑞尔/瑟提/奎桑提)随轮次(1→4 屏)小幅递减(仍是先验)
func stickerValue(st *stickerInfo, c *dbChamp) float64 {
	return stickerValueRound(st, c, currentAugRound())
}

func stickerValueRound(st *stickerInfo, c *dbChamp, round int) float64 {
	if st == nil {
		return 0
	}
	v := st.value
	if c != nil {
		switch st.key {
		case "ezreal":
			if c.Dmg == "mixed" {
				v = 0.014
			} else {
				v = 0.010
			}
		case "sett":
			if c.Class == "tank" || c.Class == "fighter" {
				v = 0.010
			} else {
				v = 0.006
			}
		case "yone":
			switch c.Class {
			case "marksman":
				v = 0.010
			case "fighter":
				v = 0.008
			default:
				v = 0.007
			}
		case "kayn":
			if c.Class == "fighter" || c.Class == "assassin" {
				v = 0.005
			}
		}
	}
	// 成长/等级型贴纸在早期轮次滚雪球空间更大, 末屏剩余成长空间变小
	if round >= 1 && round <= 4 && (st.key == "ezreal" || st.key == "sett" || st.key == "ksante") {
		switch round {
		case 1:
			v += 0.001
		case 4:
			v -= 0.002
		}
		if v < 0.002 {
			v = 0.002
		}
	}
	return v
}

func stickerOf(key string) *stickerInfo {
	for i := range heartsteelStickers {
		if heartsteelStickers[i].key == key {
			return &heartsteelStickers[i]
		}
	}
	return nil
}

// 贴纸按「这一屏的卡位 + 卡」记: 贴纸跟着卡位走, 卡名偶尔认错(刷新动画中)时记下的也还是这个卡位真实的贴纸;
// 换一屏就清掉(同一张卡下一屏可能没贴纸或换了成员): 收起时(closeOffer)、画面上没有选卡界面时(stickerScreenGone)清,
// 另外 15 秒没再碰到的也作废(兜底; 一屏开着时每次扫描都会碰到它, 不会过期)
type stickerKey struct {
	slot int
	id   string
}

var stickerSeen struct {
	sync.Mutex
	game  int64
	epoch int                           // 每收起一屏 +1: 收起前开始的识别不再记账
	found map[stickerKey]string         // 已确认的成员 key("" = 试够次数都没有)
	tries map[stickerKey]int            // 读过几次(每屏每个卡位上的每张卡最多 4 次)
	votes map[stickerKey]map[string]int // 成员 key → 读到几次(没读到冒号时同一成员读到两次才算, 防一次误读一直加分)
	seen  map[stickerKey]time.Time      // 最近一次扫描碰到它的时刻
}

// stickerScreenGone 画面上没有选卡界面了(没有三张卡的金边、也没在标注): 贴纸记录清掉。
// 只认出一张、没显示标注就被选走的那屏不走 closeOffer, 靠这里(15 秒过期是最后的兜底)
func stickerScreenGone() {
	stickerSeen.Lock()
	had := stickerSeen.found != nil
	stickerSeen.Unlock()
	if had {
		stickerOfferClosed()
	}
}

// stickerOfferClosed 这一屏三选一收起(closeOffer): 贴纸记录清掉
func stickerOfferClosed() {
	stickerSeen.Lock()
	stickerSeen.epoch++
	stickerSeen.found, stickerSeen.tries, stickerSeen.votes, stickerSeen.seen = nil, nil, nil, nil
	stickerSeen.Unlock()
}

// detectSticker 第 k 个卡位的这张卡(id)有没有心之钢贴纸。只在本局乐队是心之钢或还没认出乐队时读(省 OCR)
func detectSticker(img *image.RGBA, k int, id string) string {
	band := headlinerNow()
	if band != "" && band != "Heartsteel" {
		return ""
	}
	game := session.GameID()
	sk := stickerKey{k, id}
	stickerSeen.Lock()
	if stickerSeen.game != game || stickerSeen.found == nil {
		stickerSeen.game, stickerSeen.found, stickerSeen.tries = game, map[stickerKey]string{}, map[stickerKey]int{}
		stickerSeen.votes, stickerSeen.seen = map[stickerKey]map[string]int{}, map[stickerKey]time.Time{}
	}
	if at, ok := stickerSeen.seen[sk]; ok && time.Since(at) > 15*time.Second { // 上一屏留下的
		delete(stickerSeen.found, sk)
		delete(stickerSeen.tries, sk)
		delete(stickerSeen.votes, sk)
	}
	stickerSeen.seen[sk] = time.Now()
	if key, ok := stickerSeen.found[sk]; ok || stickerSeen.tries[sk] >= 4 {
		stickerSeen.Unlock()
		return key
	}
	stickerSeen.tries[sk]++
	epoch := stickerSeen.epoch
	stickerSeen.Unlock()
	b := img.Bounds()
	W, H := float64(b.Dx()), float64(b.Dy())
	cx := float64(b.Min.X) + W/2 + float64(k-1)*cardDX*H
	rc := image.Rect(int(cx-0.135*H), b.Min.Y+int(0.455*H), int(cx+0.135*H), b.Min.Y+int(0.64*H)).Intersect(b)
	if rc.Dx() < 40 || rc.Dy() < 20 {
		return ""
	}
	words, err := ocrImage(cropScale(img, rc, 1))
	if err != nil {
		return ""
	}
	var sb strings.Builder
	for _, w := range words {
		sb.WriteString(w.T)
	}
	return recordStickerText(game, epoch, k, id, sb.String())
}

// parseStickerText 从卡面描述 OCR 文本里识别心之钢贴纸成员; 名字紧跟冒号(「瑟提：每级…」)为强确认
func parseStickerText(raw string) (key string, strong bool) {
	text := normName(raw)
	for _, s := range heartsteelStickers {
		if strings.Contains(text, s.name) {
			return s.key, strings.Contains(raw, s.name+"：") || strings.Contains(raw, s.name+":")
		}
	}
	return "", false
}

// recordStickerText 计票确认心之钢贴纸, 确认后反向补认本局乐队为 Heartsteel(按 gameID 严格隔离)
func recordStickerText(game int64, epoch, k int, id, raw string) string {
	key, strong := parseStickerText(raw)
	sk := stickerKey{k, id}
	stickerSeen.Lock()
	confirmed := ""
	switch {
	case stickerSeen.epoch != epoch || stickerSeen.game != game || stickerSeen.found == nil: // 读的时候这一屏已收起
	case key != "":
		if stickerSeen.votes[sk] == nil {
			stickerSeen.votes[sk] = map[string]int{}
		}
		stickerSeen.votes[sk][key]++
		if stickerSeen.votes[sk][key] >= 2 || strong {
			confirmed = key
			stickerSeen.found[sk] = key
		}
	case stickerSeen.tries[sk] >= 4:
		stickerSeen.found[sk] = ""
	}
	stickerSeen.Unlock()
	if confirmed != "" {
		headlinerInferForGame(game, "Heartsteel", "心之钢贴纸")
		stName := confirmed
		if st := stickerOf(confirmed); st != nil {
			stName = st.name
		}
		logf("aug: 心之钢贴纸 卡%d %s → %s", k+1, augName(id), stName)
	}
	return confirmed
}
