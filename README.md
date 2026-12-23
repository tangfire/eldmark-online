# Eldmark Online · Go Dedicated Zone + Nakama

> 当前开发分支：`m7/integration-delivery`（M7-03 功能提交 `1217d07` / 工具提交 `4ade16a`；`main` 仍为 `ccf08f4`，未合并）。
> 运行时依赖：TickFire `github.com/tangfire/tickfire v0.5.1`（未修改 TickFire / `eldmark-original` / `nakama-template-original`）。
> 最新验证（M7-03）：GitHub Actions **真实 PostgreSQL + Nakama + 当前提交插件 + 独立 Go Zone** 实库 job 在 `1217d07` 通过（run `51368401828`）：新增独立 `cmd/go-zone` 进程 + 两个真实 UDP 客户端经真实 Nakama 登录/真实装备/真实票据/真实战斗/击杀结算/任务/重启读回；Terrain3D 1.0.2 原生依赖由 `terrain3d_bins.sha256` + `scripts/prepare_terrain3d.sh` 可复现准备并在全新完整检出验证；本机 Godot headless `GoZoneTransport` 探针连接独立 Zone PASS；本机 Docker 仍 rc=124，真实双图形 original/control 双窗口验收仍 **BLOCKED / NOT RUN**；最终提交门禁与 Actions 核对见 `test-results/m7-03/20261223-224424/SUMMARY.md`。

## 1. 项目是什么

Eldmark Online 是一个用真实 Godot 动作游戏内容验证 **Nakama 控制面 + Go Dedicated Zone 实时面** 分工的联机服务端项目：

- **Godot 客户端**保留原版预测、插值、动画、战斗反馈、HUD 与资源；只把传输层替换为 `GoZoneTransport`（UDP 到 Go Zone）并保留 `NakamaFlow`（登录、角色、取票）。
- **Nakama Go runtime**（`nakama-server/`）负责账号/角色身份、等级/XP/金币、背包/装备、战斗权威快照、消耗品确认、商人、任务、组队/聊天、Zone 注册与票据签发、奖励结算与堡垒版本化存储。
- **Go Dedicated Zone**（`go-zone-server/`）负责 60 Hz 单写者权威模拟：输入队列、移动与碰撞、动作机、伤害、投射物、状态/技能、NPC AI/导航/战斗、堡垒、击杀贡献与异步外部 IO。
- **TickFire v0.5.1** 提供 Zone actor、固定 Tick、UDP 传输、快照分片/重组、事件 ACK/重传、metrics 等运行骨架。

```text
Godot Client ──HTTP/WS──> Nakama (accounts, progression, inventory, merchant, quests,
   │                       party/chat, join_zone ticket, authoritative snapshots)
   │  UDP (frozen TickFire v0.5.1 wire: DRAFT v1 + v3 SPAWN)
   ▼
Go Dedicated Zone (60 Hz single-writer World.Step)
   ├─ movement/collision, action machine, damage, projectiles, statuses/abilities
   ├─ NPC AI/navigation/combat, fortress state machine
   └─ background workers only: reward settler, snapshot/consume fetcher,
      fortress persistence (bounded async workers + coalescing/backoff)
```

### TickFire 与 Nakama 如何分工

| 关注点 | 归属 | 说明 |
|---|---|---|
| 账号、角色身份、存档、等级/装备/背包/金币/任务/社交 | Nakama Go runtime + Storage | 服务端唯一真值；客户端只提交意图 |
| 进区票据、Zone 注册与分配 | Nakama RPC + HMAC 票据 | Zone 验签、防重放、票据带已校验角色身份 |
| 60 Hz 输入→移动→战斗→快照/事件 | Go Zone + TickFire actor | 单写者、确定性 seeded RNG、固定 Tick |
| 奖励/消耗确认/快照/堡垒持久化等外部 IO | Go Zone 后台 worker | 不进 `World.Step`；异步回执在 Step 前应用 |
| 快照分片/事件 ACK/重传/metrics | TickFire v0.5.1 | 冻结协议，不为游戏功能私改框架 |

## 2. 已实现且有真实运行证据的玩法

