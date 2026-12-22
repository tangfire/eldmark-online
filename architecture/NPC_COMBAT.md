# M6-3C/3D NPC 战斗架构与迁移对照

分支：`m6/npc-combat`（基于已核实导航基线 `f868777`）。本文件描述本轮
（阶段 A–J）落地到生产 `World.Step` 的 NPC 战斗、队长 Boss、增援/尸体、
击杀奖励链与客户端显示，以及与 `eldmark-original` 的逐项对照和切片偏差。
TickFire 公共框架、两个 original 目录均未修改；仅推送 `m6/npc-combat`。

## 1. 数据对齐（阶段 B）

- 导出器：`go-zone-server/tools/export_npc_combat.go`（`//go:build ignore`）
  解析原版 `data/combat/combat_rules.tres`、`data/combat/npc/*.tres`、
  `data/combat/sword_shield/*.tres`、`data/combat/npc/shapes/*.tres`、
  `data/npcs/{hollow,realm,bandits}/*.tres` 与 `npc_definition.gd` 默认值，
  按 60 Hz `roundi(s*60)` 转 tick，生成 `internal/game/testdata/npc_combat_v1.json`
  （10 个攻击、4 把武器、5 个形状、5 个 NPC、规则子集）。
- 重生成命令：
  `go run ./tools/export_npc_combat.go --orig ../../eldmark-original --out internal/game/testdata/npc_combat_v1.json`
- Go 表：`internal/game/npc_combat.go`（`WeaponDef`、`attackNpcGuardSlash/Bash`、
  `attackNpcHollowSwipe/Slam`、`attackNpcCaptainSweep/Crush`、`attackSwordHeavy`、
  `swordShieldWeapon`、目录 ID 1..10 常量 `AttackID*`、`LightReach/HeavyReach`）；
  玩家轻击连段 `combat.go` 的 `LightCombo`。
- 黄金测试：`internal/game/npc_combat_test.go`
  - `TestNpcCombatGoldenVectors` 逐字段比较规则/形状/攻击（含目录 ID 按字母序 1..10）/
    武器轻击序列、重击、格挡角/减伤/移速/转向/体力倍率。
  - `TestNpcCombatSliceDeviations` 显式记录并断言切片保留值与原版差异。

| 定义 | 武器 | 轻击 | 重击 | 关键原版值 | 切片保留差异 |
|---|---|---|---|---|---|
| `npc_guard`（强盗剑士/阵营守卫） | 减伤 1.0，格挡角 120° | slash 85 斩 前摇27/有效6/后摇42 | bash 150 钝 42/7/54，体力150，蓄力21..36，霸体，僵直30t，击退3 | heavy 0.2，block 0.15/0.2，攻击间隔 0.5..1.2s / 0.6..1.2s | 阵营守卫生命 300（原 2500） |
| `npc_hollow`（中立 Hollow） | 减伤 0.9 | swipe 70 斩 30/7/45 | slam 160 钝 45/9/54，体力150，蓄力21..36，霸体 | heavy 0.2，block 0.12，间隔 0.7..1.4s | 生命 300（原 2500），感知/拴绳等见下 |
| `npc_captain`（两类队长） | 减伤 1.0 | sweep 110 斩 36/9/48，扇形3.2m/170° | crush 300 钝 60/12/72，不可格挡，蓄力21..30，僵直48t，击退6 | heavy 0，block 0，`special_every=3` | Ford Captain 生命 500（原 30000），感知18/警觉4/失去26/拴绳14（原 22/6/34/36）；Realm Captain 同 |

## 2. 动作状态机（阶段 C）

`internal/game/combat.go`：`CombatState` + `Step(in, grounded, tick, prevButtons)`，
按原版 `action_machine.gd` 子集实现：

1. `finishExpired`：LIGHT/HEAVY 到期结束（连段缓冲 `PendingLink` 命中则立刻起下一段），
   STAGGER/STUN 到期回 NONE。
2. `regenStamina`：延迟 `StaminaRegenTick` 后回体 3/tick；力竭 1/tick，>300 退出；
   BLOCK/CHARGE 期间不回体。
