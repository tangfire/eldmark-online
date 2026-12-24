# M7-03/M7-04 校招交付材料（3 分钟 / 10 分钟路线、架构时序、性能、简历与面试问答）

> 所有数字/结论来自本仓库实际代码、测试与本地证据（M7-04：`test-results/m7-04/20261224-130754/`；M7-01/M7-02/M7-03：`test-results/m7-03/20261223-224424/`、`test-results/m7-02/20261223-172237/`、`test-results/m7-01/20261223-145819/`、`test-results/m6-4-night/20261222-185948/`）。不虚构线上部署、用户规模或个人经历。真实 Nakama/PostgreSQL 实库验收已在 GitHub Actions ubuntu-latest 实际通过（含 M7-03 独立 `cmd/go-zone` + 两个真实 UDP 客户端 L2b 完整战斗/奖励/任务/重启读回）；本机 Docker 仍无响应（`timeout 10 docker version` rc=124），真实双图形 original/control 双窗口仍未运行，明确标为 **BLOCKED / NOT RUN**；M7-04 新增本机双真实图形 Godot 客户端局部演示（独立 Go Zone、正式票据校验、真实地图/渲染/截图/NPC 轨迹对比；缺 Nakama 登录/落库/切区，不替代真实双窗口实库验收）；离线层次（Go 逻辑/真实 UDP/真实 `cmd/go-zone` 进程/Nakama 生产处理器+内存存储替身/Godot headless/本机 Godot headless↔独立 Zone 真实传输/WSL Linux `-race`/Nakama 插件构建/干净检出 Terrain3D 准备）均有实际结果。

## 1. 三分钟面试讲解路线

1. **一句话定位**（20s）：Eldmark Online 用真实 Godot 动作游戏验证“Nakama 做控制面/权威存档 + Go Dedicated Zone 做 60Hz 权威模拟 + TickFire 做 Zone 运行时”的分工。
2. **职责边界**（40s）：Nakama 管账号、角色、等级/装备/背包/金币、任务、聊天/组队、Zone 注册/票据、签名权威快照与奖励结算；Go Zone 管输入队列、移动碰撞、动作机、伤害、投射物、状态/技能、NPC AI/导航/战斗、堡垒；TickFire v0.5.1 提供 actor、固定 Tick、UDP 快照分片、事件 ACK/重传与 metrics，未修改框架。
3. **两个最硬的工程问题**（80s）：
   - **60Hz tick 不碰 IO**：奖励结算、权威快照/消耗品确认、堡垒持久化全部有界后台 worker；堡垒持久化把不可变快照合并、失败指数退避、版本冲突保护、限时 Flush/Close；注入 50ms 存储延迟后单 tick 仍 ~µs（同步基线 50.6965ms）。
   - **权威与一致性**：客户端只发意图；Nakama 单对象 OCC + Revision + 幂等键指纹（同 ID 换参数拒绝）；消耗品“本地预留→确认→生效/拒绝回滚”，消费 revision 成为快照下限，旧快照不能回写已扣药数量；奖励/任务重复提交不双发。
4. **可验证性**（40s）：Go 逻辑黄金向量（31 条伤害向量、760 tick Go↔Godot 动作机轨迹）、真实 UDP/真实 `cmd/go-zone` 进程演示（普通箭/满蓄力/墙遮挡、组队 Boss 两命/增援/重连）、Nakama 生产处理器一致性测试、Godot headless 战斗表现桥接测试、WSL Linux `-race`、Nakama 插件构建、8–64 客户端真实 UDP 压测。
5. **M7-03 工程收口**（30s）：Terrain3D 1.0.2 以 SHA256 清单+准备脚本在全新检出验证；真实 GitHub Actions 实库 job 跑通独立 Zone 进程+两个真实 UDP 客户端经真实登录/装备/票据/战斗/击杀/任务/重启读回，并修复 `join_zone` 全失联时签发空 zone 票的真实控制面 bug（返回 UNAVAILABLE 码14）；用有界 tick 诊断把 64 客户端超预算定位到事件突发时逐客户端 UDP Send 循环（15.7–23.7ms）并保持严格 FAIL 记录；导航失败全量回放证实只有“跳跃目标吸附失败（落地后可达）”和“keep 塔楼内部 60 格孤立分量”两类；本机 Godot headless `GoZoneTransport` 连接独立 Zone 真实 UDP 校验通过。
6. **M7-04 工程收口**（30s）：修正 NPC 存活统计把尸体计入的问题（独立复核测试先红后绿，改为每 tick 存活直方图+registered/corpses/engaged 分列）；补齐线缆级事件/ACK/重传/control 分类诊断，用 64 客户端 random/burst/stagger 对照证明应用侧无重复广播、根因是冻结 TickFire v0.5.1 逐事件×逐客户端 `MsgEvent` 发送与 ACK/重传放大，并输出独立 v0.6.0 批量事件/批量 ACK 评审；用同 tick 寻路慢搜索追踪把 16 客户端长测尖峰对齐到 4096 展开预算搜索（追 keep 孤立分量目标），实现 1–2s 有界失败退避与落地/切层/门变立即重试；本机 Docker 仍不可用时交付了**双真实图形 Godot 局部演示**（两个 Vulkan 窗口+独立 Zone+正式传输/真实地图/24 截图/NPC 轨迹两侧 0.0m 差异，明确缺 Nakama 登录落库切区，不冒充完整验收）。
7. **诚实边界**（20s）：本机 Docker 不可用导致真实双图形 original/control 双窗口未验收（GitHub Actions 实库、本机双图形局部演示与 headless 传输不等同完整实库双窗口）；持续 NPC 64 客户端在 burst/stagger 严格 `over_budget_zero`/`control_drops_zero` FAIL，终态 60s 部分正常/诊断轮也有 1–4 个超预算（含冷瓦片构建与宿主调度脉冲，原始失败保留、已分类）；冻结 TickFire v0.5.1 缺 STATUS/HEAL/投射物/OwnState 字段，Godot 侧箭矢/武器/状态/预测是兼容桥接/估计并已文档化；不宣称生产容量。

## 2. 十分钟详细项目演示路线

### 0–1 分钟：最短可复跑演示（无 Docker）

