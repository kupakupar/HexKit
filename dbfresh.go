// dbfresh.go — 推荐库比游戏旧时提醒(2026-10-24: 4.0 上线后服务器生成连续失败 3 天, 用户这边看不出来)
//
// 游戏版本取客户端 /lol-patch/v1/game-version(阶段切换时取; 没取到 30 秒后重试, 取到了也每 10 分钟再取一次), 只比主.次版本。
// 推荐库的 ddragon 版本落后游戏 = 服务器还没发新版本的库: 新卡认不出/没有数据, 删掉的卡还在刷新卡池里。
// 这时检查更新的间隔从 6 小时缩到 1 小时(只下 manifest, 很轻)。
package main

import (
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"

	"hexkit/internal/dbgen"
)

var gamePatch atomic.Value // string, 如 "16.21"; 没取到时是 nil

func minorPatch(v string) string {
	p := strings.Split(strings.Trim(strings.TrimSpace(v), `"`), ".")
	if len(p) >= 2 {
		return p[0] + "." + p[1]
	}
	return ""
}

func majorOf(p string) int {
	n, _ := strconv.Atoi(strings.SplitN(p, ".", 2)[0])
	return n
}

// noteGameVersion 记下客户端版本(lcu.go 在阶段切换时调用); 变了就写一行日志
func noteGameVersion(raw string) {
	p := minorPatch(raw)
	if p == "" {
		return
	}
	if old, _ := gamePatch.Load().(string); old != p {
		gamePatch.Store(p)
		db := curDB()
		dp := ""
		if db != nil {
			dp = minorPatch(db.DDragon)
		}
		logf("lcu: 游戏版本 %s, 推荐库版本 %s", p, dp)
	}
}

// isNextSeason 判断是否属于相邻新赛季主版本跃迁:
// 常规主版本 +1 (如 16.24 → 17.1、26.24 → 27.1), 以及拳头年份化编号跃迁 (如 16.24 → 26.x / 27.1)
func isNextSeason(oldMaj, newMaj int) bool {
	if oldMaj <= 0 || newMaj <= oldMaj {
		return false
	}
	if newMaj == oldMaj+1 {
		return true
	}
	if oldMaj >= 14 && oldMaj <= 19 && (newMaj == oldMaj+10 || newMaj == oldMaj+11) {
		return true
	}
	return false
}

// dbBehindGame 推荐库落后游戏几个版本(0 = 不落后或不知道)及两边的版本号
func dbBehindGame() (int, string, string) {
	gp, _ := gamePatch.Load().(string)
	db := curDB()
	if gp == "" || db == nil {
		return 0, "", gp
	}
	dp := minorPatch(db.DDragon)
	switch g := dbgen.PatchGap(dp, gp); {
	case g > 0 && g <= 6:
		return g, dp, gp
	case g == 99 && isNextSeason(majorOf(dp), majorOf(gp)): // 新赛季(16.2x → 17.x 或年份化 26.x / 27.x)
		return 1, dp, gp
	}
	return 0, dp, gp // 不落后; 差得离谱(主版本差好几个)多半是版本号格式不同, 不提醒
}

// carriedPatch 海克斯实战出装是沿用的旧版本统计时返回「 16.20 版本」(面板上标出来), 否则 ""
func carriedPatch(v *dbVariant) string {
	db := curDB()
	if v == nil || db == nil || v.Patch == "" || v.Patch == minorPatch(db.DDragon) {
		return ""
	}
	return " " + v.Patch + " 版本"
}

// dbStaleNote 面板上的一句提醒; 不落后返回 ""
func dbStaleNote(short bool) string {
	n, dp, gp := dbBehindGame()
	if n == 0 {
		return ""
	}
	if short {
		return fmt.Sprintf("推荐库还是 %s(游戏 %s), 新卡可能认不出", dp, gp)
	}
	return fmt.Sprintf("推荐库还是 %s 版本的(游戏已是 %s): 本版新卡可能认不出、没有数据。服务器发新库后会自动换(每小时查一次, 也可以托盘「立即更新推荐数据」)", dp, gp)
}
