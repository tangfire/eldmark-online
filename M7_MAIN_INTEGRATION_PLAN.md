# M7-03 主分支集成预演与合并建议（不执行合并）

> 分支：`m7/integration-delivery`（只推此分支）；`main` / `origin/main` 保持 `ccf08f42b2448f102b646fc8d78bf26c96b0afa4` 未合并、未建 tag、未强推；TickFire `v0.5.1`、`eldmark-original`、`nakama-template-original` 与其他来源分支未改。
> 证据目录：`test-results/m7-03/20261223-224424/`（本机 Docker rc=124；真实 PostgreSQL/Nakama 验收在 GitHub Actions ubuntu-latest 实际执行并成功）。

## 1. 当前基线统计（相对 main，基于功能提交 `1217d07` + 工具 `4ade16a`；最终文档提交后以 SUMMARY 为准）

| 项 | 值 |
|---|---|
| 仓库 | `tangfire/eldmark-online` |
| `main` / `origin/main` | `ccf08f42b2448f102b646fc8d78bf26c96b0afa4`（未改） |
| 已验证功能基线 | `m6/player-combat` = `dd1fd92242c44f5990190d8dbe7c99d17ddf4c02`（未改） |
| M7-01 最终提交 | `b758e8d2784b889f8702275d2f182c3477f494e9` |
| M7-02 最终提交 | `14a6a51346283d95fb968970822d61dbeb4ae886` |
| M7-03 提交 | `0926763` A Terrain3D 清单/准备/preflight；`40f850b`/`a2acdda` B 独立 Zone+双 UDP 客户端 CI；`9f3131c` C tick 诊断/导航分类/持续 NPC 夹具/世界时间序列；`32ec355`/`f02c3dd` 真实 bandit 等待新体 SPAWN/同体 RESPAWN；`7e9d04f`/`7957501` 验收失败诊断；`d476727` 夹具移至连通导航区 + nav replay；`1217d07` 修复 Nakama 全失联 Zone 分配空 zone 票（UNAVAILABLE 码14）+ 回归测试；`4ade16a` nav replay 可达性校验 + 本地 Godot-Zone 探针/脚本 |
| 差异统计（截至 `4ade16a`） | `187` 提交、`330` 文件、`+112488 / -1001` 行（`git rev-list --count main..HEAD` / `git diff --shortstat main...HEAD`） |
| TickFire | `github.com/tangfire/tickfire v0.5.1`（module 依赖，无 replace/go.work；框架未修改） |
| 运行时版本 | Go 1.23.2（zone）/ 1.23.5（nakama-server go.mod）；Nakama 3.26.0 插件；PostgreSQL 12.2-alpine；Godot 4.7.2；协议 DRAFT v1 + v3 SPAWN（ticket pv2） |

## 2. 提交范围与阶段

