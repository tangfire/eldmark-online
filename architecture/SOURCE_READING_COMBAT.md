# 中文源码精读：Eldmark NPC 战斗迁移（M6-3C/3D）与面试问答

> 本文所有路径均来自本次工作树/原版仓库；Go 路径相对 `wt-integration/go-zone-server/`，
> 原版路径相对迁移根 `eldmark-original/`。未实现/未迁移内容在文中明确标注为“未迁/简化”。

## 一、推荐源码阅读顺序

1. **入口与一帧时序**：`internal/game/world.go` 的 `World.Step`（步骤 0–4b）→
   `adapter.go` 的 `Adapter.Step`（输入转换 + 寻路统计发布）→ `cmd/go-zone/main.go`（装配）。
2. **输入与协议**：`internal/game/input.go`（`FromProtocol`、`btn*`）→
   `$(go env GOMODCACHE)/github.com/tangfire/tickfire@v0.5.1/zone/input_queue.go`
   （`Push`/`Take`/`DefaultNeutralInput`：替代输入与 `BtnSubstitut` 位）→
   `protocol/protocol.go`（事件/记录/按钮常量）。
3. **动作机与伤害**：`internal/game/combat.go`（`CombatState.Step` → `ComputeDamageFormula`、
   `SectorHitsCapsule`、`IsBackstab/InFront`）→ 原版对照
   `eldmark-original/scripts/shared/combat/action_machine.gd`、
   `scripts/shared/combat/damage_formula.gd`、`scripts/shared/combat/hit_shapes.gd`。
4. **世界命中与防御**：`internal/game/world.go` 的 `resolveHits` → `meleeLineOfSight` →
   `applyHitAt` → `tryHitGate`（`fortress_controller.go`）→ `stepLifecycle`。
5. **NPC 脑与决策**：`internal/game/npc.go`（`think` → `trackAttack` → `thinkCombat` →
   `plannedAttack/startAttack/startBlock/trackAttack/closeIn/circle`；
   `enterCombat/alertNpcGroup/receiveAlert/alertTarget`；`maybeCallReinforcements`；
   `OnRespawn/onDeath`）→ 原版对照 `scripts/server/ai/hfsm_brain.gd`、
   `scripts/server/ai/attack_tokens.gd`、`scripts/server/ai/npc_world.gd`。
6. **增援/尸体/换防**：`internal/game/fortress_controller.go`（`stepSite` 的相位/易主/重置分支、
   `spawnGarrison`/`spawnFortCaptain`/`spawnMissingGuards`/`retireDefenders`）+
   `world.go` 的 `requestReinforcements/retireExtras/stepLifecycle/respawnBody` +
   原版 `scripts/server/ai/npc_spawner_system.gd`。
7. **击杀→贡献→奖励→任务**：`world.go`（`applyHitAt` 死亡分支 → `onNPCKill`、
   `NPCKillCredit/contributionLedger`）→ `internal/game/kill_sink.go` →
   `kill_reward.go`/`kill_members.go` → `internal/game/contribution.go` →
   `internal/reward/{reward.go,kill_intents.go}` → `nakama-server/{progression_rpc.go,quest_rpc.go}`。
8. **测试地图**：`npc_combat_test.go`（黄金向量）、`npc_combat_behavior_test.go`（§C 行为）、
   `npc_boss_test.go`（§D）、`npc_reinforcement_test.go`（§E）、`kill_chain_test.go`（§F）、
   `combat_replay_test.go`（§H）、`lifecycle_consistency_test.go`（§I）、
   `combat_perf_test.go`（§J）、`internal/e2e/npc_combat_test.go`（真实 UDP 协议）。

## 二、状态图 / 时序图