- **动作与战斗**：轻击连段、重击蓄力/取消、格挡/招架/破防、闪避（27t、无敌 `[3,18)`、4.5m、300 体力）、输入缓冲/交换/冲刺、体力、背刺暴击/护甲/抗性完整伤害公式、延迟补偿回溯。
- **投射物与技能**：普通箭/满蓄力箭、连续线段碰撞（薄墙/门/地板/胶囊/友军穿透/闪避/格挡/盾墙）、`bow_quick/bow_drawn`、六个原版技能（`bow_volley`、`bow_slowing_shot`、`bow_evasive_shot`、`shield_bash`、`shield_rush`、`shield_wall`）。
- **状态系统**：8 槽 REFRESH/STACK/STRONGEST、精确脉冲/过期/死亡清理/作者移除、减速/定身/易伤/吸血等真实模拟影响。
- **权威成长与装备**：Nakama 签名 `zone_combat_snapshot`（等级、两武器槽、护甲、消耗品计数、Revision）；Zone 异步拉取/周期刷新，版本/身份护栏拒绝旧快照。
- **背包/消耗品/商人**：物品定义/UID/槽位/容量/堆叠/拆分/合并/穿脱/销毁/幂等；药水“预留→Nakama 确认→生效”，确定拒绝回滚；服务器定价买/卖/回购（OCC/幂等/审计）；真实 PostgreSQL 并发购买（8 并发恰 5 成功/3 余额不足、同请求 1 应用/7 duplicate）。
- **NPC 与 Boss**：巡逻/导航/追击/攻击令牌/拴绳/重生、队长特殊攻击（sweep×2→不可格挡 crush）、半血增援、两命奖励链、尸体/换防。
- **堡垒与持久化**：占领/城门/队长/阶段截止时间；异步持久化（不可变快照、按堡垒合并、有界 worker、失败退避、版本冲突保护、限时 Flush/Close、启动读失败禁止覆盖真实档）；内存/本地文件/版本化 Nakama Storage 后端（真实请求以 Nakama 的 md5 版本哈希作为 CAS token，协议版本保存在对象 envelope 内保持单调）。
- **跨模块链**：进区→穿装→战斗→消耗→任务/XP/金币→升级→换装→切区→重连；重复请求/响应丢失/重启恢复/同名与多角色隔离；真实 Nakama/PostgreSQL 重启后全部数据读回。
- **Godot 表现桥接**：技能 HIT `16384+`/状态脉冲 `32768+` 原样进入 `CombatSource`；权威 HIT 推断武器并发出 `LOADOUT`（仅 Go 模式应用，避免覆盖原始 ENet 的 active/alt 槽位）；箭矢 SPAWN/DESPAWN 转为 `PROJECTILE` 事件并显示 quick/drawn/volley 样式；`bow_slowing_shot` 命中合成 slowed `STATUS`；Go 模式预测保留体力/冷却/非 LIGHT 动作；断线/切区清理临时状态；离线回放覆盖伤害/治疗/血条/死亡/重生/收包乱序/资源回收。

## 3. 真实验证层次（不混用）