- **M7-03 新增（本分支）**：
  - A `0926763`：Terrain3D 1.0.2 真实来源/版本/平台/描述文件/SHA256 清单 `terrain3d_bins.sha256` + 不依赖兄弟目录的 `scripts/prepare_terrain3d.sh --source/--check`（缺失/错版本/篡改清晰非零且不写半成品）+ `m7_preflight.sh --graphics/--root` 与 `m6_preflight.sh` 接入 + README/godot-README 修正；不提交二进制、不改全局忽略；在完整全新检出（无 `.godot`/bin）验证缺库、错版本、损坏、恢复后 import/world/Terrain3D/vado 测试；保留无 Godot 的 Go 演示。
  - B `40f850b`/`a2acdda`/`32ec355`/`f02c3dd`/`7e9d04f`/`7957501`/`1217d07`：GitHub Actions Real job 增加 L2b 独立 `cmd/go-zone` 进程 + 两个真实 UDP 客户端 + 真实 Nakama/PostgreSQL 完整闭环（4 真实账号占位/真实 starter 装备/真实票据/真实战斗/3 击杀/真实 KillRewardSink 自动签名结算+任务/重启后重新登录读回+新票）；修复 `join_zone` 在注册表全部 Zone 心跳失联时使用零值 zoneRecord 签空 zone 票的 bug（现在返回 UNAVAILABLE 码14；仅空注册表回退静态配置）；新增回归单测 `TestJoinZoneAllLostReturnsUnavailable`；失败诊断增强。
  - C `9f3131c`/`d476727`/`4ade16a`：`TickDiagnostics` 有界慢 tick 环（默认关闭，显式 `-tick-diag`；同 tick 起止/activity/Adapter/World 11 阶段/Drain/Snapshot prep/OwnState/EntityRecords/Send 次数/字节/max/未观测 gap/实体/NPC/投射物/客户端/nav delta/GC/goroutine/heap；`/debug/tick-diag`）；导航失败分类 `findPath` 返回原因+展开数、`/debug/nav-failures` 有界环（64）+ `game_nav_fail_*` 指标；`loseTarget` target_lost；`live_npcs_engaged`/npc/player deaths/respawns/reinforcements 指标；验收专用持续 NPC 夹具 `-load-npcs/HP/respawn/radius`（默认关闭，位于北院 `(0,10.2,-11)` 主连通导航区）；loadbot `-aim=nearest`、metric 采样 `world_series`、diag 抓取；`m7_standalone_load.sh`/summary 解析与严格 NPC 持续断言；env-gated `TestNavFailureReplay` 真实几何回放 + 无界 BFS 可达性验证；新增 `tick_diag_test.go`。
  - 本地真实传输补充 `4ade16a`：`godot-client/tools/m7_local_zone_probe.gd` + `scripts/m7_local_godot_zone.sh`（真实 Godot headless `GoZoneTransport`/`NetClient` ↔ 独立 `cmd/go-zone` UDP + 正常 HMAC 票据，不绕过 Zone 校验；不替代真实双图形）。
- **M7-02（`14a6a51` 及之前，已由独立复核确认）**：A PowerShell 入口 + CI clean checkout；B GitHub Actions 真实 PostgreSQL/Nakama/插件/独立 Zone + 玩家经济探针；C Godot 全量 3613/3613；D 独立进程负载/soak；E 文档。
- **M7-01 及更早**：见 `M7-02` 集成计划历史与 `PROGRESS.md`。

## 3. 当前版本真实通过的功能

1. **Terrain3D/干净检出**：全新完整检出无 `.godot`/bin；`prepare_terrain3d.sh --check` 缺失/损坏/错版本非零且提示；官方 1.0.2 合法来源准备后 `--import` rc0、Terrain3D 7/7、vado_gris 8/8、真实世界场景启动 rc0；`m7_preflight.sh --graphics` 缺库判 MISS，默认离线 Go 演示可过（仅 WARN）。
2. **真实 PostgreSQL + Nakama + 当前插件 + 独立 Go Zone + 真实双 UDP 客户端**（GitHub Actions run `51368401828` @ `1217d07`，Real job SUCCESS；M7-02 run `51338219303` @ `edf19da` 三 job SUCCESS）：
   - 堡垒：首写/inspect/重启加载/签名更新/旧实例冲突/坏签名/PG+Nakama 同卷重启读回/重启 Zone 再加载；
   - 玩家经济：账号/角色/装备/快照/签名结算升级/商人/消耗/任务/每日奖励/并发 5+3 与同请求 1+7/旧档/隔离/幂等/重启读回；
   - L2b 真实进程双 UDP 客户端：fillers 占用槽 0/1 后离开，heroA/heroB 获得槽 2/3；真实 starter 背包 `get_profile`/`equip_item`（3 件穿戴，非强制配装）；真实 `join_zone` 票；顺序击杀真实 passive bandit 3 次（新 body SPAWN 新 net id），真实 KillRewardSink POST `settle_combat`+`progress_event`（测试不直调奖励 RPC）；heroA XP140/G14（含 `daily_patrol` 进度/完成→claim 60XP/10G）、heroB XP40/G2 且 `daily_patrol` 1/2；metrics attacks=5/hits=5/deaths=3/sessions=2；PG+Nakama 重启后 `TestRealZoneProgressionVerify` 重新登录读回 profile/items/equipped/quests + 新 `join_zone` 票；
   - 控制面修复：全部心跳失联时 `join_zone` 返回 UNAVAILABLE（码14）而非签发 zone="" 票；空注册表仍静态回退；新增单测通过。
