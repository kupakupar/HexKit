package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestSkillRank(t *testing.T) {
	for _, c := range []struct {
		order []int
		want  []int
	}{
		{[]int{1, 3, 2, 1, 1, 4, 1, 1, 3, 3, 4, 3, 3, 2, 2, 4, 2, 2}, []int{0, 2, 1}},    // Q 先满, 再 E
		{[]int{3, 1, 2, 3, 3, 4, 3, 3, 1, 1, 4, 1, 1, 2, 2, 4, 2, 2}, []int{2, 0, 1}},    // E 先满
		{[]int{2, 1, 3, 2, 2, 4, 2}, []int{1, 0, 2}},                                     // 不到 18 级: 点数多的在前, 同点数先点的在前
		{[]int{4, 2, 3, 4, 4, 2, 4, 4, 2, 2, 2, 3, 3, 3, 3, 1, 1, 1}, []int{3, 1, 2, 0}}, // 乌迪尔: R 点满 5 次, 也算基础技能
	} {
		if got := skillRank(c.order); fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("skillRank(%v) = %v, 要 %v", c.order, got, c.want)
		}
	}
	if got := skillPriority([]int{1, 3, 2, 1, 1, 4, 1, 1, 3, 3, 4, 3, 3, 2, 2, 4, 2, 2}); got != "Q > E > W" {
		t.Errorf("skillPriority = %q", got)
	}
}

// 五杀乐队: 第一次选主升的基础技能, 17 级以后提示第二次(大招/第二主升); 有局内技能名就带上
func TestPentakillAdvice(t *testing.T) {
	v := &dbVariant{}
	v.Skills = &struct {
		Order []int   `json:"order"`
		Games int     `json:"games"`
		WR    float64 `json:"wr"`
	}{Order: []int{1, 3, 2, 1, 1, 4, 1, 1, 3, 3, 4, 3, 3, 2, 2, 4, 2, 2}}
	abil := [4]string{"光之束缚", "曲光屏障", "透光奇点", "终极闪光"}
	a := bandAdvice("Pentakill", v, 3, abil)
	if !strings.Contains(a, "选主升的 Q「光之束缚」") {
		t.Errorf("前期应推荐主升 Q: %s", a)
	}
	a = bandAdvice("Pentakill", v, 18, abil)
	if !strings.Contains(a, "R「终极闪光」") || !strings.Contains(a, "E「透光奇点」") {
		t.Errorf("18 级应提示大招或第二主升 E: %s", a)
	}
	if a := bandAdvice("Pentakill", v, 3, [4]string{}); !strings.Contains(a, "选主升的 Q(") {
		t.Errorf("没有技能名时只写按键: %s", a)
	}
	if a := bandAdvice("Pentakill", nil, 3, abil); !strings.Contains(a, "主升") {
		t.Errorf("没有加点数据时给通用说法: %s", a)
	}
	if bandAdvice("Disco", v, 3, abil) != "" || bandThinkNote("Pentakill") != "" || bandThinkNote("Heartsteel") == "" {
		t.Error("只有能改变决定的乐队才给建议")
	}
	// 乌迪尔(没有大招): 18 级第二次不提大招, 选第二主升
	v.Skills.Order = []int{4, 2, 3, 4, 4, 2, 4, 4, 2, 2, 2, 3, 3, 3, 3, 1, 1, 1}
	if a := bandAdvice("Pentakill", v, 3, abil); !strings.Contains(a, "R「终极闪光」") {
		t.Errorf("乌迪尔主升 R 也能选: %s", a)
	}
	if a := bandAdvice("Pentakill", v, 18, abil); strings.Contains(a, "大招") || !strings.Contains(a, "W「曲光屏障」") {
		t.Errorf("乌迪尔 18 级应选第二主升 W: %s", a)
	}
}

func TestDBStaleNote(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	defer gamePatch.Store("")
	dp := minorPatch(db.DDragon)
	gamePatch.Store(dp)
	if dbStaleNote(true) != "" {
		t.Error("同版本不提醒")
	}
	var maj, mnr int
	if _, err := fmt.Sscanf(dp, "%d.%d", &maj, &mnr); err != nil {
		t.Fatal(err)
	}
	next := itoa(maj) + "." + itoa(mnr+1)
	noteGameVersion(`"` + next + `.729.1234"`)
	if n := dbStaleNote(true); !strings.Contains(n, dp) || !strings.Contains(n, next) {
		t.Errorf("推荐库落后一个版本应提醒: %q", n)
	}
	if dbFreshFor().Hours() != 1 && !dbLocalGen() {
		t.Errorf("落后时应每小时查一次更新: %v", dbFreshFor())
	}
}