| 层次 | 命令/位置 | 当前结果 |
|---|---|---|
| Go 规则/模拟单测、黄金向量、重放、性能、持久化 | `cd go-zone-server && go test -count=1 ./internal/game` | PASS（含 31 伤害向量、760 tick 动作机轨迹、重放/生命周期/异步持久化/性能，以及 M7-03 `TickDiagnostics`、`NavFailureReplay` 有界诊断/回放校验） |
| Go 真实 UDP 协议与真实 `cmd/go-zone` 进程 | `cd go-zone-server && go test -count=1 ./internal/e2e` | PASS（闪避/弓箭/技能/组队 Boss/消耗确认/真实进程/堡垒 Nakama 后端/负载/弱网） |
| Nakama 生产 RPC 处理器 + 内存 OCC 存储替身 | `cd nakama-server && go test -count=1 ./...` | PASS（身份/进度/背包/商人/任务/聊天/组队/快照/消费/堡垒 Storage 契约） |
| **真实 PostgreSQL + Nakama + 当前提交插件 + 独立 Go Zone + 真实双 UDP 客户端** | GitHub Actions job `Real Nakama + PostgreSQL (isolated Docker, current-commit plugin)`；`scripts/m7_real_nakama_e2e.sh`；证据 `B/real-ci-1217d07.log`、`B/local-godot-zone/` | **PASS**（M7-03 run `51368401828` @ `1217d07` Real job **SUCCESS**；M7-02 `51338219303`@`edf19da` 三 job 全 SUCCESS）。隔离 compose 项目/卷/网络、loopback 动态端口、当前提交插件构建。覆盖：堡垒首写/inspect/重启加载/更新/旧实例冲突/坏签名/PG+Nakama 同卷重启恢复；玩家账号/角色/装备/战斗快照/签名结算升级/商人买-卖-回购/消耗/任务/每日奖励/并发/幂等冲突/同名与同账号隔离/旧档/重启读回/回购持久化；**M7-03 L2b 独立 `cmd/go-zone` 进程 + 两个真实 UDP 客户端**：4 个真实 Nakama 账号（fillers 占真实槽位 0/1 后离开，heroes 获槽 2/3），heroes 用真实 `get_profile`/`equip_item` 装备真实 starter 背包（非强制配装）、真实 `join_zone` 票入区，顺序击杀真实 bandit 3 次，由 `cmd/go-zone` 真实 KillRewardSink 自动签名 `settle_combat`+`progress_event`（测试从不直调奖励 RPC）；heroA XP140/G14（含 `daily_patrol` 完成→领奖 60XP/10G）、heroB XP40/G2 且 `daily_patrol` 1/2、attacks=5/hits=5/deaths=3/sessions=2；PG+Nakama 重启后 `TestRealZoneProgressionVerify` 重新登录读回 profile/items/equipped/quests 并再次 `join_zone` 取新票。本轮还修复控制面 bug：注册表全部 Zone 心跳失联时 `join_zone` 不再用零值记录签发空 zone 票，而是返回 UNAVAILABLE（码 14），新增 `TestJoinZoneAllLostReturnsUnavailable` 回归单测。清理只移除本轮 compose 项目 |
| 真实 Nakama 容器（本机） | 同上脚本本地执行 | **BLOCKED**（本机 Docker 无响应 rc=124，`B-local-blocked.log` rc=2）；由 GitHub Actions ubuntu-latest 的 Docker 29.4.2/compose 5.1.3 实际验证 |
| 双图形客户端（原始/对照导航、双 Godot 战斗、截图） | 既有 `scripts/m6_*_e2e.sh` | **BLOCKED / NOT RUN**（本机 Docker 无响应；M7-03 新增本机 Godot headless `GoZoneTransport` + 独立 Zone 真实 UDP 传输探针 PASS（`scripts/m7_local_godot_zone.sh`，无 Nakama/无图形），不把 headless/回放/CI 当真实双图形联机） |
| Godot 全量分片回归（不是 184 项筛选） | `bash scripts/m7_godot_full_regression.sh`；`scripts/m7_godot_full_summary.py`；证据 `C-godot/` | **最终全量 8 shard / 272 文件 / 3613 项全部 PASS（0 失败、0 重复、0 跳过，elapsed sum 2393.78s）**。首轮 3612 项中 14 失败的修复过程保留：12 项因 `export_presets.cfg` 被旧 `.gitignore` 忽略缺失→跟踪后 export 15 项全 PASS；1 项 `test_net_processes` 冷启动时序 flake→shard 重跑 PASS；1 项 `test_progress_platform_loopback` 真回归→own LOADOUT 桥接仅 Go 模式应用后 PASS；新增健康/治疗/死亡/重生/重置回放测试（最终 3613 = 3612+1）。退出警告基线：ObjectDB/resource 泄漏 19 条、导航网格同步警告 111 次、deprecated interpolation 等（不视为失败，未在本轮修复） |
| Windows PowerShell 启动入口 | `powershell -NoProfile -ExecutionPolicy Bypass -File scripts\m6_4_demo.ps1`；`scripts/m7_ps_entry_selftest.ps1` | PASS（7 项替身/场景自测：WSL 在 PATH 首位、仅 WSL 拒绝、无 bash、含空格安装路径、仅 Git Bash、子进程非零、非项目目录；CI Windows clean checkout 在非项目目录执行并真实跑完 72 项演示；`A-ci-green.json`） |
| 独立进程负载与长稳定性 | `bash scripts/m7_standalone_load.sh`；`scripts/m7_standalone_summary.py`；证据 `test-results/m7-03/20261223-224424/C/` | 见 §3.1（M7-02 历史）与 §3.2（M7-03 固定机器/提交复测）：自然 16/32/64 60s 全 PASS；持续 NPC（6×HP12000，北院连通区）16/32 PASS、64 严格 FAIL（over 2 / control_drops 768，但 NPC 6/6 全程存活+交战、30Hz、0 事件丢失）；610s 自然诊断 PASS（over=0），持续 NPC 16 610s soak 见 §3.2/`SUMMARY.md` |
| WSL Linux `-race` | 证据目录 `race-wsl-m7-03.sh`（以及 M7-02 历史脚本） | 见 `SUMMARY.md` 最终门禁 |
| Nakama 插件构建（Linux 口径） | 证据目录 `nakama-plugin-wsl-m7-03.sh` | 见 `SUMMARY.md` 最终门禁（M7-02 约 23 MB `backend.so`） |
| Terrain3D 1.0.2 原生依赖准备/校验 | `bash scripts/prepare_terrain3d.sh --source=<合法1.0.2目录>` / `--check`；清单 `godot-client/addons/terrain_3d/terrain3d_bins.sha256`；证据 `A/` | **PASS**：不提交二进制/不改全局忽略；干净检出缺库/错版本/损坏非零且清晰报错；合法官方 1.0.2 来源恢复后 Godot `--import` rc=0、Terrain3D 7/7、vado zone 8/8、world boot rc=0（见 §3.2、§4.1） |
| 性能/容量 | `scripts/m7_perf_matrix.sh`；`test-results/m7-01/.../perf/`（同进程夹具 11 场景）与 M7-02 独立进程报告 | 见 `SUMMARY.md`；同进程/独立进程夹具，均不是生产容量承诺 |

> 证据日志位于迁移根 `test-results/m7-03/<run-id>/` 与 `test-results/m7-02/<run-id>/`（被 `.gitignore` 忽略，不随 clone 下载）；本轮 run-id `20261223-224424`，见 `SUMMARY.md`。

### 3.1 M7-02 独立进程负载结果（Windows 10.0.26100，i7-13650HX 14C/20T，Go 1.23.2）

每个场景启动独立 `cmd/go-zone -npc -fortress -fortress-store file -join-loadout mixed -acceptance-control` 进程与独立 `cmd/m7-loadbot` 进程（真实 UDP，每客户端 ~60Hz 输入，自动 ack；测量窗口开始前通过 `/debug/window/reset` 同时清空 TickFire ring 与高分辨率 Adapter ring，保证两个时钟分位数是同一测量窗口；`game_tick` 用 QPC/单调时钟，`tickfire` 用 `time.Now`）。

