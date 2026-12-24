# 面试指南：TickFire + Eldmark Online（Nakama + Go Dedicated Zone）

> 本指南已按 2026-12-24 M7-04 状态更新；旧的 M3/M4/M7-01 数值/“未迁移”描述已失效，以本文件与 `M7_CAREER_DELIVERY_CN.md`、`M7_01_SOURCE_READING_CN.md`、`architecture/PLAYER_COMBAT*.md`、`architecture/SIMULATION.md`、`test-results/m7-04/20261224-130754/SUMMARY.md`、`test-results/m7-03/20261223-224424/SUMMARY.md` 为准。只描述实际实现与实测证据；本机 Docker 阻塞的真实双图形 original/control 验收标为 BLOCKED/NOT RUN（M7-04 完成本机双真实图形 Godot 局部演示，缺 Nakama 登录/落库/切区，不替代实库双窗口验收）；真实 PostgreSQL/Nakama 已由 GitHub Actions 实库 job 验证（含独立 Zone + 双 UDP 客户端），不伪造。

## 1. 三分钟与十分钟路线

- **3 分钟**：`M7_CAREER_DELIVERY_CN.md` §1（定位→Nakama/Go Zone/TickFire 分工→60Hz 无 IO/一致性两个难点→可验证性→边界）。
- **10 分钟**：同文件 §2（先跑 `bash wt-integration/scripts/m6_4_demo.sh`，再讲架构/调用链/一致性/异步持久化/客户端桥接/性能/限制）。
- 最短可复跑命令（无需 Docker）：

```bash
cd D:/FedLab04/eldmark-nakama-migration
bash wt-integration/scripts/m6_4_demo.sh          # 期望 M6_4_DEMO_OK
# Windows PowerShell:
powershell -NoProfile -ExecutionPolicy Bypass -File wt-integration\scripts\m6_4_demo.ps1
# M7-03 本机真实 Godot 传输（无 Docker/Nakama）：独立 Zone + Godot headless GoZoneTransport
bash wt-integration/scripts/m7_local_godot_zone.sh
# 干净检出先准备 Terrain3D 1.0.2 原生库（SHA256 校验）：
bash wt-integration/scripts/prepare_terrain3d.sh --source=/path/to/Terrain3D_v1.0.2-stable
```

## 2. 架构与职责边界（被问到就这么讲）

- **Nakama（控制面 + 权威存档）**：device 账号/会话、角色身份/CharRef、等级/XP/金币、背包/装备、战斗权威快照、消耗品确认、商人、任务、聊天/组队、Zone 注册/票据、击杀贡献奖励与堡垒版本化 Storage。生产代码在 `wt-integration/nakama-server/`；测试用内存 OCC `fakeStore` 模拟 Storage 版本 CAS（**不是**真实 PostgreSQL）。
- **Go Dedicated Zone（实时面）**：60Hz 单写者 `World.Step`，输入队列、移动/真实地图碰撞、动作机、伤害、投射物、状态/技能、NPC AI/导航/战斗、堡垒、贡献/击杀奖励意图；外部队列/worker 只处理奖励结算、快照/消耗品、堡垒持久化，不在 tick 中做文件/HTTP/数据库 IO。代码在 `go-zone-server/`。
- **TickFire v0.5.1**：Zone actor、固定 Tick、UDP 传输、快照分片/assembler、事件 ACK/重传/有序交付、JoinEvents、metrics；通过 Go module `github.com/tangfire/tickfire v0.5.1` 使用，**未修改框架**，无 local replace/go.work。
- **Godot 客户端**：保留原场景/预测/插值/UI；`GoZoneTransport` 做原 `NetMessages` ↔ Go 协议翻译（含 Go 故障/版本兼容桥接）、`NakamaFlow` 登录/取票/角色。真实图形客户端回归在本轮受 Docker 阻塞，本轮完成了 headless 套件。

## 3. 高频问题与深入追问

完整版见 `M7_CAREER_DELIVERY_CN.md` §8；核心要点：

