// dbgen — HexKit 推荐库生成器
//
// 两处调用同一套代码: 开发期 cmd/gendb(写进项目根目录, 再内嵌进 exe);
// 运行时自更新(HexKit.exe -gen-db 独立子进程, 写进 %LOCALAPPDATA%\HexKit\, 见 dbupdate.go)
//
// 用法(在项目根目录):
//
//	go run ./cmd/gendb            // 拉最新数据, 输出 reco_db.json + assets/augmap.json + assets/augicons/
//	go run ./cmd/gendb -refresh   // 忽略缓存强制重拉
//
// 数据来源(全部公开免鉴权):
//
//	Data Dragon      英雄/装备/符文/召唤师技能 静态数据(zh_CN)
//	aramgg.com       海克斯大乱斗强化列表(名字/描述/稀有度/enabled/图标文件名)
//	CommunityDragon  强化图标(kiwi / cherry 两个目录)
//	iesdev(Blitz)    aram_mayhem_* : 海克斯大乱斗 英雄 tier / 强化 tier / 每英雄的强化与装备 tier
//	                 champion_builds(HOWLING_ABYSS_ARAM) : 极地大乱斗出装/符文/技能/召唤师技能(含流派)
//	                 champion_postmatch_stats(ARAM) : 胜率、伤害构成、治疗/控制/承伤(阵容特征)
//	OP.GG            海克斯大乱斗(ARAM_MAYHEM 队列)每英雄装备页: 核心组合/鞋/出门装/单件热度
//	                 (iesdev 没有海克斯队列的出装统计, Blitz 自己的海克斯页面也是用 450 的出装;
//	                 OP.GG 页面是 Next.js 渲染, 从 self.__next_f 载荷里解析统计表)
//
// 原始响应缓存在 %LOCALAPPDATA%\HexKit\gendb_cache(默认 20 小时有效), 重跑很快。
package dbgen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hexkit/internal/atomicfile"
)

// generator 持有单次推荐库生成运行的全部可变状态，避免包级全局状态污染和并发冲突。
type generator struct {
	opt           Options
	blocked       bool
	aramggKeyBad  bool
	aramggUsedAPI bool
	mayhemFresh   int
	am            arammetaState
	cd            cdCatalog
	httpc         *http.Client
	httpcSlow     *http.Client
}

func newGenerator(o Options) *generator {
	if o.Light <= 0 {
		o.Light = 20 * time.Hour
	}
	if o.Heavy <= 0 {
		o.Heavy = 72 * time.Hour
	}
	fast, slow := newHTTPClients()
	return &generator{
		opt:       o,
		httpc:     fast,
		httpcSlow: slow,
	}
}

// Run 生成一次推荐库: 抓取 → 组装 → 校验(硬错误不写) → (自更新时)和现有库比覆盖 → 先写临时文件、回读校验再替换。
// 生成过程中的致命错误用 panic 抛出, 在这里转成 error(运行时是独立子进程, 崩了也不影响托盘程序)
func Run(o Options) error {
	return newGenerator(o).run()
}

func (g *generator) run() (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("生成中断: %v", r)
		}
		if err == nil && g.blocked {
			err = errBlocked
		}
	}()
	_ = os.MkdirAll(g.opt.Cache, 0o755)
	_ = os.MkdirAll(filepath.Join(g.opt.Out, "assets", "augicons"), 0o755)
	g.pruneCache(14 * 24 * time.Hour)

	var versions []string
	must(g.fetchJSON(ddBase+"api/versions.json", &versions))
	if len(versions) == 0 {
		return fmt.Errorf("Data Dragon 版本表为空")
	}
	ver := versions[0]
	log.Printf("Data Dragon 版本 %s", ver)

	db := &outDB{Version: 2, GenVer: GenVersion, Generated: time.Now().Format("2006-01-02T15:04:05"), DDragon: ver,
		Items: map[string]*outItem{}, Runes: map[string]*outRune{}, Styles: map[string]*outRune{},
		Spells: map[string]*outSpell{}, Augments: map[string]*outAug{}, Champions: map[string]*outChamp{},
		Sources: map[string]string{
			"tiers":  "iesdev aram_mayhem(海克斯大乱斗)",
			"builds": "iesdev champion_builds(极地大乱斗 ARAM 450)",
			"mayhem": "OP.GG 海克斯大乱斗(ARAM_MAYHEM) 装备统计",
			"static": "Data Dragon " + ver + " / CommunityDragon / aramgg",
		}}

	g.buildItems(db, ver)
	g.buildRunes(db, ver)
	g.buildSpells(db, ver)
	champs := g.loadChampions(ver)
	augIDs := g.buildAugments(db)
	g.markAugChanges(db)
	g.buildChampions(db, champs, augIDs)
	if g.blocked {
		return errBlocked
	}
	if n, note := g.buildCombos(db); n > 0 {
		db.Sources["combos"] = "arammayhem.com 社区组合(CC BY 4.0)"
		db.Meta["combos"] = &outMeta{Note: "Data: arammayhem.com (CC BY 4.0) — " + note}
	} else {
		log.Printf("社区组合不可用: %s", note)
	}

	// 自洽性校验: 硬错误不写库
	errs, report := validateDB(db)
	if g.opt.Guard {
		if why := g.coverageRegression(db); why != "" {
			errs = append(errs, why)
		}
	}
	if g.opt.Only == "" {
		writeReport(g.opt.Out, report)
	}
	if len(errs) > 0 {
		for i, e := range errs {
			if i < 50 {
				log.Printf("  校验失败: %s", e)
			}
		}
		return fmt.Errorf("推荐库校验失败 %d 项, 没有写 reco_db.json(报告 db_report.md)", len(errs))
	}
	log.Printf("推荐库校验通过; 体检报告 db_report.md")
	if g.opt.Only != "" {
		log.Printf("只生成了部分英雄(-only), 不写库")
		return nil
	}

	// 写 DB(序列化失败绝不能写出空库)
	b, err := json.Marshal(db)
	must(err)
	must(CommitFile(filepath.Join(g.opt.Out, "reco_db.json"), b))
	log.Printf("OK reco_db.json %d KB: %d 英雄 / %d 装备 / %d 强化 (统计 %s %s)",
		len(b)/1024, len(db.Champions), len(db.Items), len(db.Augments), db.Patch, db.StatsDate)
	return nil
}