| 场景 | 窗口 | 判定 | game_tick p50/p95/p99/max (µs) | TickFire p50/p95/p99/max (µs, 含零样本) | 超预算 | 动作/行为（窗口） |
|---|---|---|---|---|---|---|
| standalone_16 | 60s | **PASS** | 240.4 / 425.0 / 586.7 / 7560.5 | 528 / 1041 / 1224 / 9143（zero 1795） | 0 | 攻击 582、命中 70、投射物 402/398/4（发/命中/过期）、状态 6、死亡 13、重生 11、快照 28800、CPU 4.53%、GC 115 |
| standalone_32 | 60s | **FAIL**（over=1） | 616.6 / 866.5 / 998.1 / 8482.6 | 1145 / 2493 / 3297 / 24813（zero 28） | 1 | 攻击 1196、命中 65、投射物 844/829/15、状态 4、死亡 6、重生 6、快照 57600、CPU 11.17%、GC 264 |
| standalone_56 | 60s | **FAIL**（over=1） | 1030.1 / 1375.9 / 1586.7 / 22141.8 | 2740 / 5272 / 6680 / 24459（zero 0） | 1 | 攻击 2079、命中 34、投射物 1457/1419/39、状态 1、死亡 7、重生 6、快照 100800、CPU 24.35%、GC 556 |
| standalone_64 | 60s | **FAIL**（over=2） | 1147.6 / 1518.3 / 1701.7 / 23618.1 | 3537 / 6206 / 8107 / 30584（zero 0） | 2 | 攻击 2397、命中 100、投射物 1691/1669/23、状态 5、死亡 1、重生 3、快照 115200、CPU 31.69%、GC 676 |
| soak_16_610s | 610s（总运行 >10min） | **FAIL**（over=5） | 394.2 / 579.0 / 709.9 / 63453.0 | 594 / 1174 / 1631 / 63576（zero 4878） | 5 / 36600（0.014%） | 攻击 6066、命中 274、投射物 4236/4116/119、状态 18、死亡 29、重生 23、快照 292800、事件 141600 全部 ack/0 dropped、CPU 7.05%、GC 869、goroutine 9→9、end heap 4.87MB、entities 22/NPC 5、fortress pending 0 |

口径与结论：所有场景客户端 30.00Hz 快照、零快照客户端 0、inputs_rejected=0、events_dropped=0、control_drops=0、fortress 写失败/队列满=0；soak 中实体/NPC/投射物/令牌/队列/goroutine/内存未增长。32/56/64 与 10min soak 的极少数 >16.67ms 脉冲（p99 仍 0.6–1.7ms，max 63ms 远大于 GC 总暂停 42.5ms，更像 Windows 宿主调度/抢占或宿主后台活动）使严格 `over_budget_zero` 断言 FAIL；本轮未放宽断言、未在无稳定 profile 证据下优化；不把这些 60s/10min 数据外推为生产容量。

### 3.2 M7-03 发布准备验收结果（证据 `test-results/m7-03/20261223-224424/`）

**A. Terrain3D 与完整干净检出（PASS）**：核对 `plugin.cfg version="1.0.2"`、`terrain.gdextension` 的平台库路径、官方 `v1.0.2-stable` 发布来源与 6 个平台二进制 SHA256（清单 `terrain3d_bins.sha256` 已跟踪）。全新完整检出（无旧 `.godot` 缓存）验证：缺库时 prepare/preflight/Godot 导入均给出明确错误并非零（Godot `--import` 缺 GDExtension 退出 139，Terrain3D 测试报 GDExtension/Terrain3D 缺失）；错误版本/篡改/缺源 prepare rc=1；从合法 1.0.2 来源执行 prepare 后 `--import` rc=0、Terrain3D 7/7 PASS、vado_gris 场景 8/8 PASS、真实世界场景启动 `DONE total=220 loaded=0` rc=0；离线 Go 服务端演示不依赖 Godot/DLL。

**B. 真实双客户端与实库闭环**：本机 Docker `timeout 10 docker version` rc=124（BLOCKED）。GitHub Actions `ubuntu-latest` Real job（`1217d07` / run `51368401828`）实际运行真实 PostgreSQL 12.2 + Nakama 3.26 + 当前提交插件 + 独立 `cmd/go-zone` + 两个真实 UDP 客户端：真实登录/真实 starter 背包装备/真实 join_zone 票/真实战斗/3 次真实击杀/真实 KillRewardSink 自动签名结算/任务推进与领奖/重启后重新登录读回+新票，全部 PASS（详见 §3 表与 `B/real-ci-1217d07.log`）。本机另用真实 Godot headless `GoZoneTransport`/`NetClient` 连接独立 `cmd/go-zone`（正常 HMAC 票据经 Zone 校验，无 Nakama/无 Docker），实测 `WELCOME zone=vado_gris`、`SPAWN`、`snapshot_tick=464`、`snapshot_updates=76`、`events=1`（`B/local-godot-zone/`）；真实双图形 original/control 双窗口与截图仍 **NOT RUN（BLOCKED）**，不以 headless/回放/CI 替代。

