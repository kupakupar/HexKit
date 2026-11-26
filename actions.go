// actions.go — 选人阶段对客户端的操作(原生面板按钮直接调用; 开发模式的 HTTP 接口也走这里)
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

var runesMu sync.Mutex

// actionReroll 摇骰子(大乱斗)
func actionReroll() (string, error) {
	cli, port, token, err := lcuClient()
	if err != nil {
		return "", fmt.Errorf("客户端未连接")
	}
	sess, err := getSession(cli, port, token)
	if err != nil {
		return "", err
	}
	if !sess.AllowRerolling {
		return "", fmt.Errorf("当前模式不能摇骰子")
	}
	if sess.RerollsRemaining <= 0 {
		return "", fmt.Errorf("没有骰子了")
	}
	before := sess.myChampion()
	rerollMu.Lock()
	err = doReroll(cli, port, token)
	rerollMu.Unlock()
	if err != nil {
		return "", err
	}
	logf("lcufeat: 手动摇骰 %s", champDisplay(before))
	return "已摇骰子, 剩余 " + itoa(sess.RerollsRemaining-1), nil
}

var benchMu sync.Mutex // 板凳换英雄排队(连点时不会交错)

// actionBenchSwap 从板凳换英雄
func actionBenchSwap(id int) (string, error) {
	benchMu.Lock()
	defer benchMu.Unlock()
	cli, port, token, err := lcuClient()
	if err != nil {
		return "", fmt.Errorf("客户端未连接")
	}
	sess, err := getSession(cli, port, token)
	if err != nil {
		return "", err
	}
	onBench := false
	for _, b := range sess.BenchChampions {
		onBench = onBench || b.ChampionID == id
	}
	for _, b := range sess.BenchChampionIDs {
		onBench = onBench || b == id
	}
	if !onBench {
		return "", fmt.Errorf("这个英雄已经不在板凳上了")
	}
	if _, err := lcuPost(cli, port, token, "/lol-champ-select/v1/session/bench/swap/"+strconv.Itoa(id), nil); err != nil {
		return "", fmt.Errorf("交换失败(可能被队友抢先了)")
	}
	logf("lcufeat: 板凳换英雄 → %s", champDisplay(id))
	// 不等事件推送: 面板立刻按换后的状态显示(连着换下一个时点到的是最新的板凳); 推送/轮询随后会校正。
	// 换下来的英雄和板凳按换之前刚取到的 session 算(不用可能过时的缓存)
	old := sess.myChampion()
	var nb []benchChamp
	for _, b := range sess.BenchChampions {
		if b.ChampionID > 0 && b.ChampionID != id {
			nb = append(nb, benchChamp{ID: b.ChampionID, Priority: b.IsPriority})
		}
	}
	if len(sess.BenchChampions) == 0 {
		for _, b := range sess.BenchChampionIDs {
			if b != id {
				nb = append(nb, benchChamp{ID: b})
			}
		}
	}
	if old > 0 && old != id {
		nb = append(nb, benchChamp{ID: old})
	}
	reco.Lock()
	if reco.phase == "ChampSelect" && !reco.devHold {
		reco.myChamp, reco.bench = id, nb
		csSeq.Add(1) // 在途的轮询结果作废
	}
	reco.Unlock()
	return "已换成 " + champDisplay(id), nil
}

func champVariant(champID int, vid string) (*dbChamp, *dbVariant, error) {
	c := champByID(champID)
	if c == nil {
		return nil, nil, fmt.Errorf("没找到英雄")
	}
	reco.Lock()
	mayhem := recoMayhemLocked()
	if vid == "" {
		vid = reco.variant[variantKey(c.ID, mayhem)]
	}
	reco.Unlock()
	v := c.pickVariant(vid, mayhem)
	if v == nil {
		return nil, nil, fmt.Errorf("这个英雄没有出装数据")
	}
	return c, v, nil
}

