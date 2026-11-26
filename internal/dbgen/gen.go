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
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// GenVersion 生成规则版本: 库的字段含义/估计模型/口径变了就 +1。运行时只加载同版本的外部库
// (旧程序不会误用新规则生成的库, 新程序也不会用旧规则的库)
const GenVersion = 6

// Options 生成参数
type Options struct {
	Out     string        // 输出根目录: reco_db.json、db_report.md、assets/augmap.json、assets/augicons/
	Cache   string        // 原始响应缓存目录
	Refresh bool          // 忽略缓存强制重新下载
	Only    string        // 只生成这些英雄 id(逗号分隔, 调试用; 设了就不写库)
	Light   time.Duration // 轻量源(aramgg/iesdev 档位与胜率、版本表)缓存有效期
	Heavy   time.Duration // 重源(OP.GG 页面、iesdev 450 出装、ddragon/cdragon 静态)缓存有效期
	Guard   bool          // 自更新: 和现有库比, 同一补丁内某来源覆盖掉一半以上就拒绝(多半是站点改版)
	// aramgg 官方数据 API 的 Key(开发者后台生成, 免费每天 200 额度, 同步 173 个英雄约 175)。
	// 有 Key 就走官方接口 data.dtodo.cn/api/v1; 没有或 Key 失效/额度用完就用网站公开的数据文件
	AramggKey string
}

var opt Options

// errBlocked 源站限流/拒绝: 本次立刻停, 不重试
var errBlocked = fmt.Errorf("源站限流或拒绝访问(429/403), 本次停止更新")

var blocked bool

const (
	iesBase   = "https://data.v2.iesdev.com/api/v1/query_objects/prod/lol/"
	ddBase    = "https://ddragon.leagueoflegends.com/"
	cdBase    = "https://raw.communitydragon.org/latest/game/assets/ux/"
	aramggJS  = "https://aramgg.com/data/aram-mayhem-augments.zh_cn.json"
	opggBase  = "https://op.gg/lol/modes/aram-mayhem/"
	aramggAPI = "https://data.dtodo.cn/api/v1/zh-CN/data/"
)

// ---------- 下载 + 缓存 ----------

var httpc = func() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone() // 保留默认的代理/超时设置, 只换拨号
	t.DialContext = dialAltDNS
	return &http.Client{Timeout: 30 * time.Second, Transport: t}
}()

// httpcSlow arammeta 在 GitHub Pages 上, 从国内服务器下载很慢(2026-10-17 阿里云上海: tier-list 压缩后 211KB 要 2.5 秒,
// 不压缩 30 秒下不完), 单个请求放宽到 2 分钟
var httpcSlow = &http.Client{Timeout: 2 * time.Minute, Transport: httpc.Transport}

// iesdev(Blitz 数据接口, Bunny CDN)在国内解析成 127.0.0.1: 2026-10-15 在阿里云上海实测, 系统 DNS、223.5.5.5、
// 119.29.29.29、8.8.8.8、国内 DoH 都是这样; 用 Quad9(不带客户端网段)解析能拿到真实边缘节点, 直连正常。
// 只对这个主机、且系统解析没有可用地址时才改用备用 DNS(走代理时拨的是代理地址, 不会进这里)
var (
	altDNSHosts   = map[string]bool{"data.v2.iesdev.com": true}
	altDNSServers = []string{"9.9.9.9:53", "149.112.112.112:53"}
)

func dialAltDNS(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || !altDNSHosts[host] {
		return d.DialContext(ctx, network, addr)
	}
	usable := func(ip net.IP) bool { return !ip.IsLoopback() && !ip.IsUnspecified() }
	if ips, err := net.DefaultResolver.LookupIPAddr(ctx, host); err == nil {
		for _, ip := range ips {
			if usable(ip.IP) {
				return d.DialContext(ctx, network, addr)
			}
		}
	}
	var last error
	for _, srv := range altDNSServers {
		r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, nw, _ string) (net.Conn, error) {
			return d.DialContext(ctx, nw, srv)
		}}
		ips, err := r.LookupIPAddr(ctx, host)
		if err != nil {
			last = err
			continue
		}
		for _, ip := range ips {
			if !usable(ip.IP) {
				continue
			}
			c, err := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			if err == nil {
				return c, nil
			}
			last = err
		}
	}
	return nil, fmt.Errorf("%s: 本机 DNS 只给了回环地址, 备用 DNS 也连不上: %v", host, last)
}

// maxBody 单个响应的上限(最大的是 Data Dragon 的装备/英雄表, 几 MB)
const maxBody = 32 << 20

func fetch(url string) ([]byte, error) { return fetchH(url, nil) }

// errAramggAPI aramgg 官方接口拒绝(Key 无效 401 / 额度或频率 429): 退回公开数据文件, 不算整体被封
var errAramggAPI = fmt.Errorf("aramgg 官方接口拒绝(Key 无效或额度用完)")

// errArammetaBlocked arammeta 拒绝(429/403): 只停这一个来源, 不算整体被封
var errArammetaBlocked = fmt.Errorf("arammeta 拒绝访问")

func fetchH(url string, hdr map[string]string) ([]byte, error) {
	sum := sha1.Sum([]byte(url))
	p := filepath.Join(opt.Cache, hex.EncodeToString(sum[:8]))
	if !opt.Refresh {
		if st, err := os.Stat(p); err == nil && time.Since(st.ModTime()) < maxAgeFor(url) && time.Since(st.ModTime()) >= 0 {
			return os.ReadFile(p)
		}
	}
	if blocked {
		return nil, errBlocked
	}
	var last error
	for try := 0; try < 3; try++ {
		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("User-Agent", "Mozilla/5.0 (HexKit gendb)")
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		cli := httpc
		if strings.HasPrefix(url, arammetaBase) {
			cli = httpcSlow
		}
		resp, err := cli.Do(req)
		if err != nil {
			last = err
			time.Sleep(time.Duration(try+1) * time.Second)
			continue
		}
		b, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
		resp.Body.Close()
		if resp.StatusCode == 404 {
			return nil, fmt.Errorf("404 %s", url)
		}
		if strings.HasPrefix(url, aramggAPI) && (resp.StatusCode == 401 || resp.StatusCode == 429) {
			log.Printf("aramgg 官方接口 HTTP %d(剩余额度 %s), 改用公开数据文件", resp.StatusCode, resp.Header.Get("x-credits-remaining"))
			return nil, errAramggAPI
		}
		if strings.HasPrefix(url, arammetaBase) && (resp.StatusCode == 429 || resp.StatusCode == 403) {
			log.Printf("arammeta 拒绝 HTTP %d, 本次不再请求它(其它来源照常)", resp.StatusCode)
			return nil, errArammetaBlocked
		}
		if resp.StatusCode == 429 || resp.StatusCode == 403 {
			blocked = true
			log.Printf("源站拒绝 HTTP %d %s(Retry-After=%q), 本次停止", resp.StatusCode, url, resp.Header.Get("Retry-After"))
			return nil, errBlocked
		}
		if resp.StatusCode != 200 {
			last = fmt.Errorf("HTTP %d %s", resp.StatusCode, url)
			time.Sleep(time.Duration(try+1) * time.Second)
			continue
		}
		if rerr != nil { // 读到一半断了: 不能把半份内容当成功(更不能进缓存)
			last = fmt.Errorf("读取 %s: %v", url, rerr)
			time.Sleep(time.Duration(try+1) * time.Second)
			continue
		}
		if len(b) > maxBody {
			return nil, fmt.Errorf("响应超过 %d MB: %s", maxBody>>20, url)
		}
		_ = writeFile(p, b, false)
		if strings.HasPrefix(url, iesBase) {
			time.Sleep(150 * time.Millisecond) // 对 iesdev 客气点
		}
		if strings.HasPrefix(url, opggBase) {
			time.Sleep(500 * time.Millisecond) // 网页比接口重, 更慢一点
		}
		if strings.HasPrefix(url, aramggAPI) {
			time.Sleep(1100 * time.Millisecond) // 官方接口每个 Key 每分钟 60 次
		}
		if strings.HasPrefix(url, arammetaBase) {
			time.Sleep(250 * time.Millisecond)
		}
		return b, nil
	}
	return nil, last
}

func fetchJSON(url string, v any) error {
	b, err := fetch(url)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		dropCache(url) // 坏内容不留在缓存里等过期
		return err
	}
	return nil
}

// dropCache 删掉某个地址的缓存(内容解析失败时调用)
func dropCache(url string) {
	sum := sha1.Sum([]byte(url))
	_ = os.Remove(filepath.Join(opt.Cache, hex.EncodeToString(sum[:8])))
}

