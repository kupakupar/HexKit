// combos.go — 社区整理的「英雄 + 海克斯组合」(arammayhem.com 公开数据集, CC BY 4.0, 署名 "Data: arammayhem.com")
//
// 数据: https://arammayhem.com/data/v1/index.json → latest.files.combos.json
//
//	rows[{championId(Riot key), augmentIds[], augmentNames[{en, zh-CN...}], types[](god/strong/trap/blackTech/entertainment/bug), url}]
//
// 授权只覆盖组合本身和编辑标签(网站上的评级、文字说明不在授权里, 不用)。索引里的授权名不是 CC BY 4.0 就整批不用。
// 2026-10-17 对照我们的胜率: 标「神级」的单卡组合 91% 在本英雄同稀有度前 1/3, 「陷阱」只有 25%;
// 多卡组合里约 17% 的组成卡单看数据排在后一半(= 单卡平均低、配上就强, 边际胜率看不到的那部分)。
// 引用了当前海克斯池里没有的卡(改名/移除)的组合整条丢掉。
package dbgen

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const comboIndexURL = "https://arammayhem.com/data/v1/index.json"

// outCombo 一条社区组合(按英雄存: outChamp.Combos)
type outCombo struct {
	Augs []string `json:"augs"`           // 海克斯 id(1~N 张)
	Tags []string `json:"tags,omitempty"` // god / strong / trap / blackTech / entertainment / bug; 空 = 收录但没标签
	ID   int      `json:"id,omitempty"`   // arammayhem 组合 id(核对用)
}

var comboNameRE = regexp.MustCompile(`[\s:：!！?？·・\-—_，,。.()（）'"“”]`)

func comboNorm(s string) string {
	s = strings.TrimPrefix(strings.TrimSpace(s), "任务：")
	s = strings.TrimPrefix(s, "任务:")
	return strings.ToLower(comboNameRE.ReplaceAllString(s, ""))
}

// buildCombos 下载组合数据, 按当前英雄和海克斯池对上的写进各英雄; 返回(采用条数, 说明)
func buildCombos(db *outDB) (int, string) {
	var idx struct {
		License struct {
			Name        string `json:"name"`
			Attribution string `json:"attribution"`
		} `json:"license"`
		LatestPatch string `json:"latestPatch"`
		Latest      struct {
			Files map[string]map[string]string `json:"files"`
		} `json:"latest"`
	}
	if err := fetchJSON(comboIndexURL, &idx); err != nil {
		return 0, "索引下载失败: " + err.Error()
	}
	if idx.License.Name != "CC BY 4.0" {
		return 0, fmt.Sprintf("授权变了(%q), 不用", idx.License.Name)
	}
	u := idx.Latest.Files["combos"]["json"]
	if !strings.HasPrefix(u, "https://arammayhem.com/") {
		return 0, "组合文件地址异常: " + u
	}
	var data struct {
		License string `json:"license"`
		Rows    []struct {
			ComboID  int                 `json:"comboId"`
			Champion string              `json:"championId"`
			AugNames []map[string]string `json:"augmentNames"`
			Types    []string            `json:"types"`
		} `json:"rows"`
	}
	if err := fetchJSON(u, &data); err != nil {
		return 0, "组合下载失败: " + err.Error()
	}
	if !strings.HasPrefix(data.License, "CC BY 4.0") {
		return 0, "组合文件授权不是 CC BY 4.0, 不用"
	}
	byKey := map[string]*outChamp{}
	for _, c := range db.Champions {
		byKey[strings.ToLower(c.Key)] = c
	}
	byName := map[string]string{}
	for id, a := range db.Augments {
		byName[comboNorm(a.Name)] = id
	}
	known := map[string]bool{"god": true, "strong": true, "trap": true, "blackTech": true, "entertainment": true, "bug": true}
	n, noChamp, staleAug := 0, 0, 0
	for _, r := range data.Rows {
		c := byKey[strings.ToLower(r.Champion)]
		if c == nil {
			noChamp++
			continue
		}
		var augs []string
		ok := len(r.AugNames) > 0
		seen := map[string]bool{}
		for _, nm := range r.AugNames {
			id := byName[comboNorm(nm["zh-CN"])]
			if id == "" {
				ok = false
				break
			}
			if !seen[id] {
				seen[id] = true
				augs = append(augs, id)
			}
		}
		if !ok {
			staleAug++
			continue
		}
		var tags []string
		for _, t := range r.Types {
			if known[t] {
				tags = append(tags, t)
			}
		}
		sort.Strings(augs)
		c.Combos = append(c.Combos, outCombo{Augs: augs, Tags: tags, ID: r.ComboID})
		n++
	}
	note := fmt.Sprintf("arammayhem.com 组合 %d 条(数据集 %s), 采用 %d, 英雄对不上 %d, 含当前没有的海克斯 %d(丢弃)",
		len(data.Rows), idx.LatestPatch, n, noChamp, staleAug)
	log.Printf("社区组合: %s", note)
	return n, note
}