1. **为什么不用 Nakama Match 做 60Hz？** 职责边界（动作模拟 vs 控制面/存档）；未做同机 benchmark，不宣称性能绝对优势（`FRAMEWORK_CHOICES.md`）。
2. **60Hz 怎么不被 IO 拖慢？** `World.Step` 只做不可变快照/合并/回执；固定 worker 有界队列；失败指数退避、版本冲突保护、限时 Flush/Close、读失败禁写保护；50ms 慢写注入下 tick p99 3.1µs/max 15.4µs（同步基线 50.6965ms），120 tick 失败仅 3 次写尝试（同步基线 120）。
3. **经济/消耗品一致性怎么保证？** Nakama OCC + Revision + 幂等键参数指纹（同 ID 换参数 code 9 拒绝）；`settle_combat` duplicate 改只读 `peekCharacter` 不涨 Revision；消耗响应 Revision 设快照下限，pending 槽位防旧快照覆盖；确定 4xx 回滚，离区清理 pending。边界：已扣药但回复永久丢失且无 outbox 时依赖周期快照校正，不能虚假承诺“绝不吞物”。
4. **Go↔Godot 动作机一致性？** 760 tick 黄金轨迹逐字段对比、31 条伤害向量、投射物量化/连续碰撞一致；`M6_4_SOURCE_READING_CN.md` 有真实调用链/状态图/时序。
5. **Go 冻结协议下客户端怎么显示战斗？** 技能 HIT 16384+/状态 32768+ 直通 `CombatSource`；权威 HIT 推断武器 LOADOUT；箭矢复用 SPAWN/DESPAWN 合成 PROJECTILE 事件并显示 quick/drawn/volley 样式；`bow_slowing_shot` 合成 slowed STATUS；OwnState 缺失字段用客户端预测保留并明确标为预测/估计；真实权威显示需协议扩展（`TICKFIRE_GAP_APPENDIX_M7.md`）。
6. **负载数字怎么读？** 区分纯逻辑、真实 UDP 同进程夹具、真实独立进程、图形观察者；区分高分辨率 `game_tick` 与 TickFire `time.Now`（Windows 亚毫秒零样本）及批均值；报告样本/零样本/超预算/CPU/内存/GC/网络/实体/快照完整率；不推算生产容量。
7. **为什么 Docker 阻塞不算完成？** 真实容器/PostgreSQL 与双图形验收必须真实运行；M7-03 已在 GitHub Actions ubuntu-latest 真实运行隔离 PostgreSQL+Nakama+当前插件+独立 `cmd/go-zone`+两个真实 UDP 客户端（真实登录/装备/票据/战斗/3 击杀/真实 KillRewardSink 自动结算/任务/重启读回），并修复 `join_zone` 全失联空 zone 票 bug（返回 UNAVAILABLE 码14）；本机 Docker 仍 rc=124，真实双图形双窗口仍 **BLOCKED/NOT RUN**，本机 Godot headless 传输探针/离线回放/headless 全量不冒充真实图形。
8. **M7-04 性能诊断结论？** 保留 `over_budget_zero`/`control_drops_zero` 严格断言。64 客户端 60s：random PASS（over0/control0/retrans0，首发送291392），burst FAIL（over117/control237973/critical0，重传237973=bot重复，重传字节12553495，Send调用548181，TickFire max 79.3ms），stagger FAIL（over1/control128）；逐 tick wire 分解证明应用侧 `first_sends == drained × recipients` 无重复广播，loadbot 与正式 Godot ACK 行为一致，瓶颈是冻结 TickFire v0.5.1 逐事件×逐客户端 `MsgEvent` Send + ACK/重传反馈放大；已输出 `TICKFIRE_v0.6.0_EVENT_BATCHING_REVIEW.md`（批量事件/批量 ACK/MTU/顺序/兼容/背压/指标/验证矩阵）。16 客户端 610s 优化前诊断：651 条 4096 展开寻路预算搜索追 keep 孤立分量 grounded 目标，窗口单次最高 26.1ms、慢搜索总耗时 4.01s/610s，同 tick 对齐 tick28114 31.9ms↔activity 32.5ms 等 16 条（GC 累计、gap≤0.4ms）；实现有界失败退避（1–2s+netID 错峰，落地/切层/移动/门变立即重试，保留 partial path）与 4 项回归测试，loadbot 增加 tick 同步（旧版落后持续发过期 tick → 已修）；终态 60s/610s：16 客户端 610s 正常轮 FAIL over=8/36600（30Hz、events 全ACK/0 dropped、inputs_rejected=0、寻路失败 -64%）；诊断轮 FAIL over=4/36601，4 个超预算全为非寻路（3 个 adapter 外宿主暂停 22–41ms + 单次 UDP Send 63ms），窗口 203 条预算搜索最高 11.3ms 且无寻路 tick 超预算（旧 26.1ms/4.01s→1.04s），失败较 M7-03 -63%；详见 `test-results/m7-04/20261224-130754/SUMMARY.md`。
9. **导航失败分类/回放？** `findPath` 分类 start/goal_snap、search_budget、unreachable、path_too_long；`/debug/nav-failures` 环 + counters；`TestNavFailureReplay` 在真实 Vado 几何重放并核对原因/展开数，用无界 BFS 验证可达性：自然 610s 61/61 goal_snap 为目标高于地面 0.65–1.51m（跳跃），吸附地板后 61/61 可达；unreachable/budget 全指向 keep 塔楼内部 60 格孤立分量（one-sided 墙，玩家可出不可进），非可达路径误拒；M7-04 `/debug/nav-slow` 进一步记录每次慢搜索的 NPC/目标状态、起终点、结果、expansions、路径、瓦片缓存、gate 与同 tick 阶段/gap/GC。
10. **M7-04 图形交付做到哪一步？** 本机 Docker 仍 rc=124（BLOCKED），真实双图形 original/control 双窗口与真实落库切区未运行；新增本机双真实图形 Godot 局部演示（`scripts/m7_local_dual_godot_zone.sh`）：独立 `cmd/go-zone` + 两个真实 Vulkan `OnlineMain` 客户端 + 正式 `GoZoneTransport`/`NetClient` + 真实 Vado Gris/正常 HMAC 票据验签；双方可见、移动/跳跃/闪避/弓箭/技能1-3/命中/死亡/重生、24 张真实截图、avg FPS 101/112、共享服务器 tick 118 个 NPC 轨迹最大差 0.0m、验证 36/36 PASS；但缺 Nakama 登录/落库/切区，两客户端用本地 bow 夹具，不冒充完整实库验收。真实数据库仍由 GitHub Actions 实库 L2b 路径验证。