```bash
cd D:/FedLab04/eldmark-nakama-migration/wt-integration
bash scripts/m6_4_demo.sh          # 输出 M6_4_DEMO_OK
# 或 Windows PowerShell：
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\m6_4_demo.ps1
# M7-03/M7-04 本机真实客户端传输（无 Docker/Nakama）：独立 Zone + Godot headless GoZoneTransport
bash scripts/m7_local_godot_zone.sh
# M7-04 本机双真实图形 Godot 局部演示（两个 Vulkan 窗口 + 独立 Zone；无 Nakama 登录/落库/切区）：
M7_DUAL_OUT=../test-results/m7-04/<run-id>/C/local_dual bash scripts/m7_local_dual_godot_zone.sh
# Terrain3D 1.0.2 原生库（干净检出首次需要）：
bash scripts/prepare_terrain3d.sh --source=/path/to/Terrain3D_v1.0.2-stable && bash scripts/prepare_terrain3d.sh --check
```

脚本分 4 段并逐项校验必需测试真实执行（过滤器零匹配/缺文件/失败都会非零）：

1. Nakama 生产处理器 + 内存 OCC 存储（库存/消耗/商人/链 K/一致性/堡垒 Storage 契约），打印商人/消耗品/任务结果；
2. 真实 UDP 协议 + 真实 `cmd/go-zone` 进程（闪避、弓箭普通/蓄力/墙遮挡、组队 Boss 两命与默认单杀对照、消耗确认/回滚、`shield_bash`、快照刷新、堡垒 Nakama 存储进程写入/重启）；
3. Go 规则/状态/技能/堡垒异步持久化/重放/性能；
4. 堡垒 Nakama 存储客户端 + HTTP 契约替身（冲突/重启/错误路径）。

### 1–4 分钟：架构与真实调用链

- 输入链路：`LocalPlayerController.build_input` → `NetClient` INPUT_BATCH → `GoZoneTransport` → UDP → TickFire actor 输入队列 → `Adapter.Step` → `World.Step`（动作机/移动/命中/投射物/状态/NPC/堡垒）。
- 战斗公式：`combat.go` 动作机 → `resolveHits` 回溯扇形/视线 → `applyHitCore`（无敌→不可格挡→招架→格挡→`ComputeDamageFull` 背刺/护甲/抗性→控制/死亡）→ HIT/DEATH/KILL 事件。
- 权威成长：Nakama `zone_combat_snapshot`（HMAC + Revision + 等级/武器/护甲/消耗品）→ `combatsnap.Fetcher` 后台拉取 → `Adapter` 队列 → `World.ApplyCombatSnapshot` 版本/身份护栏。
- 经济一致性：`zone_consume_item`（签名/event_id 幂等/指纹）→ 确认携带 Revision → `ConfirmConsumeWithRevision` 设下限并应用效果；旧快照被拒绝；离区清理 pending；重复/丢失响应测试。
- 堡垒持久化：`World.Step` 只生成不可变快照并处理回执 → 固定 worker 有界队列 → `FortressStore`（Memory/File/Nakama Storage）→ 版本冲突/退避/限时 Flush。

### 4–7 分钟：代码与测试证据

展示关键文件与测试（`file:line` 可在 IDE 跳转）：

- `go-zone-server/internal/game/fortress_persistence.go`（异步选项/worker/collect/dispatch/Flush/Close）
- `go-zone-server/internal/game/fortress_persistence_async_test.go`（阻塞 store、50ms 延迟、退避、陈旧 ack、歧义提交、队列背压、关闭超时）
- `nakama-server/idempotency.go`、`inventory_rpc.go`、`merchant_rpc.go`、`consistency_c_test.go`
- `go-zone-server/internal/game/consistency_c_test.go`（快照/确认乱序、离区清理）
- `godot-client/scripts/client/net/go_zone_transport.gd`、`tests/test_go_combat_d.gd`
- `go-zone-server/internal/fortressstore/nakama.go`、`nakama-server/fortress_state.go`、`testdata/fortress_state_v1.json`
- `go-zone-server/internal/e2e/load_test.go`、`scripts/m7_perf_matrix.sh`
- M7-04 新增：`go-zone-server/internal/game/tick_diag.go`（wire 分解/慢 tick）、`go-zone-server/internal/game/{nav.go,npc.go,nav_backoff_test.go,world.go,review_alive_test.go,npc_alive_stats_test.go}`（存活统计/寻路退避/慢搜索）、`godot-client/tools/m7_dual_client_driver.gd` + `scripts/m7_local_dual_godot_zone.sh` + `scripts/m7_dual_demo_verify.py`（双真实图形局部演示）、`TICKFIRE_v0.6.0_EVENT_BATCHING_REVIEW.md`。

运行单个亮点：

```bash
cd go-zone-server
go test -count=1 -v -run 'TestFortressAsync|TestConsumeSnapshot|TestWeakNetSeededReplay' ./internal/game
go test -count=1 -v -run 'TestZoneProcessBowDemo|TestPartyBossProtocol|TestZoneProcessFortressNakamaStorageWriteAndRestart' ./internal/e2e
cd ../nakama-server
go test -count=1 -v -run 'TestConsistency|TestFortressState' .
```

### 7–10 分钟：性能与边界

```bash
cd wt-integration
bash scripts/m7_perf_matrix.sh
```

展示报告中的 **高分辨率 `game_tick`**（`monotonicNanos`/QPC）与 TickFire `time.Now` 分位数分列，说明 Windows 下 time.Now 粒度会把亚毫秒 tick 记成 zero sample；展示 8/16/32/56/64 客户端、arena/npc/fortress、弱网/存储故障结果；最后主动交代 Docker BLOCKED、协议字段缺口、未迁内容与测试范围。

## 3. 架构图与时序图

### 3.1 系统架构

```mermaid
flowchart LR
  G[Godot Client<br/>Prediction / Interp / HUD / CombatFeedback] -- HTTP+WS --> N[Nakama Go Runtime<br/>identity, progression, inventory, merchant, quests,<br/>party/chat, join_zone ticket, combat snapshot, rewards]
  G -- UDP frozen TickFire v0.5.1 --> Z[Go Dedicated Zone<br/>60Hz single-writer World.Step]
  Z -- signed RPC: snapshot/consume/reward/quest/fortress --> N
  Z --> W[Background workers<br/>bounded queues, retry/backoff<br/>NO IO in tick]
  W --> FS[FortressStore<br/>Memory / File / Nakama Storage OCC]
  subgraph TF[TickFire v0.5.1 - unmodified]
    A[Actor / fixed tick / input queue]
    T[UDP transport / snapshot sharding / event ACK+retransmit / metrics]
  end
  Z --- TF
```

