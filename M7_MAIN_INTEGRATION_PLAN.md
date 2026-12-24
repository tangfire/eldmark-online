# M7-04 主分支集成预演与合并建议（不执行合并）

> 分支：`m7/integration-delivery`（只推此分支）；`main` / `origin/main` 保持 `ccf08f42b2448f102b646fc8d78bf26c96b0afa4` 未合并、未建 tag、未强推；TickFire `v0.5.1`、`eldmark-original`、`nakama-template-original` 与其他来源分支未改。
> 证据目录：`test-results/m7-04/20261224-130754/`（本机 Docker rc=124；真实 PostgreSQL/Nakama 验收在 GitHub Actions ubuntu-latest 实际执行；M7-04 完成本机双真实图形局部演示与终态性能回归）。

## 1. 当前基线统计（相对 main，基于功能提交 `1217d07` + 工具 `4ade16a`；最终文档提交后以 SUMMARY 为准）

| 项 | 值 |
|---|---|
| 仓库 | `tangfire/eldmark-online` |
| `main` / `origin/main` | `ccf08f42b2448f102b646fc8d78bf26c96b0afa4`（未改） |
| 已验证功能基线 | `m6/player-combat` = `dd1fd92242c44f5990190d8dbe7c99d17ddf4c02`（未改） |
| M7-01 最终提交 | `b758e8d2784b889f8702275d2f182c3477f494e9` |
| M7-02 最终提交 | `14a6a51346283d95fb968970822d61dbeb4ae886` |
| M7-03 提交 | `0926763` A Terrain3D 清单/准备/preflight；`40f850b`/`a2acdda` B 独立 Zone+双 UDP 客户端 CI；`9f3131c` C tick 诊断/导航分类/持续 NPC 夹具/世界时间序列；`32ec355`/`f02c3dd` 真实 bandit 等待新体 SPAWN/同体 RESPAWN；`7e9d04f`/`7957501` 验收失败诊断；`d476727` 夹具移至连通导航区 + nav replay；`1217d07` 修复 Nakama 全失联 Zone 分配空 zone 票（UNAVAILABLE 码14）+ 回归测试；`4ade16a` nav replay 可达性校验 + 本地 Godot-Zone 探针/脚本；`0ddd959` 最终文档 |
| M7-04 提交 | `24e216f` A 存活统计修正/每 tick 分布；`5e57c92` B 线缆级事件/ACK 诊断 + 同 tick 寻路慢搜索追踪；`eb0d6f0` C 本机双真实图形 Godot 局部演示；`9370b5c` TickFire v0.6.0 评审；`8ccff8d` B 有界寻路失败退避 + loadbot tick 同步 + load 脚本绝对路径；最终文档提交见 `SUMMARY.md` |
| 差异统计（M7-04 最终） | 见 `test-results/m7-04/20261224-130754/SUMMARY.md`（`git rev-list --count main..HEAD` / `git diff --shortstat main...HEAD`） |
| TickFire | `github.com/tangfire/tickfire v0.5.1`（module 依赖，无 replace/go.work；框架未修改） |
| 运行时版本 | Go 1.23.2（zone）/ 1.23.5（nakama-server go.mod）；Nakama 3.26.0 插件；PostgreSQL 12.2-alpine；Godot 4.7.2；协议 DRAFT v1 + v3 SPAWN（ticket pv2） |

## 2. 提交范围与阶段