// maxAgeFor 按来源分档的缓存有效期: 统计页/静态数据变化慢, 胜率/档位每天更新
func maxAgeFor(url string) time.Duration {
	switch {
	case strings.HasPrefix(url, opggBase), strings.Contains(url, "champion_builds"),
		strings.HasPrefix(url, ddBase+"cdn/"), strings.HasPrefix(url, cdBase):
		return opt.Heavy
	}
	return opt.Light
}

// ---------- 输出结构(reco_db.json v2) ----------

type outItem struct {
	Name  string   `json:"name"`
	Gold  int      `json:"gold"`
	Tags  []string `json:"tags"`
	Desc  string   `json:"desc"`
	Boots bool     `json:"boots,omitempty"`
	Final bool     `json:"final,omitempty"` // 成装(可进推荐)
	Canon string   `json:"canon,omitempty"` // 变体 → 规范 id(如 ARAM 专属版本)
	From  []string `json:"from,omitempty"`  // 合成材料(局内判断已有小件、还差多少钱)
}

type outRune struct {
	Name  string `json:"name"`
	Icon  string `json:"icon"`
	Style int    `json:"style,omitempty"`
	Desc  string `json:"desc,omitempty"`
}

type outSpell struct {
	Name  string `json:"name"`
	Image string `json:"image"`
}

type outAug struct {
	Name    string `json:"name"`
	Rarity  string `json:"rarity"` // silver/gold/prismatic
	Tier    int    `json:"tier,omitempty"`
	Desc    string `json:"desc"`
	Icon    string `json:"icon,omitempty"`    // assets 相对路径, 空 = 无图标
	IconKey string `json:"iconKey,omitempty"` // 共用图标的强化 iconKey 相同(识别时无法区分)
	// 描述里【】点名的装备(规范成装 id; 点名的是小件则展开成用它合成的成装), 如 升级：中娅 → 中娅沙漏
	Items []string `json:"items,omitempty"`
	// 版本变化(和上一份库比, 见 markAugChanges): 第一次出现的版本 / 描述最近一次变化的版本
	Since   string `json:"since,omitempty"`
	Changed string `json:"changed,omitempty"`
	// 选取轮次修正(finishStage): 第 1~4 屏相对平均的胜率偏差 / 各屏选取占比(重新居中用)
	Stage    *[4]float64 `json:"stage,omitempty"`
	StageW   *[4]float64 `json:"stageW,omitempty"`
	StageP   string      `json:"stageP,omitempty"`   // 分轮数据的统计版本
	StageOld bool        `json:"stageOld,omitempty"` // 新版本数据不够、沿用上个版本的(已减半, 再沿用不再减)
	Src      string      `json:"src,omitempty"`      // cdragon = 只在游戏文件里(aramgg 列表还没有), 没有描述
}

type statRow struct {
	IDs   []string `json:"items"`
	Games int      `json:"games"`
	PR    float64  `json:"pr"`
	WR    float64  `json:"wr"`
}

type outVariant struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Tags     string            `json:"tags"`
	Mode     string            `json:"mode,omitempty"`     // "mayhem" = 海克斯大乱斗队列统计(OP.GG); 空 = 极地大乱斗 450
	Patch    string            `json:"patch,omitempty"`    // mayhem: 统计版本; 新版本样本不够时沿用上个版本的(界面标出版本)
	SpellSrc string            `json:"spellSrc,omitempty"` // 召唤师技能来源: mayhem / 450(借用)
	SkillSrc string            `json:"skillSrc,omitempty"` // 技能加点来源: mayhem / 450(借用)
	Games    int               `json:"games"`
	PR       float64           `json:"pr"`
	WR       float64           `json:"wr"`
	Core     []statRow         `json:"core"`
	Next     []statRow         `json:"next,omitempty"` // 核心三件后第四件候选
	Situ     []statRow         `json:"situ"`           // 情境成装(按出场率)
	Boots    []statRow         `json:"boots"`
	Spells   []statRow         `json:"spells"`
	Skills   *outSkills        `json:"skills,omitempty"`
	Runes    *outRunes         `json:"runes,omitempty"`
	Start    []statRow         `json:"start,omitempty"`
	extra    map[string]string `json:"-"`
}

type outSkills struct {
	Order []int   `json:"order"`
	Games int     `json:"games"`
	WR    float64 `json:"wr"`
}

type outRunes struct {
	Primary   int     `json:"primary"`
	Keystone  int     `json:"keystone"`
	Perks     []int   `json:"perks"`
	Secondary int     `json:"secondary"`
	SPerks    []int   `json:"sperks"`
	Shards    []int   `json:"shards"` // 进攻/灵活/防御
	PR        float64 `json:"pr"`
	WR        float64 `json:"wr"`
}

type outFeat struct {
	AP   float64 `json:"ap"`   // 伤害中魔法占比
	AD   float64 `json:"ad"`   // 物理占比
	True float64 `json:"true"` // 真伤占比
	Heal float64 `json:"heal"` // 回复(自疗+治疗队友+护盾队友) 百分位 0..1
	CC   float64 `json:"cc"`   // 控制 百分位
	Tank float64 `json:"tank"` // 承伤+减免 百分位
}

type outChamp struct {
	Name     string         `json:"name"`
	Title    string         `json:"title"`
	Key      string         `json:"key"`
	Class    string         `json:"class"`
	Tags     []string       `json:"tags"`
	Dmg      string         `json:"dmg"`
	Tier     int            `json:"tier,omitempty"` // 海克斯大乱斗 英雄 tier 1..5
	ARAMWR   float64        `json:"aramWr,omitempty"`
	ARAMGame int            `json:"aramGames,omitempty"`
	Feat     outFeat        `json:"feat"`
	Variants []*outVariant  `json:"variants"`
	ITier    map[string]int `json:"itier"` // 海克斯大乱斗 装备 tier
	Aug      map[string]int `json:"aug"`   // 海克斯大乱斗 强化 tier
	iesTier  int            // iesdev 原始英雄档位(只给 db_report 对照用, 不进库)
	TierSrc  string         `json:"tierSrc,omitempty"` // 英雄档位来源: cnwr = 由国服海克斯英雄胜率按固定切点推出; iesdev = 退回 iesdev
	CNWR     float64        `json:"cnwr,omitempty"`    // 国服海克斯英雄胜率(aramgg champions-stats, 来源 tencent CN)
	CNPick   float64        `json:"cnpick,omitempty"`
	// aramgg 每英雄海克斯(国服客户端上传), 见 aramgg.go
	AWR        map[string][2]float64 `json:"awr,omitempty"`      // 本英雄各海克斯 [历史胜率, 局数](≥255 局才有)
	AMean      float64               `json:"amean,omitempty"`    // 本英雄所有海克斯按局数加权的平均胜率(同一来源, 估计模型的基线)
	AWRPatch   string                `json:"awrPatch,omitempty"` // 这个英雄多数海克斯胜率的统计版本
	AWRMinor   map[string]string     `json:"awrMinor,omitempty"` // 版本和多数不同的海克斯 → 它的版本(界面标出来)
	awrPatchOf map[string]string     // 每条胜率的版本(finishAramgg 检查用)
	Trios      []outTrio             `json:"trios,omitempty"` // 本英雄胜率最高的三海克斯组合(只有前 5 组, ≥151 局)
	// arammeta 台服每英雄海克斯(还原后的原始值), 见 arammeta.go
	MWR      map[string][2]float64 `json:"mwr,omitempty"`      // [原始胜率, 局数]
	MMean    float64               `json:"mmean,omitempty"`    // 同一批记录按局数加权的英雄均值
	MPrevMix float64               `json:"mprevmix,omitempty"` // 混入上个版本数据的比例(版本刚切换时 >0)
	// 合并估计(augmodel.go): 运行时直接用, 不再自己算
	AEst     map[string][2]float64 `json:"aest,omitempty"`     // [估计胜率, 不确定度 sd]
	ABase    float64               `json:"abase,omitempty"`    // 英雄基准(估计 = 基准 + 加成)
	ABaseSrc string                `json:"abaseSrc,omitempty"` // 基准来源 cnwr / aramgg / arammeta
	// 社区组合(arammayhem.com, CC BY 4.0), 见 combos.go
	Combos []outCombo `json:"combos,omitempty"`
}

// outMeta 一个数据来源的版本与口径(界面注脚、db_report 用)
type outMeta struct {
	Patch string `json:"patch,omitempty"`
	Date  string `json:"date,omitempty"`
	Note  string `json:"note"`
}

type outTrio struct {
	IDs []string `json:"ids"`
	WR  float64  `json:"wr"`
	N   int      `json:"n"`
}