### 3.2 一次攻击/技能结算时序

```mermaid
sequenceDiagram
  participant C as Godot Client
  participant Z as Go Zone (60Hz)
  participant N as Nakama
  C->>Z: INPUT_BATCH (12B PlayerInput, redundant)
  Z->>Z: action machine / movement / ActiveFrom commit
  alt bow / ability projectile
    Z->>Z: fireProjectiles: aim ray, quantize, segment collision each tick
    Z-->>C: SPAWN("arrow") / HIT(attack_id=1/2/16384+id) / DESPAWN(4/5)
  else melee
    Z->>Z: resolveHits (rewind, sector, LoS)
  end
  Z->>Z: applyHitCore: dodge/parry/block -> ComputeDamageFull -> statuses/death
  Z-->>C: EVENT HIT/DEATH/KILL + SNAPSHOT
  Z-->>N: settle_combat (HMAC grant_id) + progress_event
  N-->>N: OCC CharacterState + grant/event idempotency
```

### 3.3 消耗品确认与乱序保护

```mermaid
sequenceDiagram
  participant C as Client
  participant Z as Go Zone
  participant N as Nakama
  C->>Z: CONSUM_1 input
  Z->>Z: cast commit: reserve charge/cooldown (no effect yet)
  Z-->>N: zone_consume_item(event_id, HMAC)
  N->>N: OCC remove 1 item + event_id fingerprint, Revision++
  N-->>Z: applied/duplicate, remaining, Revision
  Z->>Z: ConfirmConsumeWithRevision: floor=Revision; apply potion effect once
  Note over Z: snapshots with Revision < floor rejected;<br/>pending consume slots not clobbered by pre-consume snapshot
```

### 3.4 堡垒异步持久化

```mermaid
sequenceDiagram
  participant W as World.Step (single writer)
  participant P as FortressPersistence
  participant Q as bounded pending map / worker pool
  participant S as FortressStore (File/Nakama)
  W->>P: Step(tick): processAcks + collect snapshot (no IO)
  P->>Q: coalesce one immutable snapshot per fortress
  Q->>S: PutFortress(id, record, expected_version)
  S-->>P: entry/conflict/error
  W->>P: next Step handles ack (version/backoff/conflict)
  Note over P: failure -> exponential tick backoff;<br/>conflict -> stop stale writer;<br/>Flush/Close bounded timeout
```

## 4. 性能报告（M7-01 §F，最新版本实测）

环境：Windows 10.0.26100，13th Gen Intel i7-13650HX（14C/20T），Go 1.23.2 windows/amd64，`GOMAXPROCS=20`。
口径：`TestZoneLoad` 为**同进程机器人 + 同进程 Zone actor + 真实 UDP socket**，每场景 2s 暖机 + 5s 测量窗口；不是生产容量承诺。`game_tick` 是 Adapter.Step 高分辨率墙钟（QPC/`monotonicNanos`，累计环覆盖 ramp+warmup+window，last 4096 ticks）；TickFire `tick_percentiles` 使用 `time.Now`，Windows 粒度下低负载大量零样本，两者**分列**，不把批均值当单 tick。

| 场景 | 客户端 | 高分辨率 game_tick p50/p95/p99/max (µs) | 零样本/样本 | TickFire 超预算 | 快照 Hz/客户端 | 完整快照比 | CPU(单核%,含bot) | 世界计数（实体/攻击/命中/死亡/重生/寻路） |
|---|---:|---|---|---:|---:|---:|---:|---|
| courtyard | 8 | 18.2 / 43.7 / 68.3 / 161.8 | 0 / 436 | 0 | 30.0 | 1.000 | 7.2 | 9 / 24 / 0 / 0 / 0 / 0 |
| courtyard | 16 | 26.7 / 53.7 / 93.5 / 184.1 | 0 / 452 | 0 | 30.0 | 1.000 | 7.2 | 17 / 48 / 0 / 0 / 0 / 0 |
| courtyard | 32 | 41.2 / 85.0 / 163.5 / 386.6 | 0 / 484 | 0 | 30.0 | 1.000 | 9.0 | 33 / 96 / 0 / 0 / 0 / 0 |
| courtyard | 56 | 59.1 / 139.4 / 281.0 / 894.5 | 0 / 533 | 0 | 30.1 | 1.000 | 22.4 | 57 / 168 / 6 / 0 / 0 / 0 |
| courtyard | 64 | 68.7 / 146.9 / 381.0 / 498.8 | 0 / 549 | 0 | 30.1 | 1.000 | 25.6 | 65 / 177 / 6 / 0 / 0 / 0 |
| arena（真实地图几何） | 32 | 272.2 / 584.3 / 769.2 / 1443.4 | 0 / 484 | 0 | 30.0 | 1.000 | 20.6 | 33 / 96 / 0 / 0 / 0 / 0 |
| arena | 64 | 500.8 / 739.5 / 1178.7 / 1711.6 | 0 / 549 | 0 | 30.1 | 1.000 | 32.4 | 65 / 177 / 5 / 0 / 0 / 0 |
| npc（4 高血 Hollow 追击/战斗） | 16 | 32.6 / 53.3 / 90.2 / 432.3 | 0 / 452 | 0 | 30.0 | 1.000 | 9.4 | 21 / 47 / 18 / 8 / 0 / 0 |
| npc | 32 | 49.0 / 79.7 / 131.5 / 144.2 | 0 / 484 | 0 | 30.0 | 1.000 | 15.6 | 37 / 99 / 35 / 16 / 0 / 0 |
| fortress（真实 arena + 驻军） | 16 | 195.1 / 331.7 / 664.2 / 862.4 | 0 / 452 | 0 | 30.0 | 1.000 | 15.0 | 22 / 46 / 12 / 8 / 4 / 47 |
| fortress | 32 | 306.7 / 616.4 / 801.8 / 1008.5 | 0 / 484 | 0 | 30.0 | 1.000 | 15.3 | 38 / 93 / 25 / 14 / 5 / 51 |