**C. 性能尖峰与场景代表性**：保持原始 `over_budget_zero` 断言，不降标准、不删失败。固定机器（Windows 10.0.26100，i7-13650HX 14C/20T，Go 1.23.2）与提交复测：
- 自然击杀场景 16/32/64 客户端 60s：全部 **PASS**（over_budget=0；p99 721/1056/1686µs；30.00Hz；0 dropped；自然 16 的 60 次导航失败经回放为 45 次 keep 内部孤立+15 次目标高于地面）。
- 持续 NPC 负载对照（验收夹具 `-load-npcs 6 -load-npc-hp 12000 -load-npc-respawn 4s -load-npc-radius 3.5 -dummy=false`（夹具环心固定北院 `(0,10.2,-11)`，摘要 `npc_config` 记录 center/aim） + 机器人 `-aim=nearest`；6 个 `Hollow Guard` 位于北院主连通导航区，`alive_frac=1.0`、`engaged_frac=1.0`，`live_npcs=6` 全程，不是只剩玩家）：16 客户端 **PASS**（over=0，NPC 0 死/6 活，玩家死亡 54/重生 56，p99 5196µs/max 7683µs）；32 客户端 **PASS**（over=0，NPC 死亡 5/重生 5，玩家死亡 68/重生 62，p99 5619µs/max 7784µs）；64 客户端 **FAIL**（over_budget=2、control_drops=768；但 NPC 死亡 11/重生 11、alive/engaged 100%、30.00Hz、events_dropped=0、p99 1661µs/max 8498µs；未放宽断言，记录为严格 FAIL）。
- 64 客户端有界诊断（`-tick-diag -tick-diag-slow 6ms -tick-diag-max-slow 1024`，单独诊断运行）：4 个超预算 Tick `1045/2406/3432/3575` 与 diag 中 `activity_span>=16.67ms` 的 4 条记录一一对应：activity 17.38–26.04ms，其中 **网络发送循环 15.70–23.71ms（80–91%）**、1024–1856 次 Send（每客户端 16–29 次，单次 max 0.09–0.21ms）、adapter 0.61–1.38ms、snapshot prep 0.22–0.37ms、max gap 0.01–0.20ms；tick 3432 activity 26.04ms 与 TickFire max 26.16ms 同 tick 对齐；`events_drained` 30–56（箭矢 SPAWN/DESPAWN 与 HIT 广播在 64 客户端放大为 O(clients×events) 次 UDP Send）；未观察到稳定性 GC/锁/调度归因证据（累计 GC pause 27.48ms 在 549 次 GC，不能单独归因）；另有 tick 4144 npc_inputs 6.8ms（A* 波峰）但低于阈值。结论：64 客户端超预算可定位到事件突发时的逐客户端 UDP Send 循环（TickFire 冻结传输层/事件复制语义；未做无依据或破坏协议的改动），运营建议降并发至 16/32；严格判定仍 FAIL。
- 导航失败分类/回放：新增 `/debug/nav-failures` 有界环（64 条）+ `game_nav_fail_*` counters（`start_snap_failed`/`goal_snap_failed`/`search_budget_exhausted`/`unreachable`/`path_too_long`）+ `game_npc_*` 指标与 `world_series` 时间序列；`TestNavFailureReplay` 在真实 Vado 几何上回放并验证：自然 610s 窗口 61/61 记录精确复现，61 个 `goal_snap_failed` 全部是目标高于地面 0.65–1.51m（超过 `NpcSameFloorTol=0.62`，跳跃中），吸附到实际地板后 61/61 可达；自然 16 的 45 条 `unreachable` 经无界 BFS 证实为目标/起点位于中心 8×8m keep 塔楼的 60 格孤立导航分量（one-sided keep 墙设计，非新回归）；持续 NPC 16/32/64 的 `search_budget_exhausted` 同样经无界 BFS 证实为孤立分量（A* 在 4096 展开预算内未穷尽主连通域前停机，不是可达路径被误拒）；所有 goal_snap 吸附后可达（npc_16 53/53、npc_32 60/60、npc_64 62/62）。`target_lost`/`stalls` 为 0（自然 16/610s target_lost=2）。
- 自然 16 客户端 610s 有界诊断（`-tick-diag-slow 6ms`）：**PASS**（over_budget=0，p99 727µs/max 5939µs，30.00Hz，0 dropped，events 144112 ack 144080）；34 条慢记录中 32 条是 0→16 客户端加入期的正常 60Hz 间隔（gap≈16ms，adapter/world/send 合计<0.7ms，且在测量窗口外），窗口内仅 2 条：tick2391 activity 6.30ms（world movement 5.77ms 首次导航搜索）、tick26776 activity 6.73ms（send 5.64ms/40 calls max 3.61ms，adapter+world 0.91ms），两者均低于 16.67ms 预算。
- 持续 NPC 16 客户端 610s soak：**FAIL（严格 over_budget_zero=1/36600，0.0027%）**：无诊断正常模式 610s；game p50/p95/p99/max=312.7/571.7/4844.2/26268.5µs；TickFire 549/1552/6009/26243µs（over=1）；30.00Hz，events 210752 全 ack/0 dropped，快照 292800；NPC 6/6 全程存活（alive_frac=1.0，engaged_frac=1.0），NPC 死/生 26/26，玩家死/生 528/527，攻击 6017/命中 3855，投射物 3826/3737/89；nav 4577 搜 2770 败（goal 2337+budget 433，因高搜索频率导致 p99 约 4.8ms；窗口内记录均回放验证为跳跃目标+keep 孤立分量，与实际目标一致）；CPU 7.42% 单核，goroutine 8→8，heap 4.82MB，GC 1062/pause 56.68ms；连续卡顿不成立（仅 1/36600 tick 超预算，p95 572µs），快照/事件/队列业务无影响（0 dropped/30Hz/无断线），单次 26ms 尖峰发生于无诊断正常测量轮，按规则不归因 GC/宿主/调度，未放宽断言/未复测到绿。