- **M7-04 新增（本分支）**：
  - A `24e216f`：修正 `World.publishLiveStats` 仅统计 `!Dead` 存活 NPC（独立复核测试先红后绿）；分列 registered/corpses/alive/engaged 与每 tick alive-any/alive-hist 0..15+ 累计；同体复活/新实体补员/堡垒换防增援/尸体清理测试；summary 区分“每 tick 至少一名存活/全部配置存活/有交战 tick 比例”；旧 M7-03 报告口径更正说明。
  - B `5e57c92`：修正 diagGame 重复观测；逐 tick wire 分解（drained 类型、首发送/重传按 `(session,event seq)`、真实字节/调用/扇出、ACK 入站、`ControlDropsCritical` 分列）；loadbot ACK/重复与 `random|burst|stagger`；`/debug/nav-slow` 慢搜索记录与 `/debug/tick-diag` 同 tick 关联；64 客户端 random PASS / burst FAIL / stagger FAIL 严格断言失败证据保留；`TICKFIRE_v0.6.0_EVENT_BATCHING_REVIEW.md` 只读评审。
  - B `8ccff8d`：steer 层有界寻路失败退避（`60+netID%60` tick，目标移动>1.5m/落地切层>0.62m/门状态变化/成功搜索立即重试，保留 partial path，`game_nav_fail_backoffs`）；`nav_backoff_test.go` 4 项 + 262 起点/跨层/环形停滞/破门回归；loadbot 落后按 snapshot lead 同步 tick（旧 loadbot 在宿主卡顿后持续发过期 tick 致 `inputs_rejected`）；load 脚本 OUT 绝对路径修复；summary 显示 backoffs。
  - C `eb0d6f0`：`scripts/m7_local_dual_godot_zone.sh` + `godot-client/tools/m7_dual_client_driver.gd` + `scripts/m7_dual_demo_verify.py`：独立 Go Zone + 两个真实 Vulkan Godot OnlineMain 客户端（正式传输/地图/HUD/渲染/正常 HMAC 票）+ 真实截图/动作/NPC 轨迹/退出码验证（36/36 PASS）；明确缺 Nakama 登录/落库/切区与本地 bow 夹具。
- **M7-03（`0ddd959` 及之前）**：A–D 见 `test-results/m7-03/20261223-224424/SUMMARY.md`。
- **M7-02（`14a6a51` 及之前，已由独立复核确认）**：A PowerShell 入口 + CI clean checkout；B GitHub Actions 真实 PostgreSQL/Nakama/插件/独立 Zone + 玩家经济探针；C Godot 全量 3613/3613；D 独立进程负载/soak；E 文档。
- **M7-01 及更早**：见 `M7-02` 集成计划历史与 `PROGRESS.md`。

## 3. 当前版本真实通过的功能

- **M7-04 新增通过/已交付**：
  1. **存活/尸体/交战统计**：`game_live_npcs` 仅存活 NPC；registered/corpses/engaged 分列；每 tick 累计与存活直方图；独立复核测试/生命周期测试/旧报告 fallback PASS；旧报告口径更正。
  2. **线缆级诊断/64 客户端对照**：首发送/重传/ACK/字节/扇出/control 分类完整；应用侧无重复广播；64 random PASS、burst/stagger FAIL 原因明确（冻结 TickFire 逐事件×逐客户端 Send + ACK/重传放大）；TickFire v0.6 评审独立文档（框架只读）。
  3. **寻路尖峰同 tick 诊断 + 有界退避**：610s 诊断 651 条 4096 展开预算搜索全部追 keep 孤立分量目标，窗口最高 26.1ms，tick28114 等 16 条与 tick-diag 对齐；有界退避 4 项测试与 262 起点/跨层/停滞/破门回归通过；loadbot 落后 tick 同步修正。
  4. **本机双真实图形 Godot 局部演示**：两个真实 Vulkan `OnlineMain` 客户端 + 独立 Go Zone + 正常 HMAC 票据；双方可见/移动/跳跃/闪避/弓箭/技能/命中/死亡/重生；24 真实截图；平均 FPS 101/112；共享 tick 118 个 NPC 轨迹差 0.0m；验证 36/36 PASS；明确缺 Nakama 登录/落库/切区与本地 bow 夹具。
  5. **终态性能回归/门禁**：60s 正常/诊断矩阵全部保留（自然 16/32 与持续 NPC 16 正常 PASS；其余失败已分类）；16 客户端 610s 正常/诊断、最终 CI 与本地门禁见 `SUMMARY.md`。