type outDB struct {
	Version   int                  `json:"version"`
	GenVer    int                  `json:"genVer"` // 生成规则版本(GenVersion)
	Generated string               `json:"generated_at"`
	Patch     string               `json:"patch"`      // 统计数据版本
	DDragon   string               `json:"ddragon"`    // 静态资源版本
	StatsDate string               `json:"stats_date"` // iesdev 统计日期
	Sources   map[string]string    `json:"sources"`
	Items     map[string]*outItem  `json:"items"`
	Runes     map[string]*outRune  `json:"runes"`
	Styles    map[string]*outRune  `json:"styles"`
	Spells    map[string]*outSpell `json:"spells"`
	Augments  map[string]*outAug   `json:"augments"`
	Champions map[string]*outChamp `json:"champions"` // key = 英雄数字 id
	// 海克斯估计模型(见 aramgg.go finishAramgg): 先验 = 英雄均值 + AugTierOff[iesdev 本英雄档位]; 收缩强度 AugK
	AugTierOff    map[string]float64  `json:"augTierOff,omitempty"`
	AugK          float64             `json:"augK,omitempty"`
	AugWRPatch    string              `json:"augWrPatch,omitempty"`    // 海克斯胜率的主要统计版本
	AugPatchCheck string              `json:"augPatchCheck,omitempty"` // 版本混用检查结论(db_report)
	ChampTierCut  []float64           `json:"champTierCut,omitempty"`  // 英雄档位切点(国服海克斯英雄胜率)
	AugModel      *outAugModel        `json:"augModel,omitempty"`      // 合并估计的参数(augmodel.go)
	AugTWPatch    string              `json:"augTwPatch,omitempty"`    // arammeta 统计版本
	Meta          map[string]*outMeta `json:"meta,omitempty"`          // 各来源版本与口径
	// Catalog 游戏文件(kiwi.bin)里本版本的海克斯大乱斗海克斯 id(原始目录, 排序)。下一份库和它比: 上一版有、这一版没有 = 删掉的卡;
	// Removed 累计删掉的卡(一直过滤: aramgg 新版本后还挂着删掉的卡时, 留着会进刷新卡池算期望; 游戏文件里又出现就恢复)
	Catalog []string `json:"catalog,omitempty"`
	Removed []string `json:"removed,omitempty"`
}

// ---------- 入口 ----------

// Run 生成一次推荐库: 抓取 → 组装 → 校验(硬错误不写) → (自更新时)和现有库比覆盖 → 先写临时文件、回读校验再替换。
// 生成过程中的致命错误用 panic 抛出, 在这里转成 error(运行时是独立子进程, 崩了也不影响托盘程序)
func Run(o Options) (err error) {
	opt, blocked = o, false
	aramggKeyBad, aramggUsedAPI = false, false
	if opt.Light <= 0 {
		opt.Light = 20 * time.Hour
	}
	if opt.Heavy <= 0 {
		opt.Heavy = 72 * time.Hour
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("生成中断: %v", r)
		}
		if err == nil && blocked {
			err = errBlocked
		}
	}()
	_ = os.MkdirAll(opt.Cache, 0o755)
	_ = os.MkdirAll(filepath.Join(opt.Out, "assets", "augicons"), 0o755)
	pruneCache(14 * 24 * time.Hour)

	var versions []string
	must(fetchJSON(ddBase+"api/versions.json", &versions))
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

	buildItems(db, ver)
	buildRunes(db, ver)
	buildSpells(db, ver)
	champs := loadChampions(ver)
	augIDs := buildAugments(db)
	markAugChanges(db)
	buildChampions(db, champs, augIDs)
	if blocked {
		return errBlocked
	}
	if n, note := buildCombos(db); n > 0 {
		db.Sources["combos"] = "arammayhem.com 社区组合(CC BY 4.0)"
		db.Meta["combos"] = &outMeta{Note: "Data: arammayhem.com (CC BY 4.0) — " + note}
	} else {
		log.Printf("社区组合不可用: %s", note)
	}

	// 自洽性校验: 硬错误不写库
	errs, report := validateDB(db)
	if opt.Guard {
		if why := coverageRegression(db); why != "" {
			errs = append(errs, why)
		}
	}
	if opt.Only == "" {
		writeReport(report)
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
	if opt.Only != "" {
		log.Printf("只生成了部分英雄(-only), 不写库")
		return nil
	}

	// 写 DB(序列化失败绝不能写出空库)
	b, err := json.Marshal(db)
	must(err)
	must(CommitFile(filepath.Join(opt.Out, "reco_db.json"), b))
	log.Printf("OK reco_db.json %d KB: %d 英雄 / %d 装备 / %d 强化 (统计 %s %s)",
		len(b)/1024, len(db.Champions), len(db.Items), len(db.Augments), db.Patch, db.StatsDate)
	return nil
}