### 1) NPC 状态机（`npc.go`，对应 hfsm State）
```
                 threat seen (scan: radius/cone/LoS or awareness) / recent damage
   +--------+    +-------------------------------+    +---------+  alert_until<=tick  +----------+
   | REST   |--->| ALERT (receive_alert / scan)  |--->| COMBAT  |------------------->| COMBAT   |
   | route  |    | reactionUntil=t+rand(反应)     |    | think   |  leash exceeded    +----+-----+
   | rest   |    +---------------+---------------+    | Combat  |       |                 |
   +---+----+                    | nobody & !damaged  +----+----+       v                 |
       | restUntil<=tick         v                         |        +----+     arrive      |
       +--> PATROL <-------------+ (Rest)                  |        |RETURN|------------>| REST |
             | 到点 advanceRoute, rest 180..420, REST       |        |steer | 到家满血       +-----+
             | 3 次卡住/导航停滞: 跳过点                      |        |steer post; 超时/3stuck teleport
             +--------------------------------------------+        +----+
```
战斗内动作机（`combat.go`）：
```
NONE --PRIMARY edge--> LIGHT(windup→active→recovery) --连段窗口PRESS--> LIGHT(next) / 结束->NONE
NONE --PRIMARY edge--> LIGHT --Hold>=8ticks & rel<windup--> CHARGE --释放>=min or 真实到max--> HEAVY(w→a→r)-->NONE
NONE --BLOCK down--> BLOCK(parry window 6t on real edge, cooldown 30t) --松手/离地/不可挡--> NONE
任意(非DEAD) --ImposeStagger--> STAGGER(until) --到期--> NONE
任意(非DEAD) --ImposeStun--> STUN(until) --到期--> NONE
任意 --ImposeDeath--> DEAD (Respawn Reset -> NONE)
```

### 2) 一帧命中结算（`World.Step` 第 1/3/4 步）
```
stepNpcInputs(tick)                     // NPC Update(6t 思考) + InputForTick
 for each living entity (netID asc):
   Combat.Step(in, grounded, tick, PrevButtons) -> ActionOutput
   CharState.Simulate(in, output, Arena)         // 移动/突进/击退/碰撞
record history(tick, pos, yaw)
resolveHits(tick):
 for each attacker with ActiveAttackAt(tick) != nil:
   rewind budget -> viewTick -> attPos,attYaw
   for each target != attacker, alive, !HitTargets:
      SectorHitsCapsule(attPos,attYaw,shape,tPos) && meleeLineOfSight(attPos,tPos)
      HitTargets[tid]=true; applyHitAt(...)
   tryHitGate(...)
stepLifecycle(tick): 短重生 / 尸体300移除 + pendingSpawns 新实体
stepFortresses(tick): 堡垒相位/易主/重置/补员/城门修复
```

### 3) 增援时序
```
thinkCombat: chooseTarget -> maybeCallReinforcements
  health <= max*0.5 && !reinforced && def.ReinforcementID!="" && groupHasLivingAlly
    -> reinforced=true
    -> requestReinforcements(caller,"hollow",2,tick)
         wanted = 2 - aliveExtras(fortID)
         for i in 0..wanted-1:
           angle=TAU*i/2+0.5; pos=caller+(cos,0,sin)*3.5; yaw=angle+PI
           spawnNpcInternal("Hollow Guard", HollowGuard(), ..., seed=900001+total*7919)
           extras[fortID].append(id); receiveAlert(caller.targetID)
retireDefenders -> retireExtras(fortID)（易主/重置/占领）
```

### 4) 击杀→结算链
```
applyHitAt lethal
 -> DeathTick/RespawnTick, ImposeDeath, Npc.onDeath, DEATH+KILL events
 -> noteDefenderDeath (队长开圈)
 -> onNPCKill(killer, victim, tick)                 // 仅玩家击杀 NPC
      默认: Settler.Submit(Grant{id:kill:zone:tick:netID}) + SubmitGameplay(kill_npc)
      显式: KillRewardIntents -> NPCKillCredit(ledger, 阈值/队伍/离在线/位置)
            -> KillMembers(CharRef->UserID/CharacterID) -> BuildKillIntents(签名)
            -> Settler.Submit(每个 Grant) + SubmitGameplay(event)
Settler worker: POST /v2/rpc/settle_combat | /v2/rpc/progress_event
  (401 重认证; 5xx/网络/NOT_FOUND 退避重试; 4xx 丢弃; grant 与 event 独立)
Nakama 生产处理器: 验签 -> 幂等(grant_id/event_id) -> Storage CAS 写角色 XP/金币/任务
```