## 4. 当前实测数据（可引用；截至 M7-04）

- M7-04：存活统计修正（独立复核测试红→绿；每 tick 存活直方图；同体复活/新实体补员/堡垒换防增援测试）；64 客户端 60s 对照 random PASS（over0/control0/retrans0，首发送291392）、burst FAIL（over117/control237973/critical0/retrans237973=bot重复）、stagger FAIL（over1/control128）；16 客户端 610s 优化前诊断 651 条 4096 展开寻路搜索（窗口最高 26.1ms，慢搜索总耗时 4.01s/610s，tick28114 31.9ms↔activity32.5ms）→ 有界退避 60+netID%60 tick + 落地/切层/移动/门变立即重试；终态 60s 正常/诊断矩阵全部保留（自然16/32 PASS、自然64 FAIL over1/control256；持续NPC正常16 PASS、32 FAIL over1、64 FAIL over4/control384；诊断16/32/64 over2/2/1）；终态 16 客户端 610s 正常轮 FAIL over=8/36600 (0.0219%)、game p99 625.5µs/max 29138.9µs、30Hz/events 全ACK/0 dropped/inputs_rejected=0、寻路搜索/失败较 M7-03 降 38%/64%、NPC alive_any=1.0/all_configured=0.8302/corpse=0.1698/engaged=1.0、死/生27/27；终态 16 客户端 610s 诊断轮 FAIL over=4/36601 (0.0109%)、game p50/p95/p99/max=277.8/506.6/723.0/40997.6µs、30Hz/events 213232 全ACK/0 dropped/inputs_rejected=0、窗口 203 条预算慢搜索最高 11.285ms、无寻路 tick 超预算、4 个超预算全为 adapter 外宿主暂停 22–41ms 与单次 UDP Send 63ms；详见 `test-results/m7-04/20261224-130754/SUMMARY.md`。
- M7-04 双真实图形局部演示：两真实 Vulkan Godot OnlineMain 客户端+独立 Go Zone（正常 HMAC 票据，A#3/B#5+headless 对齐#4），双方可见/移动/跳跃/闪避/弓箭/技能1-3/命中/死亡/重生，24 张真实截图、avg FPS 101.0/112.3、共享 tick 118 个 NPC 轨迹最大差 0.0m、验证 36/36 PASS；缺 Nakama 登录/落库/切区、本地 bow 夹具，不替代真实双窗口实库验收（本机 Docker rc=124 BLOCKED/NOT RUN）。
- 演示：`scripts/m6_4_demo.sh` / PowerShell 输出 `M6_4_DEMO_OK`；新检出 `core.autocrlf=true/false` 均通过；M7-03 本机 Godot headless `GoZoneTransport` ↔ 独立 Zone 真实 UDP 探针 rc0（`WELCOME zone=vado_gris`、`SPAWN`、`snapshot_tick=464/snapshot_updates=76/events=1`）。
- Terrain3D：清单 `terrain3d_bins.sha256` + `prepare_terrain3d.sh`；全新完整检出缺库/错版本/损坏非零清晰；合法 1.0.2 恢复后 `--import` rc0、Terrain3D 7/7、vado_gris 8/8、世界场景启动 rc0；不提交二进制。
- 真实实库：GitHub Actions run `51368401828` @ `1217d07` Real job **SUCCESS**（真实 PG/Nakama/插件/独立 Zone/双真实 UDP 客户端 L2b 完整战斗→3 击杀→奖励 XP140/G14+40/2→daily_patrol 领奖→重启读回+新票；并修复 `join_zone` 全失联空 zone 票 bug→UNAVAILABLE 码14+单测）。M7-02 run `51338219303` @ `edf19da` 三 job SUCCESS。
- Go Zone/Nakama 全量、WSL race、插件、Godot 受影响回归/最终门禁：见 `test-results/m7-03/20261223-224424/SUMMARY.md`；M7-02 Godot 全量 8 分片 3613/3613 PASS（0 失败/0 重复/0 跳过）。
- 负载（M7-03 固定机器/提交，独立进程，60s 窗口）：自然 16/32/64 全 PASS（over=0，p99 721/1056/1686µs）；自然 16 610s 诊断 PASS（over=0，p99 727µs/max 5939µs）；持续 NPC（6×HP12000 北院主连通区，alive/engaged=100%）16/32 PASS、64 FAIL（over 2 + control_drops 768；p99 1661µs/max 8498µs）；64 有界诊断（1024 环）对齐 4 个超预算到 Send 循环 15.7–23.7ms（1024–1856 次 UDP Send），业务指标 30Hz/events_dropped=0。
- 真实图形客户端：真实 Nakama/PostgreSQL + original/control 双窗口 **BLOCKED/NOT RUN**（本机 Docker rc=124）；M7-04 本机双真实图形 Godot 局部演示 PASS（`C/local_dual/`，24 张真实 Vulkan 截图、avg FPS 101/112、NPC 轨迹共享 tick 最大差 0.0m、验证 36/36；缺 Nakama 登录/落库/切区、本地 bow 夹具，不替代实库双窗口）；`godot-client/docs/screenshots/` 是上游参考图，不能配新功能说明。