- 所有场景窗口 `over_budget=0`；快照交付比（窗口内机器人收到/服务器发送）为 1.000；`inputs_rejected=0`、`events_dropped=0`、`control_drops=0`。56/64 客户端出现快照分片（例如 64 客户端 27970 parts / 13985 sharded frames，即每帧 2 片），`snap_ratio` 仍 1.000。
- 网络/资源细节见 `perf/load_*.json`（含 `bytes_in/out` 累计值、GC、堆、快照分片、窗口输入等）；例如 courtyard 64：net in/out 1.7/21.8 MB（累计含 ramp+warmup），堆 ~5.8 MB，GC 96 次/5s 窗口，窗口输入 19546 接受/0 拒绝。
- 逻辑层 `TestCombatPerfScenarios`（同进程纯规则，非网络）：9 个场景（空场、堡垒巡逻 5NPC+2P、4NPC 追击、4NPC 近战、3P Boss、2P Boss 增援、弓齐射+减速、剑盾+弓 Boss、混合 arena+fortress）全部 `over_budget=0`；例如混合场景单 tick p50/p95/p99/max=27.2/63.4/103.9/581.5 µs，batch-100 avg 33.86 µs/tick。
- 弱网/故障：`TestSnapshotImpairRecovery` 56 客户端 RTT60ms±40ms、8% 丢包、4% 重复，roster 收敛 56+dummy，6476 帧中 1918 丢帧/1735 分片被恢复，set 违规 0；`TestWeakNetSeededReplayFirstDivergence` 1700 tick 同种子重放一致（丢 164/延迟 168/重复 102），首次偏差可精确定位；堡垒 50ms 慢写场景 `World.Step` p99 3.1µs / max 15.4µs（同步基线 50.6965ms），持续失败 120 tick 仅 3 次写尝试（同步基线 120）。

### 4.1 M7-03 固定机器独立进程/持续 NPC/诊断结果（Windows 10.0.26100，i7-13650HX 14C/20T，Go 1.23.2）

每轮独立 `cmd/go-zone` + 独立 `cmd/m7-loadbot`（真实 UDP、窗口起止 `/debug/window/reset` 对齐双时钟）；自然场景 `-npc -fortress -fortress-store file -join-loadout mixed -acceptance-control`；持续 NPC 场景 `-dummy=false -load-npcs 6 -load-npc-hp 12000 -load-npc-respawn 4s -load-npc-radius 3.5`（北院连通区 `(0,10.2,-11)`）+ bot `-aim=nearest`。严格 `over_budget_zero` 未放宽、失败原始数据保留。

| 场景 | 判定 | game_tick p50/p95/p99/max (µs) | TickFire p50/p95/p99/max (µs) | 超预算 | NPC 存活/交战与战斗（窗口） |
|---|---|---|---|---|---|
| 自然 16 60s | **PASS** | 325.3/557.6/721.1/1420.0 | 537/1144/1664/2670 | 0 | NPC avg 3.07 alive_frac 1.0；攻击 586/命中 68/死亡 11/重生 8；30Hz/0 dropped |
| 自然 32 60s | **PASS** | 557.4/861.3/1055.6/2450.6 | 1080/2248/3277/5275 | 0 | NPC avg 1.97；攻击 1201/命中 77/死亡 7/重生 7；30Hz/0 dropped |
| 自然 64 60s | **PASS** | 1018.6/1472.0/1685.8/2735.3 | 2874/5905/7387/12011 | 0 | NPC avg 0.98 alive_frac 0.333；攻击 2398/命中 159/死亡 2/重生 2；30Hz/0 dropped |
| 自然 16 610s（诊断 -tick-diag 6ms） | **PASS** | 372.4/596.8/727.4/5939.3 | 563/1183/1629/6681 | 0 | NPC 死 5/生 0，玩家死 31/生 32；攻击 6064/命中 433；30Hz；窗口慢 tick 2 条（5.8/5.6ms 阶段） |
| 持续 NPC 16 60s | **PASS** | 302.5/543.4/5195.8/7682.6 | 551/1510/6012/8154 | 0 | live_npcs=6 全程，alive_frac=1.0，engaged_frac=1.0；NPC 死/生 0/0，玩家死/生 54/56；攻击 580/命中 365 |
| 持续 NPC 32 60s | **PASS** | 516.7/833.2/5618.7/7783.5 | 1078/2863/6554/11956 | 0 | live_npcs=6，alive/engaged 1.0；NPC 死/生 6/5，玩家 68/62；攻击 1160/命中 646 |
| 持续 NPC 64 60s | **FAIL**（over=2, control_drops=768） | 960.9/1351.3/1660.7/8497.6 | 2880/6568/8645/17436 | 2 | live_npcs=6，alive/engaged 1.0；NPC 死/生 11/11，玩家 65/66；攻击 2337/命中 1079；30Hz/events_dropped 0 |
| 持续 NPC 64 诊断（1024 慢环） | **FAIL**（over=4） | 987.8/1456.6/1770.7/7378.7 | 3039/7134/9947/26160 | 4 | 4 个超预算 tick 1045/2406/3432/3575 ↔ diag activity 18.71/22.77/26.04/17.38ms，send 16.61/20.33/23.71/15.70ms（1024–1856 calls），adapter 0.61–1.38ms，snap 0.22–0.37ms，gap≤0.20ms；tick3432 26.04ms↔26.16ms |

导航失败分类/回放（`/debug/nav-failures` 64 环 + `TestNavFailureReplay` 无界 BFS）：自然 610s 61/61 goal_snap 全部目标高于地面 0.65–1.51m（跳跃），吸附地板后 61/61 可达；自然 16 的 45 条 unreachable 与持续 NPC 的 search_budget 记录经无界 BFS 证实为 keep 塔楼内部 60 格孤立分量（one-sided 墙），非可达路径误拒；npc16/32/64 goal_snap 吸附后 53/53、60/60、62/62 可达。

持续 NPC 16 610s soak（无诊断正常模式）：**FAIL（严格 over_budget_zero=1/36600，0.0027%）**——game p50/p95/p99/max=312.7/571.7/4844.2/26268.5µs，TickFire p50/p95/p99/max=549/1552/6009/26243µs，30.00Hz、events 210752 全 ack/0 dropped、快照 292800；NPC 6/6 全程存活+交战（alive/engaged=1.0），NPC 死/生 26/26，玩家 528/527，攻击 6017/命中 3855；CPU 7.42% 单核、goroutine 8→8、heap 4.82MB、GC 1062/pause 56.68ms；单次 26ms 尖峰发生在无诊断正常测量轮、不归因 GC/宿主/调度；未放宽断言、未复测到绿。