3. **本机真实 Godot 传输层**：Godot headless `GoZoneTransport`+`NetClient` 连接独立 `cmd/go-zone` 成功 `WELCOME zone=vado_gris`、`SPAWN`、`snapshot_tick=464/snapshot_updates=76/events=1`（正常 HMAC 票据校验），无 Docker/Nakama；真实双图形双窗口仍 BLOCKED/NOT RUN。
4. **性能/诊断/持续 NPC 负载**：
   - 自然 16/32/64 60s 全 **PASS**（over=0；30Hz；0 dropped）；
   - 自然 16 610s 诊断 **PASS**（over=0；p99 727µs/max 5939µs；窗口内慢 tick 2 条：tick2391 movement 5.77ms、tick26776 send 5.64ms；窗口外 32 条加入期正常 60Hz 间隔）；
   - 持续 NPC（6 Hollow Guard HP12000 respawn4s radius3.5 center=0,10.2,-11；`alive_frac=1.0/engaged_frac=1.0`）16/32 60s **PASS**；64 60s **FAIL**（严格 over=2/control_drops=768，业务上 6/6 NPC 存活+交战、30Hz、0 dropped、NPC 11 死/11 重生）；64 有界诊断（1024 环）把 4 个超预算 tick 1045/2406/3432/3575 对齐到 `activity 17.38–26.04ms`，其中逐客户端 UDP Send 循环 15.70–23.71ms（1024–1856 次，单次 max 0.09–0.21ms）、adapter 0.61–1.38ms、snapshot prep 0.22–0.37ms、gap 0.01–0.20ms；tick3432 activity 26.04ms ↔ TickFire max 26.16ms；未归因 GC/锁/调度；
   - 导航失败分类与回放：自然 610s 61/61 goal_snap 回放匹配、全为目标高于地面 0.65–1.51m（跳跃），吸附地板后 61/61 可达；自然 16 的 45 unreachable 与 NPC 夹具 budget 记录经无界 BFS 证实为 keep 内部 60 格孤立分量（one-sided keep 墙，非新回归）；`goal_snap` 吸附后可达 100%；target_lost/stalls 为 0（自然 16/610s target_lost=2）；
   - 持续 NPC 16 610s soak：**FAIL（严格 over_budget_zero=1/36600，0.0027%）**：无诊断正常模式 610s；game p50/p95/p99/max=312.7/571.7/4844.2/26268.5µs；TickFire 549/1552/6009/26243µs（over=1）；30.00Hz，events 210752 全 ack/0 dropped，快照 292800；NPC 6/6 全程存活（alive_frac=1.0，engaged_frac=1.0），NPC 死/生 26/26，玩家死/生 528/527，攻击 6017/命中 3855，投射物 3826/3737/89；nav 4577 搜 2770 败（goal 2337+budget 433，因高搜索频率导致 p99 约 4.8ms；窗口内记录均回放验证为跳跃目标+keep 孤立分量，与实际目标一致）；CPU 7.42% 单核，goroutine 8→8，heap 4.82MB，GC 1062/pause 56.68ms；连续卡顿不成立（仅 1/36600 tick 超预算，p95 572µs），快照/事件/队列业务无影响（0 dropped/30Hz/无断线），单次 26ms 尖峰发生于无诊断正常测量轮，按规则不归因 GC/宿主/调度，未放宽断言/未复测到绿。
5. **自动化/回归**：两模块 gofmt/vet/build/全量、WSL Linux `-race`、Nakama 插件构建、受影响 Godot 回归（Terrain3D/vado/Go 离线回放）、PowerShell 演示、preflight/golden、最终 HEAD CI 三 Job 结果见 `test-results/m7-03/20261223-224424/SUMMARY.md`。

## 4. 未完成 / 未通过 / 受阻项