## 5. 源码阅读路线

1. `wt-integration/README.md`（当前分支、架构、快速开始、限制）
2. `wt-integration/architecture/PLAYER_COMBAT.md` + `PLAYER_COMBAT_ACCEPTANCE.md`
3. `M6_4_SOURCE_READING_CN.md`（M6-4 玩家战斗/成长/持久化中文精读）
4. `M7_01_SOURCE_READING_CN.md`（M7 行尾/异步持久化/一致性/Godot 桥接/堡垒 Storage/负载）
5. `go-zone-server/internal/game/world.go` → `combat.go` → `projectile.go` → `status_effects.go` → `fortress_persistence.go`
6. `nakama-server/idempotency.go` → `inventory_rpc.go` → `merchant_rpc.go` → `progression_rpc.go` → `fortress_state.go`
7. `godot-client/scripts/client/net/go_zone_transport.gd` → `projectile_world.gd` → `net_client.gd` → `client_prediction.gd`
8. `TICKFIRE_GAP_APPENDIX_M7.md`（只读差距与扩展建议）
9. `TICKFIRE_v0.6.0_EVENT_BATCHING_REVIEW.md`（批量事件/批量 ACK 评审）、`go-zone-server/internal/game/tick_diag.go`（wire 分解）、`nav.go`/`npc.go`（nav-slow 与失败退避）、`scripts/m7_local_dual_godot_zone.sh`/`godot-client/tools/m7_dual_client_driver.gd`（双图形局部演示）。