**D. 交付/CI**：最终提交门禁（两模块 vet/build/全量、WSL race、Nakama 插件、受影响 Godot 回归、PowerShell 演示、preflight/golden）与最终 SHA 的 GitHub Actions 三个 Job 结果见 `test-results/m7-03/20261223-224424/SUMMARY.md`。

## 4. 快速开始（无需 Docker）

前置：Go 1.23+；Godot 4.7.2 仅 Godot headless 测试需要；PowerShell 入口需要 Git for Windows（Git Bash）。

```bash
# 最短可复跑演示（Nakama 生产处理器 + 真实 UDP/真实 cmd/go-zone 进程 + 规则/持久化 + 堡垒 Nakama 存储客户端）
bash scripts/m6_4_demo.sh
# 输出 M6_4_DEMO_OK；会逐个校验必需测试真实执行（零匹配/缺文件/失败即非零）

# Windows PowerShell 入口（自动通过 git.exe 定位 Git Bash，拒绝 System32\bash.exe WSL 启动器，
# 校验 uname 为 MINGW/MSYS/CYGWIN，支持非默认/含空格安装路径，转发子进程退出码）
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\m6_4_demo.ps1
# 入口行为自测（临时替身，不改 PATH/系统配置）
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\m7_ps_entry_selftest.ps1
```

### 4.1 Godot / Terrain3D 1.0.2 原生依赖准备（全新检出必需，不提交二进制）

- **来源与版本**：`godot-client/addons/terrain_3d/plugin.cfg` 为 `version="1.0.2"`；官方发布 `Terrain3D v1.0.2-stable`（2026-05-19，<https://github.com/TokisanGames/Terrain3D/releases/tag/v1.0.2-stable>，资产 `Terrain3D_v1.0.2-stable.zip`）。`terrain.gdextension` 声明各平台原生库路径与 `terrain_3d_init` 入口。
- **校验清单**：`godot-client/addons/terrain_3d/terrain3d_bins.sha256` 记录平台/相对路径/SHA256（Windows x86_64 debug/release DLL、Linux x86_64 debug/release `.so`、macOS debug/release framework 二进制；与 1.0.2 上游副本逐字节一致）。`bin/` 保持被 Git 忽略，不强制提交第三方二进制，也不修改全局忽略规则。
- **准备（任选合法本地来源：解压官方 zip 后的目录，或含 `addons/terrain_3d/{plugin.cfg,bin/}` 的 Terrain3D 1.0.2 源码/发布目录）**：
  ```bash
  # 例：从官方 Terrain3D_v1.0.2-stable.zip 解压目录导入（脚本自动识别 addons/terrain_3d/bin 或 bin/）
  bash scripts/prepare_terrain3d.sh --source=/path/to/Terrain3D-1.0.2-stable
  bash scripts/prepare_terrain3d.sh --check     # 校验已安装版本/描述文件/全部 SHA256
  # 之后首次导入与测试（在 wt-integration 根目录）：
  ../.tools/Godot_v4.7.2-stable_win64_console.exe --headless --path godot-client --import
  ```
- **行为**：源目录若带 `plugin.cfg` 必须为 `1.0.2`；缺失文件、版本不匹配、SHA256 不符（错误版本/损坏）一律非零退出且不写半成品；`--check` 缺失/损坏时返回非零并提示准备命令。图形/Godot 验收前运行 `bash scripts/m7_preflight.sh --graphics` 会把缺失/无效依赖判为 MISS；不带 `--graphics` 的默认 preflight 与离线 Go 服务端演示（`m6_4_demo.sh` / `m6_4_demo.ps1`）在缺少 Godot/DLL 时仍可运行（仅 WARN，明确标注 Godot BLOCKED）。`m6_preflight.sh` 也会通过同一脚本核对原生库。

## 5. 运行测试