// markAugChanges 和上一份库(输出目录里的正式库, 没有就 .prev)比, 记每张海克斯第一次出现的版本和描述最近变化的版本。
// 新版本当天: 新卡 Since = 当前版本, 改了描述的卡 Changed = 当前版本(界面标「新卡」「本版改动」, 估计模型对它们的旧数据加大失配)。
// 没有上一份库(第一次生成)时都留空。
func markAugChanges(db *outDB) {
	old := loadOldDB()
	if old == nil {
		return
	}
	cur := patchMinor(db.DDragon)
	descNorm := func(s string) string { return strings.Join(strings.Fields(markupRE.ReplaceAllString(s, "")), "") }
	nNew, nChg := 0, 0
	for id, a := range db.Augments {
		o := old.Augments[id]
		if o == nil {
			// 上一份库完整、且是上一个版本的才算「新卡」: 同一版本里新冒出来的是目录补全(比如游戏文件补的), 不是新出的卡
			if len(old.Augments) > 100 && patchMinor(old.DDragon) != cur {
				a.Since = cur
				nNew++
			}
			continue
		}
		a.Since, a.Changed = o.Since, o.Changed
		if descNorm(o.Desc) != descNorm(a.Desc) && o.Desc != "" && a.Desc != "" {
			a.Changed = cur
			nChg++
		}
	}
	log.Printf("海克斯版本变化(和上一份库 %s 比): 新卡 %d, 描述有变化 %d", old.DDragon, nNew, nChg)
}

// loadOldDB 输出目录里上一份库(正式库, 没有就 .prev); 读不到返回 nil
func loadOldDB() *outDB {
	for _, n := range []string{"reco_db.json", "reco_db.json.prev"} {
		b, err := os.ReadFile(filepath.Join(opt.Out, n))
		if err != nil {
			continue
		}
		var old outDB
		if json.Unmarshal(b, &old) == nil && len(old.Augments) > 0 {
			return &old
		}
	}
	return nil
}

// ---------- 游戏文件里的海克斯目录(CommunityDragon): 新版本当天 aramgg 还没更新时, 新卡也能认出名字、有图标 ----------

const cdRaw = "https://raw.communitydragon.org/latest/"

type cdAug struct {
	Name, Rarity, Icon string // Icon: 大图标文件名(xxx_large.png)
}

// cdragonAugments 海克斯大乱斗模式数据(kiwi.bin 的 AugmentData: 编号/稀有度/图标) + 中文名(cherry-augments zh_cn)
// cdCatalog 游戏文件里的原始目录: 所有带 id、没被停用的 AugmentData(不管中文名/稀有度), 乐队专属选择(GoH_)的 id,
// 和停用的 id(Enabled=false: 数据还在文件里但不进卡池; 16.20 有 7 张, 16.21 又停用了 王中王靴中靴、复位)
type cdCatalog struct {
	all map[string]bool
	goh map[string]bool
	off map[string]bool
}

var cdLast cdCatalog // 最近一次 cdragonAugments 读到的原始目录(生成器单线程用)

func cdragonAugments() (map[string]cdAug, error) {
	cdLast = cdCatalog{all: map[string]bool{}, goh: map[string]bool{}, off: map[string]bool{}}
	var kiwi map[string]json.RawMessage
	if err := fetchJSON(cdRaw+"game/maps/modespecificdata/kiwi.bin.json", &kiwi); err != nil {
		return nil, err
	}
	var names []struct {
		ID   int    `json:"id"`
		Name string `json:"nameTRA"`
	}
	if err := fetchJSON(cdRaw+"plugins/rcp-be-lol-game-data/global/zh_cn/v1/cherry-augments.json", &names); err != nil {
		// 中文名只用来补 aramgg 还没收的新卡; 下载失败不影响目录(删卡/停用的判断)
		log.Printf("游戏文件海克斯中文名不可用(这次不补新卡): %v", err)
		names = nil
	}
	nm := map[int]string{}
	for _, n := range names {
		nm[n.ID] = strings.TrimSpace(n.Name)
	}
	out := map[string]cdAug{}
	for _, raw := range kiwi {
		var a struct {
			Type    string `json:"__type"`
			ID      int    `json:"AugmentPlatformId"`
			NameID  string `json:"AugmentNameId"`
			Rarity  *int   `json:"rarity"`
			Large   string `json:"AugmentLargeIconPath"`
			Enabled *bool  `json:"Enabled"` // 没有这个字段 = 启用
		}
		if json.Unmarshal(raw, &a) != nil || a.Type != "AugmentData" || a.ID <= 0 {
			continue
		}
		if strings.HasPrefix(a.NameID, "GoH_") { // 乐队(Headliner)专属的选择(五杀乐队: 强化哪个技能), 不是三选一卡池里的卡
			cdLast.goh[strconv.Itoa(a.ID)] = true
			continue
		}
		if a.Enabled != nil && !*a.Enabled {
			cdLast.off[strconv.Itoa(a.ID)] = true
			continue
		}
		cdLast.all[strconv.Itoa(a.ID)] = true
		name := nm[a.ID]
		if name == "" || strings.Contains(name, "_") { // 没有中文名 / 占位名(GoH_..._BlankName)
			continue
		}
		r := "silver"
		if a.Rarity != nil {
			r = map[int]string{1: "gold", 2: "prismatic"}[*a.Rarity]
		}
		if r == "" {
			continue
		}
		icon := strings.ToLower(filepath.Base(a.Large))
		if strings.HasPrefix(icon, "{") { // 路径是哈希: 没有可用的图标文件名
			icon = ""
		}
		icon = strings.TrimSuffix(icon, ".tex")
		if icon != "" {
			icon += ".png"
		}
		out[strconv.Itoa(a.ID)] = cdAug{Name: name, Rarity: r, Icon: icon}
	}
	if len(cdLast.all) < 100 {
		n := len(cdLast.all)
		cdLast = cdCatalog{all: map[string]bool{}, goh: map[string]bool{}, off: map[string]bool{}}
		return nil, fmt.Errorf("游戏文件里的海克斯太少(%d), 格式可能变了", n)
	}
	return out, nil
}