> M7-04 口径更正：M7-03 的 `game_live_npcs` 含未清理尸体，上表与旧 soak 段落中的 `live_npcs=6 全程`/`alive_frac=1.0` 仅表示注册实体/含尸体数恒为 6；`engaged_frac=1.0`（engaged 排除尸体）与 NPC 死/生计数仍是真实交战证据。M7-04 已修正存活统计并新增每 tick 存活直方图，终态 60s/610s 重测见 §4.2 与 `test-results/m7-04/20261224-130754/SUMMARY.md`（旧原始证据保留）。

### 4.2 M7-04 终态固定机器性能回归（Windows 10.0.26100，i7-13650HX 14C/20T，Go 1.23.2；正常/诊断分开）

终态代码（`8ccff8d`，含寻找失败有界退避与 loadbot tick 同步）同机 60s，严格 `over_budget_zero`/`control_drops_zero` 未放宽，全部失败轮保留：

| 场景（60s） | 判定 | game p50/p95/p99/max (µs) | TickFire p50/p95/p99/max (µs) | over / control_drops | 说明 |
|---|---|---|---|---|---|
| 自然 16（正常） | **PASS** | 397.4/621.5/774.9/6930.0 | 627/1257/1794/7057 | 0/0 | 30.00Hz、0 dropped |
| 自然 32（正常） | **PASS** | 664.9/958.5/1145.6/2773.5 | 1223/2633/3670/6666 | 0/0 | 30.00Hz、0 dropped |
| 自然 64（正常） | **FAIL** | 1255.2/1688.1/1942.4/6574.0 | 3908/7085/9222/24581 | 1/256 | bot_dup=256、events dropped=0 |
| 持续 NPC 16（正常） | **PASS** | 356.8/588.9/1208.8/13115.6 | 611/1576/6088/13453 | 0/0 | 30.02Hz、0 dropped |
| 持续 NPC 32（正常） | **FAIL** | 399.7/780.3/1002.3/37480.9 | 1037/2653/4199/38201 | 1/0 | 单 tick 37ms 脉冲 |
| 持续 NPC 64（正常） | **FAIL** | 716.9/1551.3/1898.1/23297.0 | 2864/6901/9627/60410 | 4/384 | 发送/重传+脉冲 |
| 持续 NPC 16（诊断） | **FAIL** | 257.7/470.7/994.7/24015.1 | 539/1555/4740/24404 | 2/0 | movement 23.9ms + 调度 gap 22.6ms |
| 持续 NPC 32（诊断） | **FAIL** | 395.5/757.8/1175.8/16666.9 | 1039/2656/5024/20203 | 2/0 | 冷瓦片构建 16.2ms + 调度/Send |
| 持续 NPC 64（诊断） | **FAIL** | 726.0/1299.0/1645.8/21930.2 | 2625/5877/8426/22583 | 1/0 | npc_inputs 21.4ms、无 nav_search delta |

导航优化效果（终态 16 客户端 610s 正常模式）：搜索 2832（M7-03 旧 soak 4577，-38%）、失败 991（goal810+budget181；旧 2770，-64%）、backoffs=1700、stalls=0；该轮严格 **FAIL over_budget_zero=8/36600 (0.0219%)**，game p50/p95/p99/max=219.2/421.9/625.5/29138.9µs、TickFire 539/1299/4209/30039µs、30.00Hz、events 212400 全 ACK/0 dropped、inputs_rejected=0；NPC alive_any=1.0、全配置存活 0.8302、尸体 0.1698、交战 1.0（真实显示死亡期），NPC 死/生 27/27；8 个超预算 tick 因正常模式无同 tick 诊断未逐一定因，保留 FAIL。终态 16 客户端 610s 诊断模式：**FAIL over_budget_zero=4/36601 (0.0109%)**，game p50/p95/p99/max=277.8/506.6/723.0/40997.6µs、TickFire 558/1567/3092/64150µs、30.00Hz、events 213232 全 ACK/0 dropped/control_drops=0/inputs_rejected=0；寻路 searches=2660/failures=1003（goal800+budget203）/backoffs=1643/stalls=0；窗口 203 条 4096 展开预算搜索耗时合计 1.036s（旧 4.012s）、单次最高 11.285ms（旧 26.097ms）、无任何寻路 tick 达 16.67ms；窗口 4 个超预算 tick 全部非寻路：3 个 adapter 外宿主暂停 21.79/41.00/22.08ms（world 仅 0.24–0.27ms）与 tick25171 单次 UDP Send 63.12ms（send 63.87ms、TickFire 64.15ms），gap≤0.01ms、GC 仅累计计数（整轮 GC418/pause13.70ms）、CPU 8.38% 单核、goroutine 8→8；详细证据见 `test-results/m7-04/20261224-130754/SUMMARY.md`。

## 5. 脱敏验收摘要

- **M7-04 最新层次**（证据 `test-results/m7-04/20261224-130754/`）：
  - 存活统计修正（`24e216f`）：独立复核测试先红后绿；`game_live_npcs` 仅存活，分列 registered/corpses/engaged 与每 tick 存活直方图；同体复活/新实体补员/堡垒换防增援尸体清理测试 PASS；旧 M7-03 报告口径已更正。
  - 事件/ACK 诊断（`5e57c92`）：64 客户端 60s random PASS（over0/control0/retrans0，首发送291392）；burst FAIL（over117/control237973/critical0/retrans237973=bot重复）；stagger FAIL（over1/control128）；应用侧无重复广播，`first_sends == drained × recipients`；根因 TickFire v0.5.1 逐事件×逐客户端 UDP Send + 重传/ACK 洪泛放大；TickFire v0.6.0 批量事件/批量 ACK 评审已输出（框架只读）。
  - 寻路尖峰（`8ccff8d`）：优化前 16 客户端 610s 诊断 651 次 4096 展开预算搜索全部追 keep 孤立分量/出生点 `(0,-4)` 目标，窗口内单次最高 26.1ms，慢搜索总耗时 4.01s/610s；同 tick 对齐 tick28114 31.9ms↔activity 32.5ms 等 16 条；有界退避（1–2s + netID 错峰，目标移动/落地切层/门变立即重试）+ 4 项新测试与 262 起点/跨层/停滞/破门回归通过；loadbot 增加落后 tick 同步修正（不降负载）。
  - 图形交付：本机 Docker rc=124 **BLOCKED**；本机双真实图形 Godot 局部演示 **PASS**（两个真实 Vulkan 窗口 + 独立 Zone + 正常 HMAC 票据；A#3/B#5，双方可见/移动/跳跃/闪避/弓箭/技能/命中/死亡/重生，24 张真实截图，avg FPS 101.0/112.3，共享 tick 118 个 NPC 轨迹最大差 0.0m，验证 36/36）；明确缺 Nakama 登录/落库/切区与本地 bow 夹具，不替代真实双窗口实库验收。
  - 终态性能与最终门禁/CI/合并预演见 `SUMMARY.md`；60s 终态矩阵中自然 16/32 与持续 NPC 16 正常通过，自然 64、持续 NPC 32/64 正常与诊断 16/32/64 各 1–2/4 个 over 均保留失败；16 客户端 610s 正常/诊断结果见 SUMMARY。