## 三、20 个精读主题与面试问答

### 1. 一帧 `World.Step` 到底做了什么？
- **文件**：`internal/game/world.go` `func (w *World) Step(tick uint32, inputs map[uint16]Input)`。
- **答案**：0) `stepNpcInputs`（NPC 思考并写合成输入）；1) 按 `w.order`（netID 升序）对每个
  存活实体 `Combat.Step` → `Char.Simulate`（同一条玩家/NPC 模拟路径）；2) 记录位置/朝向历史
  供回退；3) `resolveHits`（有效帧命中、墙体/跨层过滤、防御、伤害、事件）；4) `stepLifecycle`
  （短重生、尸体过期、延迟重生新实体）；4b) `stepFortresses`（presence/相位/城门/补员）；
  最后刷新 `Arena.GateState`。顺序决定同 tick 语义：NPC 先想、命中后于移动、死亡在命中后。
- **面试追问**：为什么 NPC 用合成 `Input` 而不是直接改位置？——与玩家共用动作机/输入队列，
  保持 60Hz 权威与确定性；`InputForTick` 只在 `tick < pressUntil` 输出按压按钮。

### 2. 输入从 UDP 到模拟：替代输入 `BtnSubstitut` 的意义？
- **文件**：`input.go` `FromProtocol`；TickFire `zone/input_queue.go` `Take`/`DefaultNeutralInput`；
  `combat.go` `Step` 中 `real := in.Buttons&btnSubstituted == 0`。
- **答案**：客户端丢包/静默时队列用“上次输入（含按钮）+ `BtnSubstitut(1<<15)`，6 tick 后清移动”
  填补。原版 `ActionMachine` 用 `real` 区分：替代 tick 保持盾牌（电平式 BLOCK），但不累计
  `primary_held`、不在 `charge_max` 释放，达到 `max+input_buffer(8)` 取消蓄力且不扣体力。
  本轮修复：`FromProtocol` 原先用 `protocol.ValidButtons(0x7FFF)` 掩码把 bit15 抹掉，导致静默
  长按被当成真实按住并放出满蓄重击（e2e `TestFullChainJoinMoveAttackLeave` 命中 306 而非 90）。
- **面试追问**：为什么按住重击由服务器推断？——客户端不发送“动作”只发按钮；动作机由按钮边沿/
  电平在服务端权威推演，避免客户端伪造动作阶段。

### 3. 动作机 `CombatState.Step` 的顺序为什么重要？
- **文件**：`combat.go` `Step`；原版 `action_machine.gd` `step`。
- **答案**：`finishExpired`（到期/连段）→ `regenStamina` → PRIMARY（边沿起轻击/连段缓冲/按住转蓄力）
  → `runCharge`（松手或真实到最大释放/静默取消）→ BLOCK（电平起挡/松手结束/真实边沿开招架窗）。
  PRIMARY 在 BLOCK 之前：举盾时按攻击会先起手从而落盾；蓄力在 PRIMARY 之后：松手同 tick 即可发射；
  回体在 CHARGE/BLOCK 期间被跳过。顺序与原版 `_run_inputs` 的优先级一致（DODGE/ABILITY 等本切片未迁）。

### 4. 轻击连段与输入缓冲是如何实现的？
- **文件**：`combat.go` `finishExpired`、`Step` 中 `PendingLink` 记录、`LightCombo`；
  测试 `TestComboLinksThreeAttacks`。
