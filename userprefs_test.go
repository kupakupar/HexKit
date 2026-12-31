package main

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestUserPrefsPersistenceAndItemPlan(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	origDir := os.Getenv("HEXKIT_DATADIR")
	tmp := t.TempDir()
	_ = os.Setenv("HEXKIT_DATADIR", tmp)
	resetChampPrefsForTest()
	defer func() {
		_ = os.Setenv("HEXKIT_DATADIR", origDir)
		resetChampPrefsForTest()
		session.setForTest(func(st *sessionState) {
			st.variant = map[int]string{}
			st.liveThreat, st.augPicked, st.myItems = nil, nil, nil
		})
	}()

	// 1. 持久化读写与清零
	if err := setChampLockVariant(145, "mayhem"); err != nil {
		t.Fatalf("保存 LockVariant 失败: %v", err)
	}
	if err := setChampPrefBoot(145, "3111"); err != nil {
		t.Fatalf("保存 PrefBoot 失败: %v", err)
	}
	banned, err := toggleChampBanItem(145, "3072")
	if err != nil || !banned {
		t.Fatalf("屏蔽装备失败: banned=%v err=%v", banned, err)
	}
	if _, err := os.Stat(filepath.Join(tmp, "user_prefs.json")); err != nil {
		t.Fatalf("user_prefs.json 未落盘: %v", err)
	}
	// 清内存重新从磁盘加载核对
	resetChampPrefsForTest()
	p := getChampPrefs(145)
	if p.LockVariant != "mayhem" || p.PrefBoot != "3111" || len(p.BanItems) != 1 || p.BanItems[0] != "3072" {
		t.Fatalf("重读偏好不一致: %+v", p)
	}

	// 2. 接入 computeItemPlan: 锁流派防跟买漂移 + 偏好鞋 3111 + 屏蔽 3072
	session.setForTest(func(st *sessionState) {
		st.variant = map[int]string{}
		st.myChamp, st.gameMode, st.queueID, st.augPicked = 145, "KIWI", 3270, nil
		st.ally, st.enemy, st.liveBoost, st.liveReasons, st.liveDmg = nil, nil, nil, nil, false
		st.liveThreat = nil
		// 即使买了卢登(6655), 因为锁定了 mayhem 流派, 不应切到 AP 流派
		st.myItems, st.myItemsOK, st.myGold = []int{6655}, true, 0
		st.liveOK, st.liveAt = true, time.Now()
	})
	plan := computeItemPlan()
	if plan == nil {
		t.Fatal("computeItemPlan 返回 nil")
	}
	if plan.Dir != "" {
		t.Errorf("锁流派后不应因跟买触发切核心: Dir=%q", plan.Dir)
	}
	hasPrefBoot := false
	for _, r := range plan.Rows {
		if r.State != "owned" && r.ID == "3111" {
			hasPrefBoot = true
		}
		if r.State != "owned" && r.ID == "3072" {
			t.Errorf("屏蔽装备 3072 不应出现在待买中")
		}
	}
	if !hasPrefBoot {
		t.Errorf("偏好鞋 3111 应出现在待买清单中: %+v", plan.Rows)
	}

	// 取消屏蔽并清空全部偏好
	banned, err = toggleChampBanItem(145, "3072")
	if err != nil || banned {
		t.Fatalf("取消屏蔽失败: banned=%v err=%v", banned, err)
	}
	_ = setChampLockVariant(145, "")
	_ = setChampPrefBoot(145, "")
	if gp := getChampPrefs(145); !gp.empty() {
		t.Errorf("全部清空后应为空: %+v", gp)
	}

	// 3. 173 英雄不变量扫描: 配置偏好鞋 + 屏蔽首件情境装后, 全英雄均不出现互斥冲突
	groups := activeExclGroups(nil, nil)
	for _, c := range db.Champions {
		banID := ""
		if v := c.pickVariant("", true); v != nil && len(v.Situ) > 0 && len(v.Situ[0].IDs) > 0 {
			banID = v.Situ[0].IDs[0]
		}
		_ = setChampPrefs(c.ID, champPrefs{PrefBoot: "3111", BanItems: []string{banID}})
		session.setForTest(func(st *sessionState) {
			st.myChamp, st.gameMode, st.queueID = c.ID, "KIWI", 3270
			st.myItems, st.myItemsOK, st.myGold = nil, true, 0
			st.ally, st.enemy = []int{222, 99, 61, 89}, []int{16, 267, 32, 54, 7}
			st.liveOK, st.liveAt = true, time.Now()
		})
		pl := computeItemPlan()
		if pl == nil {
			continue
		}
		seenGrp := map[string]string{}
		for _, r := range pl.Rows {
			if banID != "" && r.State != "owned" && r.ID == banID {
				// 除非它本身在默认选中的核心三件里(styleCore 按场次选核心)
				inCore := false
				if v := c.pickVariant("", true); v != nil && len(v.Core) > 0 {
					for _, cid := range styleCore(v, 0) {
						inCore = inCore || cid == banID
					}
				}
				if !inCore {
					t.Errorf("%s: 屏蔽的情境装 %s 仍出现在待买", c.Title, itemName(banID))
				}
			}
			for _, g := range groups {
				if g.finals[r.ID] {
					if prev, ok := seenGrp[g.name]; ok && prev != r.ID {
						t.Errorf("%s: 带偏好时互斥组 %s 冲突 %s vs %s", c.Title, g.name, prev, r.ID)
					}
					seenGrp[g.name] = r.ID
				}
			}
		}
	}
}