- **M7-03 历史已验证**：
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
| M7-04 终态性能（自然/持续 NPC 60s 与 16 客户端 610s，正常/诊断） | **60s 矩阵多轮 FAIL，610s 见 SUMMARY；严格断言未放宽** | 终态 60s：自然 16/32 PASS、自然 64 FAIL（over1/control256）；持续 NPC 正常 16 PASS、32 FAIL（over1）、64 FAIL（over4/control384）；诊断 16/32/64 FAIL（over2/2/1）；分类为宿主调度/Send 脉冲、冷瓦片构建 16–20ms 与事件突发 Send（64）。64 burst/stagger 严格 FAIL（over117/control237973；over1/control128）根因为冻结 TickFire v0.5.1 逐事件×逐客户端 Send + ACK/重传放大，需 v0.6 批量协议评审后复测；未改框架/未放宽断言。 |
| 本机双真实图形 Godot 局部演示 | **PASS（局部，不替代实库验收）** | 独立 Go Zone + 两个真实 Vulkan `OnlineMain` 客户端 + 正常 HMAC 票据；36/36 验证通过；缺 Nakama 登录/落库/切区、本地 bow 夹具；真实 original/control 双窗口仍 BLOCKED/NOT RUN。 |
| 真实双图形客户端（导航 original/control、双 Godot 战斗/Boss/奖励/装备/商人/消耗品/切区重连、截图） | **BLOCKED / NOT RUN** | 本机 Docker `timeout 10 docker version` rc=124；GitHub Actions 实库 CI 不含图形/Godot 客户端；本机双图形局部演示、Godot headless 传输探针、离线回放、headless 全量不能替代真实双窗口实库验收。 |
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
- **M7-04 指标/兼容性**：`game_live_npcs` 口径修正为仅存活 NPC；需要含尸体注册数的消费者改用新增 `game_npc_registered`（旧 M7-03 报告中 `live_npcs=6 全程/alive_frac=1.0` 已注明口径更正）。新增指标/端点/开关均默认关闭或向后兼容：`-nav-diag-slow`/`-nav-diag-max`/`-nav-fail-ring`/`-load-npc-center-x/z`/`-fire-mode`、`/debug/nav-slow`、`game_nav_fail_backoffs`、`tickfire_zone_control_drops_critical`、wire 诊断字段（仅 `-tick-diag` 启用时采集）；无数据库 schema 变更。loadbot 落后 tick 同步仅修正测试客户端过期输入，不改变服务器输入窗口/协议。
- **未验证**：真实 DB 的长时间高并发 OCC 压测、`RequestFingerprints` 大档容量/归档、跨 PostgreSQL 版本升级、pg_dump/restore 演练。

## 6. 协议与客户端兼容性

- **网络协议**：TickFire wire DRAFT v1 + v3 SPAWN；ticket pv2（zone/realm/charref/HMAC/单次 nonce/30s）；旧 v1/v2 客户端拒绝；Zone 与 Godot 必须同版本。M7-03 未改变 wire 字节。
- **Godot 客户端**：M7-03 未改客户端游戏脚本，仅新增 `tools/m7_local_zone_probe.gd` 探针；`GoZoneTransport`/`NetClient`/`NetMessages` 兼容性沿用 M7-02 验证（ENet own LOADOUT 仅 Go 模式应用）。
- **M7-04 协议与客户端**：TickFire v0.5.1 只读未改、wire 字节未变；新增批量事件/批量 ACK 仅写入独立评审 `TICKFIRE_v0.6.0_EVENT_BATCHING_REVIEW.md`（`MsgEventBatch=0x15`/`MsgEventAckBatch=0x16`、v3 回退/v4 协商、MTU/顺序/背压/测试计划），本轮不实现。Godot 游戏脚本未改；新增仅测试工具 `tools/m7_dual_client_driver.gd`（真实 OnlineMain/Input/相机/截图，本地直连）与 `scripts/m7_local_dual_godot_zone.sh`/`m7_dual_demo_verify.py`；正式客户端 `GoZoneTransport`/`NetClient` 行为（事件逐到达 ACK、输入 60Hz/冗余 4-8）未变。loadbot 增加 ACK/重复计数、`fire-mode` 与落后 tick 同步（测试夹具）；`cmd/go-zone` 新增只读调试端点 `/debug/nav-slow` 与验收指标，默认世界/规则不变（寻路仅在失败后增加 1–2s 重试间隔，目标移动/落地切层/门变立即重试）。
- **Nakama RPC**：既有 RPC 兼容；M7-03 只修 `join_zone` 全失联错误路径语义（码14）并新增回归测试；无新 RPC/集合。
- **运维开关**：`-tick-diag`/`-load-npcs`/`-join-loadout`/`-acceptance-control` 等验收夹具默认关闭；生产默认路径无 diag 开销（`World.diag==nil`），NPC 夹具不改变默认世界。

## 7. 测试证据与门禁

