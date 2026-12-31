# HexKit 工程架构说明

本文档描述 HexKit 在架构治理后的模块边界、依赖方向、状态所有权、锁序约定与自动化架构守卫（`arch_test.go`），确保后续开发与多 Agent 协作能够低摩擦演化而不引入架构熵增。

## 1. 硬性工程约束

- **零第三方运行时依赖**：`go.mod` 仅声明 `go 1.25.3`，全部功能基于 Go 标准库与原生 Win32/GDI32/WinRT 系统接口实现。
- **平台行尾约定**（受 `.gitattributes` 与 `TestArchLineEndings` 约束）：
  - `ocr.go`、`panelperf_test.go`、`kb/augments_src.json` 必须维持 CRLF（禁止对其执行无过滤 `gofmt -w`）。
  - `.github/workflows/*.yml` 必须维持 LF。
- **Win32 回调预算**：全仓 `syscall.NewCallback` 调用点总计不超过 2 处（仅 `gui.go` 窗口过程与 `capture.go` 窗口枚举回调），严禁在循环或高频路径内创建回调。
- **对外契约稳定性**：保留全部 CLI 参数（`-no-window`、`-port`、`-dev`、`-gen-db`、`-after-update`）、`-ldflags` 注入变量、环境变量（`HEXKIT_*`、`LOCALAPPDATA`）、HTTP 路由、持久化 JSON schema 与 Ed25519 公私钥验证链。

## 2. 包依赖有向无环图（DAG）

```text
internal/atomicfile          (纯标准库叶子包：PID+序号临时文件、64 分片目的路径锁与退避 Replace)
        ▲
        │
internal/dbgen               (无可变全局：单次 Run 由实例级 generator 持有 HTTP 客户端与运行状态)
        ▲
        │
internal/dbpub               (Ed25519 签名/验签；ParsePublicKeys 严格模式 + ParseValidPublicKeys 客户端容错)
        ▲
        ├──────────────────────────────────────────────────────────┐
        │                                                          │
   cmd/{gendb, hexpub, mkres}                                package main (HexKit 桌面与覆盖层)
```

- `appupdate.go` 仅依赖 `internal/atomicfile` 与 `internal/dbpub`，禁止回连 `internal/dbgen`。
- 包内依赖方向由 `TestArchPackageImportDAG` 自动验证。

## 3. 根包 `package main` 模块分层与职责地图

| 分层 | 代表文件 | 职责说明 |
| --- | --- | --- |
| **入口与传输层** | `main.go`, `dev_http.go`, `imgproxy.go` | CLI 参数、单实例互斥、HTTP `guard`、统一 JSON 响应输出 `writeJSON`、`/reco/*`（含 `/reco/review`）、`/aug/*`、`/img/*` |
| **会话状态与推荐数据** | `session.go`, `db.go`, `dbfresh.go`, `reco.go`, `comp_role.go`, `userprefs.go`, `itemplan.go`, `itemplan_{aug,dir,excl,threat}.go`, `style.go`, `live.go`, `decisions.go`, `review_stats.go` | `matchSession` 唯一权威状态快照、内嵌/外置库加载（`//go:embed reco_db.json`，`GenVersion = 6`）、全量职责/出装/互斥/威胁与复盘健康聚合、单英雄本机自定义偏好持久化 |
| **识别与局内跟踪** | `aug_match.go`, `augrec.go`, `augtrack.go`, `augthink.go`, `auground.go`, `augocr.go`, `bandadvice.go`, `deathrecap.go`, `headliner.go`, `heartsteel.go`, `pentaui.go`, `relic.go`, `tabboard.go`, `tabrelic.go` | 海克斯模板库（`//go:embed assets`）、多卡 ZNCC/OCR 匹配、识别状态机、三路乐队补认与 5 屏轮次、血包学习与左手小地图判定、阵亡死亡回顾底边检测、计分板全场 10 人保守追踪 |
| **LCU 与自动化** | `lcu.go`, `lcufeat.go`, `actions.go`, `autorequeue.go`, `borderless.go` | 本地客户端 WebSocket/REST 监听、自动配置（`lcuAuto`，全部写账号开关默认关，含海克斯/普通大乱斗 450 单排续局）、符文/召唤师技能/战利品操作 |
| **更新与远端校验** | `appupdate.go`, `dbremote.go`, `dbupdate.go` | 客户端自更新与推荐库增量更新（`db-v6` / `db-v6-cdn`）、`parseTrustedKeys` 逐条公钥容错与 `logf` 诊断 |
| **Win32 与 UI 覆盖层** | `win32.go`, `capture.go`, `ocr.go`, `gui.go`, `gui_panel.go`, `gui_panel_browse.go`, `gui_panel_review.go`, `gui_draw.go`, `gui_gamewin.go`, `gui_items_overlay.go`, `gui_aug_overlay.go`, `augthink_view.go` | Win32 DLL 调用与 F8/F9 全局热键循环 `watchGlobalHotkey`、GDI32 抓屏、无依赖自绘三页签主面板（选人/图鉴/复盘）与两套透明穿透覆盖层（支持合规隐胜率与透明度/缩放） |