- **答案**：轻击结束 tick `finishExpired` 若 `ActionLight && PendingLink && grounded` 则立刻
  `startLight` 下一段（`ComboStep` 轮转 3 段）；按压落在 `end - comboWindow(9) - inputBuffer(8)`
  之后记为 `PendingLink`。切片简化：未实现通用的按键缓冲队列（原版 `BUFFER_*`）。

### 5. 重击蓄力：`ChargeTicks` 与伤害缩放？
- **文件**：`combat.go` `tryCharge`/`runCharge`/`launchHeavy`/`ChargeFactor`；
  原版 `ActionMachine._try_charge/_run_charge/_launch_heavy`、`DamageFormula.charge_factor`。
- **答案**：`tryCharge` 在按压起轻击后、仍处于其前摇且 `Below winds` 时转 CHARGE，**保留
  `ActionTick` 为按下 tick**（蓄力从按下算起），`ChargeStartTick` 用于该帧 SnapYaw；
  `launchHeavy` 时 `ChargeTicks = clamp(now - ActionTick, 0, ChargeMax)` 并把 `ActionTick=now`
  （从此进入 HEAVY 前摇）。倍率 `1 + (scale-1)*clamp((charge-min)/(max-min),0,1)`；玩家重击
  `sword_heavy` 满蓄 `180*1.7=306`（协议测试实测 Amount 306），早松手等到 min 以 1.0 发射
  （180）。NPC 重击 bash/slam/crush `ChargeDamageScale=1.0`，所以伤害固定 150/160/300。

### 6. 格挡、招架、破防与体力如何计算？
- **文件**：`combat.go` `ParryWindowAt`/`ComputeDamageFormula`/`drainStamina`/`ImposeStun`；
  `world.go` `applyHitAt`；原版 `action_machine._run_block/_is_parry_window`、
  `damage_formula.gd compute`。
- **答案**：BLOCK 为电平式；真实按下边沿且 `tick >= ParryReadyTick`（冷却 30 tick）开启
  `[t, t+6)` 招架窗；招架只对正面锥（`InFront`，武器 `block_angle_deg`）且非不可格挡命中，
  成功则无伤害并把攻击者 `ImposeStagger(36t)`。普通格挡：仅物理类型（0/1/2）、正面锥内；
  `mitigated = gross*BlockMitigation`，需要体力 `round(mitigated*BlockStaminaPerDamage)`；
  体力足吸收全部减免并扣体力；不足则按 `available/needed` 比例吸收、体力归零进入力竭并
  `GuardBreak` → 防御者 `ImposeStun(60t)`，HIT 带 `HIT_FLAG_BLOCKED|GUARD_BREAK`。例：Hollow
  0.9 减伤挡 90 → 吸收 81、耗 81 体、透 9；体力 40 时吸收 40、透 50、体 0 破防。剑盾 1.0 挡 90
  → 吸收 90、耗 90、伤害 0。不可格挡 crush 直接跳防御（300→applied 100 致死）。

### 7. 伤害公式的输入与切片差异（暴击/背刺）？
- **文件**：`combat.go` `ComputeDamageFormula`、`IsBackstab`、`IsPhysicalDamage`；
  原版 `damage_formula.gd`。
- **答案**：`gross = base × ChargeFactor × (critical?1.5:1)`；吸收后 `remaining>0.001` 才取整
  （最小 1），否则 0；不涉及护甲/抗性/状态（`armor_ref` 等切片未迁）。`IsBackstab` 用防御者
  朝向与攻击者水平偏移夹角 >120°（边界不算、无水平方向不算），已单测；`applyHitAt` 目前
  `critical=false` 并在 `NPC_COMBAT.md` 记录原因：M6-3C §B 要求不无意改写旧玩家轻击平衡（旧
  测试固定 90 伤害/背身目标）。`IsPhysicalDamage` 仅 0/1/2，元素(3)不格挡。