- **M7-03 层次**：
  - Terrain3D 1.0.2：清单+`prepare_terrain3d.sh`；全新完整检出缺库/错版本/损坏非零清晰，合法来源恢复后 `--import` rc=0、Terrain3D 7/7、vado_gris 8/8、世界场景启动 rc=0；不提交第三方二进制。
  - GitHub Actions 真实实库（`1217d07` @ run `51368401828` Real job SUCCESS）：真实 PostgreSQL 12.2 + Nakama 3.26 + 当前提交插件 + 独立 `cmd/go-zone` + 两真实 UDP 客户端 L2b（真实登录/真实 starter 背包装备/真实票据/真实 3 击杀/真实 KillRewardSink 自动签名结算+任务/重启读回+新票）；修复 `join_zone` 全失联空 zone 票 bug（UNAVAILABLE 码14）并加单测。
  - 本机真实 Godot headless `GoZoneTransport`/`NetClient` ↔ 独立 `cmd/go-zone`（正常 HMAC 票据）PASS：`WELCOME zone=vado_gris`、`SPAWN`、`snapshot_tick=464`、`snapshot_updates=76`、`events=1`。
  - 性能/诊断：自然 16/32/64 60s 与自然 16 610s 诊断 PASS（over=0）；持续 NPC 16/32 PASS；64 FAIL（over 2 / control_drops 768）且诊断同 tick 对齐到逐客户端 UDP Send 循环 15.7–23.7ms；未放宽断言/未改协议；导航回放全部验证；详见 §4.1 与 `test-results/m7-03/20261223-224424/SUMMARY.md`。
  - 阻塞：真实双图形 original/control 双窗口与截图 **BLOCKED/NOT RUN**（本机 Docker rc=124）；持续 NPC 64 严格断言 FAIL；Godot 其他平台未全量。
- **离线真实进程**：真实 `cmd/go-zone` 进程（UDP + 真实 VadoArena 碰撞）演示普通箭 launch47→hit51→despawn51 amount60；满蓄力 launch167→hit170 amount180；北墙遮挡 launch237→despawn255 reason4 无命中。真实进程 `-fortress-store=nakama` 首次启动经异步 worker 写版本1、重启后 loaded=1 且不重复写。
- **Nakama 生产处理器**：`go test .` 全绿（内存 OCC 替身，非真实 DB）；覆盖身份/进度/背包装备/消耗确认/商人/任务/聊天/组队/权威快照/奖励幂等/堡垒版本化 Storage 契约与坏签名/过期/冲突负例。
- **Godot headless**：`test_go_` 30/30；`test_projectile_world` 8、`test_combat_feedback` 32、`test_combat_animation` 34、`test_net_client` 35、`test_status_icons` 6、`test_ability_input` 2、`test_hud_combat` 37 全绿。覆盖技能 HIT 16384+/状态 32768+、武器 LOADOUT 推断、箭矢 quick/drawn/volley 样式与回收、slowed 状态、Go 模式预测保留、重置清理。
- **Linux**：WSL OracleLinux_9_1 独立副本 `go test -race` 全绿；Nakama 插件 `CGO_ENABLED=1 go build --trimpath --mod=vendor --buildmode=plugin` 通过。
- **未运行/阻塞**：真实 Nakama 容器 + PostgreSQL、隔离 compose 双图形客户端闭环（Docker rc=124）；`scripts/m7_real_nakama_e2e.sh` 已就绪但本次未执行成功；未用替身冒充真实联机/实库。

## 6. 实际运行截图索引

- `godot-client/docs/screenshots/`（character_creation/chat_demo/combat/fort_capture/hero/hud/map）是**上游美术/参考截图**，不代表 M7 新能力；不得配 M6-4/M7 新功能说明。
- **M7-04 本机双真实图形局部演示截图（真实 Vulkan 960x540 渲染，非上游参考图）**：`test-results/m7-04/20261224-130754/C/local_dual/A_*.png` / `B_*.png` 共 24 张（最小 510KB），来自两个真实 `OnlineMain` 客户端 + 独立 `cmd/go-zone`（正式 `GoZoneTransport`/`NetClient`、真实 `vado_gris`、真实 HUD/相机/渲染与正常 HMAC 票据），覆盖 spawn/jump/dodge/approach/quick_arrow/charge/projectile/volley/slowing_shot/evasive_shot/death/respawn。**限制**：无 Nakama 登录/真实落库/切区，两客户端用本地 bow 夹具与 headless 填充对齐 tick；不替代真实 Nakama/PostgreSQL 双图形 original/control 验收（后者仍 **BLOCKED/NOT RUN**，本机 Docker rc=124）。
- M7 离线证据（文本/JSON，不随 clone）：`test-results/m7-04/20261224-130754/`：`A/`（存活统计）、`B/`（64 random/burst/stagger 诊断、nav-slow 同 tick、610s 优化前诊断）、`C/`（Docker 探测、`local_dual` 双图形演示）、`D/`（终态 60s/610s 性能回归）、`P/`（最终门禁）、`CHECKPOINT.md`、`SUMMARY.md`。
- M7-03/M7-02/M7-01 历史证据：`test-results/m7-03/20261223-224424/`、`test-results/m7-02/20261223-172237/`、`test-results/m7-01/20261223-145819/`：`A-*.log`、`B-*.log`、`C-*.log`、`P-*.log`、`perf/load_*.json`、`CHECKPOINT.md`、`SUMMARY.md`。
- M6-4 历史证据：`test-results/m6-4-night/20261222-185948/`（`P-demo-run.log`、`P-final-zone-tests.log`、`P-race-wsl.log` 等）。