// 并发写回归测试: 多协程同时写同英雄不同字段与不同屏蔽装, 绝不发生 RMW 丢更新或旧快照覆盖磁盘
func TestUserPrefsConcurrentWrites(t *testing.T) {
	origDir := os.Getenv("HEXKIT_DATADIR")
	tmp := t.TempDir()
	_ = os.Setenv("HEXKIT_DATADIR", tmp)
	resetChampPrefsForTest()
	defer func() {
		_ = os.Setenv("HEXKIT_DATADIR", origDir)
		resetChampPrefsForTest()
	}()

	banIDs := []string{"3072", "3156", "3157", "3102", "3036", "3033", "3089", "3135"}
	var wg sync.WaitGroup
	wg.Add(len(banIDs) + 3)
	go func() {
		defer wg.Done()
		if err := setChampLockVariant(145, "mayhem"); err != nil {
			t.Errorf("并发 setChampLockVariant 失败: %v", err)
		}
	}()
	go func() {
		defer wg.Done()
		if err := setChampPrefBoot(145, "3111"); err != nil {
			t.Errorf("并发 setChampPrefBoot 失败: %v", err)
		}
	}()
	go func() {
		defer wg.Done()
		// 并发读取不得死锁或读到脏切片
		for i := 0; i < 20; i++ {
			_ = getChampPrefs(145)
		}
	}()
	for _, id := range banIDs {
		itemID := id
		go func() {
			defer wg.Done()
			if _, err := toggleChampBanItem(145, itemID); err != nil {
				t.Errorf("并发 toggleChampBanItem(%s) 失败: %v", itemID, err)
			}
		}()
	}
	wg.Wait()

	// 清空内存缓存后从磁盘重读, 核对所有并发修改全部完整落盘无丢失
	resetChampPrefsForTest()
	got := getChampPrefs(145)
	if got.LockVariant != "mayhem" || got.PrefBoot != "3111" {
		t.Fatalf("并发写后磁盘 LockVariant/PrefBoot 丢失: %+v", got)
	}
	if len(got.BanItems) != len(banIDs) {
		t.Fatalf("并发写后磁盘 BanItems 丢失更新: got %v want %d 项", got.BanItems, len(banIDs))
	}
	for _, id := range banIDs {
		if !slices.Contains(got.BanItems, id) {
			t.Errorf("磁盘缺失并发写入的屏蔽装 %s: %v", id, got.BanItems)
		}
	}
}