### 8. 命中判定与延迟补偿（rewind）如何做？
- **文件**：`world.go` `resolveHits/stateAt/meleeLineOfSight`、`combat.go` `SectorHitsCapsule`。
- **答案**：攻击者有效动作 `ActiveAttackAt(tick)`；回退预算 `rtt + lead + 4 + 2` 上限 24，
  `viewOffsetQ/16` 超出 `allowed+8` 拒绝并计 `hitsRejected`，否则 `rewind=clamp(viewOffset,0,allowed)`，
  `viewTick=tick-rewind` 从环形历史取双方位置/朝向（`historySize=32`）。形状判定复刻
  `HitShapes.sector_hits_capsule`：高度带 `origin.y+HeightMin..Max` 对目标胶囊
  `feet..feet+1.8`；水平距离 ≤ `Range+0.4`；≤ 胶囊半径必中；否则 `角度 ≤ 半角 + asin(0.4/d)`。
  静态遮挡用 `Geometry.SegmentBlocked(att+1.4y, tgt+0.9y, GateBlocker)`；同 tick 一次攻击
  用 `HitTargets` 去重（多有效帧/多目标各自一次）。城门无回退无防御，用结构倍率。

### 9. HIT/DEATH/KILL 事件字段与语义？
- **文件**：`world.go` `EventBody`、`applyHitAt`；TickFire `protocol.Event`；测试
  `TestHitWindowBoundariesAndMultiTarget`。
- **答案**：HIT: `Attacker, Target, Amount, DamageType, HitFlags, AttackID`。`Amount` 对
  玩家/NPC 是 applied（受剩余生命上限，过杀时显示剩余血量；木桩按公式全量并保持 1 HP）；
  `HitFlags` 常量 `HitFlagCritical=1, Blocked=2, Parried=4, GuardBreak=8, Lethal=16,...`；
  `AttackID` 是原版 CombatCatalog 目录 ID（1..10，按名排序，黄金向量锁定）。死亡同 tick 依次
  发 DEATH、KILL，并可能触发 `noteDefenderDeath`/`onNPCKill`。Events 进入 `w.pending`，
  由 `adapter.DrainEvents`/zone 排序带 Seq 发送。

### 10. NPC 感知与目标选择？
- **文件**：`npc.go` `scan/perceives/chooseTarget/alertTarget`、`world.go` `lineOfSight`。
- **答案**：感知：`d<=awareness`（听觉任意方向）或 `d<=perception && inCone && lineOfSight`
  且 `CanDamage(self.Side, player.Side)`；`scan` 取最近玩家。`chooseTarget` 在 lose 半径
  （`Def.LoseRadius` 与 `loseRadiusOverride` 取大者，被远处攻击时提升到 `dist+4`）内对
  可伤害玩家评分 `伤害账本权重 + (Perception-d)*4 + (当前目标?60:0)`；`perceives` 失败超过
  `LOST_TARGET_TICKS=180` 时 `loseTarget`（近岗 Rest/远岗 Return）。`receiveAlert` 把
  `loseRadiusOverride` 提到至少 60（被同伴远距离告知也知道敌人在哪）。

### 11. 攻击令牌（attack tokens）的设计？
- **文件**：`world.go` `tryClaimNpcToken/renewNpcToken/releaseNpcTokens`、`npc.go`
  `trackAttack/releaseToken`；原版 `attack_tokens.gd`。
- **答案**：按目标维护 `npcTokens[target] = [{npc,tick}]`，`MAX_PER_TARGET=2`、`TTL=60tick`。
  `try_claim` 已持有则续期并返回 true（修复前 Go 会重复追加导致第三人永远拿不到）；攻击
  开始需 `ready && 同层 && dist<=reach+3` 且拿令牌，真正出招要求 `dist<=reach-0.1`；无令牌
  绕圈。`trackAttack` 在思考时发现动作从攻击→非攻击即释放并将 `nextAttackTick=tick+gap`；
  换目标/失去目标/返岗/死亡/`RemoveEntity` 均释放。测试：3 守卫抢 1 目标最大并发 2、
  第三守卫等待并最终出手、死亡释放、切换目标释放旧令牌。

