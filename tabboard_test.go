package main

import (
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 实战截图(2560×1440, 按着 Tab): 自己那行第 1 个海克斯是终极九头蛇(第一屏: 终极九头蛇/珠光护手/软弹啪叽抓)
func tabTestDir(t *testing.T) string {
	t.Helper()
	d := os.Getenv("HEXKIT_TAB_TESTDIR")
	if d == "" {
		t.Skip("设 HEXKIT_TAB_TESTDIR 指向计分板截图目录才跑实战测试")
	}
	return d
}

func loadJPEGRGBA(t *testing.T, p string) *image.RGBA {
	f, err := os.Open(p)
	if err != nil {
		t.Skip(err)
	}
	defer f.Close()
	src, err := jpeg.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(src.Bounds())
	draw.Draw(img, img.Bounds(), src, image.Point{}, draw.Src)
	return img
}

func tabTestSetup(t *testing.T, seen [][]string) {
	dir := tabTestDir(t)
	f, err := os.Open(filepath.Join(dir, "Kled.png"))
	if err != nil {
		t.Skip(err)
	}
	icon, _ := png.Decode(f)
	f.Close()
	t.Setenv("HEXKIT_DATADIR", t.TempDir()) // 截图/OCR 临时文件不能写进用户的数据目录(captures 只留最近 15 张, 会挤掉真实截图)
	setDB(recoLoadDB())
	if len(augTmpls) == 0 {
		loadAugTemplates()
	}
	c := champByID(240)
	if c == nil {
		t.Skip("库里没有克烈")
	}
	imgCache.Lock()
	imgCache.raw[champSrc(c)] = icon
	imgCache.Unlock()
	session.setForTest(func(st *sessionState) {
		st.gameID, st.myChamp, st.augPicked = 11385465280, 240, nil
	})
	augScreens.Lock()
	augScreens.game, augScreens.reliable = 11385465280, true
	augScreens.screens, augScreens.seen = nil, map[string]bool{}
	for _, s := range seen {
		m := map[string]bool{}
		for _, id := range s {
			m[id] = true
			augScreens.seen[id] = true
		}
		augScreens.screens = append(augScreens.screens, m)
	}
	augScreens.Unlock()
	tabState.Lock()
	tabState.game = 0
	tabState.Unlock()
}

func TestTabBoardReal(t *testing.T) {
	dir := tabTestDir(t)
	for _, name := range []string{"tab1.jpg", "tab2.jpg"} { // tab2: 同一局 1:58, 还活着(头像是彩色的)
		t.Run(name, func(t *testing.T) { tabBoardReal(t, filepath.Join(dir, name)) })
	}
}

func tabBoardReal(t *testing.T, p string) {
	img := loadJPEGRGBA(t, p)
	tabTestSetup(t, [][]string{{"2141", "1048", "2115"}})
	tv := tabChampVec(240)
	if tv == nil {
		t.Fatal("头像模板没建出来")
	}
	t0 := time.Now()
	me, best, second, ok := tabFindSelf(img, tv)
	t.Logf("找自己: %+v best=%.2f second=%.2f ok=%v %v", me, best, second, ok, time.Since(t0))
	if !ok || me.team != 1 || me.row != 2 {
		t.Fatalf("应该认出右边第 3 行")
	}
	screens, reliable, seen := screenCards()
	t0 = time.Now()
	slots := tabReadAugs(img, me, screens, reliable, seen)
	t.Logf("读海克斯格 %v: %+v", time.Since(t0), slots)
	if slots[0].id != "2141" {
		t.Fatalf("第 1 格应是终极九头蛇, 得到 %+v", slots[0])
	}
	for k := 1; k < sbSlots; k++ {
		if slots[k].filled {
			t.Fatalf("第 %d 格应为空: %+v", k+1, slots[k])
		}
	}
	// 两帧一样才采信
	tabObserve(img)
	p1 := session.AugPicked()
	if len(p1) != 0 {
		t.Fatalf("一帧就采信了: %v", p1)
	}
	tabState.Lock()
	tabState.lastRead = time.Time{}
	tabState.Unlock()
	tabObserve(img)
	p2 := session.AugPicked()
	if len(p2) != 1 || p2[0] != "2141" {
		t.Fatalf("两帧后已选应为 [2141], 得到 %v", p2)
	}
}

// 同图案的两张卡都见过时(终极九头蛇/掷骰狂人只差外圈), 分不清就说不知道
func TestTabBoardAmbiguous(t *testing.T) {
	img := loadJPEGRGBA(t, filepath.Join(tabTestDir(t), "tab1.jpg"))
	tabTestSetup(t, [][]string{{"2141", "1048", "2115", "2095"}})
	me, _, _, ok := tabFindSelf(img, tabChampVec(240))
	if !ok {
		t.Fatal("没认出计分板")
	}
	screens, reliable, seen := screenCards()
	slots := tabReadAugs(img, me, screens, reliable, seen)
	t.Logf("%+v", slots[0])
	if slots[0].id != "" && slots[0].id != "2141" {
		t.Fatalf("认错: %+v", slots[0])
	}
}

// 没见过的卡(候选里都是别的图案): 不能硬认
func TestTabBoardUnseen(t *testing.T) {
	img := loadJPEGRGBA(t, filepath.Join(tabTestDir(t), "tab1.jpg"))
	tabTestSetup(t, [][]string{{"1048", "2115", "1004"}})
	me, _, _, ok := tabFindSelf(img, tabChampVec(240))
	if !ok {
		t.Fatal("没认出计分板")
	}
	screens, reliable, seen := screenCards()
	slots := tabReadAugs(img, me, screens, reliable, seen)
	t.Logf("%+v", slots[0])
	if slots[0].id != "" {
		t.Fatalf("不该认出: %+v", slots[0])
	}
}

// 没开计分板的画面(三选一、普通局内)不能误认
func TestTabBoardClosed(t *testing.T) {
	dir := tabTestDir(t)
	tabTestSetup(t, nil)
	tv := tabChampVec(240)
	for _, name := range []string{"off1.jpg", "neg1.jpg", "neg2.jpg", "cap_230654_f8.jpg", "cap_231221_near.jpg"} {
		p := filepath.Join(dir, name)
		img := loadJPEGRGBA(t, p)
		t0 := time.Now()
		_, best, second, ok := tabFindSelf(img, tv)
		t.Logf("%s best=%.2f second=%.2f %v", p, best, second, time.Since(t0))
		if ok {
			t.Fatalf("%s 误认成计分板", p)
		}
	}
}

// 顶部血包计时: tab1(2:42) 大/1:17/0:40/大; tab2(1:58) 0:32/大/1:24/0:32
func TestTabRelicPanel(t *testing.T) {
	dir := tabTestDir(t)
	t.Setenv("HEXKIT_DATADIR", t.TempDir())
	want := map[string][4]int{"tab1.jpg": {-2, 77, 40, -2}, "tab2.jpg": {32, -2, 84, 32}} // -2 = 在
	for name, w := range want {
		img := loadJPEGRGBA(t, filepath.Join(dir, name))
		cells := tabRelicPanel(img)
		if len(cells) != 4 {
			t.Fatalf("%s: 没找到 4 个血包格: %v", name, cells)
		}
		t0 := time.Now()
		if err := tabRelicTimes(img, cells); err != nil {
			t.Skip("OCR 不可用:", err)
		}
		t.Logf("%s %v %+v", name, time.Since(t0), cells)
		for i, c := range cells {
			got := c.secs
			if c.avail {
				got = -2
			}
			if got != w[i] {
				t.Errorf("%s 第 %d 格: 得到 %d, 应为 %d", name, i+1, got, w[i])
			}
		}
	}
	for _, p := range []string{"off1.jpg", "neg1.jpg", "cap_231221_near.jpg"} {
		if c := tabRelicPanel(loadJPEGRGBA(t, filepath.Join(dir, p))); c != nil {
			t.Errorf("%s 不该有血包格: %+v", p, c)
		}
	}
}

// 顶部计时按到用户存下的血包位置上, 同一帧小地图核对一致
func TestRelicFromTab(t *testing.T) {
	dir := tabTestDir(t)
	t.Setenv("HEXKIT_DATADIR", t.TempDir())
	setDB(recoLoadDB())
	for _, tc := range []struct {
		name string
		gt   float64
		want map[[2]int]int // 位置 → 1 在 / 2 计时中(值为重生时刻) / 0 没动
	}{
		{"tab2.jpg", 118, nil},
		{"tab1.jpg", 162, nil},
	} {
		img := loadJPEGRGBA(t, filepath.Join(dir, tc.name))
		cells := tabRelicPanel(img)
		if err := tabRelicTimes(img, cells); err != nil {
			t.Skip("OCR 不可用:", err)
		}
		session.setForTest(func(st *sessionState) {
			st.gameID = 4242
		})
		setRelicSpotsForTest(4242, 12, 2560, 1440, relicNormalize([]*relicSpot{{X: 2351, Y: 1327, R: 4, Spawn: 150, FP: 26, FA: 2}, {X: 2451, Y: 1233, R: 3, Spawn: 150, FP: 54, FA: 1}}, 2560, 12))
		relicFromTab(4242, img, cells, tc.gt)
		spots := relicSpotsSnapshot()
		for _, s := range spots {
			t.Logf("%s gt=%.0f (%d,%d) spawn=%.0f state=%d respawn=%.1f", tc.name, tc.gt, s.X, s.Y, s.Spawn, s.state, s.respawn)
		}
		got := map[string]int{}
		for _, s := range spots {
			switch {
			case s.state == 1:
				got["在"]++
			case s.state == 2:
				got["计时"]++
			}
		}
		switch tc.name {
		case "tab2.jpg": // 0:32(未首刷) / 在 / 1:24 / 0:32(未首刷)
			if got["在"] != 1 || got["计时"] != 1 {
				t.Errorf("%s: %v", tc.name, got)
			}
		case "tab1.jpg": // 在 / 1:17 / 0:40 / 在
			if got["在"] != 2 || got["计时"] != 2 {
				t.Errorf("%s: %v", tc.name, got)
			}
		}
	}
}

// 按格子合并: 认不准的格沿用点击记录同一位置的卡, 计分板确认的格覆盖点击记错的, 计分板说没有的丢掉; 换局不写
func TestTabMergePicks(t *testing.T) {
	for _, tc := range []struct {
		old    []string
		picks  [sbSlots]string
		filled int
		want   string
	}{
		{[]string{"A", "B"}, [sbSlots]string{"A"}, 2, "A,B"},           // 第二格认不准: 保留点击记录的 B
		{[]string{"A", "X"}, [sbSlots]string{"", "B"}, 2, "A,B"},       // 第二格确认是 B: 点击记的 X 换掉
		{[]string{"A", "B"}, [sbSlots]string{"A"}, 1, "A"},             // 计分板只有一格: B 没选成
		{[]string{"B"}, [sbSlots]string{"", "B"}, 2, "B"},              // 第一屏没记到点击: 第一格空着
		{nil, [sbSlots]string{"A", "B", "C"}, 3, "A,B,C"},              // 全靠计分板
		{[]string{"A", "B", "C"}, [sbSlots]string{"C", "A"}, 3, "C,A"}, // 位置以计分板为准, 第三格的点击记录(C)已被第一格用掉
	} {
		session.setForTest(func(st *sessionState) {
			st.gameID, st.augPicked = 77, tc.old
		})
		tabMergePicks(77, tc.picks, tc.filled, nil)
		got := strings.Join(session.AugPicked(), ",")
		if got != tc.want {
			t.Errorf("old=%v picks=%v filled=%d: 得到 %s, 应为 %s", tc.old, tc.picks, tc.filled, got, tc.want)
		}
	}
	session.setForTest(func(st *sessionState) {
		st.gameID, st.augPicked = 78, nil
	})
	tabMergePicks(77, [sbSlots]string{"A"}, 1, nil)
	if picked := session.AugPicked(); len(picked) != 0 {
		t.Errorf("上一局的读数写进了新局: %v", picked)
	}
}

// 已有计时被一次 OCR 读数改大幅改动: 要再读到一次一样的才改
func TestRelicTabOverrideConfirm(t *testing.T) {
	t.Setenv("HEXKIT_DATADIR", t.TempDir())
	img := loadJPEGRGBA(t, filepath.Join(tabTestDir(t), "tab1.jpg"))
	cells := tabRelicPanel(img)
	if err := tabRelicTimes(img, cells); err != nil {
		t.Skip("OCR 不可用:", err)
	}
	session.setForTest(func(st *sessionState) {
		st.gameID = 4243
	})
	setRelicSpotsForTest(4243, 12, 2560, 1440, relicNormalize([]*relicSpot{{X: 2351, Y: 1327, R: 4, Spawn: 150, FP: 26, FA: 2}, {X: 2451, Y: 1233, R: 3, Spawn: 150, FP: 54, FA: 1}}, 2560, 12))
	relicFromTab(4243, img, cells, 162) // 1:17 → 239.5
	bad := append([]relicCell(nil), cells...)
	bad[1].secs = 17 // 读错一位
	relicFromTab(4243, img, bad, 162)
	resp := func() float64 {
		for _, s := range relicSpotsSnapshot() {
			if s.Spawn == 105 && s.X < 2400 {
				return s.respawn
			}
		}
		return -1
	}
	if r := resp(); r != 239.5 {
		t.Fatalf("读错一次就改了: %v", r)
	}
	relicFromTab(4243, img, bad, 163) // 又读到一样的(重生时刻 180.5 和上次 179.5 相差 1 秒内)
	if r := resp(); r > 181 || r < 179 {
		t.Fatalf("两次一致应采用: %v", r)
	}
}

func TestTabOtherFactsConservativeAndIsolated(t *testing.T) {
	setDB(recoLoadDB())
	// 找一个单 ID 模板(具 heal 标签)验证唯一图标直认
	var healID string
	for id, ka := range kb.Augments {
		if curDB().Augments[id] == nil {
			continue
		}
		for _, g := range ka.Gives {
			if g == "heal" {
				healID = id
				break
			}
		}
		if healID != "" {
			break
		}
	}
	if healID == "" {
		t.Skip("kb 中无带 heal 的活跃海克斯")
	}
	single := tabClassifyTemplate(&augTmpl{iconKey: "uniq_heal", ids: []string{healID}})
	if single.augID != healID || len(single.tags) == 0 {
		t.Fatalf("唯一图标应直认具体 ID 与标签: %+v", single)
	}

	// 共用图标: 找另一张同样有 heal 的卡 → 交集保留 heal, 不猜具体 ID
	var healID2, nonHealID string
	for id, ka := range kb.Augments {
		if curDB().Augments[id] == nil || id == healID {
			continue
		}
		hasH := false
		for _, g := range ka.Gives {
			if g == "heal" || g == "omnivamp" || g == "lifesteal" {
				hasH = true
			}
		}
		if hasH && healID2 == "" {
			healID2 = id
		} else if !hasH && len(tabAugFactTags(id)) == 0 && nonHealID == "" {
			nonHealID = id
		}
	}
	if healID2 != "" {
		sharedSame := tabClassifyTemplate(&augTmpl{iconKey: "shared_heal", ids: []string{healID, healID2}})
		if sharedSame.augID != "" || len(sharedSame.tags) == 0 {
			t.Fatalf("同图一致类别应只给类别事实不猜 ID: %+v", sharedSame)
		}
	}
	if nonHealID != "" {
		sharedMixed := tabClassifyTemplate(&augTmpl{iconKey: "shared_mixed", ids: []string{healID, nonHealID}})
		if sharedMixed.key != "" || sharedMixed.augID != "" || len(sharedMixed.tags) != 0 {
			t.Fatalf("同图类别不一致应宁缺毋滥返回空: %+v", sharedMixed)
		}
	}

	// 线程安全深拷贝 + 换局隔离 + 保守提示
	tabState.Lock()
	tabState.game, tabState.haveMe, tabState.meTeam, tabState.meRow = 9301, true, 0, 0
	tabState.rowChamps = [2][5]int{}
	tabState.rowChamps[1][0] = 238
	tabState.otherConf = [2][5][sbSlots]tabOtherSlot{}
	tabState.otherConf[1][0][0] = single
	tabState.otherConf[1][1][0] = tabOtherSlot{key: "shared_heal", tags: []string{"heal"}}
	tabState.Unlock()

	f := tabOtherAugFacts(9301)
	if len(f.Players) != 2 || f.EnemyTags["heal"] != 2 || len(f.Hints) == 0 {
		t.Fatalf("敌方治疗事实汇总异常: %+v", f)
	}
	// 修改返回快照不得污染内部状态
	f.Players[0].AugIDs[0] = "MUTATED"
	f.EnemyTags["heal"] = 999
	f2 := tabOtherAugFacts(9301)
	if f2.Players[0].AugIDs[0] != healID || f2.EnemyTags["heal"] != 2 {
		t.Fatalf("tabOtherAugFacts 未做到深拷贝: %+v", f2)
	}
	// 换局隔离
	if fOther := tabOtherAugFacts(9302); len(fOther.Players) != 0 {
		t.Fatalf("不同对局应返回空快照: %+v", fOther)
	}
}