## 4. 状态所有权与锁顺序约定

1. **会话状态唯一归属 (`session.go`)**：
   - 原分散在 21 个文件直接加锁的 `reco` 已收口为私有结构体 `matchSession`（包级实例 `var session`）。
   - 跨文件禁止访问 `session` 私有字段或取址/别名逃逸（仅允许调用导出方法，如 `Snapshot()`、`ApplyLive(...)`、`SetLCUStatus(...)`）。
   - `ApplyLive`、`Snapshot`、`LiveBonusCopy` 对 `recoReason.Tags` 等切片/映射全部执行深拷贝。
   - **严格单向锁序**：
     - `dbUpd.mu -> session.mu`（`SwapDBIfIdle`）
     - `session.variantSaveMu -> session.mu`（`SelectVariant` / `SelectCurrentModeVariant`，磁盘原子写严格在 `session.mu` 外执行）
     - `userPrefs.saveMu -> userPrefs.mu`（`userprefs.go` 的 `updateChampPrefs` 统一串行化读改写与 `atomicfile.WriteJSON` 落盘）
2. **模块私有全局归属**：
   - `lcuAuto` 仅归属 `lcufeat.go`；`augState`、`scanBusy` 仅归属 `augrec.go`；`augGeo`、`augGeoMu` 仅归属 `aug_match.go`；`calib` 仅归属 `dev_http.go`；`devFakeGame`（原子开关）仅归属 `gui_gamewin.go`。
   - `relic` 仅归属 `relic.go`；`relicLoad` 与 `relicPersist` 严格在 `relic.mu` 之外执行，写盘通过独立 `relicSaveMu` 与单调递增 `saveSeq` 串行落盘，不阻塞 GUI 消息线程中的 `relicLabels()`。
   - `gui_panel_browse.go`、`gui_panel_review.go`、`comp_role.go`、`userprefs.go`、`deathrecap.go`、`review_stats.go`、`augthink_view.go` 及全部 `itemplan_*.go` 纯逻辑/纯自绘模块均纳入 `TestArchLayerIsolation`，严格禁止导入 `net/http`、`syscall` 或 `unsafe`。

## 5. 机器可执行架构守卫（`arch_test.go`）

`go test -count=1 ./...` 每次运行都会自动执行以下 10 项 AST/源码守卫：

1. `TestArchZeroThirdPartyDeps`：校验 `go.mod` 无第三方依赖。
2. `TestArchLineEndings`：校验特定源码与 GitHub Workflow 文件行尾。
3. `TestArchSyscallNewCallbackBudget`：校验 `syscall.NewCallback <= 2` 且不在循环体中调用。
4. `TestArchNoSecretsOrLegacyDomain`：扫描禁止遗留域名与明文私钥模式。
5. `TestArchPackageImportDAG`：校验 `internal/*` 导入 DAG 与 `appupdate.go` 隔离。
6. `TestArchCanonicalAtomicWrite`：校验生产代码禁止裸用或别名逃逸 `os.WriteFile`，统一走 `internal/atomicfile`。
7. `TestArchDBGenNoMutableRunGlobals`：校验 `internal/dbgen` 不含未登记的可变运行期全局变量，且只读查找表无写入/取址逃逸。
8. `TestArchStateOwnership`：校验 `reco` 已清除、`matchSession` 无导出字段、跨文件不得绕过 `session` 导出方法、且模块私有全局状态不被跨文件直接引用。
9. `TestArchGuardsRejectBypasses`：对上述 AST 守卫运行构造反例测试，验证绕过手法确实会被拦截。
10. `TestArchLayerIsolation`：校验核心数据库/识别/推荐/纯逻辑及非光标轮询 UI 模块不得导入 `net/http`、`syscall` 或 `unsafe`。

## 6. 新增功能开发指引

- **新增持久化文件写入**：必须调用 `hexkit/internal/atomicfile`（`Write`、`WriteJSON` 等），不得直接使用 `os.WriteFile` 或手写 `.tmp` 改名。
- **新增会话或对局字段**：加在 `sessionState` 内部，更新 `Snapshot()`（若含引用类型则补充深拷贝）并在 `session.go` 暴露明确的读写方法。
- **新增 `-dev` / HTTP 路由**：统一放入 `dev_http.go` 或功能专属传输层文件，并使用 `writeJSON` 返回响应，保持推荐与识别核心对 HTTP 传输无感知。
- **修改关键边界后**：务必先运行 `go vet ./...` 与 `go test -count=1 ./...` 确认全部架构守卫通过。
