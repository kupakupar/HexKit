// headliner.go — 海克斯大乱斗 4.0(26.21 起): 每局一支「乐队」(Headliner)上台, 改一条规则
//
// 8 支乐队(标题/说明取自 PBE 16.21 的中文字符串表, kiwi.bin 的 GoH 配置; 16.22 加第 9 支「超级粉丝」):
//
//	命令行      每轮三选一的第一次刷新会把刷出来的卡升一档稀有度  → 刷新期望值按高一档的卡池算
//	K/DA        集齐 4 张小卡多得一个海克斯                          → 第几屏允许多一屏
//	心之钢      部分海克斯带贴纸, 选带贴纸的有额外加成               → 只提示(贴纸长什么样要等上线后看截图)
//	咖啡甜心    血包多回 20% 已损生命 + 加速                          → 只提示
//	真实伤害    多杀/终结/推塔让小兵掉锻造器                          → 只提示
//	五杀乐队    强化你的一个基础技能(单独一次选择, 不是三选一卡池)    → 生成器不收这几张卡, 不会被当成一屏
//	太空律动    进舞池等迪斯科球落下, 每人 1000 金                     → 只提示
//	小蜜蜂乐队  拿蜂蜜(金币 + 回血), 躲蜜蜂                          → 只提示
//
// 识别: 出生时屏幕上方正中有一块公告(游戏 UI 配置 kiwigohceremony: 框 431..1151 × 90..413, 源 1600×1200, 锚点上中),
// 写着乐队名和规则。开局 150 秒内每 1.5 秒对这块做一次 OCR, 认出乐队名或规则里的关键词就记下(本局不变)。
// 开局 3~40 秒存一张截图(captures/*_headliner.jpg), 上线后对照调。认不出就当没有乐队规则(和以前一样)。
package main

import (
	"image"
	"strings"
	"sync"
	"time"
)

type headlinerBand struct {
	ID    string
	Title string     // 游戏里的乐队名
	Short string     // 一句话规则(面板/横幅里显示)
	Keys  [][]string // 任一组里的词全部出现就算(乐队名太普通的要和规则里的词一起出现)
}

var headlinerBands = []headlinerBand{
	{"CommandLine", "命令行", "每轮三选一的第一次刷新会升一档稀有度", [][]string{{"命令行"}, {"被黑入的刷新"}, {"提升被刷新"}}},
	{"KDA", "K/DA", "集齐 4 张小卡多得一个海克斯", [][]string{{"K/DA"}, {"4张卡片"}, {"明星卡"}}},
	{"Heartsteel", "心之钢", "部分海克斯带贴纸, 选带贴纸的有额外加成", [][]string{{"心之钢", "贴纸"}, {"心之钢", "乐队"}, {"这支乐队给增强"}}},
	{"CafeCuties", "咖啡甜心", "血包多回 20% 已损生命并加速", [][]string{{"咖啡甜心"}, {"治疗圣物", "获得强化"}}},
	{"TrueDamage", "真实伤害", "多杀/终结/推塔让小兵掉锻造器", [][]string{{"锻造器", "观众"}, {"锻造器", "真实伤害"}, {"炒热观众"}}},
	{"Pentakill", "五杀乐队", "强化你的一个基础技能", [][]string{{"五杀乐队"}, {"强化你的技能"}}},
	{"Disco", "太空律动", "进舞池等迪斯科球落下, 每人 1000 金", [][]string{{"太空律动"}, {"舞池", "迪斯科"}}},
	{"Bees", "小蜜蜂乐队", "拿蜂蜜(金币 + 回血), 躲蜜蜂", [][]string{{"小蜜蜂乐队"}, {"蜂蜜", "蜜蜂", "躲开"}}},
	// 16.22 起(测试服文字): 标题「超级粉丝」, 「21级给额外强化符文！」/「所有玩家的等级上限提升至21并获得额外经验值」
	{"Worlds", "超级粉丝", "等级上限 21, 到 21 级多一个海克斯", [][]string{{"超级粉丝"}, {"21级", "强化符文"}, {"等级上限提升至21"}}},
}

var headliner struct {
	sync.Mutex
	game      int64
	band      string
	firstSeen time.Time // 第一次看到这局的时刻(局内接口还没起来时用来算开局窗口)
	lastOCR   time.Time
	shot      bool
	tries     int
	logged    bool
	busy      bool
}

// headlinerNow 本局的乐队 id(没认出 = "")
func headlinerNow() string {
	game := session.GameID()
	headliner.Lock()
	defer headliner.Unlock()
	if headliner.game != game {
		return ""
	}
	return headliner.band
}

