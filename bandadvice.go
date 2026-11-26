// bandadvice.go — 乐队(海克斯大乱斗 4.0)落到具体决定上的建议, 显示在左侧出装的乐队那行下面
//
// 只写能改变一个决定的乐队; 太空律动/小蜜蜂/真实伤害只是地图事件, 规则那一行就够了。
//
//	五杀乐队  强化哪个技能: 技能获得 20 急速、10% 额外伤害、10% 治疗和护盾(游戏文字)。
//	          默认推主升的那个(加点顺序里最先点满的: 多数英雄是伤害/控制最依赖的技能), 只是默认 ——
//	          有的英雄主升是为了被动属性(蛮王 Q), 文字里说明「按加点顺序」, 你更依赖哪个就选哪个。
//	          18 级第二次可以选大招: 不按「冷却长」一刀切, 大招是团战核心就选大招, 否则第二主升。
//	          乌迪尔没有大招(R 也能点 5 次): R 和 Q/W/E 一样排。技能卡名(游戏文字): 重型 = Q、力量 = W、鞭挞 = E、厄运 = R。
//	心之钢    卡上的贴纸是额外加成(游戏文字, 数值见 heartsteel.go)。卡面上那行「成员名：加成」能认出来,
//	          认出的贴纸按先验点数加进估值(推荐/也可以/刷新都用); 这里再提醒一句没认出时怎么挑。
//	咖啡甜心  血包多回 20% 已损生命并加速 → 残血优先拿血包。
//	命令行    刷新建议已经按「每屏第一次刷新升一档稀有度」算(gui_ingame.go commandLineUp)。
package main

func bandAdvice(id string, v *dbVariant, level int, abil [4]string) string {
	switch id {
	case "Pentakill":
		return pentakillAdvice(v, level, abil)
	case "Heartsteel":
		return "卡上的贴纸会自动认出来、按你的英雄算进推荐; 没认出的贴纸, 和推荐差不多时带贴纸的优先"
	case "CafeCuties":
		return "血包更值钱: 残血优先去拿血包"
	case "CommandLine":
		return "刷新建议已按「第一次刷新升一档」算"
	}
	return ""
}

// bandThinkNote 三选一右侧「三张对比」面板底部的乐队提醒(选卡那一刻要看的)
func bandThinkNote(id string) string {
	if id == "Heartsteel" {
		return "心之钢贴纸(认出的已算进推荐): 伊泽瑞尔 每级+4攻击和法强 · 瑟提 每级+30生命 · 永恩 40%攻速+20急速 · 奎桑提 +1级 · 厄斐琉斯 2个属性锻造器 · 凯隐 5%全能吸血"
	}
	return ""
}

// pentakillAdvice 五杀乐队强化哪个技能(见文件头)
func pentakillAdvice(v *dbVariant, level int, abil [4]string) string {
	key := func(k int) string {
		s := []string{"Q", "W", "E", "R"}[k]
		if abil[k] != "" {
			s += "「" + abil[k] + "」"
		}
		return s
	}
	if v == nil || v.Skills == nil || len(v.Skills.Order) < 6 {
		return "强化技能: 默认选你主升的技能; 18 级第二次: 大招是团战核心就选大招"
	}
	r := skillRank(v.Skills.Order)
	noUlt := len(r) == 4 // 乌迪尔: 四个都是基础技能
	if level >= 17 {
		if noUlt {
			return "18 级第二次强化: 选第二主升的 " + key(r[1])
		}
		return "18 级第二次强化: 大招 " + key(3) + " 是团战核心(开团/控制/大范围)就选大招, 否则选第二主升的 " + key(r[1])
	}
	return "强化技能: 默认选主升的 " + key(r[0]) + "(按常见加点, 你更依赖哪个就选哪个)"
}