// actionRunes 把推荐符文写进名字以 HexKit 开头的符文页(原地更新, 不删页; 没有就新建)
func actionRunes(champID int, vid string) (string, error) {
	c, v, err := champVariant(champID, vid)
	if err != nil {
		return "", err
	}
	rn := v.Runes
	if rn == nil || len(rn.Perks) != 3 || len(rn.SPerks) != 2 || len(rn.Shards) != 3 {
		return "", fmt.Errorf("这个流派没有完整符文数据")
	}
	cli, port, token, err := lcuClient()
	if err != nil {
		return "", fmt.Errorf("客户端未连接")
	}
	runesMu.Lock()
	defer runesMu.Unlock()
	if err := checkMyChampion(cli, port, token, champID); err != nil {
		return "", err
	}
	perks := append([]int{rn.Keystone}, rn.Perks...)
	perks = append(perks, rn.SPerks...)
	perks = append(perks, rn.Shards...)
	name := "HexKit " + c.Title
	if len(c.variantsFor(false)) > 1 {
		name += " " + v.Name
	}
	page := map[string]any{"name": name, "primaryStyleId": rn.Primary, "subStyleId": rn.Secondary,
		"selectedPerkIds": perks, "current": true}
	b, err := lcuGet(cli, port, token, "/lol-perks/v1/pages")
	if err != nil {
		return "", fmt.Errorf("读取符文页失败")
	}
	var pages []struct {
		ID         int    `json:"id"`
		Name       string `json:"name"`
		IsEditable bool   `json:"isEditable"`
	}
	if err := json.Unmarshal(b, &pages); err != nil {
		return "", fmt.Errorf("符文页数据异常")
	}
	for _, p := range pages {
		if p.IsEditable && strings.HasPrefix(p.Name, "HexKit") {
			page["id"] = p.ID
			body, _ := json.Marshal(page)
			if _, err := lcuRequest(cli, http.MethodPut, port, token, "/lol-perks/v1/pages/"+strconv.Itoa(p.ID), body); err != nil {
				return "", fmt.Errorf("更新 HexKit 符文页失败")
			}
			_, _ = lcuRequest(cli, http.MethodPut, port, token, "/lol-perks/v1/currentpage", []byte(strconv.Itoa(p.ID)))
			logf("lcufeat: 已更新符文页 %s", name)
			return "已写入符文页「" + name + "」", nil
		}
	}
	body, _ := json.Marshal(page)
	if _, err := lcuPost(cli, port, token, "/lol-perks/v1/pages", body); err != nil {
		if strings.Contains(err.Error(), "Max pages") || strings.Contains(err.Error(), "400") {
			return "", fmt.Errorf("符文页已满: 删掉一页或把任意一页改名为 HexKit")
		}
		return "", fmt.Errorf("创建符文页失败")
	}
	logf("lcufeat: 已写入符文页 %s", name)
	return "已写入符文页「" + name + "」", nil
}

// actionSpells 设置推荐召唤师技能(保留玩家的闪现 D/F 习惯)
func actionSpells(champID int, vid string, idx int) (string, error) {
	_, v, err := champVariant(champID, vid)
	if err != nil {
		return "", err
	}
	if idx < 0 || idx >= len(v.Spells) || len(v.Spells[idx].IDs) != 2 {
		return "", fmt.Errorf("没有召唤师技能数据")
	}
	a, _ := strconv.Atoi(v.Spells[idx].IDs[0])
	b, _ := strconv.Atoi(v.Spells[idx].IDs[1])
	cli, port, token, err := lcuClient()
	if err != nil {
		return "", fmt.Errorf("客户端未连接")
	}
	if err := checkMyChampion(cli, port, token, champID); err != nil {
		return "", err
	}
	if raw, err := lcuGet(cli, port, token, "/lol-champ-select/v1/session/my-selection"); err == nil {
		var cur struct {
			Spell1 int `json:"spell1Id"`
			Spell2 int `json:"spell2Id"`
		}
		if json.Unmarshal(raw, &cur) == nil && ((a == cur.Spell2 && cur.Spell2 != 0) || (b == cur.Spell1 && cur.Spell1 != 0)) {
			a, b = b, a
		}
	}
	body, _ := json.Marshal(map[string]int{"spell1Id": a, "spell2Id": b})
	if _, err := lcuRequest(cli, http.MethodPatch, port, token, "/lol-champ-select/v1/session/my-selection", body); err != nil {
		return "", fmt.Errorf("设置失败(不在选人阶段?)")
	}
	return "召唤师技能已设置", nil
}

// checkMyChampion 写入前确认现在选的还是这个英雄(面板点击后玩家可能已经换了)
func checkMyChampion(cli *http.Client, port, token string, champID int) error {
	sess, err := getSession(cli, port, token)
	if err != nil {
		return nil // 不在选人阶段(符文页可以在大厅改), 不拦
	}
	if cur := sess.myChampion(); cur != 0 && cur != champID {
		return fmt.Errorf("英雄已经换成 %s, 没有写入", champDisplay(cur))
	}
	return nil
}

// ---------- 开发模式 HTTP 包装 ----------

func actionJSON(w http.ResponseWriter, r *http.Request, fn func() (string, error)) {
	if !postOnly(w, r) {
		return
	}
	msg, err := fn()
	if err != nil {
		featJSON(w, 409, map[string]any{"error": err.Error()})
		return
	}
	featJSON(w, 200, map[string]any{"ok": true, "msg": msg})
}

func featReroll(w http.ResponseWriter, r *http.Request) { actionJSON(w, r, actionReroll) }

func featBenchSwap(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.URL.Query().Get("champ"))
	actionJSON(w, r, func() (string, error) { return actionBenchSwap(id) })
}

func featRunes(w http.ResponseWriter, r *http.Request) {
	c := resolveChamp(r.URL.Query().Get("champ"))
	actionJSON(w, r, func() (string, error) {
		if c == nil {
			return "", fmt.Errorf("没找到英雄")
		}
		return actionRunes(c.ID, r.URL.Query().Get("variant"))
	})
}

func featSpells(w http.ResponseWriter, r *http.Request) {
	c := resolveChamp(r.URL.Query().Get("champ"))
	idx, _ := strconv.Atoi(r.URL.Query().Get("idx"))
	actionJSON(w, r, func() (string, error) {
		if c == nil {
			return "", fmt.Errorf("没找到英雄")
		}
		return actionSpells(c.ID, r.URL.Query().Get("variant"), idx)
	})
}