3. PRIMARY：真实边沿开始轻击（NONE 或 BLOCK 均可）；连段窗口内记录 `PendingLink`；
   持续按住累计 `PrimaryHeld`，达到 `CombatHoldToHeavyTicks=8` 且仍在轻击前摇时
   `tryCharge` 转蓄力（保留 `ActionTick` 为按下 tick，`ChargeStartTick` 用于
   蓄力首帧 SnapYaw）。
4. CHARGE：`runCharge` 在松手且 `charge>=ChargeMinTicks` 或真实输入到 `ChargeMaxTicks`
   时 `launchHeavy`（扣体力、`ChargeTicks=clamp(t-ActionTick)`、`ActionTick=t`）；
   静默客户端的替代输入（`BtnSubstitut` 位）不计按住、不在最大值直接释放，
   达到 `max+CombatInputBufferTicks` 无真实输入则取消且不扣体力。
5. BLOCK：电平式；NONE 起挡，真实边沿且冷却已过开启 `CombatParryWindowTicks=6`
   招架窗口（`BlockParryAt`）；松手/离地/武器不可格挡回 NONE；力竭不能起挡。
6. 输出 `output`：LIGHT/HEAVY 的移动缩放/突进/转向/首帧 SnapYaw、CHARGE 蓄力移动、
   BLOCK 格挡移动、STAGGER 衰减击退、STUN/DEAD 定身。

动作字节 `ActionByteAt`：`action | phase<<4 | step<<6`（LIGHT 的 step 为当前连段 0..2），
经 `EntityRecords` 写入远端记录；`BuildOwnState` 保持旧 0/1 兼容。

`input.go` 的 `FromProtocol` 保留 bit15 `BtnSubstitut`（原版掩码 `ValidButtons=0x7FFF`
会把它丢掉），修复了“静默客户端被当成持续按住→满蓄重击”的链路（e2e chain 306→90）。

## 3. 命中、防御与伤害（阶段 C）

`internal/game/world.go`：

- `resolveHits(tick)`：对每个存活攻击者取 `ActiveAttackAt(tick)`（LIGHT/HEAVY），
  沿用原版回退预算（`RTTTicks + lead + 4 + 2`，上限 24，超出 slack 8 拒绝并计
  `hitsRejected`），在 `viewTick` 采样位置/朝向：
  `SectorHitsCapsule`（高度窗/内径/扇形+胶囊半径角容差）→ `meleeLineOfSight`
  （脚+1.4m 到脚+0.9m 的射线，静态几何与关闭的城门遮挡；`SegmentBlocked`）→
  记入 `HitTargets`（同一次攻击同一目标只结算一次）→ `applyHitAt`。
  之后 `tryHitGate` 用同一动作窗与蓄力公式结算城门（结构倍率）。
- `applyHitAt` 优先级（对应 `combat_resolver._defense` + `combat_director._apply_impact`）：
  1. RETURN 归途免疫（切片 `protected_until` 等价）；
  2. `CanDamage` 阵营；
  3. 不可格挡（crush）跳过防御；
  4. 招架：格挡中且 `ParryWindowAt(tick)`、攻击者在正面锥（`InFront`，武器
     `BlockAngleDeg`）→ 无伤害、HIT `HitFlagParried`、攻击者 `ImposeStagger(36t)`；
  5. 格挡：BLOCK 中、正面锥内、物理伤害（`IsPhysicalDamage` 0/1/2）→
     `ComputeDamageFormula` 减伤 `BlockMitigation`、消耗 `round(减免量×BlockStaminaPerDamage)`
     体力；不足则按比例吸收并 `GuardBreak`（HIT `HitFlagGuardBreak` + 防御者
     `ImposeStun(60t)`）；
  6. 伤害：`gross = base × ChargeFactor × crit`（切片 `critical=false`，`IsBackstab`
     与 `CombatCritMultiplier=1.5` 已实现并有单测，但为避免改写旧玩家平衡未启用）；
     `applied = min(damage, 当前生命)`，HIT `Amount` 对玩家/NPC 为 applied、对不死
     木桩为公式全量；生命按切片旧行为可负；`lethal` 打 `HitFlagLethal`；
  7. 控制：非格挡且非致死、`StaggerTicks>0` 且目标不在自身攻击有效帧霸体
     （`HyperArmorAt`）→ `ImposeStagger` + 径向击退；
  8. 死亡：`ImposeDeath`（DEAD 动作字节 0x38）、`DeathTick`、`RespawnTick`、
     清理大脑路径/计划/令牌、发 DEATH/KILL、`noteDefenderDeath`、`onNPCKill` 结算钩子。