// CommitFile 写入并替换推荐库: 写同目录临时文件 → 刷盘 → 回读比对 → 现有正式文件是完好的 JSON 才复制成 .prev
// (坏的不覆盖上一份好备份) → 临时文件直接改名覆盖正式文件(正式文件任何时刻都在)。
// 读取方(运行时)遇到坏的正式文件会退回 .prev, 再退回内置库
func CommitFile(path string, b []byte) error {
	tmp, err := writeTemp(path, b, true)
	if err != nil {
		return err
	}
	if back, err := os.ReadFile(tmp); err != nil || !bytes.Equal(back, b) {
		_ = os.Remove(tmp)
		return fmt.Errorf("临时文件回读不一致")
	}
	if old, err := os.ReadFile(path); err == nil && dbLooksComplete(old) {
		if err := writeFile(path+".prev", old, true); err != nil {
			log.Printf("备份旧库失败(继续替换): %v", err)
		}
	}
	if err := os.Rename(tmp, path); err != nil {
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

// WriteFileAtomic 写同目录临时文件、刷盘后改名覆盖(读的人只会看到旧的或完整的新的)
func WriteFileAtomic(path string, b []byte) error { return writeFile(path, b, true) }

func writeFile(path string, b []byte, sync bool) error {
	tmp, err := writeTemp(path, b, sync)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func writeTemp(path string, b []byte, sync bool) (string, error) {
	tmp := fmt.Sprintf("%s.tmp-%d", path, os.Getpid())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	_, werr := f.Write(b)
	var serr error
	if sync {
		serr = f.Sync()
	}
	cerr := f.Close()
	if werr != nil || serr != nil || cerr != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("写临时文件失败: %v %v %v", werr, serr, cerr)
	}
	return tmp, nil
}

// pruneCache 删掉太旧的缓存文件(换过几次补丁后不再用的)
func pruneCache(age time.Duration) {
	ents, err := os.ReadDir(opt.Cache)
	if err != nil {
		return
	}
	for _, e := range ents {
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > age {
			_ = os.Remove(filepath.Join(opt.Cache, e.Name()))
		}
	}
}

// coverageRegression 自更新的回退保护: 同一 Data Dragon 版本下, 某个来源的覆盖比现有库掉了一半以上 → 多半是站点改版/解析失效
// (换版本时不比: 新补丁初期数据少是正常的)
func coverageRegression(db *outDB) string {
	b, err := os.ReadFile(filepath.Join(opt.Out, "reco_db.json"))
	if err != nil { // 上次替换到一半被打断时正式文件可能不在, 用 .prev 当基线
		if b, err = os.ReadFile(filepath.Join(opt.Out, "reco_db.json.prev")); err != nil {
			return ""
		}
	}
	var old outDB
	if json.Unmarshal(b, &old) != nil || old.DDragon != db.DDragon {
		return ""
	}
	count := func(d *outDB) (may, wr, cn, tw, cb int) {
		for _, c := range d.Champions {
			if c == nil {
				continue
			}
			for _, v := range c.Variants {
				if v != nil && v.Mode == "mayhem" {
					may++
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
	om, ow, oc, ot, ob := count(&old)
	nm, nw, nc, nt, nb := count(db)
	var bad []string
	if nm*2 < om {
		bad = append(bad, fmt.Sprintf("海克斯实战出装 %d→%d", om, nm))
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

// ---------- 装备 ----------

type ddItem struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Plaintext   string `json:"plaintext"`
	Gold        struct {
		Total       int  `json:"total"`
		Purchasable bool `json:"purchasable"`
	} `json:"gold"`
	Tags             []string           `json:"tags"`
	Maps             map[string]bool    `json:"maps"`
	From             []string           `json:"from"`
	Into             []string           `json:"into"`
	Stats            map[string]float64 `json:"stats"`
	RequiredChampion string             `json:"requiredChampion"`
	RequiredAlly     string             `json:"requiredAlly"`
	Consumed         bool               `json:"consumed"`
	SpecialRecipe    int                `json:"specialRecipe"` // 叠层变身装备的前身(如 炽天使之拥 ← 大天使之杖)
}

var tagMap = map[string]string{
	"Health": "hp", "Damage": "ad", "SpellDamage": "ap", "AbilityHaste": "haste", "CooldownReduction": "haste",
	"Armor": "armor", "SpellBlock": "mr", "NonbootsMovement": "ms", "AttackSpeed": "aspd",
	"ManaRegen": "mana", "Mana": "mana", "OnHit": "onhit", "CriticalStrike": "crit",
	"ArmorPenetration": "armpen", "MagicPenetration": "mpen", "Active": "active",
	"LifeSteal": "vamp", "SpellVamp": "vamp", "Tenacity": "tenacity", "Aura": "aura", "Slow": "slow",
	"HealthRegen": "hpregen", "Boots": "boots",
}

var statMap = map[string]string{
	"FlatHPPoolMod": "hp", "FlatPhysicalDamageMod": "ad", "FlatMagicDamageMod": "ap",
	"FlatArmorMod": "armor", "FlatSpellBlockMod": "mr", "PercentAttackSpeedMod": "aspd",
	"FlatCritChanceMod": "crit", "PercentLifeStealMod": "vamp", "FlatMPPoolMod": "mana",
}

var descKW = []struct {
	re  *regexp.Regexp
	tag string
}{
	{regexp.MustCompile(`重伤`), "grievous"},
	{regexp.MustCompile(`治疗和护盾强度|治疗与护盾强度`), "healshield"},
	{regexp.MustCompile(`护盾`), "shield"},
	{regexp.MustCompile(`穿甲|护甲穿透`), "armpen"},
	{regexp.MustCompile(`法术穿透|魔法穿透|无视目标\s*\d+%\s*的\s*魔法抗性`), "mpen"},
	{regexp.MustCompile(`凝滞|无敌`), "stasis"},
	{regexp.MustCompile(`韧性`), "tenacity"},
	{regexp.MustCompile(`全能吸血|生命偷取`), "vamp"},
	{regexp.MustCompile(`减速`), "slow"},
	{regexp.MustCompile(`攻击特效|命中时`), "onhit"},
	{regexp.MustCompile(`(目标|敌人|敌方英雄)(的)?\s*(最大|当前|已损失)生命值|\d+%\s*最大生命值的(魔法|物理|真实)伤害|敌方英雄的额外生命值`), "pctdmg"},
	{regexp.MustCompile(`护甲降低|降低.{0,6}护甲|护甲削减`), "armpen"},
	{regexp.MustCompile(`法术护盾|魔法护盾`), "spellshield"},
}

var tagRE = regexp.MustCompile(`<[^>]+>`)
var spaceRE = regexp.MustCompile(`\s+`)

var iconRE = regexp.MustCompile(`%i:[A-Za-z]+%`)

func plain(s string) string {
	s = strings.ReplaceAll(s, "<br>", " ")
	s = iconRE.ReplaceAllString(s, "") // 游戏内图标占位符, 如 %i:scaleAD%
	s = tagRE.ReplaceAllString(s, " ")
	return strings.TrimSpace(spaceRE.ReplaceAllString(s, " "))
}

func onMap12(it *ddItem) bool {
	return it.Maps["12"] && it.Gold.Purchasable && it.Gold.Total > 0 && it.RequiredChampion == "" &&
		it.RequiredAlly == "" && !it.Consumed
}

func buildItems(db *outDB, ver string) {
	var raw struct {
		Data map[string]*ddItem `json:"data"`
	}
	must(fetchJSON(ddBase+"cdn/"+ver+"/data/zh_CN/item.json", &raw))
	// 规范 id: 同名装备优先用基础 id(4 位), 其次 ARAM 专属变体(12xxxx); 77xxxx 是另一套旧版商店, 只做别名
	byName := map[string][]string{}
	for id, it := range raw.Data {
		if onMap12(it) {
			byName[it.Name] = append(byName[it.Name], id)
		}
	}
	rank := func(id string) int {
		switch {
		case len(id) <= 4:
			return 0
		case strings.HasPrefix(id, "12"):
			return 1
		case strings.HasPrefix(id, "77"):
			return 9
		}
		return 5
	}
	canon := map[string]string{}
	for _, ids := range byName {
		sort.Slice(ids, func(a, b int) bool {
			if rank(ids[a]) != rank(ids[b]) {
				return rank(ids[a]) < rank(ids[b])
			}
			return ids[a] < ids[b]
		})
		for _, id := range ids {
			canon[id] = ids[0]
		}
	}
	for id, it := range raw.Data {
		if !onMap12(it) {
			continue
		}
		tags := map[string]bool{}
		for _, t := range it.Tags {
			if m, ok := tagMap[t]; ok {
				tags[m] = true
			}
		}
		for s, v := range it.Stats {
			if m, ok := statMap[s]; ok && v != 0 {
				tags[m] = true
			}
		}
		desc := plain(it.Description)
		for _, kw := range descKW {
			if kw.re.MatchString(desc) {
				tags[kw.tag] = true
			}
		}
		boots := tags["boots"]
		delete(tags, "boots")
		// 成装: 不能再合成(或只能合成进本地图买不到的), 且 >= 2000 金; 二级鞋例外
		final := true
		for _, into := range it.Into {
			if x := raw.Data[into]; x != nil && onMap12(x) {
				final = false
			}
		}
		if boots {
			final = final && len(it.From) > 0
		} else if it.Gold.Total < 2000 {
			final = false
		}
		if rank(id) == 9 {
			final = false
		}
		var tl []string
		for t := range tags {
			tl = append(tl, t)
		}
		sort.Strings(tl)
		o := &outItem{Name: it.Name, Gold: it.Gold.Total, Tags: tl, Desc: truncRunes(desc, 90),
			Boots: boots, Final: final, From: it.From}
		if c := canon[id]; c != id {
			o.Canon = c
			o.Final = false
		}
		db.Items[id] = o
	}
	// 叠满层后变身的装备(炽天使之拥/魔切/末日寒冬等)商店里买不到, 局内出现时按前身算「已有」,
	// 否则会被当成没见过的装备, 还会重新推荐前身
	alias := 0
	for id, it := range raw.Data {
		if db.Items[id] != nil || it.SpecialRecipe == 0 || !it.Maps["12"] {
			continue
		}
		src := strconv.Itoa(it.SpecialRecipe)
		base := db.Items[src]
		if base == nil {
			continue
		}
		c := src
		if base.Canon != "" {
			c = base.Canon
		}
		db.Items[id] = &outItem{Name: it.Name, Gold: base.Gold, Tags: base.Tags, Desc: truncRunes(plain(it.Description), 90), Canon: c}
		alias++
	}
	n := 0
	for _, it := range db.Items {
		if it.Final {
			n++
		}
	}
	log.Printf("装备: 嚎哭深渊可购 %d 件, 其中成装 %d 件, 变身装备别名 %d 件", len(db.Items)-alias, n, alias)
}

func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// ---------- 符文 / 召唤师技能 ----------

func buildRunes(db *outDB, ver string) {
	var styles []struct {
		ID    int    `json:"id"`
		Name  string `json:"name"`
		Icon  string `json:"icon"`
		Slots []struct {
			Runes []struct {
				ID        int    `json:"id"`
				Name      string `json:"name"`
				Icon      string `json:"icon"`
				ShortDesc string `json:"shortDesc"`
			} `json:"runes"`
		} `json:"slots"`
	}
	must(fetchJSON(ddBase+"cdn/"+ver+"/data/zh_CN/runesReforged.json", &styles))
	for _, s := range styles {
		db.Styles[strconv.Itoa(s.ID)] = &outRune{Name: s.Name, Icon: "img:" + s.Icon}
		for _, sl := range s.Slots {
			for _, r := range sl.Runes {
				db.Runes[strconv.Itoa(r.ID)] = &outRune{Name: r.Name, Icon: "img:" + r.Icon, Style: s.ID,
					Desc: truncRunes(plain(r.ShortDesc), 80)}
			}
		}
	}
	// 属性碎片(ddragon 没有), 图标走 CommunityDragon
	shards := map[int][2]string{
		5008: {"适应之力", "statmodsadaptiveforceicon"}, 5005: {"攻击速度", "statmodsattackspeedicon"},
		5007: {"技能急速", "statmodscdrscalingicon"}, 5010: {"移动速度", "statmodsmovementspeedicon"},
		5001: {"成长生命值", "statmodshealthscalingicon"}, 5011: {"生命值", "statmodshealthplusicon"},
		5013: {"韧性与减速抗性", "statmodstenacityicon"}, 5002: {"护甲", "statmodsarmoricon"},
		5003: {"魔法抗性", "statmodsmagicresicon"},
	}
	for id, s := range shards {
		db.Runes[strconv.Itoa(id)] = &outRune{Name: s[0], Icon: "cd:" + s[1] + ".png"}
	}
}

func buildSpells(db *outDB, ver string) {
	var raw struct {
		Data map[string]struct {
			Key   string `json:"key"`
			Name  string `json:"name"`
			Image struct {
				Full string `json:"full"`
			} `json:"image"`
		} `json:"data"`
	}
	must(fetchJSON(ddBase+"cdn/"+ver+"/data/zh_CN/summoner.json", &raw))
	for _, s := range raw.Data {
		db.Spells[s.Key] = &outSpell{Name: s.Name, Image: s.Image.Full}
	}
}

// ---------- 英雄静态 ----------

type ddChamp struct {
	ID    string   `json:"id"`  // 英文 key, 如 Neeko
	Key   string   `json:"key"` // 数字 id
	Name  string   `json:"name"`
	Title string   `json:"title"`
	Tags  []string `json:"tags"`
	Info  struct {
		Attack, Defense, Magic int
	} `json:"info"`
}

func loadChampions(ver string) map[string]*ddChamp {
	var raw struct {
		Data map[string]*ddChamp `json:"data"`
	}
	must(fetchJSON(ddBase+"cdn/"+ver+"/data/zh_CN/champion.json", &raw))
	out := map[string]*ddChamp{}
	for _, c := range raw.Data {
		out[c.Key] = c
	}
	log.Printf("英雄: %d", len(out))
	return out
}

// ---------- 海克斯强化 ----------

type aramggAug struct {
	ID          int    `json:"id"`
	DisplayName string `json:"displayName"`
	Description string `json:"description"`
	Tooltip     string `json:"tooltip"`
	Enabled     bool   `json:"enabled"`
	IconLarge   string `json:"iconLarge"`
	Rarity      int    `json:"rarity"`
}

func buildAugments(db *outDB) map[string]bool {
	var lib map[string]*aramggAug
	must(fetchJSON(aramggJS, &lib))
	var tiers struct {
		Data []struct {
			AugmentID string `json:"augment_id"`
			Patch     string `json:"patch"`
			Dt        string `json:"dt"`
			Stats     struct {
				Tier int `json:"tier"`
			} `json:"stats"`
		} `json:"data"`
	}
	must(fetchJSON(iesBase+"aram_mayhem_augments", &tiers))
	gt := map[string]int{}
	for _, t := range tiers.Data {
		gt[t.AugmentID] = t.Stats.Tier
		if db.Patch == "" {
			db.Patch, db.StatsDate = t.Patch, t.Dt
		}
	}
	iconDir := filepath.Join(opt.Out, "assets", "augicons")
	_ = os.MkdirAll(iconDir, 0o755)
	keep := map[string]bool{}
	ic := newAugIcons(iconDir)
	enabled := map[string]bool{}
	augmap := map[string]map[string]string{}
	// 先算游戏文件目录和删卡集合: 已经被游戏文件移除/停用的卡直接跳过, 避免无谓请求图标(如 2108 主玩辅助每次 4 次 404)
	cd, cdErr := cdragonAugments()
	// 删掉的卡 = 以前累计的 + 上一份库的目录里有、这次原始目录里没有的(目录明显不完整时不新增删除)。
	// 游戏文件今天下载失败时照样按以前累计的删(否则 aramgg 还挂着的删掉的卡会回来), 目录沿用上一份的, 明天还能接着比
	removed := map[string]bool{}
	old := loadOldDB()
	if old != nil {
		for _, id := range old.Removed {
			removed[id] = true
		}
	}
	if cdErr != nil {
		log.Printf("游戏文件海克斯目录不可用(只用 aramgg 列表, 按上一份库累计的删卡 %d 张): %v", len(removed), cdErr)
		if old != nil {
			db.Catalog = old.Catalog
		}
	} else {
		for id := range cdLast.all {
			db.Catalog = append(db.Catalog, id)
		}
		sort.Strings(db.Catalog)
		if old != nil && len(old.Catalog) >= 100 {
			var add []string
			for _, id := range old.Catalog {
				if !cdLast.all[id] {
					add = append(add, id)
				}
			}
			switch {
			case len(cdLast.all) < len(old.Catalog)*85/100 || len(add) > 30:
				log.Printf("游戏文件海克斯目录 %d 张, 比上一份(%d 张)少太多或删得太多(%d), 可能没读全: 这次不认定删卡", len(cdLast.all), len(old.Catalog), len(add))
			default:
				for _, id := range add {
					removed[id] = true
				}
			}
		}
		for id := range removed {
			if cdLast.all[id] { // 又回来了(重新启用)
				delete(removed, id)
			}
		}
		for id := range cdLast.goh { // 乐队专属选择: 不管哪个来源收进来的都去掉
			removed[id] = true
		}
		for id := range cdLast.off { // 游戏文件里停用的卡(aramgg 列表可能还挂着): 不进卡池, 以后重新启用会回到 all, 下次自动恢复
			removed[id] = true
		}
	}
	for id := range removed {
		db.Removed = append(db.Removed, id)
	}
	sort.Strings(db.Removed)
	gone := applyAramggAugs(db, lib, gt, removed, enabled, augmap, keep, ic.get)
	if len(gone) > 0 {
		sort.Strings(gone)
		log.Printf("游戏文件里已经没有/不是三选一卡池的海克斯 %d 张, 去掉: %s", len(gone), strings.Join(gone, "、"))
	}
	nCD := 0
	for id, a := range cd {
		if db.Augments[id] != nil || removed[id] {
			continue
		}
		o := &outAug{Name: a.Name, Rarity: a.Rarity, Tier: gt[id], Src: "cdragon"}
		if a.Icon != "" {
			o.IconKey = strings.TrimSuffix(a.Icon, ".png")
			if err := ic.get(id, a.Icon); err == nil {
				fn := id + ".png"
				keep[fn] = true
				o.Icon = "augicons/" + fn
				augmap[id] = map[string]string{"name": a.Name, "icon": o.Icon, "rarity": a.Rarity, "iconKey": o.IconKey}
			}
		}
		db.Augments[id] = o
		enabled[id] = true
		nCD++
	}
	// 清理旧图标与废弃的 iconKey 记录
	if ents, err := os.ReadDir(iconDir); err == nil {
		for _, e := range ents {
			if !keep[e.Name()] {
				_ = os.Remove(filepath.Join(iconDir, e.Name()))
			}
		}
	}
	if ic.pruneKeys(keep) {
		must(ic.save())
	}
	b, _ := json.MarshalIndent(augmap, "", " ")
	must(writeFile(filepath.Join(opt.Out, "assets", "augmap.json"), b, false))
	nOn := 0
	for _, on := range enabled {
		if on {
			nOn++
		}
	}
	log.Printf("强化: 启用 %d 个(其中游戏文件补充 %d 个), 图标 %d 张(沿用已有的 %d 张), 全局 tier %d 条", nOn, nCD, len(keep), ic.reused, len(gt))
	return enabled
}

// applyAramggAugs 收录 aramgg 列表中启用且未从游戏文件卡池移除的海克斯; 返回被跳过(已移除)的卡名
func applyAramggAugs(db *outDB, lib map[string]*aramggAug, gt map[string]int, removed, enabled map[string]bool, augmap map[string]map[string]string, keep map[string]bool, getIcon func(id, icon string) error) []string {
	rar := map[int]string{0: "silver", 1: "gold", 2: "prismatic"}
	var gone []string
	for id, a := range lib {
		if a == nil || !a.Enabled {
			continue
		}
		r, ok := rar[a.Rarity]
		if !ok {
			continue
		}
		if removed[id] {
			gone = append(gone, a.DisplayName)
			continue
		}
		enabled[id] = true
		o := &outAug{Name: a.DisplayName, Rarity: r, Tier: gt[id], Desc: truncRunes(plain(a.Description), 140),
			Items: augItems(db, a.Description+a.Tooltip)}
		icon := strings.ToLower(a.IconLarge)
		if icon != "" {
			o.IconKey = strings.TrimSuffix(icon, ".png")
			if err := getIcon(id, icon); err == nil {
				fn := id + ".png"
				keep[fn] = true
				o.Icon = "augicons/" + fn
				augmap[id] = map[string]string{"name": a.DisplayName, "icon": o.Icon, "rarity": r, "iconKey": o.IconKey}
			} else {
				log.Printf("  强化图标缺失 %s %s: %v", id, a.DisplayName, err)
			}
		}
		db.Augments[id] = o
	}
	return gone
}

// fetchAugIcon 下载强化大图标(kiwi 目录优先, 回退 cherry), 缩到 64×64 RGBA
// augIcons 海克斯图标: 输出目录里已有这张卡的图标、图标文件名(iconKey)没变、而且没到期(30 天 + 按卡 id 错开 0~9 天), 就直接用,
// 不下载; 到期了才重新下载, 下载失败也沿用旧的; 一次生成里下载图标超过 10 分钟后, 已有的到期图标也先沿用(下次再刷)。
// 以前每天按 3 天的缓存重下: 2026-11-13 CDragon 很慢(每张 20~80 秒), 258 张缓存同时过期, 一次生成要 3 小时、超过 90 分钟上限被杀。
// 磁盘上每张图标对应哪个 iconKey 记在 assets/augicon_keys.json: 换图标时先删记录、再写图标、最后记新 key, 中途被杀下次会重下,
// 不会出现「新图标 + 旧 key」(没有这个文件时从上一份 augmap.json 起步)
type augIcons struct {
	dir     string
	keyFile string
	keys    map[string]string // 卡 id → 磁盘上这张图标的 iconKey
	reused  int
	spent   time.Duration
}

// augIconBudget 一次生成里下载图标(到期刷新)的总时间
const augIconBudget = 10 * time.Minute

func newAugIcons(dir string) *augIcons {
	a := &augIcons{dir: dir, keyFile: filepath.Join(filepath.Dir(dir), "augicon_keys.json"), keys: map[string]string{}}
	if b, err := os.ReadFile(a.keyFile); err == nil && json.Unmarshal(b, &a.keys) == nil && a.keys != nil {
		return a
	}
	a.keys = map[string]string{}
	var m map[string]map[string]string
	if b, err := os.ReadFile(filepath.Join(filepath.Dir(dir), "augmap.json")); err == nil && json.Unmarshal(b, &m) == nil {
		for id, v := range m {
			if v["iconKey"] != "" {
				a.keys[id] = v["iconKey"]
			}
		}
	}
	return a
}

func (a *augIcons) save() error {
	b, err := json.Marshal(a.keys)
	if err != nil {
		return err
	}
	return writeFile(a.keyFile, b, false)
}

func (a *augIcons) pruneKeys(keep map[string]bool) bool {
	changed := false
	for id := range a.keys {
		if !keep[id+".png"] {
			delete(a.keys, id)
			changed = true
		}
	}
	return changed
}

// get 保证输出目录里有这张卡的图标(id.png); err != nil 表示没有可用的图标
func (a *augIcons) get(id, name string) error {
	key := strings.TrimSuffix(name, ".png")
	p := filepath.Join(a.dir, id+".png")
	st, serr := os.Stat(p)
	same := serr == nil && st.Size() > 0 && a.keys[id] == key
	if same {
		life := time.Duration(30+crc32.ChecksumIEEE([]byte(id))%10) * 24 * time.Hour
		if time.Since(st.ModTime()) < life || a.spent > augIconBudget {
			a.reused++
			return nil
		}
	}
	t0 := time.Now()
	b, err := fetchAugIcon(name)
	a.spent += time.Since(t0)
	if err != nil {
		if same {
			a.reused++
			return nil
		}
		return err
	}
	// 写盘失败就中止整次生成(和以前 must(writeFile) 一样): 不能让后面的清理把还能用的旧图标删掉
	delete(a.keys, id)
	must(a.save())
	must(writeFile(p, b, false))
	a.keys[id] = key
	must(a.save())
	return nil
}

func fetchAugIcon(name string) ([]byte, error) {
	var raw []byte
	var err error
	names := []string{name}
	if small := strings.Replace(name, "_large.", "_small.", 1); small != name { // 4.0 的新卡游戏文件里只有 64×64 小图标
		names = append(names, small)
	}
try:
	for _, n := range names {
		for _, dir := range []string{"kiwi", "cherry"} {
			if raw, err = fetch(cdBase + dir + "/augments/icons/" + n); err == nil {
				break try
			}
		}
	}
	if err != nil {
		return nil, err
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	small := downscale(img, 64)
	var buf bytes.Buffer
	if err := png.Encode(&buf, small); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// downscale 区域平均缩放(预乘 alpha 空间), 输出 NRGBA
func downscale(src image.Image, n int) *image.NRGBA {
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		y0, y1 := b.Min.Y+y*b.Dy()/n, b.Min.Y+(y+1)*b.Dy()/n
		for x := 0; x < n; x++ {
			x0, x1 := b.Min.X+x*b.Dx()/n, b.Min.X+(x+1)*b.Dx()/n
			var r, g, bb, a, cnt float64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					pr, pg, pb, pa := src.At(sx, sy).RGBA() // 预乘
					r += float64(pr)
					g += float64(pg)
					bb += float64(pb)
					a += float64(pa)
					cnt++
				}
			}
			if cnt == 0 || a == 0 {
				continue
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(math.Min(255, r/a*255)), G: uint8(math.Min(255, g/a*255)),
				B: uint8(math.Min(255, bb/a*255)), A: uint8(a / cnt / 257),
			})
		}
	}
	return dst
}

// ---------- 英雄统计 ----------

type iesStat struct {
	Games   int     `json:"games"`
	PR      float64 `json:"pick_rate"`
	WR      float64 `json:"win_rate"`
	ItemIDs any     `json:"itemIds"` // "a,b,c" 或 ["a","b"] 或 [1,2]
	ItemID  int     `json:"itemId"`
}

func (s iesStat) ids() []string {
	switch v := s.ItemIDs.(type) {
	case string:
		return strings.Split(v, ",")
	case []any:
		var out []string
		for _, x := range v {
			switch t := x.(type) {
			case string:
				out = append(out, t)
			case float64:
				out = append(out, strconv.Itoa(int(t)))
			}
		}
		return out
	}
	if s.ItemID > 0 {
		return []string{strconv.Itoa(s.ItemID)}
	}
	return nil
}

type iesBuild struct {
	BuildID struct {
		Tags string `json:"primary_tags_f3pie"`
	} `json:"build_id"`
	NameTags       []string                        `json:"name_tags"`
	Games          int                             `json:"games"`
	PR             float64                         `json:"pick_rate"`
	WR             float64                         `json:"win_rate"`
	Patch          string                          `json:"patch"`
	CoreItems      []iesStat                       `json:"coreItems"`
	ItemsAfterCore map[string]map[string][]iesStat `json:"itemsAfterCore"`
	Situational    []iesStat                       `json:"situationalItems"`
	StartingItems  []iesStat                       `json:"startingItems"`
	SummonerSpells []struct {
		iesStat
		IDs []int `json:"summonerSpellIds"`
	} `json:"summonerSpells"`
	SkillOrders []struct {
		iesStat
		Order []int `json:"skillOrder"`
	} `json:"skillOrders"`
	Keystone []struct {
		iesStat
		ID   int `json:"keystone_id"`
		Tree int `json:"treeId"`
	} `json:"keystone"`
	Runes []struct {
		iesStat
		Index int `json:"index"`
		ID    int `json:"runeId"`
		Tree  int `json:"treeId"`
	} `json:"runes"`
	Shards map[string][]struct {
		iesStat
		ID string `json:"shard_id"`
	} `json:"shards"`
}

var variantTagCN = map[string]string{
	"AD": "物理", "AP": "法术", "On-Hit": "攻击特效", "Lethality": "穿甲", "Crit": "暴击",
	"Bruiser": "战士", "Tank": "坦克", "Hybrid": "混伤", "Heal & Shield": "治疗护盾",
	"Support": "辅助", "Utility": "功能", "Mana": "法力", "Attack Speed": "攻速",
}

func cnTags(s []string) string {
	var out []string
	for _, t := range s {
		t = strings.TrimSpace(t)
		if cn, ok := variantTagCN[t]; ok {
			out = append(out, cn)
		} else if t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, "·")
}

func r4(f float64) float64 { return math.Round(f*10000) / 10000 }

func buildChampions(db *outDB, champs map[string]*ddChamp, augEnabled map[string]bool) {
	only := map[string]bool{}
	for _, s := range strings.Split(opt.Only, ",") {
		if s = strings.TrimSpace(s); s != "" {
			only[s] = true
		}
	}
	// 海克斯大乱斗 英雄 tier
	var ct struct {
		Data []struct {
			ID    string `json:"champion_id"`
			Stats struct {
				Tier int `json:"tier"`
			} `json:"stats"`
		} `json:"data"`
	}
	must(fetchJSON(iesBase+"aram_mayhem_champions", &ct))
	ctier := map[string]int{}
	for _, r := range ct.Data {
		ctier[r.ID] = r.Stats.Tier
	}
	// ARAM 赛后统计: 胜率 + 伤害构成 + 阵容特征
	var pm struct {
		Data []struct {
			ID    int                `json:"champion_id"`
			Games int                `json:"games"`
			WR    float64            `json:"win_rate"`
			Stats map[string]float64 `json:"postmatch_stats"`
		} `json:"data"`
	}
	must(fetchJSON(iesBase+"champion_postmatch_stats?queue_id=HOWLING_ABYSS_ARAM&region=WORLD", &pm))
	type raw struct{ heal, cc, tank, mag, phy, tru float64 }
	feats := map[string]*raw{}
	pmWR := map[string][2]float64{}
	for _, r := range pm.Data {
		if r.Games < 200 {
			continue
		}
		g := float64(r.Games)
		s := r.Stats
		id := strconv.Itoa(r.ID)
		feats[id] = &raw{
			heal: (s["total_heal"] + s["total_heals_on_teammates"] + s["total_damage_shielded_on_teammates"]) / g,
			cc:   s["time_c_cing_others"]/g + 3*s["enemy_champion_immobilizations"]/g,
			tank: (s["damage_self_mitigated"] + s["total_damage_taken"]) / g,
			mag:  s["magic_damage_dealt_to_champions"], phy: s["physical_damage_dealt_to_champions"],
			tru: s["true_damage_dealt_to_champions"],
		}
		pmWR[id] = [2]float64{r.WR, g}
	}
	pct := func(get func(*raw) float64) map[string]float64 {
		type kv struct {
			k string
			v float64
		}
		var l []kv
		for k, f := range feats {
			l = append(l, kv{k, get(f)})
		}
		sort.Slice(l, func(a, b int) bool { return l[a].v < l[b].v })
		out := map[string]float64{}
		for i, x := range l {
			out[x.k] = r4(float64(i) / float64(len(l)-1))
		}
		return out
	}
	pHeal := pct(func(r *raw) float64 { return r.heal })
	pCC := pct(func(r *raw) float64 { return r.cc })
	pTank := pct(func(r *raw) float64 { return r.tank })

	ids := make([]string, 0, len(champs))
	for id := range champs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(a, b int) bool { x, _ := strconv.Atoi(ids[a]); y, _ := strconv.Atoi(ids[b]); return x < y })

	variantTags := map[string]int{}
	mayhemPatch := map[string]int{}
	var mayhemMiss []string
	mayhemCarry := 0
	oldDB := loadOldDB()
	augPatch := map[string]int{}
	var augMiss []string
	arammetaInit()
	if amState.off != "" {
		log.Printf("arammeta 不可用(只用 aramgg): %s", amState.off)
	}
	var amMiss []string
	defer func() {
		finishAramgg(db)
		best, bestN := "", 0
		for p, n := range augPatch {
			if n > bestN {
				best, bestN = p, n
			}
		}
		db.AugWRPatch = best
		db.Sources["augwr"] = "aramgg 每英雄海克斯历史胜率(玩家客户端上传, 地区 WORLD, ≥255 局) " + best
		cnVer, cnDate := buildCNChampStats(db)
		db.ChampTierCut = champTierCut
		finishArammeta(db)
		db.AugTWPatch = amState.patch
		nTW := 0
		for _, c := range db.Champions {
			if len(c.MWR) > 0 {
				nTW++
			}
		}
		log.Printf("海克斯胜率(arammeta 台服): %d 个英雄有数据, 版本 %s; 缺 %d 个 %s", nTW, amState.patch, len(amMiss), amState.off)
		for i, m := range amMiss {
			if i < 10 {
				log.Printf("  台服海克斯胜率缺失: %s", m)
			}
		}
		fitAugEstimates(db)
		stageNote := finishStage(db, amState.patch != patchMinor(db.DDragon))
		if n := carryStage(db, oldDB); n > 0 {
			stageNote += fmt.Sprintf("; 这次数据不够的 %d 张沿用上一份库(上个版本的减半)", n)
		}
		log.Printf("海克斯分轮修正: %s", stageNote)
		if nTW > 0 {
			db.Sources["augwr_tw"] = "arammeta 台服每英雄海克斯胜率 " + amState.patch
		}
		db.Meta = map[string]*outMeta{
			"static":   {Patch: db.DDragon, Note: "Data Dragon zh_CN 英雄/装备/符文/召唤师技能"},
			"tiers":    {Patch: db.Patch, Date: db.StatsDate, Note: "iesdev aram_mayhem_*: 每英雄海克斯档位(估计模型的先验)、装备档位、全局海克斯档位"},
			"builds":   {Patch: db.Patch, Date: db.StatsDate, Note: "iesdev champion_builds 极地大乱斗(450) 流派/符文/技能/召唤师技能"},
			"mayhem":   {Patch: strings.Join(keysOf(mayhemPatch), "/"), Note: "OP.GG ARAM_MAYHEM 每英雄 核心组合/鞋/出门装/单件热度/召唤师技能/技能加点" + carryNote(mayhemCarry)},
			"augwr":    {Patch: best, Note: fmt.Sprintf("aramgg 每英雄海克斯历史胜率(玩家客户端匿名上传, 地区 WORLD, ≥255 局; 取自%s); 版本分布 %v", aramggVia(), augPatch)},
			"champwr":  {Patch: cnVer, Date: cnDate, Note: "aramgg champions-stats 国服海克斯英雄胜率(来源 tencent CN), 英雄档位由它按固定切点推出"},
			"augwr_tw": {Patch: amState.patch, Note: "arammeta 台服每英雄海克斯胜率(公开数据文件, 收缩值按分轮原始值/反收缩还原) " + amState.note},
		}
		if m := db.AugModel; m != nil {
			db.Meta["stage"] = &outMeta{Patch: amState.patch, Note: "arammeta 台服分轮(第几屏)胜率偏差, 跨英雄合并收缩: " + stageNote}
			db.Meta["estimate"] = &outMeta{Patch: m.Patch, Note: fmt.Sprintf("海克斯估计胜率 = 英雄基准(国服英雄胜率) + 合并加成; 先验 = iesdev 档位差 %v; τ²=%.2fe-4, 过时版本 δ²=%.2fe-4; %s",
				m.TierOff, m.Tau2*1e4, m.Stale*1e4, m.Note)}
		}
		log.Printf("海克斯胜率(aramgg): %d 个英雄有数据, 版本分布 %v; 缺 %d 个; 估计模型先验差 %v", sumMap(augPatch), augPatch, len(augMiss), db.AugTierOff)
		for _, m := range augMiss {
			log.Printf("  海克斯胜率缺失: %s", m)
		}
		log.Printf("海克斯大乱斗出装(OP.GG): %d 个英雄有数据, 版本分布 %v(其中 %d 个样本不够、沿用上一份库); 缺 %d 个", sumMap(mayhemPatch), mayhemPatch, mayhemCarry, len(mayhemMiss))
		for _, m := range mayhemMiss {
			log.Printf("  海克斯出装缺失: %s", m)
		}
		var ps []string
		for p := range mayhemPatch {
			ps = append(ps, p)
		}
		sort.Strings(ps)
		db.Sources["mayhem"] = "OP.GG 海克斯大乱斗(ARAM_MAYHEM) 装备统计 " + strings.Join(ps, "/")
	}()
	for i, id := range ids {
		if len(only) > 0 && !only[id] {
			continue
		}
		dc := champs[id]
		c := &outChamp{Name: dc.Name, Title: dc.Title, Key: dc.ID, Tags: dc.Tags, Tier: ctier[id], iesTier: ctier[id], TierSrc: "iesdev",
			ITier: map[string]int{}, Aug: map[string]int{}}
		if len(dc.Tags) > 0 {
			c.Class = strings.ToLower(dc.Tags[0])
		}
		if f := feats[id]; f != nil {
			tot := f.mag + f.phy + f.tru
			if tot > 0 {
				c.Feat.AP, c.Feat.AD, c.Feat.True = r4(f.mag/tot), r4(f.phy/tot), r4(f.tru/tot)
			}
			c.Feat.Heal, c.Feat.CC, c.Feat.Tank = pHeal[id], pCC[id], pTank[id]
			c.ARAMWR, c.ARAMGame = r4(pmWR[id][0]), int(pmWR[id][1])
		} else {
			// 无统计: 用 ddragon info 粗估
			m, a := float64(dc.Info.Magic), float64(dc.Info.Attack)
			if m+a > 0 {
				c.Feat.AP, c.Feat.AD = r4(m/(m+a)), r4(a/(m+a))
			}
		}
		switch {
		case c.Feat.AP >= 0.6:
			c.Dmg = "ap"
		case c.Feat.AD >= 0.6:
			c.Dmg = "ad"
		default:
			c.Dmg = "mixed"
		}

		// 海克斯大乱斗 每英雄 强化/装备 tier
		var mc struct {
			Data []struct {
				Data struct {
					Augments map[string]struct{ Tier int } `json:"augments"`
					Items    map[string]struct{ Tier int } `json:"items"`
				} `json:"data"`
			} `json:"data"`
		}
		if err := fetchJSON(iesBase+"aram_mayhem_champion?champion_id="+id, &mc); err == nil && len(mc.Data) > 0 {
			for aid, t := range mc.Data[0].Data.Augments {
				if augEnabled[aid] && t.Tier > 0 {
					c.Aug[aid] = t.Tier
				}
			}
			for iid, t := range mc.Data[0].Data.Items {
				if it := db.Items[iid]; it != nil && it.Final && t.Tier > 0 {
					c.ITier[iid] = t.Tier
				}
			}
		} else if err != nil {
			log.Printf("  %s %s 海克斯数据缺失: %v", id, dc.Name, err)
		}

		// 本英雄各海克斯的历史胜率/档位/三件套(aramgg, 玩家客户端上传)
		if p, err := buildAramggChamp(c, id, augEnabled); err != nil {
			augMiss = append(augMiss, dc.Name+"("+err.Error()+")")
		} else {
			augPatch[p]++
		}
		// 台服同口径数据(arammeta), 还原放到最后(要先用全体数据拟合反收缩常数)
		if amState.tl != nil {
			if err := buildArammetaChamp(c, id, augEnabled); err != nil {
				amMiss = append(amMiss, dc.Name+"("+err.Error()+")")
			}
		}

		// 极地大乱斗出装(含流派)
		var cb struct {
			Data []*iesBuild `json:"data"`
		}
		if err := fetchJSON(iesBase+"champion_builds?champion_id="+id+"&queue_id=HOWLING_ABYSS_ARAM", &cb); err != nil {
			log.Printf("  %s %s 出装数据缺失: %v", id, dc.Name, err)
		}
		sort.Slice(cb.Data, func(a, b int) bool { return cb.Data[a].Games > cb.Data[b].Games })
		for vi, b := range cb.Data {
			if vi > 0 && (b.PR < 0.05 || len(c.Variants) >= 4) {
				continue
			}
			v := convertBuild(db, b)
			if v == nil {
				continue
			}
			for _, t := range b.NameTags {
				variantTags[t]++
			}
			c.Variants = append(c.Variants, v)
		}
		// 海克斯大乱斗队列的出装(OP.GG); 样本不够或解析失败时沿用上一份库里上个版本以内的(新版本头一两周 OP.GG 样本很少,
		// 4.0 上线第三天只有 21/173 个英雄够数), 也没有就不加, 运行时退回极地大乱斗出装
		if mv, patch, err := opggMayhemVariant(db, c, dc.ID); err != nil {
			if ov := carryMayhemVariant(db, oldDB, id); ov != nil {
				c.Variants = append(c.Variants, ov)
				mayhemPatch[ov.Patch]++
				mayhemCarry++
			} else {
				mayhemMiss = append(mayhemMiss, dc.Name+"("+err.Error()+")")
			}
		} else {
			mv.Patch = patch
			c.Variants = append(c.Variants, mv)
			mayhemPatch[patch]++
		}
		db.Champions[id] = c
		if (i+1)%20 == 0 {
			log.Printf("  英雄进度 %d/%d", i+1, len(ids))
		}
	}
	log.Printf("流派标签分布: %v", variantTags)
}

func convertBuild(db *outDB, b *iesBuild) *outVariant {
	if b.Games < 100 {
		return nil
	}
	v := &outVariant{
		ID:    strings.ToLower(strings.NewReplacer(" ", "", ",", "-", "&", "").Replace(b.BuildID.Tags)),
		Name:  cnTags(b.NameTags),
		Tags:  cnTags(strings.Split(b.BuildID.Tags, ",")),
		Games: b.Games, PR: r4(b.PR), WR: r4(b.WR),
	}
	if v.ID == "" {
		v.ID = "main"
	}
	if v.Name == "" {
		v.Name = "主流"
	}
	final := func(id string) bool { it := db.Items[id]; return it != nil && it.Final }
	canon := func(id string) string {
		if it := db.Items[id]; it != nil && it.Canon != "" {
			return it.Canon
		}
		return id
	}
	// 核心三件
	for _, s := range b.CoreItems {
		ids := s.ids()
		ok := len(ids) > 0
		for i := range ids {
			ids[i] = canon(strings.TrimSpace(ids[i]))
			if !final(ids[i]) {
				ok = false
			}
		}
		if ok && len(v.Core) < 3 {
			v.Core = append(v.Core, statRow{ids, s.Games, r4(s.PR), r4(s.WR)})
		}
	}
	coreSet := map[string]bool{}
	if len(v.Core) > 0 {
		for _, id := range v.Core[0].IDs {
			coreSet[id] = true
		}
		// 第四件: itemsAfterCore 的 key 是排序后的核心 id
		k := append([]string(nil), v.Core[0].IDs...)
		sort.Strings(k)
		if m := b.ItemsAfterCore[strings.Join(k, ",")]; m != nil {
			l := m["1"]
			sort.Slice(l, func(x, y int) bool { return l[x].Games > l[y].Games })
			for _, s := range l {
				ids := s.ids()
				if len(ids) == 1 && final(canon(ids[0])) && len(v.Next) < 4 {
					v.Next = append(v.Next, statRow{[]string{canon(ids[0])}, s.Games, r4(s.PR), r4(s.WR)})
				}
			}
		}
	}
	// 情境装 + 鞋
	sit := b.Situational
	sort.Slice(sit, func(x, y int) bool { return sit[x].Games > sit[y].Games })
	seen := map[string]bool{}
	for _, s := range sit {
		id := canon(strconv.Itoa(s.ItemID))
		it := db.Items[id]
		if it == nil || !it.Final || seen[id] || s.Games < 30 {
			continue
		}
		seen[id] = true
		row := statRow{[]string{id}, s.Games, r4(s.PR), r4(s.WR)}
		if it.Boots {
			if len(v.Boots) < 4 {
				v.Boots = append(v.Boots, row)
			}
		} else if len(v.Situ) < 18 {
			v.Situ = append(v.Situ, row)
		}
	}
	// 召唤师技能
	for _, s := range b.SummonerSpells {
		if len(v.Spells) < 3 && len(s.IDs) == 2 {
			v.Spells = append(v.Spells, statRow{[]string{strconv.Itoa(s.IDs[0]), strconv.Itoa(s.IDs[1])}, s.Games, r4(s.PR), r4(s.WR)})
		}
	}
	// 技能加点: 场次最多的
	best := -1
	for i, s := range b.SkillOrders {
		if len(s.Order) >= 15 && (best < 0 || s.Games > b.SkillOrders[best].Games) {
			best = i
		}
	}
	if best >= 0 {
		s := b.SkillOrders[best]
		v.Skills = &outSkills{Order: s.Order, Games: s.Games, WR: r4(s.WR)}
	}
	// 出门装
	st := b.StartingItems
	sort.Slice(st, func(x, y int) bool { return st[x].Games > st[y].Games })
	for _, s := range st {
		if len(v.Start) < 2 && s.PR >= 0.05 {
			v.Start = append(v.Start, statRow{s.ids(), s.Games, r4(s.PR), r4(s.WR)})
		}
	}
	v.Runes = assembleRunes(b)
	return v
}

// assembleRunes 从逐符文统计拼出最常用的一整页
func assembleRunes(b *iesBuild) *outRunes {
	if len(b.Keystone) == 0 {
		return nil
	}
	ks := b.Keystone[0]
	for _, k := range b.Keystone {
		if k.Games > ks.Games {
			ks = k
		}
	}
	r := &outRunes{Primary: ks.Tree, Keystone: ks.ID, PR: r4(ks.PR), WR: r4(ks.WR)}
	pick := func(tree, idx int) (int, int) {
		bestID, bestG := 0, -1
		for _, x := range b.Runes {
			if x.Tree == tree && x.Index == idx && x.Games > bestG {
				bestID, bestG = x.ID, x.Games
			}
		}
		return bestID, bestG
	}
	for idx := 0; idx < 3; idx++ {
		if id, _ := pick(r.Primary, idx); id > 0 {
			r.Perks = append(r.Perks, id)
		}
	}
	// 副系: index 3/4 里场次最多的非主系
	treeG := map[int]int{}
	for _, x := range b.Runes {
		if (x.Index == 3 || x.Index == 4) && x.Tree != r.Primary {
			treeG[x.Tree] += x.Games
		}
	}
	for t, g := range treeG {
		if r.Secondary == 0 || g > treeG[r.Secondary] {
			r.Secondary = t
		}
	}
	for idx := 3; idx <= 4; idx++ {
		if id, _ := pick(r.Secondary, idx); id > 0 {
			r.SPerks = append(r.SPerks, id)
		}
	}
	for _, k := range []string{"offenseShard", "flexShard", "defenseShard"} {
		l := b.Shards[k]
		bestID, bestG := 0, -1
		for _, s := range l {
			if s.Games > bestG {
				n, _ := strconv.Atoi(s.ID)
				bestID, bestG = n, s.Games
			}
		}
		if bestID > 0 {
			r.Shards = append(r.Shards, bestID)
		}
	}
	return r
}