### 12. 计划保留（planned attack）为什么不能每次思考重掷？
- **文件**：`npc.go` `plannedAttack/startAttack/startBlock`；原版 `hfsm_brain._planned_attack`。
- **答案**：`planned` 在首次需要时决定：`special_every>0 && (attacksDone+1)%special_every==0`
  → SPECIAL；否则一次 `randf` 落入 BLOCK/HEAVY/LIGHT。之后每次思考只读，直到出招
  （`startAttack`：`attacksDone++`、`planned=-1`；`startBlock`：`planned=-1` 不计数）。
  若每 tick/每 6tick 思考重掷：接近过程会不断变卦、同一次攻击消耗多次随机数、重击/特殊
  概率被距离与思考次数扭曲。测试 `TestPlannedAttackRetainedUntilExecuted` 断言接近期间
  planned 不变；`TestBlockPlanStartsShield` 验证 BLOCK 时长与不计攻击数。

### 13. 队长 Boss 的“每第三次攻击”如何计数、何时重置？
- **文件**：`npc.go` `plannedAttack/startAttack/OnRespawn`；测试
  `TestCaptainAttackSequenceEveryThirdCrush`、`TestCaptainAttackInterruptedStillCounts...`。
- **答案**：`attacksDone` 在 `startAttack`（攻击真正开始）自增，`special_every=3` 时
  `(attacksDone+1)%3==0` 即第 3、6、9…次计划为 SPECIAL，用武器重击 `crush`（300 钝、
  不可格挡、60 tick 前摇=1s 预警）。被打断（`ImposeStagger`）时已自增仍计数，因此下一击
  仍按序列进入 crush（测试验证）；死亡时新实体/`OnRespawn` 清零计数，第二生命重新从
  sweep,sweep,crush 开始。序列实测 `[2 2 1 2 2 1 2]`。两类队长 `heavy_chance=block_chance=0`。

### 14. 增援为什么需要“同组存活同伴”？如何保证不无限召唤？
- **文件**：`npc.go` `maybeCallReinforcements/groupHasLivingAlly`、`world.go`
  `requestReinforcements/aliveExtras/retireExtras`；原版 `_maybe_call_reinforcements`。
- **答案**：原版规则：`health <= max*fraction` 且 `!reinforced`、配置非空、组内存活同伴
  `>0` 时调用一次并立刻置 `reinforced=true`；回岗 `arriveHome` 只回血不重置；`OnRespawn`
  新生命或完整重置产生的新队长才 `reinforced=false`。切片组键=驻军站点（`siteOfDefender`）
  + `Def.Family`。`wanted = count - aliveExtras(fort)` 保证同一堡垒同时存活增援不超过
  count（旧存活计入）；增援登记在 `w.extras[fortID]`，不是 `site.guards/defenders`，
  不影响固定岗补员；位置/朝向/种子/警报见 `NPC_COMBAT.md §6`。测试覆盖 251/250、跨阈值、
  多击、回血再击、致死、同 tick 召唤+死亡、上限/重新武装、299/300/301、独立补员、
  易主/周期重置。

### 15. 尸体 300 tick 与重生时钟如何分离？
- **文件**：`world.go` `stepLifecycle/respawnBody`、`pendingSpawns`；原版
  `npc_spawner_system.CORPSE_TICKS=300` 与 `_remove_corpses/_step_slot due`。
- **答案**：死亡时写 `DeathTick` 与 `RespawnTick=death+RespawnTicks`。每 tick：
  `tick>=RespawnTick` → 同体复活（适用于 `RespawnTicks<=300` 的短时钟与玩家 300）；
  否则 NPC 且 `tick-DeathTick>=300` → 移除尸体（DESPAWN，清贡献/令牌/增援登记）并若
  `RespawnTicks` 有限且 >300 则排入 `pendingSpawns(at=RespawnTick)`；到期生成新实体
  （新 netID、新 SPAWN、满血 Rest）。`MaxInt32`（堡垒守军/队长）不排期，由堡垒逻辑重建。
  边界测试 60/300/301/600 与 299/300/301 尸体 tick 均固定断言。