// CommitFile 写入并替换推荐库: 写同目录临时文件 → 刷盘 → 回读比对 → 现有正式文件是完好的 JSON 才复制成 .prev
// (坏的不覆盖上一份好备份) → 临时文件直接改名覆盖正式文件(正式文件任何时刻都在)。
// 读取方(运行时)遇到坏的正式文件会退回 .prev, 再退回内置库
func CommitFile(path string, b []byte) error {
	tmp, err := atomicfile.WriteTemp(path, b, true)
	if err != nil {
		return err
	}
	if back, err := os.ReadFile(tmp); err != nil || !bytes.Equal(back, b) {
		_ = os.Remove(tmp)
		return fmt.Errorf("临时文件回读不一致")
	}
	if old, err := os.ReadFile(path); err == nil && dbLooksComplete(old) {
		if err := atomicfile.Write(path+".prev", old); err != nil {
			log.Printf("备份旧库失败(继续替换): %v", err)
		}
	}
	if err := atomicfile.Replace(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换失败: %v", err)
	}
	return nil
}

// dbLooksComplete 现有正式库值得留作备份: 版本对、英雄和装备齐(只是合法 JSON 不够)
func dbLooksComplete(b []byte) bool {
	var h struct {
		Version   int                        `json:"version"`
		GenVer    int                        `json:"genVer"`
		Champions map[string]json.RawMessage `json:"champions"`
		Items     map[string]json.RawMessage `json:"items"`
	}
	return json.Unmarshal(b, &h) == nil && h.Version == 2 && h.GenVer > 0 && len(h.Champions) >= 100 && len(h.Items) >= 100
}

// coverageRegression 自更新的回退保护: 同一 Data Dragon 版本下, 某个来源的覆盖比现有库掉了一半以上 → 多半是站点改版/解析失效
// (换版本时不比: 新补丁初期数据少是正常的)
func (g *generator) coverageRegression(db *outDB) string {
	b, err := os.ReadFile(filepath.Join(g.opt.Out, "reco_db.json"))
	if err != nil { // 上次替换到一半被打断时正式文件可能不在, 用 .prev 当基线
		if b, err = os.ReadFile(filepath.Join(g.opt.Out, "reco_db.json.prev")); err != nil {
			return ""
		}
	}
	var old outDB
	if json.Unmarshal(b, &old) != nil || old.DDragon != db.DDragon {
		return ""
	}
	cur := patchMinor(db.DDragon)
	count := func(d *outDB) (may, mayCur, wr, cn, tw, cb int) {
		for _, c := range d.Champions {
			if c == nil {
				continue
			}
			for _, v := range c.Variants {
				if v != nil && v.Mode == "mayhem" {
					may++
					if v.Patch == "" || v.Patch == cur {
						mayCur++
					}
				}
			}
			if len(c.AWR) > 0 {
				wr++
			}
			if c.CNWR > 0 {
				cn++
			}
			if len(c.MWR) > 0 {
				tw++
			}
			cb += len(c.Combos)
		}
		return
	}
	om, omCur, ow, oc, ot, ob := count(&old)
	nm, _, nw, nc, nt, nb := count(db)
	var bad []string
	if nm*2 < om {
		bad = append(bad, fmt.Sprintf("海克斯实战出装 %d→%d", om, nm))
	} else if omCur > 0 && g.mayhemFresh*2 < omCur {
		bad = append(bad, fmt.Sprintf("海克斯实战出装新抓 %d→%d(全部沿用旧库)", omCur, g.mayhemFresh))
	}
	if nw*2 < ow {
		bad = append(bad, fmt.Sprintf("海克斯胜率 %d→%d", ow, nw))
	}
	if nc*2 < oc {
		bad = append(bad, fmt.Sprintf("国服英雄胜率 %d→%d", oc, nc))
	}
	if nt*2 < ot {
		bad = append(bad, fmt.Sprintf("台服海克斯胜率 %d→%d", ot, nt))
	}
	if nb*2 < ob {
		bad = append(bad, fmt.Sprintf("社区组合 %d→%d", ob, nb))
	}
	if len(db.Augments)*5 < len(old.Augments)*4 || len(db.Items)*5 < len(old.Items)*4 {
		bad = append(bad, fmt.Sprintf("海克斯 %d→%d 装备 %d→%d", len(old.Augments), len(db.Augments), len(old.Items), len(db.Items)))
	}
	if len(bad) == 0 {
		return ""
	}
	return "同一补丁内覆盖骤降(多半是来源站点改版): " + strings.Join(bad, ", ")
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
