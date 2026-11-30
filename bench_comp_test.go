package main

import (
	"testing"
)

func TestBenchCompFit(t *testing.T) {
	setDB(recoLoadDB())
	if curDB() == nil {
		t.Skip("没有推荐库")
	}
	defer func() {
		session.setForTest(func(s *sessionState) {
			s.phase, s.myChamp, s.ally, s.bench, s.benchOn = "", 0, nil, nil, false
		})
	}()
	// 1. 阵容缺前排(全脆皮) + 板凳有胜率不掉 0.5pp 的前排阿木木(32, 48.82%) vs 手上的金克丝(222, 48.07%)
	me := champByID(222)
	amumu := champByID(32)
	malph := champByID(54)
	syndra := champByID(134)
	cait := champByID(51)
	ori := champByID(61)
	if me == nil || amumu == nil || malph == nil || syndra == nil || cait == nil || ori == nil {
		t.Skip("缺少测试英雄")
	}

	// 队友不足 3 人: 不下阵容结论
	if tag, _ := benchCompGap(me, []int{99, 61}); tag != "" {
		t.Errorf("队友不足 3 人不应判缺口, 得到 %q", tag)
	}

	// 全脆皮无前排(金克丝 + 拉克丝 99 + 奥莉安娜 61 + 阿狸 103)
	allySquishy := []int{99, 61, 103}
	tag, txt := benchCompGap(me, allySquishy)
	if tag != "tank" || txt == "" {
		t.Fatalf("应判缺前排, 得到 tag=%q txt=%q", tag, txt)
	}
	if !benchCompFit(me, amumu, tag, allySquishy) {
		t.Errorf("阿木木(%v) 胜率不低于金克丝(%v)-0.5pp 且可补前排, 应推荐", amumu.CNWR, me.CNWR)
	}
	// 辛德拉(50.47%) 拿着时, 墨菲特(48.91%) 胜率低超过 0.5pp → 不乱推补位
	if benchCompFit(syndra, malph, tag, allySquishy) {
		t.Errorf("墨菲特(%.4f) 比辛德拉(%.4f) 低超过 0.5pp, 不应推", malph.CNWR, syndra.CNWR)
	}

	// 2. 已有前排阿木木(32), 其余全是纯法伤(奥莉安娜 61 + 拉克丝 99 + 萨勒芬妮 147) → 缺物理, 凯特琳(51) 可补物理
	allyAP := []int{32, 99, 147}
	tag, txt = benchCompGap(ori, allyAP)
	if tag != "ad" || txt == "" {
		t.Fatalf("全 AP + 前排应判缺物理, 得到 tag=%q txt=%q", tag, txt)
	}
	if !benchCompFit(ori, cait, tag, allyAP) {
		t.Errorf("凯特琳应可补物理短板")
	}

	// 2b. 自己是队里唯一前排(阿木木 32) + 3 个纯法伤队友(61/99/147): 绝不能为了补物理把唯一前排换掉(即使 ally 传入含自己)
	allyAllMage := []int{61, 99, 147}
	tagSolo, _ := benchCompGap(amumu, allyAllMage)
	if tagSolo != "ad" {
		t.Fatalf("唯一前排 + 3 法伤应判缺物理, 得到 %q", tagSolo)
	}
	if benchCompFit(amumu, cait, tagSolo, allyAllMage) {
		t.Errorf("阿木木是唯一前排, 不应推荐换成射手凯特琳导致队里没前排")
	}
	if benchCompFit(amumu, cait, tagSolo, []int{32, 61, 99, 147}) {
		t.Errorf("ally 包含自己(32)时也不应误留阿木木导致把唯一前排换掉")
	}

	// 3. 已有前排和物理输出(波比 78 + 凯特琳 51 + 金克丝 222 + 厄运小姐 21) → 缺法伤, 奥莉安娜(61) 可补法伤
	jinx := champByID(222)
	allyAD := []int{78, 51, 21}
	tag, txt = benchCompGap(jinx, allyAD)
	if tag != "ap" || txt == "" {
		t.Fatalf("全 AD + 前排应判缺法伤, 得到 tag=%q txt=%q", tag, txt)
	}
	if !benchCompFit(jinx, ori, tag, allyAD) {
		t.Errorf("奥莉安娜应可补法伤短板")
	}

	// 4. 验证选人状态 JSON 与面板绘制都不越界
	session.setForTest(func(s *sessionState) {
		s.phase, s.myChamp, s.gameMode, s.queueID = "ChampSelect", 222, "KIWI", 3270
		s.ally = []int{99, 61, 103}
		s.bench, s.benchOn = []benchChamp{{ID: 32}, {ID: 51}}, true
	})
	st := recoStateJSON()
	bench, _ := st["bench"].([]map[string]any)
	if len(bench) != 2 || bench[0]["compFit"] != "补前排" {
		t.Errorf("recoStateJSON 应标记 compFit=补前排: %+v", bench)
	}
	cv, _ := drawPanel(takePanelSnap(), 1.5, "", false, "")
	if cv == nil || cv.h <= 0 {
		t.Fatal("drawPanel 绘制失败")
	}
}