- 常量：`CombatStaminaMax=1000`、`CombatParryWindowTicks=6`、`CombatGuardBreakStunTicks=60`、
  `HitFlag*`（critical1/blocked2/parried4/guard_break8/lethal16/interrupted32/downed64）。

## 4. NPC 决策、令牌与群体警报（阶段 C）

`internal/game/npc.go`（对应 `hfsm_brain.gd`）：

- `think()` 开头 `trackAttack`：攻击动作结束时释放令牌并在下一个 6 tick 思考
  设置 `nextAttackTick = tick + gapTicks`（`attack_gap_s`）。
- `thinkCombat`：`chooseTarget`（伤害账本+距离+粘性 60）→ 感知容忍 180 tick →
  目标切换释放旧令牌 → 拴绳检查 → `maybeCallReinforcements` → 攻击动作/按压窗口
  内只瞄准并续令牌 → 僵直/眩晕/闪避原地 → `ready` 时先 `plannedAttack()`：
  BLOCK 立即 `startBlock`（block_s 时长+间隔，不计数）；否则按 planned 取
  轻/重击距离（武器 `LightReach/HeavyReach`），在 `reach+3` 内 `tryClaimNpcToken`
  （已持有即续期，`MAX_PER_TARGET=2`，TTL 60），在 `reach-0.1` 内 `startAttack`
  （轻击按压 2 tick；重击按压 `charge_min+1` tick，由共享状态机转蓄力并释放），
  否则 `closeIn`（距 `reach-0.5` 停）或无令牌 `circle`（环距 `CircleDistance`，
  内/外死区 0.4/0.5，横移符号每 120..300 tick 随机翻转）。
- 跨层目标（|ΔY|>0.62m）走导航 `steer` 追击（坡道/走道）；同层才进入挥击/绕圈。
- `plannedAttack`：`special_every>0 && (attacksDone+1)%special_every==0` → SPECIAL；
  否则 `randf`：`<block_chance` BLOCK、`<block+heavy` HEAVY、否则 LIGHT；决定后
  保存在 `planned` 直到 `startAttack/startBlock` 清除，不在每次思考重掷。
- `receiveAlert`：仅 REST/PATROL 响应；校验目标为可伤害玩家；进入 ALERT、
  掷反应延迟、`loseRadiusOverride >= SHOUT_RADIUS(60)`；`alertNpcGroup` 以
  `Def.Family` 为组键（hollow/bandit/realm），Boss `Shouts` 且有存活同伴时以
  `max(alert_radius,60)` 喊话，再按 `alert_radius` 常规警报（无目标脚本测试
  保留旧的“无目标唤醒”路径）。
- 令牌清理：`RemoveEntity` 释放被移除者持有的令牌并删除以它为目标的令牌表项
  （阶段 I 修复）；死亡/返岗/换目标/丢失目标均释放。

## 5. 队长 Boss 与特殊攻击（阶段 D）

- 两类队长 `HeavyChance=0`、`BlockChance=0`、`SpecialEvery=3`；`attacksDone` 在
  `startAttack` 时自增（不是计划时/完成时），被打断也计数；`OnRespawn` 清零
  （新生命重新从 sweep,sweep,crush 开始）。
- 序列测试 `TestCaptainAttackSequenceEveryThirdCrush`：7 次连续出招
  `[2 2 1 2 2 1 2]`（2=sweep 110 斩，1=crush 300 钝），crush 前摇 60 tick 观测 120 tick。
- `TestCaptainSweepAndCrushMultiTarget`：单次挥击对扇形内每个目标恰好结算一次
  （sweep 170°/crush 120°），背后/超距不中；`TestCaptainFiltersWallAndCrossFloor`
  验证墙与跨层过滤；`TestCaptainAttackInterruptedStillCountsAndLeavesArea` 验证
  打断仍计数、目标离开/死亡不结算。