| 项 | 状态 | 说明 |
|---|---|---|
| 真实双图形客户端（导航 original/control、双 Godot 战斗/Boss/奖励/装备/商人/消耗品/切区重连、截图） | **BLOCKED / NOT RUN** | 本机 Docker `timeout 10 docker version` rc=124；GitHub Actions 实库 CI 不含图形/Godot 客户端；本机 Godot headless 传输探针、离线回放、headless 全量不能替代真实双窗口验收。 |
| 本机 Docker 真实容器 | **BLOCKED** | 同上；真实实库由 GitHub Actions 完成并通过。 |
| 持续 NPC 64 客户端严格 `over_budget_zero`/`control_drops_zero` | **FAIL（已定位并如实记录）** | over=2（诊断轮 4/1 波动；同批 run 3 次重测分别 2/1/4）与 control_drops=768；诊断证明超预算 tick 由事件突发时逐客户端 UDP Send 循环（15.7–23.7ms/1024–1856 次）主导；业务指标 30Hz、events_dropped=0、NPC/玩家战斗正常；未放宽断言、未改冻结 TickFire/事件复制协议；建议 16/32 并发或后续协议级批量/合并事件设计。 |
| 导航 keep 内部孤立分量 | 已知结构限制（未改玩法） | 中心 8×8m keep 塔楼 concave 墙 one-sided，内部 60 格导航分量与外部不连通；玩家可穿墙出，外部 NPC 不可进入，导致自然/NPC 场景的目标在 room 内时 `goal_snap` 后不可达或 A* 预算耗尽；回放验证，非新回归。 |
| 原版内容未全迁 | 未迁 | 90 件护甲/词缀/升级/宝石/银行/制作/市场、完整任务目标/编辑器、账号/角色产品化。 |
| 冻结协议限制 | 兼容桥接/需扩展评审 | TickFire v0.5.1 无 STATUS/HEAL/投射物/OwnState 完整字段；Godot 箭矢 owner/source/speed、武器与缺失 OwnState 字段为估计/预测；见 `TICKFIRE_GAP_APPENDIX_M7.md`。 |
| 其它平台 Terrain3D | 清单/脚本就绪，未跑其它平台 Godot | 仓库不提交平台二进制；Windows 已实测，Linux/macOS 需用官方 1.0.2 来源 prepare 后运行（本机未跑完整 Godot 其它平台）。 |

## 5. 数据库兼容性

- **真实 Nakama 3.26 + PostgreSQL 12.2 已验证**：角色集合 `eldmark` 单对象 OCC（`progress:<char>`，owner=用户，Revision 单调，RequestFingerprints 可选），堡垒集合 `eldmark_fortress`（`fortress:<id>`，runtime Storage 归属共享 zone-fortress 服务用户，storage version 为 md5(value)，插件 envelope 保存单调协议版本并以其 opaque version 做 CAS/`*` create）。
- **旧档兼容**：`format` ≤1；缺少 `char_ref`/`revision`/`fingerprints`/`buyback` 字段的旧记录可加载，身份补全、等级由 XP 重算、旧槽位规范化、无指纹重复键退化为 duplicate-only；真实 PG 旧格式 fixture + 重启读回已验证。
- **旧档/旧版本边界**：更老 `format>1` 拒绝；新增字段均可选/omitempty；`eldmark_fortress` 新集合不影响旧集合；envelope 对旧 raw-record 按 version=1 兼容读取。
- **M7-03 控制面修复兼容性**：`join_zone` 空注册表仍回退静态 env；非空但全失联/满时返回 UNAVAILABLE 码14（之前错误签 zone="" 票，所有 Zone 拒为 wrong zone）；显式 `zone_id` 行为不变（未知5/满8/不可用14）；不影响旧客户端正常 live 心跳路径。
- **未验证**：真实 DB 的长时间高并发 OCC 压测、`RequestFingerprints` 大档容量/归档、跨 PostgreSQL 版本升级、pg_dump/restore 演练。

## 6. 协议与客户端兼容性

- **网络协议**：TickFire wire DRAFT v1 + v3 SPAWN；ticket pv2（zone/realm/charref/HMAC/单次 nonce/30s）；旧 v1/v2 客户端拒绝；Zone 与 Godot 必须同版本。M7-03 未改变 wire 字节。
- **Godot 客户端**：M7-03 未改客户端游戏脚本，仅新增 `tools/m7_local_zone_probe.gd` 探针；`GoZoneTransport`/`NetClient`/`NetMessages` 兼容性沿用 M7-02 验证（ENet own LOADOUT 仅 Go 模式应用）。
- **Nakama RPC**：既有 RPC 兼容；M7-03 只修 `join_zone` 全失联错误路径语义（码14）并新增回归测试；无新 RPC/集合。
- **运维开关**：`-tick-diag`/`-load-npcs`/`-join-loadout`/`-acceptance-control` 等验收夹具默认关闭；生产默认路径无 diag 开销（`World.diag==nil`），NPC 夹具不改变默认世界。