## 7. 简历描述草案（真实、可核对；明确 AI 辅助）

> **Eldmark Online · Go Dedicated Zone + Nakama 实时服务端（个人项目，AI 编程助手辅助）**
> - 使用 Go 1.23 + TickFire v0.5.1 实现 60Hz 单写者 Zone 权威模拟，移植动作机、连击/蓄力/格挡/闪避、完整伤害公式、连续线段投射物、8 槽状态与六个技能；用 Godot 烘焙黄金向量与 760 tick 轨迹锁定 Go/Godot 动作机一致性。
> - 设计 Nakama 权威存档链路：签名 `zone_combat_snapshot`（等级/装备/护甲/消耗品 + Revision 版本护栏）、`zone_consume_item` 确认/回滚与幂等指纹、商人 OCC 买卖回购、奖励/任务幂等；对丢失响应、重复确认、乱序快照、旧实例写入与重启恢复编写故障注入测试。
> - 将堡垒持久化从同步文件 IO 改为有界异步 worker：不可变快照、按堡垒合并、失败指数退避、版本冲突保护、限时 Flush/Close；注入 50ms 存储延迟时 tick p99 3.1µs（同步基线 50.7ms），120 tick 失败仅 3 次写尝试。
> - 在冻结 TickFire v0.5.1 协议下补齐 Godot 可见战斗桥接：技能/状态 HIT ID 直通、权威 HIT 推断武器 LOADOUT、箭矢 SPAWN/DESPAWN→ProjectileWorld（quick/drawn/volley 样式）、`bow_slowing_shot` 状态合成；用真实 UDP 8–64 客户端压测与 Godot headless 套件验证。
> - **M7-04 补充**：修正 NPC 存活统计（排除尸体）并建立 registered/corpses/alive/engaged 分列与每 tick 存活直方图；实现同 tick 线缆级事件/ACK/重传/control 分类诊断并用 64 客户端 random/burst/stagger 对照定位冻结 TickFire 逐事件发送与 ACK/重传放大，输出 v0.6.0 批量事件/批量 ACK 技术评审；用 `/debug/nav-slow` 同 tick 追踪定位 4096 展开预算寻路尖峰并实现有界失败退避（落地/切层/门变立即重试）；交付本机双真实图形 Godot 局部演示（两个 Vulkan OnlineMain 客户端 + 独立 Go Zone + 正常 HMAC 票据，24 张真实截图、FPS 与 NPC 轨迹逐 tick 对比），明确不等同真实 Nakama/PostgreSQL 双窗口实库验收。
> - **M7-03 补充**：建立 Terrain3D 1.0.2 SHA256 清单与可复现准备脚本并在干净检出验证；扩充 GitHub Actions 实库验收为独立 Zone+双真实 UDP 客户端完整战斗→奖励→任务→重启读回，并修复 `join_zone` 全失联返回空 zone 票据的控制面 bug；实现有界同 tick 诊断（阶段/发送/gap/GC/实体）与导航失败分类/回放（无界 BFS 验证），将 64 客户端超预算定位到事件突发时逐客户端 UDP Send 循环 15.7–23.7ms；用真实 Godot headless `GoZoneTransport` 与独立 Zone 的 UDP 票据校验传输验证本地链路。
> - 说明：开发由本人设定目标、审阅代码与验收边界，AI 助手参与编码/测试/文档起草；本机 Docker 仍不可用，真实双图形联机验收明确未完成（GitHub Actions 实库与本地 headless 传输不等同真实图形联机）；持续 NPC 64 客户端严格断言如实记录 FAIL。

## 8. 高频面试问题与深入追问

1. **为什么不用 Nakama Match 做 60Hz 战斗？**
   - 答：Nakama 擅长账号/存档/社交/匹配/控制面；高频动作模拟需要固定 tick 单写者、确定性 RNG、二进制快照/事件重传与可预测 tick 预算，放在专用 Go Zone + TickFire actor 中职责更聚焦。**注意**：没有做同机 benchmark，所以只主张职责边界，不主张性能绝对优于 Match。
   - 追问：那一致性怎么保证？→ Nakama 单对象 OCC + Revision + 幂等键；Zone 只发意图/签名服务调用，快照版本护栏拒绝旧数据；客户端不提交坐标/血量/奖励。

2. **60Hz 循环里怎么避免被存储/HTTP 拖死？**
   - 答：`World.Step` 只做快照生成、队列合入、回执处理；后台固定 worker 执行文件/HTTP；堡垒持久化按堡垒合并 pending，失败 tick 退避，版本冲突停止陈旧写入，Flush/Close 限时；测试用可控阻塞 channel 证明存储阻塞时 tick 继续推进，并对照 50ms 延迟前后 p99/max。
   - 追问：旧 ack 会不会清掉新脏状态？→ ack 只更新“确认过的快照 major/minor/version”，不读取实时世界；若世界已前进，下一次 collect 仍会创建新快照；seq/generation 不匹配的 ack 被丢弃并计入 `StaleAcks`。
   - 追问：启动读失败怎么办？→ `Load` 失败后 `loadFailed=true` 阻止所有写入，绝不用默认状态覆盖真实档；必须显式重新 `Load` 成功后才恢复写。

3. **消耗品/奖励的一致性边界在哪里？**
   - 答：Nakama 按 `event_id`/`grant_id` 幂等并保存参数指纹，同 ID 换参数返回冲突；消耗响应携带 Revision，Zone 用它作为快照下限并阻止 pending 槽被旧快照回写；确定 4xx 回滚本地充能/冷却，瞬时错误重试；离区/断线清理 pending，避免旧确认影响新角色。
   - 追问：如果 Nakama 已扣药但响应永久丢失？→ 客户端保持本地乐观状态，周期权威快照最终把数量校正为服务端真值；该窗口无法在无持久化 outbox 情况下自动证明效果已应用，这是已记录的一致性边界（不是“绝不吞物”的过度承诺）。