```bash
# 1) Go Zone 全量（Windows 原生；e2e 约 3 分钟；CI 用 -p 1 避免跨包计时噪声）
cd go-zone-server
go vet ./...
go build ./...
go test -count=1 -p 1 -timeout 600s ./...

# 2) Nakama 生产处理器全量（内存 OCC 替身，不是真实数据库）
cd ../nakama-server
go vet ./...
go test -count=1 ./...

# 3) Godot headless 过滤套件（需先按 §4.1 准备 Terrain3D 1.0.2 原生库并 --import）
cd ../godot-client
../../.tools/Godot_v4.7.2-stable_win64_console.exe --headless --path . \
  -s res://tests/run_tests.gd -- --filter=test_go_
# 完整回归：8 分片（全部 test_*.gd），自动汇总发现数/去重/失败/警告
cd ..
M7_GODOT_OUT=../test-results/m7-02/<run-id>/C-godot-final bash scripts/m7_godot_full_regression.sh

# 4) 独立 Zone + 独立机器人固定窗口负载（16/32/56/64 与 10min soak）
M7_LOAD_OUT=../test-results/m7-02/<run-id>/D M7_LOAD_LABEL=standalone_16 \
  M7_LOAD_CLIENTS=16 M7_LOAD_WARMUP=15s M7_LOAD_DURATION=60s bash scripts/m7_standalone_load.sh
# 10 分钟混合负载：M7_LOAD_LABEL=soak_16 M7_LOAD_CLIENTS=16 M7_LOAD_WARMUP=20s M7_LOAD_DURATION=610s

# 4b) M7-03 本机真实传输演示（无需 Docker/Nakama）：独立 Go Zone + Godot headless GoZoneTransport
bash scripts/m7_local_godot_zone.sh
# 4c) M7-03 持续 NPC 负载/有界诊断/导航回放
M7_LOAD_OUT=../test-results/m7-03/<run-id>/C M7_LOAD_LABEL=npc_16_60s M7_LOAD_CLIENTS=16 \
  M7_LOAD_WARMUP=15s M7_LOAD_DURATION=60s M7_LOAD_NPCS=6 M7_LOAD_NPC_HP=12000 M7_LOAD_AIM=nearest \
  bash scripts/m7_standalone_load.sh
# 可选诊断：M7_LOAD_DIAG=1 M7_LOAD_DIAG_SLOW=6ms M7_LOAD_DIAG_MAX=1024
# 导航回放：M7_NAV_REPLAY=<窗口记录 JSON> go test -run '^TestNavFailureReplay$' -v ./internal/game

# 5) 干净环境自检 / 黄金向量总门禁 / 性能基线对比 / 完整 Godot 回归脚本
bash scripts/m7_preflight.sh
bash scripts/m7_golden_check.sh
python scripts/m7_perf_compare.py --base <baseline-dir> --current <current-dir>
# GitHub Actions: .github/workflows/ci.yml (ubuntu-latest + windows-latest:
# preflight, golden, demo, Windows PowerShell selftest+demo, zone/nakama vet+build+full tests,
# Linux plugin build+perf matrix; 另有 Real Nakama + PostgreSQL 隔离实库 job，仅在推送
# m7/integration-delivery 时运行，上传脱敏 summary artifact)
```

跨平台/自动化补充：`scripts/m7_golden_check.sh` 跨两模块运行 26 项黄金/向量测试；`scripts/m7_perf_compare.py` 输出各报告高分辨率 p99/max/超预算/快照 Hz 并可选回归阈值；`TestOldSaveCompatibilityM7`、`TestFortressFileBackupRestoreDrill`、`TestFortressAsyncLongLifecycleRotations` 覆盖旧档、临时存储备份恢复与多轮异步换防。

Linux/WSL：`go test -race` 在独立副本运行（M7-03 用 `race-wsl-m7-03.sh`）；Nakama 插件构建使用 `CGO_ENABLED=1 go build --trimpath --mod=vendor --buildmode=plugin -o backend.so`。

## 6. 启动真实联机

### 6.1 受信任的 GitHub Actions 隔离实库验收（本机 Docker 不可用时的真实执行路径）

`.github/workflows/ci.yml` 的 `real-nakama` job 在 `ubuntu-latest`（运行器自带 Docker）上执行 `bash scripts/m7_real_nakama_e2e.sh`：

- 独立 compose 项目 `m7real-<ts>-<pid>`、独立项目卷/网络、PostgreSQL 不发布端口、仅 loopback 动态端口；
- 从当前提交构建 Nakama 插件（`nakama-server/Dockerfile`，`--mod=vendor --buildmode=plugin`），真实 PostgreSQL 12.2-alpine + Nakama 3.26.0，独立 `cmd/go-zone -fortress-store=nakama`；
- 临时测试设备/角色（无生产密钥/数据库/用户数据），失败/超时由脚本非零退出；退出时仅清理本项目容器/卷/进程；
- 只上传脱敏 `summary.txt`（artifact `real-nakama-summary-<sha>`）。
- M7-03 增加 L2b：独立 `cmd/go-zone` 进程 + 两个真实 UDP 客户端（真实登录、真实 starter 背包装备、真实 join_zone 票据、真实战斗、真实 KillRewardSink 自动结算/任务）与重启后重新登录读回；并修复注册表全失联时 `join_zone` 返回 UNAVAILABLE（原始 bug 记录见 `B/` 失败日志）。

### 6.2 本地真实联机（需要可用 Docker）