- 协议前摇：TickFire v0.5.1 事件仅 Hit/Death/Kill/Respawn/Spawn/Despawn，没有
  TELEGRAPH 事件。本轮**不改 TickFire**，用既有 `EntityRecord.Action` 字节的
  CHARGE(0x03) 与 HEAVY 前摇(0x02) 作为前摇预警/动作表现；真实协议测试
  `TestNpcCombatProtocolCaptainSpecial` 记录到 CHARGE 采样→HEAVY 前摇 30 帧→
  命中 tick（≈前摇 60）与血量 100→0。若要原版地面预警圈，扩展设计：新增可选
  EventKind `TELEGRAPH`（`attack_id u16, shape u8, pos xyz, yaw u16, windup_end u32`），
  由 `World` 在 NPC 进入 HEAVY/CHARGE 时发一次，客户端仅增量识别；不改现有字段。

## 6. 增援、尸体与换防（阶段 E）

- `maybeCallReinforcements`：`health <= max × fraction(0.5)` 且未 `reinforced`、
  配置非空、`groupHasLivingAlly`（同驻军站点+同 Family 有存活同伴）→ 置位并
  `requestReinforcements`（一次生命只一次；`arriveHome` 回血不重新授权）。
- `requestReinforcements`（`npc_spawner_system._spawn_reinforcements` 等价）：
  只支持 `"hollow"`→`HollowGuard()`；`wanted = count - aliveExtras(fort)`；
  第 i 个角度 `TAU*i/count + 0.5`，位置 `caller + (cos,0,sin)*3.5`，朝向 `angle+PI`，
  阵营=调用者，种子 `900001 + reinforcementTotal*7919`，名 `"Hollow Guard"`，
  登记到 `w.extras[fortID]`（与固定岗 `site.guards/defenders` 完全独立），
  立即 `receiveAlert(caller.targetID)`。
- 清理：`retireDefenders`（易主/重置/占领）→ `retireExtras(site.ID)`；周期/完整
  中立重置（`WarFortReset`）走 `retireDefenders + spawnGarrison(full)`，新队长
  `reinforced=false`（等价原版 `rearm_reinforcements`，另提供
  `NpcBrain.rearmReinforcements()`）。
- 尸体：`NpcCorpseTicks=300`。`stepLifecycle`：死亡后 `RespawnTick<=death+300`
  的短重生（如 30/60/300）同体复活并保留旧 RESPAWN 语义；`RespawnTicks>300`
  或 `MaxInt32` 的 NPC 在 `death+300` 发 `DESPAWN(DespawnLeave)` 移除并清账本/令牌/
  增援登记/记录；有限且 >300 的时钟在到期 tick 由 `pendingSpawns` 生成**新实体**
  （新 netID、新 SPAWN）；`MaxInt32`（堡垒守军/队长）由堡垒逻辑重建。
- 边界测试：阈值 251/250、单击跨过、思考前多击、回血再击、致死、同 tick 召唤+死亡；
  299/300/301 尸体；60/300/301/600 重生时钟；固定岗独立；易主/周期重置/重新授权。

## 7. 击杀 → 贡献 → 奖励 → 任务（阶段 F）

- 生产接线抽取为 `World.InstallKillRewardSink(settler, zoneID, partyRewards, rosters, log)`
  （`internal/game/kill_sink.go`，`cmd/go-zone/main.go` 调用，默认 `-party-rewards=false`）：
  - 默认路径（单击杀者，原样）：`GrantID/EventID = kill:<zoneID>:<tick>:<netID>`，
    XP/金币来自 `reward.ForVictim(victim.Name)`；`progress_event` 只带击杀者。
  - 显式开启路径：`KillRewardIntents` → `NPCKillCredit`（贡献账本 900 tick 窗口、
    阈值按 `NpcRank` 10%/5%/3%/1%、100m/60s/同实例校验、队伍扩展需含直接贡献者、
    离线/越界/无行动成员不资格）→ `KillMembers`（CharRef→UserID/CharacterID，
    缺失整体中止不部分支付）→ `reward.BuildKillIntents`（`event_id=kill:<life>:<tick>`，
    `grant_id=event_id:<charRef>`，签名 grant + kill_npc 事件）。
  - `reward.Settler` 后台队列+HTTP：401 重新认证、5xx/网络/NOT_FOUND 退避重试、
    4xx 定义性丢弃；grant 与事件相互独立。
