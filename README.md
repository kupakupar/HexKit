# HexKit — 国服「海克斯大乱斗」辅助工具

HexKit 是一个面向国服《英雄联盟》海克斯大乱斗（ARAM: Mayhem / 游戏模式 `KIWI`）的原生 Windows 单文件桌面助手。使用 Go 编写、直接调用 Win32 API，**单 `.exe` 即可运行，无浏览器内核或第三方运行时依赖**。

> [!WARNING]
> **免责与 Riot 政策风险提示**
> - 本项目为第三方开源工具，与 Riot Games、腾讯无任何关联。
> - Riot Games 开发者政策原文不允许第三方产品展示海克斯强化（Augments）或斗魂竞技场装备的胜率（*"Products cannot display win rates for Augments or Arena Mode items"*），也不批准替玩家直接做决定的应用；该政策在国服的适用情况未明确，**请自行评估使用与二次分发风险**。
> - 本工具不读取游戏内存、不向游戏进程注入、不修改任何游戏文件，亦不上传任何个人对局记录。

---

## 界面预览

<table>
  <tr>
    <td align="center" valign="top" width="28%">
      <strong>选人阶段推荐面板</strong><br />
      <img src="docs/images/preview_panel.png" alt="选人推荐面板" />
    </td>
    <td align="center" valign="top" width="72%">
      <strong>局内三选一识别 · 心之钢贴纸 · 左侧动态出装</strong><br />
      <img src="docs/images/preview_augment.jpg" alt="局内三选一与心之钢贴纸标注" /><br /><br />
      <strong>阵亡期完整出装 · 期望值建议刷新</strong><br />
      <img src="docs/images/preview_build.jpg" alt="阵亡期出装清单与建议刷新" />
    </td>
  </tr>
</table>

---

## 核心功能

1. **选人阶段推荐面板（多页签 + 流派对比 + 自定义偏好）**
   - 自动停靠在客户端旁显示当前英雄强度、主流流派核心/情境出装、出门装、召唤师技能与**技能加点顺序**（主升顺序 + 前 3 级），并严格区分海克斯大乱斗与普通极地大乱斗（450）数据口径。
   - 板凳英雄按当前模式胜率对比，高出 ≥ 1.5pp 标出推荐；当己方已有 ≥ 3 名队友且明显缺少前排、物理或法术输出时，对胜率相近（≤ 0.5pp）的补位英雄高亮金框提醒，同时保护队伍唯一前排不被误换。
   - 内置**流派横向对比**小视图、单英雄本机偏好（锁定流派防跟买漂移 / 偏好鞋 / 屏蔽单件情境装）以及面板内快捷出装风格切换。
   - 顶栏支持三页签与快捷设置抽屉：**「选人」**（进选人自动切回）、**「图鉴速查」**（离线检索全部英雄强度/出装/社区组合与海克斯 1~4 屏偏差曲线）、**「复盘诊断」**（仅读本机 `decisions.jsonl`，统计胜率、三选一采纳率与 OCR/Tab/血包/死亡回顾健康诊断，绝不上传）。
   - **合规与自动化开关**：支持一键开启**「合规仅显示档位（隐藏胜率）」**（面板与局内覆层隐藏 `%` 胜率数字、改显 `S/A/B/C/D` 或 `T1~T5` 档位，底层估值排序不变）；全部写账号/客户端自动化功能（自动接受、自动摇骰子、海克斯/普通大乱斗 450 单排自动续局、一键开箱、强制无边框）**默认全部关闭**，可在托盘或设置抽屉手动开启。
2. **局内动态出装覆盖层**
   - 贴在屏幕左侧的透明无焦点覆盖层，不参与截图、不挡视野；结合当前已购装备（含心之钢/日炎等坦装核心变阵）、背包空格（6 格满时支持二级配件合成预购）、金币预算与双方实时阵容自动调整出装。
   - **商店唯一被动互斥过滤**：依据游戏数据 `mMaxGroupOwnable=1` 过滤同组互斥成装与小件（如多救主灵刃、轻语/法穿、女神泪、咒刃、耀光系等），并豁免未完成的任务海克斯（终极九头蛇/虚空献祭），确保推荐装备买得到、不重复。
   - **局势感知与动态避让**：支持 1 行实时局势威胁摘要、800 金便宜重伤小件先挂提示（不挤占核心三件）、Tab 敌方海克斯保守类别提示与威胁感知提前保命装；阵亡态自动检测左上角死亡回顾面板底边动态释放空间（`[0.26H, 0.47H]` 带防抖），左手小地图玩家自动收紧底部区域避免遮挡；支持三档暗底透明度（淡/标准/深）、90%/100%/110% 字号缩放及 **F9 一键显隐左侧出装**。