### 16. 击杀奖励为什么有“默认”和“组队”两个入口？幂等键是什么？
- **文件**：`kill_sink.go` `InstallKillRewardSink`、`internal/reward/kill_intents.go`、
  `progression_rpc.go`/`quest_rpc.go`（Nakama 生产处理器）。
- **答案**：原版默认单击杀者路径必须保持不变（`-party-rewards=false`）：`GrantID/EventID =
  kill:<zoneID>:<tick>:<netID>`，只付 killer、任务事件只带 killer。显式开启后按贡献账本：
  900 tick 窗口累计伤害/格挡/治疗（治疗仅对自身已达阈值者），阈值=品阶
  10%/5%/3%/1%×MaxHealth，资格还要求存活/同实例/100m 内/60s 内有行动/非排除；队伍名单
  只扩展含直接贡献者的队伍中“有效”成员；`CharRef` 映射到 `(UserID, CharacterID)` 缺失则
  整体报错不部分发放。事件 ID=`kill:<zone>#<netID>#<generation>:<tick>`（实例+生命代数+tick，
  重生/重启/另一实例都不同）；grant ID=`<eventID>:<charRef>`（全局 CharRef 避免两个账号
  共用一个 legacy CharacterID 被合并）。Nakama `settle_combat` 按 grant_id 幂等，
  `progress_event` 按 event_id+参与者去重；Settler 401 重认证、5xx/网络/NOT_FOUND 退避重试、
  4xx 丢弃；grant 与 quest 事件互相独立。

### 17. 确定性从哪来？固定种子重放如何验证？
- **文件**：`npc.go` `newNpcBrain/newNpcBrainSeeded`（种子 `netID<<32 ^ spawnTick ^ MaxHealth`；
  增援种子 `900001+total*7919`）、`world.go` 升序 `w.order`、`math/rand` 独立 RNG、
  `combat_replay_test.go`。
- **答案**：无墙钟/全局随机/并发写；每 NPC 一个 seed RNG；遍历全部按 netID 升序；命中/事件
  同 tick 顺序固定。重放测试记录每 tick 的玩家输入、全部实体状态（位置/朝向/生命/动作机/
  体力/蓄力/NPC 状态/目标/令牌/路径长度）、事件串、令牌表、增援表；仅喂回录制输入到全新
  `World` 重跑 1700 tick 逐 tick 字节级一致；第二份独立录制也一致；扰动某 tick 的 PRIMARY
  在 tick 21 精确报出 `field=entity:3(Alice)`、want/got 状态与 applied input（含 buttons）。

### 18. 生命周期不变量与令牌泄漏修复？
- **文件**：`lifecycle_consistency_test.go`、`world.go` `RemoveEntity`、`retireDefenders`。
- **答案**：四轮 owner 轮换（neutral→Vardheim→Solmarch→neutral）覆盖：新驻军、脚本战斗到半血、
  中立队长 2 增援/阵营队长 0、击杀守卫+尸体 300+补员 4/4、击杀队长+开圈+尸体、临时玩家
  领令牌后离场、玩家离开后 60 tick 静置。每周期断言：`order` 严格升序且与 `entities`/
  `history` 一致；尸体有 DeathTick 且无 path；贡献账本只指向存在 NPC；令牌表目标/持有者
  都存在且存活；extras 只引用存在 NPC；`pendingSpawns` 有界且未过期；`guards` 4/4、
  `defenders` 一致；无 NPC 目标指向缺失/死亡实体；goroutine 不增长。发现并修复
  `RemoveEntity` 未清理 `npcTokens`（离场玩家作为目标键/退场 NPC 作为持有者残留）。