## 7. 测试证据与门禁

- **GitHub Actions**：`1217d07` Real job SUCCESS（run `51368401828`，L2b 真实双 UDP 客户端 + 重启读回；go matrix 见 run）；`4ade16a` 工具提交；最终文档提交三 Job 与脱敏 summary 见 `SUMMARY.md`。
- **本机 Docker**：`timeout 10 docker version` rc=124；实际容器验收在 GitHub Actions 完成。
- **Terrain3D 干净检出**：`A/clean-checkout` 与 `A/A-clean-*.log`（缺库/错版本/损坏/恢复后 import、Terrain3D 7/7、vado 8/8、world boot rc0、preflight graphics rc0）。
- **真实实库证据**：`B/real-ci-1217d07.log`（L2b PASS 行、join_zone zone_id=vado_gris、L3 PASS、重启读回 `REAL_ZONE_PHASE2_OK`）；失败迭代 `B/B-ci-fail-*.log`。
- **本地 Godot 传输**：`B/local-godot-zone/`（probe WELCOME/SPAWN/OK）。
- **Stage C 原始数据**：`C/natural_{16,32,64}_60s/`、`C/npc_{16,32,64}_60s/`、`C/diag_natural_16_610s/`、`C/npc_64_diag_60s/`、`C/npc_64_diag1024_60s/`、`C/soak_npc_16_610s/`、`C/nav-replay-*.log`、`C/_aborted/`（旧夹具中止轮保留）。
- **最终门禁**：见 `SUMMARY.md`（最终 SHA 的演示、preflight、golden 26、两模块 vet/build/全量、WSL race、Nakama 插件构建、受影响 Godot 回归、最终 CI run 链接、最新远端 HEAD）。

## 8. 性能数据摘要（非生产容量承诺）

- M7-03 自然场景（独立 `cmd/go-zone` + `cmd/m7-loadbot` 进程，60s 窗口，同一窗口重置双 ring）：16/32/64 全 PASS（game p99 721/1056/1686µs，max 1420/2451/2735µs；TickFire p99 1664/3277/7387µs，max 2670/5275/12011µs；over=0；30.00Hz；CPU 6.15/10.34/27.81% 单核；GC 114/261/661）。
- 自然 16 610s 有界诊断：PASS over=0，p99 727µs/max 5939µs，TickFire p99 1629µs/max 6681µs，30Hz，events 144112/acked 144080/dropped 0；窗口内慢 tick 2 条（5.8–5.6ms 阶段），无 >16.67ms。
- 持续 NPC（6×HP12000 respawn4s，北院连通区）：16/32 PASS（over=0，p99 5196/5619µs，NPC 0/5 死与 0/5 重生，alive/engaged 100%）；64 FAIL（over 2 / control_drops 768；p99 1661µs/max 8498µs；NPC 11 死/11 重生；30Hz/0 dropped）；有界诊断对齐 4 个 >16.67ms tick 到 Send 循环 15.7–23.7ms（1024–1856 Send）。
- 结论：16/32 持续 NPC 与自然 64 运行稳定；64 持续 NPC 在事件突发时逐客户端 UDP 发送循环成为明确瓶颈，超过严格 tick 预算并伴随非关键 control queue 丢弃（无事件丢失/快照缺失）；未放宽断言、未修改冻结 TickFire/协议；不将 60s/610s 数据外推生产容量；运营建议 16/32 并发或后续做事件合并/批量传输协议评审。

## 9. 集成风险

- **真实双图形未验收**：最大风险项；Go/ENet/Godot 桥接与真实实库/本地 headless 传输已验证，但图形渲染、输入手感、双窗口完整旅程与截图仍待 Docker 恢复后验收。
- **变更面大**：相对 main 约 187 提交、330 文件、+112k 行；建议整体评审/合并，不随意 cherry-pick。
- **真实 Nakama Storage/控制面语义**：依赖 runtime Storage 属主=调用者与 md5 value 版本；`join_zone` 丢失心跳错误路径已修（码14）但 Zone 心跳间隔/注册表 TTL 行为需生产监控；测试用临时身份，不触碰用户数据。
- **Terrain3D 原生依赖**：不在 Git 中，由清单+prepare 脚本管理；新开发者/CI 图形环节需提供合法 1.0.2 来源；缺库会阻塞图形/Godot，离线 Go 演示可用。
- **64 持续 NPC 压力**：严格失败已定位；若上线大量弓箭/高事件频率，需评估 TickFire/事件复制层批量化或 Zone 并发上限。
- **CI 时长/成本**：Real job ~5–8 分钟、Go matrix ~6–10 分钟；GitHub runner 缓存/配额需观察。