3. **三选一海克斯智能标注与期望刷新**
   - 通过截图 + Windows 自带中文 OCR 识别当前三张海克斯卡片名称、卡位与卡底官方徽章只读信号（「潜力组合 / 额外强化 / 近期上新」），在卡片旁透明叠加推荐结论与可隐藏的「三张对比」详情面板。
   - 统一加法估值模型 `V = E + S + C`（见 [LOGIC.md](LOGIC.md)）：
     - `E`：国服（aramgg）与台服（arammeta 精确反收缩还原）双来源按精度合并，并以 Blitz 档位做经验贝叶斯先验收缩；国服缺档或过旧时自动以 `arammeta` 主导降级兜底；
     - `S`：按当前是第 1~4 屏（支持「超级粉丝」21 级与「K/DA」集齐 4 张小卡的第 5 屏）叠加分轮胜率修正；
     - `C`：有上限的情境修正（已选海克斯 2~3 卡社区组合与 ≥4 卡主题合集协同、4.0 升级/任务卡点名装备匹配、双方阵容克制与短板、按英雄定位与轮次加权的心之钢贴纸加成）。
   - **期望值刷新建议**：按当前本英雄同稀有度未出现卡池逐一计算统一估值 `V` 下的刷新期望，期望高于保留当前最高卡 ≥ 0.2pp 时才提示「建议刷新」（支持「命令行」乐队首次刷新升档规则）。
4. **4.0 乐队（Headliner）与局内信息感知**
   - 开局自动 OCR 出生公告识别全局乐队，并支持由五杀技能卡、心之钢贴纸、Tab 计分板顶部信息三路反向补认（五杀乐队技能卡直接标推荐、心之钢贴纸算入估值与刷新期望、命令行刷新升档、超级粉丝/K/DA 5 屏计数、咖啡甜心血包提示等）。
   - 按 `Tab` 键查看计分板时自动读取自己已选的海克斯格（与点击记录按格合并）并保守统计其他 9 人关键海克斯类别，赛后与战绩 `playerAugment1..6` 自动对账；同时利用计分板顶部 4 个血包计时校准小地图血包重生倒计时。

---

## 系统要求与使用方式