4. **Go 与 Godot 动作机如何保证一致？**
   - 答：Godot 烘焙黄金向量（`player_combat_v2.json`、`player_combat_trace_v1.json` 760 tick、31 伤害向量），Go 逐字段回放比较动作/动作 tick/冷却/体力/缓冲/动作字节/速度；伤害公式在 Go 实现并对比 Godot 向量；投射物用相同量化/连续线段规则。
   - 追问：Go 模式 OwnState 字段不够怎么办？→ 保留 v0.5.1 回退；客户端预测保留未复制的战斗字段（体力/冷却/非 LIGHT 动作），权威命中/Despawn 仍来自服务端事件；精确服务器权威显示需要扩展 OwnState/STATUS/HEAL/投射物事件，已写只读差距附录。

5. **负载测试数字怎么读？**
   - 答：区分纯逻辑（`TestCombatPerfScenarios`）、真实 UDP 同进程夹具（`TestZoneLoad`）、真实独立进程/图形观察者；区分 TickFire `time.Now` 与高分辨率 `game_tick`（Windows time.Now 粒度会把亚毫秒 tick 记为 0 样本）；报告有效样本、零样本、单 tick P50/P95/P99/max、批均值、超预算、CPU/内存/GC/网络/实体/快照完整率；5s×若干样本不足以推算生产容量。
   - 追问：有没有发现瓶颈并 profile？→ 本轮未发现稳定超预算瓶颈，因此没有做无依据的“优化”；异步持久化改造有明确的修前 50.6965ms vs 修后 µs 级对照。

6. **为什么 Docker 阻塞不算完成？**
   - 答：真实 Nakama/PostgreSQL 落库、隔离 compose、双图形客户端需要真实容器与图形环境；Docker 守护进程无响应（rc=124）无法执行。我们完成了生产 RPC handler + 内存 OCC 替身、HTTP 契约 fake、真实 `cmd/go-zone` 进程、Godot headless、WSL race 和可执行隔离脚本（含负例），并把真实容器/双窗口明确标为 BLOCKED，不用替身冒充。

7. **如果继续做，下一步是什么？**
   - 恢复 Docker 后跑 `scripts/m7_real_nakama_e2e.sh` + 既有双图形 E2E，验证真实 DB 落库/重启/堡垒 Nakama Storage；补 TickFire 兼容扩展设计评审（不私改框架）；补完整 Godot 全量回归与长时间稳定性/内存 profile；扩展原版内容（护甲/词缀/任务目标/市场等）。

9. **M7-03 的 64 客户端超预算怎么定位，为什么没“优化到绿”？**
   - 答：保留 `over_budget_zero` 原断言，另开 `-tick-diag -tick-diag-slow 6ms -tick-diag-max-slow 1024` 诊断（与正常性能测量分开）。1024 环保留全部 608 条慢 tick；4 个超预算 tick 1045/2406/3432/3575 与 diag 中 activity>=16.67ms 的 4 条一一对应：activity 17.38–26.04ms，其中 Send 循环 15.70–23.71ms（1024–1856 次 UDP Send，单次 max 0.09–0.21ms），adapter 0.61–1.38ms、snapshot prep 0.22–0.37ms、gap≤0.20ms；tick3432 的 26.04ms 与 TickFire max 26.16ms 对齐。根因是箭矢 SPAWN/DESPAWN 与 HIT 事件按 O(clients×events) 广播到 64 客户端；GC/锁/调度没有直接归因证据。修它需要改冻结的 TickFire 传输/事件复制协议或客户端事件语义，不属于可安全小改；因此保留修前数据、按实记录 FAIL，运营建议 16/32 并发（16/32 持续 NPC 均 PASS）。追问“业务有没有受影响？”→ 30.00Hz、events_dropped=0、NPC 6/6 全程存活/交战，但 control queue 非关键 ACK/control 丢弃 768/1472，因此严格判定与业务影响分开报告。

10. **导航失败如何避免“看 counters 猜”？**
   - 答：`findPath` 返回失败原因与展开数，World 保留 64 条记录（tick/from/to/realm/reason/expansions/gate_blocked），同时输出 counters；`TestNavFailureReplay` 用这些真实采样在真实 Vado 几何上重放：先核对原因/展开数完全一致，再解释 goal_snap（目标高于地面 0.65–1.51m，超过 0.62 同层容差，吸附地板层后 61/61 可达），并对 unreachable/budget 用同一图上的无界 BFS 判断连通分量——证实全部指向 keep 塔楼内部 60 格孤立分量（one-sided 墙，内部可走出外部不可进），不是搜索预算误拒的短路径。还发现验收夹具把 2/6 NPC 生成在该孤立 room 内，已把夹具移到北院主连通区，未改正式地图玩法。

11. **`join_zone` 在实库测试里暴露了什么 bug？**
   - 答：真实 L2b 测试后约 29s，前面 Zone 的心跳记录过期（3×2s=6s TTL），注册表存在但全部 `lost`；`Allocate("")` 返回 `found=true, err=errZoneUnavailable`，旧代码只在显式 zone_id 时检查错误，空请求则用零值 `zoneRecord` 把 `zoneID` 覆盖为空字符串，签出 `zone=""` 的票，于是 L3 进程内 Zone 以 `auth: wrong zone` 拒绝。修复：非空注册表且无可用 Zone 时返回 UNAVAILABLE（码14）；仅真正空注册表才回退静态配置；新增 `TestJoinZoneAllLostReturnsUnavailable`（live→过期 7s→隐式/显式都码14→重新心跳恢复），真实实库重跑 PASS。这是实库+真实进程测试比单测更能暴露的状态机缺陷。

12. **Clean checkout 的 Terrain3D 依赖怎么做到可复现又不提交二进制？**
   - 答：核对上游官方 `v1.0.2-stable` 与 `plugin.cfg=1.0.2`，跟踪 `terrain3d_bins.sha256`（平台/相对路径/SHA256，6 个 win/linux/macos 二进制），`prepare_terrain3d.sh --source=<合法1.0.2目录>` 先校验版本+全部 SHA256 再复制并复验，`--check` 供 preflight/CI 使用；缺源/错版本/文件损坏/缺文件全部非零且不写半成品，保持 `.gitignore **/bin/` 不变。全新完整检出无 `.godot`/bin 实测：缺库 Godot 导入 rc=139、Terrain3D 测试明确报缺 GDExtension；合法来源准备后 import rc=0、Terrain3D 7/7、vado_gris 8/8、真实世界场景启动 rc=0；离线 Go 演示缺 Godot/DLL 仍可运行（仅 WARN）。