- **M7-04 证据（`test-results/m7-04/20261224-130754/`）**：`A/`（存活 red/control/生命周期/旧报告 fallback/smoke）；`B/`（64 random/burst/stagger 诊断、smoke wire/nav、优化前 16 客户端 610s 诊断与 `nav_analysis.txt`、`after_opt30_16_60s_diag`、`stale_after_opt_16_60s_diag`）；`C/`（Docker 探测 rc=124、`local_dual/` 双图形演示报告/截图/zone 日志/验证）；`D/`（终态自然/持续 NPC 16/32/64 60s 正常与诊断、16 610s 正常/诊断）；`P/`（最终门禁/WSL race/插件/LF gofmt/合并预演）；`CHECKPOINT.md`/`SUMMARY.md`。
- **M7-04 最终门禁（见 `SUMMARY.md`）**：`m6_4_demo.sh`/PowerShell、`m7_preflight.sh`、`m7_golden_check.sh`、`m7_ps_entry_selftest.ps1`、两模块 vet/build/全量、WSL Linux `-race`、Nakama 插件构建、受影响 Godot（`test_vado_gris`/`test_go_`）、本机 headless 传输探针、本机双图形演示、最终提交 GitHub Actions 三 Job、远端 HEAD 与 merge-tree 预演。
- **GitHub Actions**：`1217d07` Real job SUCCESS（run `51368401828`，L2b 真实双 UDP 客户端 + 重启读回；go matrix 见 run）；`4ade16a` 工具提交；最终文档提交三 Job 与脱敏 summary 见 `SUMMARY.md`。
- **本机 Docker**：`timeout 10 docker version` rc=124；实际容器验收在 GitHub Actions 完成。
- **Terrain3D 干净检出**：`A/clean-checkout` 与 `A/A-clean-*.log`（缺库/错版本/损坏/恢复后 import、Terrain3D 7/7、vado 8/8、world boot rc0、preflight graphics rc0）。
- **真实实库证据**：`B/real-ci-1217d07.log`（L2b PASS 行、join_zone zone_id=vado_gris、L3 PASS、重启读回 `REAL_ZONE_PHASE2_OK`）；失败迭代 `B/B-ci-fail-*.log`。
- **本地 Godot 传输**：`B/local-godot-zone/`（probe WELCOME/SPAWN/OK）。
- **Stage C 原始数据**：`C/natural_{16,32,64}_60s/`、`C/npc_{16,32,64}_60s/`、`C/diag_natural_16_610s/`、`C/npc_64_diag_60s/`、`C/npc_64_diag1024_60s/`、`C/soak_npc_16_610s/`、`C/nav-replay-*.log`、`C/_aborted/`（旧夹具中止轮保留）。
- **最终门禁**：见 `SUMMARY.md`（最终 SHA 的演示、preflight、golden 26、两模块 vet/build/全量、WSL race、Nakama 插件构建、受影响 Godot 回归、最终 CI run 链接、最新远端 HEAD）。

## 8. 性能数据摘要（非生产容量承诺）