// headlinerInfer 从局内强信号(如五杀技能卡、心之钢贴纸、计分板顶部)反向补认本局乐队。
// 严格按当前对局 gameID 隔离; 本局已有乐队时不覆盖。
func headlinerInfer(band, why string) bool {
	return headlinerInferForGame(session.GameID(), band, why)
}

func headlinerInferForGame(game int64, band, why string) bool {
	info := headlinerInfo(band)
	if game == 0 || info == nil {
		return false
	}
	if cur := session.GameID(); cur != game {
		return false
	}
	headliner.Lock()
	if headliner.game != game {
		headliner.game, headliner.band, headliner.firstSeen = game, "", time.Now()
		headliner.lastOCR, headliner.shot, headliner.tries, headliner.logged = time.Time{}, false, 0, false
	}
	if headliner.band != "" {
		headliner.Unlock()
		return false
	}
	headliner.band = band
	headliner.Unlock()
	logf("headliner: 通过 %s 补认本局乐队 %s(%s)", why, info.Title, info.Short)
	return true
}

func headlinerInfo(id string) *headlinerBand {
	for i := range headlinerBands {
		if headlinerBands[i].ID == id {
			return &headlinerBands[i]
		}
	}
	return nil
}

// matchHeadliner 从 OCR 文字(各行之间用空格隔开, 免得跨行拼出新词)认乐队; 同时像两支乐队时不认
func matchHeadliner(text string) string {
	hit := ""
	for _, b := range headlinerBands {
		for _, group := range b.Keys {
			all := true
			for _, k := range group {
				all = all && strings.Contains(text, k)
			}
			if all {
				if hit != "" && hit != b.ID {
					return ""
				}
				hit = b.ID
				break
			}
		}
	}
	return hit
}

// headlinerObserve 自动扫描每一帧顺便看(三选一开着也看: 出生时第一屏三选一和公告同时出现): 开局 150 秒内认乐队
func headlinerObserve(img *image.RGBA) {
	game, mode, inGame := session.HeadlinerContext()
	if img == nil || mode != "KIWI" || !inGame || game == 0 {
		return
	}
	t := relicGameTime()
	headliner.Lock()
	if headliner.game != game {
		headliner.game, headliner.band, headliner.firstSeen = game, "", time.Now()
		headliner.lastOCR, headliner.shot, headliner.tries, headliner.logged = time.Time{}, false, 0, false
	}
	if t < 0 { // 局内接口还没起来(读条刚结束): 按第一次看到这局算
		t = time.Since(headliner.firstSeen).Seconds()
	}
	if t > 150 || headliner.band != "" || headliner.busy || time.Since(headliner.lastOCR) < 1500*time.Millisecond {
		headliner.Unlock()
		return
	}
	headliner.busy, headliner.lastOCR = true, time.Now()
	headliner.tries++
	shot := !headliner.shot && t >= 3 && t <= 40
	if shot {
		headliner.shot = true
	}
	headliner.Unlock()
	if shot {
		queueCapture(img, "headliner")
	}
	go func() {
		W, H := img.Rect.Dx(), img.Rect.Dy()
		x0, y0 := sbPtTop(W, H, 431, 90)
		x1, y1 := sbPtTop(W, H, 1151, 413)
		rc := image.Rect(int(x0), int(y0), int(x1), int(y1)).Add(img.Rect.Min).Intersect(img.Rect)
		band, text := "", ""
		if rc.Dx() > 50 && rc.Dy() > 20 {
			if words, err := ocrImage(cropScale(img, rc, 1)); err == nil {
				var sb strings.Builder
				line := -1
				for _, w := range words {
					if w.L != line && line >= 0 {
						sb.WriteString(" ")
					}
					line = w.L
					sb.WriteString(w.T)
				}
				text = sb.String()
				band = matchHeadliner(text)
			}
		}
		headliner.Lock()
		defer headliner.Unlock()
		headliner.busy = false
		if headliner.game != game {
			return
		}
		if band != "" && headliner.band == "" {
			headliner.band = band
			b := headlinerInfo(band)
			logf("headliner: 本局乐队 %s(%s), 开局约 %.0f 秒认出; OCR「%s」", b.Title, b.Short, t, trimRunes(text, 40))
			if !headliner.shot {
				headliner.shot = true
				queueCapture(img, "headliner")
			}
		} else if !headliner.logged && t > 60 {
			headliner.logged = true
			logf("headliner: 开局 60 秒还没认出乐队(OCR %d 次; 最后一次「%s」), 本局按没有乐队规则算", headliner.tries, trimRunes(text, 40))
		}
	}()
}

// sbPtTop 源坐标(1600×1200, 锚点上中) → 截图像素
func sbPtTop(W, H int, x, y float64) (float64, float64) {
	s := sbScale(W, H)
	return float64(W)/2 + (x-sbSrcW/2)*s, y * s
}

func trimRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