- **系统环境**：Windows 10 / 11（64 位），系统需已安装 **中文（简体）语言包**（用于 Windows 内置 OCR：*设置 → 时间和语言 → 语言和区域 → 添加「中文(简体)」*）。
- **游戏设置**：游戏视频显示模式建议设为 **无边框** 或 **窗口化**（独占全屏下系统无法截取三选一画面；可在托盘菜单勾选「强制无边框」）。
- **运行与目录**：
  1. 前往 [Releases](https://github.com/kupakupar/HexKit/releases/latest) 下载 `HexKit-<版本>.zip` 并解压到任意有写入权限的目录（请勿放在 `C:\Program Files`）。
  2. 双击运行 `HexKit.exe`，左下/右下角系统托盘会出现图标（左键显隐面板，右键设置与工具菜单）。
  3. 对局中若三选一未出现标注，可在三张卡仍在屏幕时按 **F8** 手动触发识别（顶部显示 2 秒无焦点状态提示并保存截图到 `captures/` 排查）；按 **F9** 可随时一键显隐局内左侧出装覆层。
  4. 本地数据与缓存保存在 `%LOCALAPPDATA%\HexKit\`（含 `reco_db.json`、`decisions.jsonl`、`lcu_auto.json`、`user_prefs.json` 等）；运行日志 `HexKit.log` 位于 `.exe` 同级目录（> 2 MB 自动轮转）。

---

## 推荐库与更新架构

HexKit 采用**云端每日构建 + 本地 Ed25519 强验签**的更新机制，本地客户端不携带任何抓取密钥：

- **推荐库生成（GitHub Actions）**：[`.github/workflows/update-db.yml`](.github/workflows/update-db.yml) 每天定时抓取公开数据源并由 `cmd/hexpub` 打包签名后：
  - 发布到滚动预发布通道 `db-v6`（[GitHub Releases `db-v6`](https://github.com/kupakupar/HexKit/releases/tag/db-v6)），始终先传新增压缩包与图标包、最后替换 `manifest.json`；
  - 同步强制单提交覆盖至独立的 orphan 分支 `db-v6-cdn`（[jsDelivr 镜像](https://cdn.jsdelivr.net/gh/kupakupar/HexKit@db-v6-cdn/manifest.json)），避免与 `db-v6` 标签同名冲突并防止主仓库历史膨胀。
- **客户端多源自动回退（`dbremote.go`）**：按 `GitHub Releases` → `cdn.jsdelivr.net` → `fastly.jsdelivr.net` 顺序拉取 `manifest.json`（15 秒超时快速切换），所有数据必须通过内嵌公钥的 Ed25519 签名、SHA256 哈希、生成时间戳单调递增与完整性校验后才会替换。
- **程序自更新（`appupdate.go`）**：检查 `releases/latest`，使用作者离线保存的独立私钥签名（与数据公钥隔离）；只在未开游戏且不在选人时下载换包，启动失败 60 秒内自动回滚旧版并拉黑损坏版本。

### 环境变量与自托管构建参数

| 变量 / 构建参数 | 作用 |
|---|---|
| `HEXKIT_DB_URL` | 运行时覆盖推荐库下载地址，支持多个英文逗号分隔地址（仍强制验签） |
| `HEXKIT_APP_URL` | 运行时覆盖程序自更新检查地址（仍强制验签） |
| `HEXKIT_DATADIR` | 覆盖 `%LOCALAPPDATA%\HexKit` 数据目录（测试/隔离运行使用） |
| `-ldflags "-X main.dbRemoteRepo=owner/repo -X main.appRemoteRepo=owner/repo"` | Fork 自托管时编译期替换默认 GitHub 仓库（若自签更新还需替换 `dbremote.go` / `appupdate.go` 中的公钥） |

---

## 从源码构建

前置依赖：**Go 1.25+**、**Python 3**（仅重建 `kb.json` 时需要）。

```powershell
# 运行单元测试（无游戏/无网络环境自动跳过联机项）
go vet ./...
go test -count=1 ./...

# 编译单文件 Windows GUI 程序（资源文件 rsrc_windows_amd64.syso 已预生成）
go build -trimpath -ldflags "-H windowsgui -s -w" -o HexKit.exe .
```

### 目录说明

| 路径 | 说明 |
|---|---|
| `*.go` | 主程序（Win32 原生 UI、LCU/live 接口、OCR 识别、估值与出装规划、自更新） |
| `internal/dbgen` | 推荐库多源抓取、arammeta 精确反收缩、经验贝叶斯合并与校验引擎 |
| `internal/dbpub` | `manifest.json` 信封格式与 Ed25519 签名/验签库 |
| `cmd/gendb` | 本地命令行生成 `reco_db.json`（调试/自建库使用） |
| `cmd/hexpub` | 推荐库签名发布工具与作者离线 `.exe` 签名工具 |
| `cmd/mkres` | 生成 `rsrc_windows_amd64.syso` 程序图标与清单元数据 |
| `kb/`、`tools/kb_build.py` | 英雄与海克斯机制标注源及知识库编译器（生成 `kb.json`） |
| `LOGIC.md` | 三选一估值、期望刷新、出装规划与 4.0 乐队决策逻辑说明 |

---

## 数据来源与致谢

- 静态英雄 / 装备 / 符文 / 技能数据：Riot Data Dragon（`zh_CN`）与 CommunityDragon
- 英雄及海克斯历史胜率统计：`aramgg.com`、`arammeta.com`（上游开源参考：[Lanternko/ARAM-Mayhem-Database](https://github.com/Lanternko/ARAM-Mayhem-Database)）
- 英雄 / 海克斯 / 装备先验档位与对局出装：`Blitz (iesdev)`、`OP.GG`
- 社区海克斯组合数据：**Data: [arammayhem.com](https://arammayhem.com)**（依据 [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/) 协议使用）

---

## 开源协议

本项目基于 **[GNU General Public License v3.0 (GPL-3.0)](LICENSE)** 协议开源。