### 19. 协议边界：远端动作字节、攻击 ID、血量上限与 TELEGRAPH？
- **文件**：`godot-client/scripts/client/net/go_zone_transport.gd`（`_apply_snapshot`/
  `_emit_spawn`/`_attack_id_for`/`_deliver_event_dict`）、`character_animator.gd`、
  `combat_animation_layer.gd`、`combat_feedback.gd`、`combat_vfx.gd`；
  测试 `test_go_transport_npc.gd`。
- **答案**：Go 远端记录 `Action` 已是原版动作字节（含 phase/step），客户端
  `update_remote` 直接消费；本轮补充 ① 从 SPAWN v3 `max_health` 记忆上限量化 `health_q`
  （300/500 HP 血条不再虚满）；② 按显示名发 `LOADOUT` 事件把 NPC 武器设为
  npc_hollow/npc_guard/npc_captain，匹配既有 npc_*_clips；③ HIT `attack_id`(1..10)
  按名映射到客户端 `CombatCatalog.attack_id`（轻/重/bash/crush 的飘字/VFX 分支）。
  `OwnState.Action` 维持旧 0/1（玩家本地由预测驱动）；TickFire v0.5.1 无 TELEGRAPH 事件，
  前摇预警以 CHARGE/HEAVY 动作字节体现，扩展设计见 `NPC_COMBAT.md §5`。

### 20. 性能口径：单 tick、批均值、实时负载怎么看？
- **文件**：`combat_perf_test.go`、`tick_timing.go`、`cmd/go-zone/main.go` `/metrics`、
  `internal/e2e/load_test.go` `TestZoneLoad`；证据 `J-combat-perf.log`、`J-live-zone-load.log`。
- **答案**：三口径分开：① 单 tick 样本（每 tick `monotonicNanos` 包住 `World.Step`，p50/
  p95/p99/max、零样本、>16666µs 超预算计数）；② 100 tick 批均值（抵消时钟粒度，用于
  µs/tick 均值）；③ 实时 actor（`TestZoneLoad` 真实 UDP 8 bot arena 5s：p50/p95/p99/max =
  505/774/1047/1047 µs，over_budget=0，CPU 0.3s，堆 3.6MB；注意其 zero_samples=279 属
  zone actor 计时器粒度口径）。本轮 7 场景批 p95 ≤110.6 µs/tick、单 tick max ≤432.9 µs、
  0 超预算，无可复现尖峰，因此不做无依据优化重写；`-race` 只保证正确性不用于性能数字。

## 四、可复现实验（真实命令）

```bash
cd wt-integration/go-zone-server
# 黄金数据与原版资源对照
go test -count=1 -v -run 'TestNpcCombatGoldenVectors|TestNpcCombatSliceDeviations' ./internal/game
# 战斗行为/队长/增援/生命周期
go test -count=1 -v -run 'TestNpcLightAttackThroughStep|TestNpcHeavyChargeReleaseDamageAndStamina|TestBlockDirectionMitigationAndGuardBreak|TestPlayerBlockParryAndGuardBreakAgainstNpcAttack|TestHitWindowBoundariesAndMultiTarget|TestMeleeOcclusionWallAndCrossFloor|TestCaptainAttackSequenceEveryThirdCrush|TestFordCaptainReinforcementsHalfHealthThreshold|TestCorpseAndRespawnClocksSeparate|TestLifecycleConsistencyAcrossRotationsAndResets' ./internal/game
# 真实 UDP 协议（真实 action 字节/HIT/血量/死亡）
go test -count=1 -v -run 'TestNpcCombatProtocol' ./internal/e2e
# 击杀→奖励→任务（HTTP 契约替身，非真实 Nakama）
go test -count=1 -v -run 'TestKillChain' ./internal/game
# 确定性重放 / 性能
go test -count=1 -v -run 'TestCombatTimelineReplay' ./internal/game
go test -count=1 -v -run 'TestCombatPerfScenarios' ./internal/game
```