- **M7-04 终态 60s（Windows 10.0.26100，i7-13650HX 14C/20T，Go 1.23.2；`D/`，严格断言未放宽）**：自然 16 PASS（game p99 774.9µs/max 6930µs；over0/control0）、自然 32 PASS（p99 1145.6µs/max 2773µs；over0/control0）、自然 64 FAIL（p99 1942.4µs/max 6574µs；over1/control256/bot_dup256）；持续 NPC 正常 16 PASS（p99 1208.8µs/max 13116µs；over0/control0）、32 FAIL（p99 1002.3µs/max 37481µs；over1/control0）、64 FAIL（p99 1898.1µs/max 23297µs；over4/control384/bot_dup384）；诊断 16/32/64 FAIL（game max 24015/16567/21930µs；over2/2/1；分类：冷瓦片构建 16–20ms、宿主调度/Send 脉冲 20–24ms、npc_inputs 21ms 无 nav_search delta）；全部失败轮保留，不因单轮通过改变结论。
- **M7-04 64 客户端对照**：random PASS（over0/control0/retrans0）；burst FAIL（over117/control237973/critical0/重传237973=bot重复）；stagger FAIL（over1/control128/retrans128）；根因 TickFire v0.5.1 逐事件×逐客户端 UDP Send + ACK/重传放大（与 16 客户端 610s 的寻路尖峰是两类不同问题）。
- **M7-04 寻路**：优化前 16 客户端 610s 诊断 651 条 4096 展开预算搜索全部指向 keep 孤立分量 grounded 目标（窗口单次最高 26.1ms，慢搜索总耗时 4.01s/610s）；有界退避 60+netID%60 tick 后 60s 诊断 16/32/64 客户端 searches=320/256/170、failures=112/80/56、backoffs=182/100/68；**终态 16 客户端 610s 正常模式**：搜索 2832（旧 soak 4577，-38%）、失败 991（旧 2770，-64%）、backoffs=1700、stalls=0，严格 **FAIL over=8/36600 (0.0219%)**，game p50/p95/p99/max=219.2/421.9/625.5/29138.9µs，TickFire 539/1299/4209/30039µs，30Hz、events 212400 全 ACK/0 dropped、control_drops=0、inputs_rejected=0、NPC alive_any=1.0/all_configured=0.8302/corpse=0.1698/engaged=1.0、NPC 死/生27/27；610s 诊断终态 **FAIL over=4/36601 (0.0109%)**：game p50/p95/p99/max=277.8/506.6/723.0/40997.6µs、TickFire 558/1567/3092/64150µs、30Hz、events 213232 全 ACK/0 dropped/control_drops=0/retrans=0/inputs_rejected=0、NPC alive_any=1.0/all_configured=0.8378/corpse=0.1622/engaged=1.0、死/生29/29；searches=2660/failures=1003(goal800+budget203)/backoffs=1643；窗口 203 条预算慢搜索合计 1.036s、最高 11.285ms（旧 4.012s/26.097ms）、无寻路 tick 超预算；4 个超预算全部分类为 adapter 外宿主暂停 21.79/41.00/22.08ms（world 0.24–0.27ms）与 tick25171 单次 UDP Send 63.12ms（TickFire 64.15ms）。
- M7-03 自然场景（独立 `cmd/go-zone` + `cmd/m7-loadbot` 进程，60s 窗口，同一窗口重置双 ring）：16/32/64 全 PASS（game p99 721/1056/1686µs，max 1420/2451/2735µs；TickFire p99 1664/3277/7387µs，max 2670/5275/12011µs；over=0；30.00Hz；CPU 6.15/10.34/27.81% 单核；GC 114/261/661）。
- 自然 16 610s 有界诊断：PASS over=0，p99 727µs/max 5939µs，TickFire p99 1629µs/max 6681µs，30Hz，events 144112/acked 144080/dropped 0；窗口内慢 tick 2 条（5.8–5.6ms 阶段），无 >16.67ms。
- 持续 NPC（6×HP12000 respawn4s，北院连通区）：16/32 PASS（over=0，p99 5196/5619µs，NPC 0/5 死与 0/5 重生，alive/engaged 100%）；64 FAIL（over 2 / control_drops 768；p99 1661µs/max 8498µs；NPC 11 死/11 重生；30Hz/0 dropped）；有界诊断对齐 4 个 >16.67ms tick 到 Send 循环 15.7–23.7ms（1024–1856 Send）。
- 结论：16/32 持续 NPC 与自然 64 运行稳定；64 持续 NPC 在事件突发时逐客户端 UDP 发送循环成为明确瓶颈，超过严格 tick 预算并伴随非关键 control queue 丢弃（无事件丢失/快照缺失）；未放宽断言、未修改冻结 TickFire/协议；不将 60s/610s 数据外推生产容量；运营建议 16/32 并发或后续做事件合并/批量传输协议评审。

## 9. 集成风险