- 分层验证（证据见 SUMMARY）：
  - 生产 Zone 侧（真实 `World.Step` 战斗入口 + 生产 sink + 真实 Settler）对
    **HTTP 契约替身**（`kill_chain_test.go` 的 `fakeNakama`：验签、幂等 grant/event、
    按 (user,character) 计 XP/金币/任务计数、故障注入）——**不是真实 Nakama 落库**；
  - 生产 Nakama 处理器 + 内存 fakeStore（`nakama-server` 既有测试：settle 幂等/
    OCC 冲突重试/并发、golden 签名、双账号同 legacy CharacterID 分开结算、任务
    生命周期/领奖原子性）在本轮重跑通过；
  - 真实 Nakama 持久化需 Docker，本轮 **BLOCKED**（见 G）。

## 8. 协议与 Godot 客户端兼容矩阵

| 能力 | 服务端状态 | 客户端可见性（现有 Godot 资源/兼容协议） |
|---|---|---|
| 远端 NPC 动作（LIGHT/HEAVY/CHARGE/BLOCK/STAGGER/STUN/DEAD） | `EntityRecords.Action = ActionByteAt(tick)` | GoZoneTransport 原样透传；`combat_animation_layer.update_remote` 按 action/phase/step 播放；本分支补充：SPAWN 名字→`LOADOUT`（`npc_guard/npc_hollow/npc_captain`），使用既有 `npc_*_clips.tres` |
| 命中事件攻击 ID | HIT `AttackID` = Go 目录 1..10 | 本分支 `_attack_id_for` 按名映射到客户端 `CombatCatalog.attack_id`，飘字/VFX/受击反馈能区分轻/重/bash/crush；未知 ID 回退旧逻辑 |
| 命中标志 | blocked/parried/guard_break/lethal | `combat_feedback.gd`/`combat_vfx.gd` 已消费对应 `HIT_FLAG_*` |
| 血条 | 记录含原始 Health（uint16） | 本分支 GoZoneTransport 从 SPAWN v3 `max_health` 记忆上限再量化 `health_q`（300/500 HP NPC 不再虚满）；`OwnState` 自身血量原样 |
| 死亡/尸体/重生 | DEATH/KILL、300 tick DESPAWN、SPAWN/RESPAWN | 事件转 `NetMessages` 既有管线；尸体 DESPAWN 走 `DISCONNECTED` 原因移除视图 |
| 招架/格挡自身动作 | 玩家本地预测+服务端权威 | `OwnState.Action` 维持旧 0/1（不含 BLOCK/HEAVY 阶段），本地动画由客户端预测驱动；远端可完整看到 |
| TELEGRAPH 地面预警圈 | 未实现（协议无事件） | 仅动作字节 CHARGE/HEAVY 前摇动画；地面预警需扩展协议（见 §5 设计），未改 TickFire |
| 组队奖励默认 | `-party-rewards=false` | 默认仍单击杀者；实验路径需显式开启 |

## 9. 切片简化与已知边界

- 未迁：闪避动作（常量占位）、技能/状态/护甲/抗性/倒地/处决、背刺暴击实际启用
  （公式与函数已备）、输入缓冲完整模型（仅连段 PendingLink）、`can_sprint`。
- 格挡方向按目标当前朝向/位置判定（未对防御者做 view_tick 历史回溯采样）；
  格挡/招架对每个攻击者每 tick 用当前状态。
- 治疗/护盾/无敌（除 RETURN 免疫）未模拟；`DamageType` 只区分物理 0/1/2 与非物理。
- 尸体过期 DESPAWN 使用 TickFire 现有 `DespawnLeave(0)`（框架只有 Leave/Kick）。
- 完整中立重置由切片 `retireDefenders + spawnGarrison(full)` 重建队长（原版保留
  存活队长并 `rearm_reinforcements`，语义等价：新队长 `reinforced=false`）。
- 原版 `attack_gap_s`/`reaction_s` 的浮点连续随机在本切片用整数 tick 区间
  `randRange`；`npc_damage_scale`（等级/品阶输出缩放）未启用（切片无等级来源）。
- 玩家/NPC 生命可因过杀为负（沿用 M5 旧行为）；事件/账本/贡献使用 applied 上限。
