// schema.go — 推荐库生成器参数、上游数据源模型与 reco_db.json(v2) 输出结构
package dbgen

import "time"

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

type aramggAug struct {
	ID          int    `json:"id"`
	DisplayName string `json:"displayName"`
	Description string `json:"description"`
	Tooltip     string `json:"tooltip"`
	Enabled     bool   `json:"enabled"`
	IconLarge   string `json:"iconLarge"`
	Rarity      int    `json:"rarity"`
}