- **真实双图形实库未验收**：最大风险项；M7-04 本机双真实图形局部演示已验证渲染/输入/战斗/NPC 轨迹（缺 Nakama 登录/落库/切区），但完整 original/control 双窗口实库旅程（导航对照、Boss/奖励/装备/商人/消耗品/切区重连、截图）仍待 Docker 恢复后验收。
- **M7-04 性能/协议风险**：64 客户端 burst/stagger 严格 FAIL（over117/control237973；over1/control128），终态 60s 部分轮次也有 1–4 个超预算；冻结 TickFire v0.5.1 无法在应用侧安全合批/丢弃事件，需按 `TICKFIRE_v0.6.0_EVENT_BATCHING_REVIEW.md` 在独立框架仓库实现批量事件/ACK 后复测；宿主调度/单次 UDP Send 20ms 尖峰与冷瓦片构建（83 tile 57ms 预热/16–20ms 窗口）仍会偶发超预算，不做“已彻底消除”承诺。
- **M7-04 指标口径变更**：`game_live_npcs` 仅存活，旧 dashboard/脚本若需含尸体数量应改用 `game_npc_registered` 或 `game_npc_corpses`；旧 M7-03 报告已加更正说明。
- **寻路结构限制**：keep 塔楼内部 60 格孤立分量导致部分玩家目标不可达（NPC 只能到最近可达点并周期重试），有界退避降低重复 4096 展开搜索频率但不改变可达性；若产品需要 NPC 进入 keep/楼梯需地图/导航图设计变更，不在本轮范围。
- **变更面大**：相对 main 约 187 提交、330 文件、+112k 行；建议整体评审/合并，不随意 cherry-pick。
- **真实 Nakama Storage/控制面语义**：依赖 runtime Storage 属主=调用者与 md5 value 版本；`join_zone` 丢失心跳错误路径已修（码14）但 Zone 心跳间隔/注册表 TTL 行为需生产监控；测试用临时身份，不触碰用户数据。
- **Terrain3D 原生依赖**：不在 Git 中，由清单+prepare 脚本管理；新开发者/CI 图形环节需提供合法 1.0.2 来源；缺库会阻塞图形/Godot，离线 Go 演示可用。
- **64 持续 NPC 压力**：严格失败已定位；若上线大量弓箭/高事件频率，需评估 TickFire/事件复制层批量化或 Zone 并发上限。
- **CI 时长/成本**：Real job ~5–8 分钟、Go matrix ~6–10 分钟；GitHub runner 缓存/配额需观察。

## 10. 回退方案

- 当前所有工作仅在 `m7/integration-delivery`；`main`、`m6/player-combat`、`m6/npc-navigation`、`m6/npc-combat` 与 TickFire/两个 original 未改，可随时不合入。
- 若合入后需要回退：在 main 上对 merge commit 做一次反向 revert（不改写历史）；数据库 schema 无破坏性变更（仅既有 RPC 错误路径语义修正，旧档可读）；`terrain3d_bins.sha256`/`prepare_terrain3d.sh`/文档可直接保留或随 revert 移除，不影响 Go 服务端；`-tick-diag`/`-load-npcs`/`-join-loadout`/`-acceptance-control` 默认关闭，回退无需迁移数据。
- 运行开关：`-npc-passive`、`-npc-max-health`、`-tick-diag*`、`-load-npcs*`、M7-04 新增 `-nav-diag-slow/-nav-diag-max/-nav-fail-ring`、`-load-npc-center-x/z`、`-fire-mode` 均默认关闭/保持原默认；`real-nakama` job 仅推 `m7/integration-delivery` 时运行，可在 workflow 移除；本地双图形演示/headless 探针均为测试工具，不进入生产路径。
- M7-04 行为/指标回退注意：`game_live_npcs` 口径已修正（0=无存活），旧消费者改用 `game_npc_registered`；若合入后需回退仅 revert merge commit，不改数据库；寻路失败退避只改变失败后的重试节奏（1–2s，落点/移动/门变仍立即重试），回退该常量即可恢复旧行为；诊断端点与指标无状态、无 schema。
- 数据库回退：不要无备份清库；堡垒/角色记录兼容旧格式；真实 postgres 12.2 镜像版本固定。

## 11. 主分支集成预演（非破坏性，不实际合并）

在 `wt-integration` 执行（均不改变工作树/远端）：
```bash
git fetch origin --prune
git log --oneline --decorate main..origin/m7/integration-delivery | head -30
git diff --stat main...origin/m7/integration-delivery | tail -3
git merge-tree --write-tree main origin/m7/integration-delivery   # 仅内存合并树检查，不写 refs/工作树
```
预演结果见 `test-results/m7-04/20261224-130754/SUMMARY.md`（记录 merge-tree tree OID、最终差异统计、远端 HEAD 与冲突检查结果；不写 refs/工作树）。实际合并命令（仅在用户批准且 Docker 双图形实库验收解除 BLOCKED 后）：`git switch main && git merge --no-ff origin/m7/integration-delivery -m "Merge M7 integration delivery"`，不使用 force/改写历史；合并前保留本分支与版本记录（TickFire v0.5.1 / Go 1.23.2 / Godot 4.7.2 / Nakama 3.26.0 / PG 12.2 / 协议 DRAFT v1 + v3）。

