# 堡垒/城门/占领 迁移表（M5 第二功能域）

日期：2026-12-15　分支：`m5/fortress`　TickFire 依赖：**v0.2.0（不改）**
原版依据：`eldmark-original/docs/fortress.md`（v2 设计）、`docs/world.md`、
`docs/zones/vado_gris.md`、`scripts/shared/war/*`、`scripts/server/war/*`。

状态：**移植**（规则等价）/ **适配**（语义保留、载体改变，注明原因）/ **简化**
（切片范围裁剪，注明丢掉什么）/ **跳过**（切片不做，列明）。

## 1. 原规则 → Go 代码

| 原版 | 位置 | Go | 状态 |
|---|---|---|---|
| `FortressDefinition`（capture_s=30、decay5、height4、gate9000、consolidation120、captain300/guard180、under_attack30、repair300、reset1800、半径只来自 CaptureCircle 标记=5m） | `fortress_definition.gd` | `game.FortressDefinition`（`fortress.go`，秒→tick 用 `round(s*60)`，capture_ticks 至少1）+ `VadoFortress()`（`vado.go`：圆心 (-8.5,10.2,0)、半径5、城门 (-20,10.2,0)（与客户端 FortGate 节点对齐，庭院 HalfX=20 通到西墙）） | 移植（数值同表；reset_to_neutral 默认0=永不，测试自设） |
| `FortressState` 纯状态机（§1.4/§1.5 决策表：GARRISONED/VULNERABLE/CAPTURING/CONSOLIDATING、整数进度 P=capture_ticks×12、速率12/16/20/24、空圈−4、非攻方−24、progress(t)=clamp(p0+rate·(t−t0),0,P) 重锚定） | `fortress_state.gd` | `game.FortressState`（同名字段、`Advance/OnCaptainDied/OnGateDamaged/ResetToNeutral/ProgressAt/GuardsRespawnDue/GateRepairDue/RepairGate/ClaimAttackNotice`，NO_TICK=-1 int64，逐 tick 推进） | 移植（逐行对照；`capture_rate_multiplier` 保留为测试钩子） |
| `FortressPresence`（alive/未倒地/已连接/60s 内真实输入/圆柱 feet.y∈[c−1,c+4)；NPC 不计；每6 tick 重数） | `fortress_presence.gd` | `game.PresenceCandidate` + `countPresence`（`fortress.go`）；`Entity.LastRealInputTick`（输入无 BtnSubstitut 位即真实，`input.go` 不再掩掉该位）；`World.stepFortresses` 每6 tick（`s%6==0`）重数 | 移植（"倒地"切片无→恒 false；"已连接"=实体存在） |
| `FortressController.step`（4b：重数→advance→效果→通知→OBJECT_STATE） | `fortress_controller.gd` | `World.stepFortresses(tick)`，挂在 `World.Step` 第4步后（原版4b位次） | 移植 |
| 战争通知1–7（UNDER_ATTACK…FORT_RESET，`u8 war_event, u8 realm`，节流1/min 与10s） | `war_events.gd` | `game.WarEvent*` 常量；经 `EventBody{Kind:EventDespawn, Target:fortNetID, Reason:code\|realm<<4}` 广播；节流同（3600/600 tick） | **适配**：协议冻结（TickFire v0.2），无 ENTITY_EVENT WAR 消息；Despawn 的 Target+Reason 正好承载 (fort, code, realm)，客户端按 `Target==堡垒id` 识别为通知而非移除实体 |
| OBJECT_STATE 0x22 字段1–17（每6 tick 增量） | `fortress_fields.gd` | 快照 `EntityRecord`（每2 tick 全量）：`Health=gate_health`、`Flags=owner(0-1)\|phase(2-3)\|contested(4)\|under_attack(5)\|circle_empty(6)\|captain_alive(7)`、`Action=进度%`、`Yaw=capture_realm`（原值0–3，非量化角） | **适配**：TickFire 无 OBJECT_STATE；全量快照替代增量字段（频率更高、语义覆盖）。`Yaw` 复用为 capture_realm、presence 不上 wire（HUD 简化）——协议冻结下的字段映射 |
| STRUCTURE ENTITY_SPAWN（definition id + 全字段） | §2 | `EventSpawn{Target:fortNetID, Name:"struct:"+displayName, MaxHealth:gate_max}`，`AnnounceExisting` 对迟到者补发 | **适配**：Spawn 的 Name 前缀 `struct:` 是切片约定（原版有独立消息类型），客户端据此建堡垒视图而非角色体 |
| 城门两身体/碰撞层/预测（§3.1/3.2） | `fort_gate.gd` | 跳过（切片无物理碰撞体；"门破"只走规则与 HUD）；门框占用检测保留（修复延后用） | **跳过**（客户端视觉由堡垒视图驱动；原版的 s+1 层切换预测属客户端物理，切片无门碰撞） |
| 城门受击（9000HP、非攻方可打、结构倍率 slash.35/pierce.2/blunt1.0/ele.6、HIT 带 fort net_id、无 rewind 无暴击、5min 无伤自修、占领/重置即修、门框有人则延后） | §3.3、`structure_target.gd` | `World.resolveHits` 内 `SectorHitsBox`（切片为轴对齐盒近似）→ `site.State.OnGateDamaged` → `HIT{Target:fortNetID}`；`structureDamageMultiplier`；`gate_repair_due`/`repair_pending`/`doorwayBlocked`（`fortress_controller.go`） | 移植（几何为轴对齐近似；倍率表同原版） |
| 阵营规则（同阵营互不伤害、Hollow 对所有敌对、RvR 区才允许 realm 对 realm） | `faction_rules.gd` | `game.CanDamage(a,b)`（`faction.go`），在 `applyHit` 入口统一检查；`Entity.Side`（0=Hollow/中立，1–3=realm；玩家按加入顺序轮转分配1/2/3，NPC 出生默认0，驻军=owner） | 移植（zone 按 RvR 处理——堡垒即争夺区；玩家 realm 来源简化为加入顺序，正式版应来自账号元数据） |
| 守卫/队长生命周期（中立=Hollow×4+Ford Captain；GARRISONED 进入→驻军4+captain；captain 死→VULNERABLE+300s 重生回 GARRISONED；守卫180s 补员；owner 变更/重置→撤走 defenders） | §4.3、controller `_note_transitions/garrison_due/guards_respawn_due` | `FortressSite`（captain+guards 注册表）、`stepFortresses` 的效果段：`retireDefenders`（RemoveEntity+DESPAWN）、`spawnGarrison`（`SpawnNpc`+Side）、守卫补员定时、captain 重生（尸体移除+新 spawn）；NPC 定义 `FordCaptain()/HollowGuard()/GarrisonGuard()`（`npc.go`，复用 M5 大脑，数值切片化） | 移植（数量与计时同原版；队长特殊招式/传送 Telegraph/boss 血条**跳过**——M5 大脑+普通攻击替代，数值见 §3） |
| 阵营切换时 NPC 撤走/驻军出现（defenders_retired/garrison_due 信号） | controller | 同上（owner 变化与 CONSOLIDATING→GARRISONED 检测） | 移植 |
| RespawnRules（营地恒有效；堡垒点需 owner==realm、GARRISONED、`tick≥under_attack_until`；失效回营地） | `respawn_rules.gd` | `game.RespawnPoint/PointsFor`（`respawn_rules.go`，纯函数）+ 玩家重生时选点（`stepLifecycle`，仅在堡垒启用时生效；营地=切片新增的三个营地标记） | 移植（切片无12标记场景序，用显式表；"客户端同算"不需要——切片重生由服务器决定） |
| 计分/奖励（score_keeper：captures、gate_damage、circle_ticks、defend_ticks；`fortress_captured` 信号给圈内攻方+1 captures；objective merits） | `score_keeper.gd`、§1.6 | `game.WarScore`（captures/gateDamage/circleTicks per player）；占领完成→圈内新阵营玩家各 +1 capture（`onCaptured` 触发点） | **简化**：奖励=计数触发点（progression/merits 属平台层，跳过）；`defend_ticks`/`objective_time` 不做 |
| 每 tick presence 重数节流、OBJECT_STATE6tick 节流、under_attack 字段60tick 门槛 | controller | presence6 tick 同；状态随全量快照每2 tick 自然携带（无需字段级节流） | 适配 |
| debug 命令 fort_reset/fort_owner/fort_kill_captain/fort_capture_speed | controller | 状态机方法公开（单测直接调用）；无网络命令通道（TickFire 协议无命令消息） | **跳过**（测试经 Go API 驱动；周期性 reset_to_neutral_s 字段保留） |
| fortress_persistence（平台持久化）、battle_log/battle_summary、approach_routes、siege_view、realm_catalog、HUD/地图/记分板（§6）、Gate Guardians、**Hollow 巡逻路线（M6-3A 已迁：见 SIMULATION.md 巡逻节）** | war/* | — | **跳过**（切片范围：状态机+占领+城门+驻军+通知+重生点+计数；平台/导航/UI 细节属后续矩阵项；巡逻路线在 M6-3A 落地） |

## 2. Wire 映射（协议冻结，TickFire v0.2）

| 语义 | 消息 | 字段 |
|---|---|---|
| 堡垒存在宣告 | EVENT Spawn | `Target=fortNetID`、`Name="struct:"+display_name`、`MaxHealth=gate_max`、位置=圆心 |
| 堡垒连续状态 | SNAPSHOT EntityRecord | `Health=gate`、`Flags` 位域（见 §1）、`Action=进度%`、`Yaw=capture_realm` |
| 战争通知1–7 | EVENT Despawn | `Target=fortNetID`、`Reason=code\|realm<<4`（1–7=原版 war_event，高4位=realm） |
| 城门伤害 | EVENT Hit | `Target=fortNetID`、`Attacker=攻击者`、`Amount`（已乘结构倍率） |
| 队长死亡 | EVENT Death/Kill | 走既有 NPC 死亡路径（`Target=captainNetID`） |
| 守卫/驻军/队长生灭 | EVENT Spawn/Despawn/Respawn | 既有实体事件（Side 不上 wire，客户端按 Name/阵营色自行区分） |

已知缺口（记录，不阻塞本阶段）：**玩家自身 realm 不在 wire 上**——原版来自账号数据；
切片按加入顺序服务端分配，E2E 按加入顺序推断；正式接入需协议演进或账号元数据下发。

## 3. 切片数值（与原版差异处）

- Ford Captain：`MaxHealth=500`（原版独立招式未迁；切片用 M5 大脑+普通攻击）。
- Hollow/驻军守卫：`MaxHealth=300`（原版 Hollow 数值见 data/npcs；切片为可测性下调）。
- 城门倍率表同原版；E2E 用 `-fort-gate-health`（默认9000）缩短破坏时间。
- 占领 `-fort-capture-s`（默认30）、守卫/队长重生 `-fort-guard-respawn`/`-fort-captain-respawn`
  （默认180s/300s）仅服务端 flag，等价于原版 definition 字段。
- `-fort-passive-garrison`（`FortressDefinition.PassiveDefenders`）：切片 E2E
  专用——守卫与队长既不感知也不攻击、血量100（原版无此开关；NPC 战斗已由
  M5 功能域验收）。图形 E2E 同时受几何约束：进攻方站位距 bandit 哨位
  (-14,-14) ≥16.2m（bandit 感知半径16），由编排路径保证。