```bash
# 1) 启动 Nakama + PostgreSQL（工作区约定端口 HTTP 8450 / realtime 8449 / console 8451）
cd nakama-server
ZONE_TICKET_KEY='<shared-secret>' docker compose up -d --build

# 2) 启动 Go Zone（按需启用战斗/堡垒/持久化/快照/奖励）
cd ../go-zone-server
ZONE_TICKET_KEY='<shared-secret>' go run ./cmd/go-zone \
  -zone vado_gris -addr 127.0.0.1:24700 -metrics 127.0.0.1:24701 \
  -nakama-addr 127.0.0.1:8450 -nakama-server-key defaultkey \
  -fortress -fortress-store nakama -party-rewards

# 3) 两个真实 Godot 客户端
godot --path ../godot-client -- --nakama=127.0.0.1:8450 --device-id=dev-a --name=Ana
godot --path ../godot-client -- --nakama=127.0.0.1:8450 --device-id=dev-b --name=Boris
```

本机 Docker 仍无响应；恢复后先运行 `scripts/m7_real_nakama_e2e.sh`（隔离实库闭环）与既有 `scripts/m6_*_e2e.sh`（双图形 original/control 导航、双 Godot 战斗/奖励/商人/消耗品/切区重连）。

## 7. 当前限制与未完成项

- **双图形客户端**：本机 Docker 不可用，真实双窗口/图形联机与截图本轮未运行（**BLOCKED / NOT RUN**）；Godot headless 全量回归、离线回放与 M7-03 本机 headless `GoZoneTransport` + 独立 Zone 真实传输探针 PASS；GitHub Actions 真实数据库验收**不能替代**真实图形联机。
- **导航结构限制**：中心 8×8m keep 塔楼内部是 one-sided 墙包围的 60 格孤立导航分量（玩家出生后可穿墙走出，外部 NPC 无法导航进入）；回放已验证，非本轮回归，未改地图/玩法。
- **Docker 本机**：`timeout 15 docker version` rc=124；真实容器验收在 GitHub Actions 上完成并取得成功证据。
- **冻结协议限制（TickFire v0.5.1）**：无 STATUS/HEAL/投射物/OwnState 完整字段；Godot 侧箭矢/武器/状态为兼容桥接/估计（权威命中与 DESPAWN 来自服务端）；OwnState 缺失的体力/冷却/非 LIGHT 动作为本地预测 UI，需要兼容协议扩展（见 `TICKFIRE_GAP_APPENDIX_M7.md`）。
- **原版内容未全迁**：90 件护甲/词缀/升级/宝石/银行/制作/市场等；商人/任务/奖励为已标注的最小切片。
- **性能口径**：同进程夹具（M7-01 11 场景）与独立进程夹具（M7-02/M7-03）均不是生产容量承诺，未用短时窗口推算生产承载量。持续 NPC 对照下 16/32 客户端 PASS，64 客户端严格 `over_budget_zero` FAIL（over 2 + control_drops 768，已定位为事件突发时逐客户端 UDP Send 循环 15.7–23.7ms；未放宽断言/未改冻结协议）；自然 64 客户端与 610s 自然诊断 PASS；详见 §3.2。
- **Godot/Terrain3D 原生依赖**：Terrain3D 1.0.2 的原生库**不在 Git 中**（根 `.gitignore` 的 `**/bin/` 忽略 `godot-client/addons/terrain_3d/bin/`），跟踪的是 `terrain3d_bins.sha256` 清单与准备脚本 `scripts/prepare_terrain3d.sh`；干净检出必须先从合法本地 Terrain3D 1.0.2 来源准备并校验（见 §4.1）。缺库/版本/校验不符时 Godot 图形与 Terrain3D 测试明确 BLOCKED 并给出错误，离线 Go 服务端演示不受影响；全量回归在 Windows + Godot 4.7.2 headless 执行；退出时引擎存在既有的 ObjectDB/resource泄漏与导航警告（记录于 `C-godot/` 汇总，不视为测试失败，也未在本轮修复）。

## 8. 文档索引

- `architecture/PLAYER_COMBAT.md`、`architecture/PLAYER_COMBAT_ACCEPTANCE.md`：玩家战斗/成长/持久化架构与验收。
- `architecture/M6_4_SOURCE_READING_CN.md`：M6-4 中文源码精读。
- 根目录 `M7_CAREER_DELIVERY_CN.md`：3 分钟/10 分钟路线、架构/时序图、性能报告、脱敏验收摘要、简历草案、高频问答、截图索引。
- 根目录 `M7_MAIN_INTEGRATION_PLAN.md`：主分支集成清单（基线/提交范围/统计/风险/验证/回退/GO-NO-GO，不执行合并）。
- 根目录 `M7_01_SOURCE_READING_CN.md`：M7-01 工程集成/异步持久化/一致性/客户端桥接/负载源码精读。
- 根目录 `TICKFIRE_GAP_APPENDIX_M7.md`：TickFire 只读差距与兼容性附录。
- 根目录 `PROGRESS.md`、`MIGRATION_MATRIX.md`、`architecture/SIMULATION.md`：进度、迁移矩阵与模拟架构（含 M7-03 更新）。
- `test-results/m7-03/20261223-224424/SUMMARY.md`、`CHECKPOINT.md`：M7-03 全部证据、最终 SHA/Actions/门禁与阻塞项。
- `godot-client/docs/screenshots/` 是上游美术/参考截图，**不是**本轮真实图形验收截图；M7-02/M7-03 离线证据为日志/JSON/headless 测试。