## 10. 回退方案

- 当前所有工作仅在 `m7/integration-delivery`；`main`、`m6/player-combat`、`m6/npc-navigation`、`m6/npc-combat` 与 TickFire/两个 original 未改，可随时不合入。
- 若合入后需要回退：在 main 上对 merge commit 做一次反向 revert（不改写历史）；数据库 schema 无破坏性变更（仅既有 RPC 错误路径语义修正，旧档可读）；`terrain3d_bins.sha256`/`prepare_terrain3d.sh`/文档可直接保留或随 revert 移除，不影响 Go 服务端；`-tick-diag`/`-load-npcs`/`-join-loadout`/`-acceptance-control` 默认关闭，回退无需迁移数据。
- 运行开关：`-npc-passive`、`-npc-max-health`、`-tick-diag*`、`-load-npcs*` 均默认关闭/0；`real-nakama` job 仅推 `m7/integration-delivery` 时运行，可在 workflow 移除。
- 数据库回退：不要无备份清库；堡垒/角色记录兼容旧格式；真实 postgres 12.2 镜像版本固定。

## 11. 主分支集成预演（非破坏性，不实际合并）

在 `wt-integration` 执行（均不改变工作树/远端）：
```bash
git fetch origin --prune
git log --oneline --decorate main..origin/m7/integration-delivery | head -30
git diff --stat main...origin/m7/integration-delivery | tail -3
git merge-tree --write-tree main origin/m7/integration-delivery   # 仅内存合并树检查，不写 refs/工作树
```
预演结果见 `test-results/m7-03/20261223-224424/SUMMARY.md`（记录 merge-tree tree OID 与冲突检查结果）。实际合并命令（仅在用户批准且 Docker 双图形验收解除 BLOCKED 后）：`git switch main && git merge --no-ff origin/m7/integration-delivery -m "Merge M7 integration delivery"`，不使用 force/改写历史；合并前保留本分支与版本记录（TickFire v0.5.1 / Go 1.23.2 / Godot 4.7.2 / Nakama 3.26.0 / PG 12.2 / 协议 DRAFT v1 + v3）。

## 12. 合并建议与 GO / NO-GO

**NO-GO（暂不合并 main，留给用户判断）。**

理由：
1. **GO 的方面**：M7-03 主要缺口已闭环——干净检出 Terrain3D 依赖可复现准备/校验并通过导入/世界/测试；真实 PostgreSQL+Nakama+插件+独立 Go Zone+两个真实 UDP 客户端完整战斗/奖励/任务/重启读回在 GitHub Actions 实库实际 PASS；控制面 `join_zone` 全失联空 zone 票 bug 修复并有单测；自然 16/32/64 与 16 610s 诊断 PASS；持续 NPC 16/32 PASS；64 失败已按同 tick 证据定位到发送循环瓶颈并如实记录；导航失败分类/回放可达性验证完成；两模块/race/插件/受影响 Godot/演示/CI 门禁见 SUMMARY。
2. **NO-GO 阻塞项**：真实双图形客户端与双窗口完整联机验收（original/control 导航、双 Godot 战斗/Boss/奖励/装备/商人/消耗品/切区重连、版本一致截图）因本机 Docker 不可用 **BLOCKED / NOT RUN**；持续 NPC 64 客户端严格 `over_budget_zero` FAIL（已定位 Send 循环瓶颈但未改冻结协议/未放宽断言）。
3. **解除条件**：恢复 Docker 后执行 `scripts/m7_real_nakama_e2e.sh` 本机复核与既有 `scripts/m6_*_e2e.sh` 双图形验收并归档截图/退出码；评估 64 并发上限（16/32）或完成事件批量/合并协议评审后复测；复核最终 HEAD CI 三 Job 与 `SUMMARY.md`；随后普通 merge commit 合入 main。