## 12. 合并建议与三结论

**结论一（是否达到校招可展示标准）：达到校招展示标准，但必须带明确边界展示。** 可展示：真实 Go Dedicated Zone + Nakama 生产处理器/真实 PostgreSQL Actions 闭环、真实 UDP/真实进程测试矩阵、Godot 4.7.2 真实图形双客户端局部演示（独立 Zone、正常 HMAC 票据、真实地图/渲染/24 张截图/共享 tick NPC 轨迹 0.0m 差异、36/36 验证）、完整诊断/性能/回归证据链与诚实失败记录（64 burst/stagger、60s 超预算、Docker BLOCKED）。不可宣称：真实 Nakama/PostgreSQL 双图形 original/control 双窗口完整旅程、生产并发容量、全量原版内容。

**结论二（是否建议合入 main）：暂不建议合入（NO-GO，留给用户决定）。** 阻塞：① 本机 Docker rc=124 → 真实双图形 original/control 双窗口实库全旅程（导航对照、Boss/奖励/装备/商人/消耗品/切区重连、截图/退出码）**BLOCKED / NOT RUN**（本地双图形演示不等同）；② 持续 NPC 64 客户端严格 `over_budget_zero`/`control_drops_zero` 在 burst/stagger FAIL（over117/control237973、over1/control128），终态 60s 部分轮次也出现 1–4 个超预算；已定位为冻结 TickFire v0.5.1 逐事件×逐客户端发送 + ACK/重传放大与偶发宿主/冷瓦片尖峰，未改框架/未放宽断言；解除需按 `TICKFIRE_v0.6.0_EVENT_BATCHING_REVIEW.md` 在独立框架仓库实现并复测，或由用户明确接受 16/32 并发边界并仍保留失败记录。③ M7-04 的存活口径指标变更为非破坏性但下游看板需同步。

**结论三（可真实宣称的并发容量/玩法范围/性能边界）**：
- 并发：单机固定测试夹具下，16 客户端自然 60s 与 16 客户端持续 NPC 60s 正常模式 PASS；32 自然 60s PASS（终态）；64 客户端仅在常规相位（random）60s 诊断过绿，burst/stagger 与部分正常/诊断轮 FAIL；不能宣称 64 稳定，亦不将 60s/610s 夹具推算生产容量；16 客户端长测（610s）正常/诊断结果见 `SUMMARY.md`（短时验证与持续稳定承诺分开）。
- 玩法：已验证动作机/连击/蓄力/格挡/闪避、弓箭/六个技能、状态、投射物、NPC AI/导航/战斗/队长 Boss/增援/换防/尸体、堡垒与异步持久化、任务/XP/金币/装备/商城/消耗品/切区重连在自动/真实 UDP/实库 Actions（两个真实 UDP 客户端）层通过；本机双真实图形局部演示覆盖进入真实地图、双方可见、移动/跳跃/闪避、弓箭/技能 1-3、NPC 命中/死亡/重生/自身死亡重生与截图；不宣称已覆盖完整 original/control 双窗口全旅程。
- 性能：16 客户端 60s 正常 p99 1.2ms/max 13.1ms（本次终态单次样本）；16 客户端 610s 正常模式严格 FAIL over=8/36600 (0.0219%)、game p99 625.5µs/max 29138.9µs、30Hz/events 212400 全 ACK/0 dropped/inputs_rejected=0、寻路搜索/失败较 M7-03 降 38%/64%、NPC alive_any=1.0/all_configured=0.8302/engaged=1.0；610s 诊断模式严格 FAIL over=4/36601 (0.0109%)、game p99 723µs、4 个超预算全部为非寻路（3 个 adapter 外宿主暂停 22–41ms + 1 个单次 UDP Send 63ms，world 0.21–0.27ms、nav_delta=0、gap≤0.01ms），寻路慢搜索最高 11.3ms 且无寻路 tick 超预算、失败较 M7-03 -63%；64 客户端事件突发 Send 循环/重传会超过 16.67ms（burst TickFire max 79.3ms、control_drops 237973）且偶发宿主调度/冷瓦片 16–50ms 尖峰；所有口径为固定机器夹具实测，非生产 SLA。
