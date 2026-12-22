# M6-4 源码精读：玩家战斗、成长与世界持久化（中文）

> 分支 `m6/player-combat`，基线 `a1d08cb`，最终提交见 `test-results/m6-4-night/20261222-185948/SUMMARY.md` 首屏。以下调用链、字段名和测试名均来自本仓库实际代码；原版对照在只读 `eldmark-original`。

## 1. 文件地图与职责

- 规则与动作机：`go-zone-server/internal/game/combat.go`（`CombatState.Step`、`ActionByteAt`、`PhaseAt`、`ComputeDamageFull`、`applyHitCore` 前身 `applyHitAt`）
- 玩家战斗数据：`internal/game/player_combat.go`、`player_combat_data.go`、`npc_combat.go`（由真实 Godot `CombatCatalog` 导出 `player_combat_v2.json` 等黄金数据）
- 世界管线：`internal/game/world.go`（`World.Step` 步骤 0~4b、`resolveHits`、`applyHitCore`、`respawnBody`、`RemoveEntity`）
- 投射物：`internal/game/projectile.go`（`fireProjectiles`、`stepProjectiles`、`flyProjectile`、`projectileGateHit`、`LiveProjectiles`）、`projectile_geometry.go`（`SegmentCapsuleFraction`、`SegmentWorldFraction`、`projectileFloorFraction`）
- 状态与技能：`internal/game/status_effects.go`（`ApplyStatus`、`StepStatuses`、`ClearStatuses`、`forgetStatusAuthor`、`statusDamageScale`/`statusDamageTakenScale`/`stealLife`）、`ability_exec.go`（`processAbilityCommits`、`ConfirmConsume`）
- 权威快照与消耗：`internal/game/combat_snapshot.go`（`World.ApplyCombatSnapshot`）、`internal/combatsnap/contract.go`（`Fetcher`）、`consume.go`（`Consumer`）
- Nakama：`nakama-server/progression.go`（`LevelForXP`、`Equip`、`CharacterState.Revision`）、`progression_store.go`（`mutateCharacter` OCC）、`combat_snapshot.go`（`ComputeCombatSnapshot`、`rpcCombatSnapshot`）、`inventory.go`/`inventory_rpc.go`、`merchant_rpc.go`
- 堡垒持久化：`internal/game/fortress_persistence.go`（`FortressRecord`、`FortressFromRecord`、`FortressPersistence`、`FortressStore`、`restoreFortressState`）
- 测试：`internal/game/*_test.go`（黄金/规则/状态/持久化/重放/性能）、`internal/e2e/*_test.go`（真实 UDP 与真实 `cmd/go-zone` 进程）、`nakama-server/*_test.go`（生产处理器 + 内存 OCC 存储）

## 2. 玩家输入 → 动作 → 伤害 → 奖励的真实调用链

1. **网络入口**：TickFire `zone.Actor` 收到 `MsgInputBatch`，按 tick 去重/延迟队列后调用 `zone.Game.Step` → `game.Adapter.Step(tick, inputs, rewind)`（`adapter.go`）。
2. **适配器**：`Adapter.Step` 先应用后台队列中的权威快照与消耗确认（`applyPendingCombatSnapshots` / `applyPendingConsumeResults`），再把 wire `protocol.Input` 经 `FromProtocol` 转成 `game.Input`，刷新 rewind 参数，然后调用 `world.Step(tick, converted)`。
3. **World.Step（`world.go`）固定顺序**：
   - 0 `stepNpcInputs`：NPC brain 思考并合成输入（玩家/ NPC 共用动作机）。
   - 1 逐实体（升序 netID）：`e.Combat.Step(in, grounded, tick, prevButtons)` 推进动作机；记录 `ActionOutput`（含移动缩放/位移/转向/体力/技能槽冷却）；`e.Char.Simulate(in, action, w.Arena)` 走真实碰撞移动；消耗品提交时若配置了 `onConsumeSink`，在此捕获提交前体力/力竭/充能/冷却并在 `Step` 后回滚本地立即恢复，等待确认。
   - 2 记录历史位置/偏航供 rewind 与投射物命中回溯。
   - 2b `processAbilityCommits(tick)`（技能自身状态/治疗、消耗品确认事件）与 `fireProjectiles(tick, inputs)`（提交 tick 发射箭矢/技能弹道）。
   - 3 `resolveHits(tick)`：近战攻击与近战技能（`ActiveAbilityHitAt`）做 sector + 视线 + 回溯命中，调用 `applyHitCore`。
   - 3b `stepProjectiles(tick)`：每支箭连续线段飞行、碰撞与首个命中结算。
   - 3c `StepStatuses(tick)`：状态精确脉冲（DOT/HOT）→ 过期。
   - 4 `stepLifecycle(tick)`：死亡/尸体/重生/假人回血。
   - 4b `stepFortresses(tick)`：堡垒存在性/推进/增援/城门；随后 `fortressPersistence.Step(tick)` 持久化。
4. **命中结算 `applyHitCore`**（`world.go`，由 `applyHitAt` 包装供近战/测试调用）：
   - 闪避无敌 `target.Combat.InvulnerableAt(tick)`、NPC 回岗免疫、阵营 `CanDamage`；
   - 防御：箭矢 `noParry`；`ActionBlock` 正面物理格挡或 `IsBlockingChannel` 的 180° 宽格挡（`wallBlock` 时减免 1.0、体力系数 0.6）；招架只在真实格挡边沿窗口；
   - 暴击：近战 `IsBackstab(attackerPos,targetPos,targetYaw,120°)`；投射物强制 `critical=false`；
   - 伤害：`ComputeDamageFull(DamageInput{...})`，带护甲类别/参考值、抗性、伤害倍率（`opts.damageScale` 或攻击者 Stats × 状态倍率 × 目标受伤倍率）、格挡减免/体力/破防、状态减益惩罚；
   - 结果：扣血/假人保底 1 HP、`hitsResolved`、暴击/格挡/破防/致命/打断 flags、体力扣除/破防眩晕、控制（stagger/stun、UNSTOPPABLE 免疫）、`ImposeInterrupt`（读条阶段打断并 6 tick rearm）、状态命中（impact 且未死）、吸血；
   - 事件：`EventHit`、致死时 `EventDeath`/`EventKill`，并调用 `w.onNPCKill(attacker,target,tick)`；目标死亡清状态与移动槽。
5. **奖励链**：`World.InstallKillRewardSink`（`kill_sink.go`）在 main 中唯一接线：默认 `partyRewards=false` 走原单击杀者 `reward.Settler.Submit(Grant)` + `SubmitGameplay(Event)`；显式 `-party-rewards` 走 `World.KillRewardIntents` → `NPCKillCredit` 贡献/队伍资格 → `KillMembers` 身份映射 → `reward.BuildKillIntents`（每受益人签名 Grant + 共享 `kill_npc` 事件）。`Settler` 后台 worker 用服务会话把签名 payload POST 到 Nakama `settle_combat` / `progress_event`；Nakama `rpcSettleCombat` 校验 HMAC、`mutateCharacter` OCC 内按 `grant_id` 去重、`AddXP`/`AddGold` 并重算等级；`rpcProgressEvent` 按事件 id 去重推进任务。tick 线程不做 HTTP 等待。

## 3. 动作状态图（文字/箭头）

```
                 edge PRIMARY                    hold>=8 & charge
   [NONE] ───────────────────────► [LIGHT] ─────────────────────► [CHARGE]
     ▲  ▲                          │  │ combo link / buffer           │ release>=min or max
     │  │ BLOCK edge               │  └──────────────► [LIGHT(next)] │
     │  ▼                          ▼                                 ▼
   [BLOCK] ◄── PRIMARY/ability ─ [HEAVY] (windup/active/recovery) ──► [NONE]
     │  ▲
     │  └─ release / ungrounded / not CanBlock
     ▼
   [DODGE] (27 ticks, i-frames [3,18), forced velocity 4.5m; cancel_to_attack=18)
     │
     └─► NONE / LIGHT / ABILITY / SWAP

   [ABILITY] (cast → active → recovery/channel; commit tick = CastTicks)
     ├─ non-channel: slot cooldown at commit; self status/heal; projectile or melee active hit
     ├─ channel (shield_wall): hold/active 360; release/stun cuts → closeChannel sets cooldown
     └─ interruptible cast hit during [0,cast) → ImposeInterrupt → NONE + 6 tick rearm

   [SWAP] 24 ticks: swaps Weapon/AltWeapon and halves ability cooldown slots (3..5)
   [STAGGER] / [STUN] until CCUntilTick; UNSTOPPABLE ignores stagger/knockback
   [DEAD] until respawnBody → Reset()
```

缓冲：单槽 `Buffered`（kind 1..9 + 4-bit 剩余 tick，8 tick 过期）；边沿优先级 `DODGE > ABILITY1..3 > CONSUMABLE > PRIMARY > SWAP > BLOCK`；`BufferLink` 保存原始 kind=3 以区分连段链接。动作字节 `action | phase<<4 | step<<6` 与 Godot `ActionMachine` 760 tick 轨迹一致（`TestPlayerCombatTraceParity`）。

## 4. 投射物与结算时序

```
tick s (commit):
  CombatState.Action/Attack or Ability 处于 ActiveFrom/CastTicks
    → fireProjectiles: AimLookFor/canonical 相机射线 + 收敛/胶囊/世界截断
    → 枪口 muzzle=feet+1.4 → dir → 扇形偏移 → 量化 origin(1cm)/velocity(1cm/s)
    → makeProjectileRoom(per-shooter 8, per-zone 64) → allocateProjectileID(60000..63999, 600 tick 隔离)
    → append Projectile{Attack, Def, ChargeTicks, DamageScale, Owner* copy}
    → EventSpawn(Target=id, Name="arrow", X/Y/Z=origin, Yaw=dir, Realm=side)
tick k >= s:
  flown=k-s; from=Reached(flown) or PositionAt(flown); to=PositionAt(flown+1)
  touches: world(geometry+closed gate+floor, kind0) / hostile shield wall OBB head-on(kind1) / hostile capsule(kind2)
  sort by (fraction, kind, netID)
  first touch:
    world → gate hit? (structure multiplier, War notices) ; despawn reason 4
    wall  → applyHitCore(wallBlock=true, mitigation 1.0, stamina 0.6) on holder; despawn reason 4
    body  → invulnerable? ignored++ continue ; else applyHitCore(projectile=true, noParry, critical=false)
            (block/stun/stagger/status OnHitStatusID/stealLife/death/reward) ; despawn reason 4
  no touch: flown+1>=120 or y<-100 → despawn reason 5
  RemoveEntity(owner) / eviction → despawn reason 5
tick same/next: applyHitCore → EventHit → onNPCKill → Settler queue → HTTP Nakama settle/progress (idempotent)
```

连续线段保证高速箭（蓄力 70 m/s，每 tick 1.17 m）不会穿过 4 cm 薄墙；`Ignored` 避免闪避无敌目标重复测试；一个投射物在首个 impact 被移除，因此不会对同一目标重复结算。`projectileGateHit` 仅对非城门拥有者且未破门时按 `StructureDamageMultiplier` 结算。

## 5. 装备与版本一致性

- **权威在 Nakama**：`CharacterState`（单对象 `progress:<cid>`）包含 XP/Gold/Items/Quests/`Revision`；`mutateCharacter` 每个 OCC 提交 `st.Revision++`。`Equip(uid)` 校验定义/等级/槽位占用（武器填主槽 `SlotWeapon` 再副槽 `SlotWeaponAlt`；护甲独占对应槽）；`inventory_op` 做 move/split/merge/destroy/穿脱与 `request_id` 幂等；`merchant_*` 做服务器价格、绑定/已装备/容量/金币校验、OCC 重试、审计与回购。
- **快照生成**：`ComputeCombatSnapshot(st)` 用 `LevelForXP(st.XP)`、已装备武器目录 ID（`sword_shield=6, bow=1`）、护甲（参考基础 393/347 + 装备件）、消耗品计数（上限 15）、`Revision`/`UpdatedAt`。`rpcCombatSnapshot` 用 `ZONE_TICKET_KEY` HMAC 校验请求并只读（`peekCharacter`），不写库、不推进版本。
- **Zone 应用**：`combatsnap.Fetcher` 在独立 worker 线程执行设备会话 + 签名请求；结果通过 `Adapter.QueueCombatSnapshot` 入无锁队列；`Adapter.Step` 开头在 actor 单线程里 `World.ApplyCombatSnapshot`。匹配键是 `(NetID, UserID, CharacterID, CharRef)` 而非名字；`Version` 小于当前或相等且非 0 一律拒绝，保证旧响应不能覆盖新装备/升级。应用后更新 `Stats`、`SetDualWeapon` 与消耗品充能。60Hz 循环内无网络/锁等待。
- **消耗品确认**：提交喝药时 `CombatState` 预留充能/冷却；`processAbilityCommits` 创建 `consume:<InstanceID>:<charKey>:<tick>:<slot>` 事件，`Consumer` 签名 POST `zone_consume_item`；Nakama `RemoveItems` 扣 1 并按 `ConsumedEvents` 幂等。`ConfirmConsume(accepted=true)` 才应用 `potion_regen` 或体力恢复；确定拒绝（4xx）回滚充能与冷却且不产生效果；瞬时错误重试；已确认事件重复不重复生效。
- **测试证据**：`TestCombatSnapshotFromSaveEquipmentAndVersion`、`TestApplyCombatSnapshotStatsVersionAndIdentity`、`TestCombatSnapshotProtocolJoinRefreshAndIsolation`、`TestZoneConsumeItemIdempotencyConcurrencyAndRollback`、`TestConsumableConfirmationHealEffectAndRollback`、`TestConsumeConfirmationProtocolAcceptedAndRollbackRetry`。

## 6. 重启恢复（FortressPersistence）

- 记录 schema 1 字段：`owner/phase/phase_ends_at_unix/captain_alive/captain_respawn_at_unix/gate_health/capture_realm/capture_progress/last_reset_at_unix`（`phase` 为 garrisoned/vulnerable/capturing/consolidating）。
- 时间换算：`FortressUnixOf(t,tick,now)=clamp(now+ceil((t-tick)/60))`；`FortressTickUntil(at,tick,now)=tick+max(0,at-now)*60`；`FortressTickSince` 用于过去时刻。`FortressFromRecord` 严格校验对象/schema/枚举/范围/类型/语义（整合必须 owner、占领必须非 owner 的 capturer），非法记录丢弃并回到初始中立状态。
- 加载恢复：`FortressPersistence.Load` 读存储（缺记录→初始状态并标 pending；非法→丢弃+pending；有效→`restoreFortressState`）。恢复先 `retireDefenders` 清除旧守卫/队长/增援（旧 net_id、令牌、贡献与箭矢全部失效），再按 owner/phase 重建守卫；GARRISONED 立即生成队长，VULNERABLE/CAPTURING/CONSOLIDATING 不生成队长，分别保留 `CaptainRespawnTick` 或整合绝对截止（`PhaseTick=ends-consolidationTicks`）→ 状态机在原始 tick 精确转换，重启不重赠周期。受损城门 `GateLastDamageTick=loadTick`，维修从启动计。
- 保存：`Step(tick)` 在堡垒步骤后：首启/major（owner/phase/周期）变化立即写；minor（门血/进度/队长截止/重置）每 3600 tick（60s）写；`Flush` 关闭前补写。`FortressStore.PutFortress(expectedVersion)` 版本不匹配返回冲突，陈旧写入者不能覆盖新记录；`MemoryFortressStore` 与原子重命名 `FileFortressStore` 均实现；读写失败计数并保留 pending，存储恢复后重试。
- 证据：`TestFortressUnixTickConversions`、`TestFortressRecordRoundTripAllPhasesAndInvalid`、`TestFortressRestoreRebuildsGuardsNoOldIdsAndCaptainDeadlines`、`TestFortressPersistenceFirstBootCadenceFlushAndFaults`、`TestFortressPersistenceRestartDoesNotRegiftCycle`、`TestFortressConcurrentAndStaleWriterAndFileStore`。

## 7. 面试问答（三组，均以本仓库代码/实测为据）

### 第一组：跨语言动作机与预测一致性

**Q1：为什么能说 Go 服务端和 Godot 客户端的动作机一致？**
A：不是“文档上抄一遍”，而是从真实 Godot `CombatCatalog`/`ActionMachine` 导出黄金数据：`player_combat_v2.json`（目录/字段）、`player_combat_trace_v1.json`（760 tick 逐 tick 状态与输出）、`damage_formula_vectors.json`（31 条公式向量）。Go 测试 `TestPlayerCombatGoldenCatalog`、`TestPlayerCombatTraceParity`、`TestDamageFormulaGoldenVectors` 逐字段比对；任何常数/优先级/取整偏差都会红。

**Q2：输入缓冲怎么避免“多放一次技能/多扣体力”？**
A：单槽 `Buffered` 含 kind+剩余 tick，新边沿覆盖旧缓冲；`BufferLink` 保留原始 kind 3 以便连段链接与普通 PRIMARY 区分；8 tick 过期丢弃。`runBuffer` 每 tick 先于新边沿执行，尝试失败则保留重试直到过期；蓄力释放/取消/死亡/复活/换区清理走 `toNone`/`Reset`。黄金轨迹包含按住/松开/替代输入/连段边界，验证不会重复释放。

**Q3：OwnState 和远端动作字节能表达全部战斗状态吗？**
A：不能。冻结 TickFire 的 OwnState 没有移动效果槽、Buff 列表、技能冷却和缓冲细节；远端动作字节能表达 action/phase/combo/ability slot，HIT 事件能带 attack id。因此慢/定身等移动变化由服务端权威模拟并在位置快照体现；状态/冷却只在服务端生效，客户端显示缺失被明确记录为协议边界（未改 TickFire，不占保留位）。

### 第二组：权威投射物、连续碰撞与状态

**Q1：高速箭如何不穿薄墙/不重复结算？**
A：`ProjectileSystem` 不做离散点检测，而是每 tick 对 `[PositionAt(n), PositionAt(n+1)]` 整段做连续测试：几何盒/墙三角/圆柱/关闭门、地板交点、盾墙 OBB、敌对胶囊（0.4+半径），按 fraction+kind 排序取最近；首个 impact 立刻结束投射物并下发 DESPAWN reason4，所以不可能对同一目标二次结算。测试用 4cm 薄墙分别验证普通 45m/s 与满蓄力 70m/s（`TestProjectileThinWallAndHighSpeedOcclusion`）。

**Q2：箭矢命中时服务器怎么计算伤害与状态？**
A：发射时把作者 `DamageScale`、`ChargeTicks`、`Attack`（含技能合成 hit）和身份复制进投射物，命中不再读发射者当前状态（发射者死亡后箭仍可命中，离场则按原版撤回箭矢）。`applyHitCore` 走同一伤害公式（箭不暴击、无招架、正面物理格挡/盾墙减免、体力/破防），impact 且未死时应用 `OnHitStatusID`（如 bow_slowing_shot 的 slowed 180 tick），DOT/HOT 在 `StepStatuses` 按 `anchor+k*pulse` 精确触发，移速状态写入 movement slot 改变真实 `CharState.Simulate`。

**Q3：投射物/状态的边界和资源上限怎么保证？**
A：每发射者 8、每区 64，超限驱逐最旧并 DESPAWN 5；ID 60000..63999 与实体 ID 隔离并 600 tick 隔离期；`RemoveEntity` 撤回发射者箭矢并 `forgetStatusAuthor`；状态每实体最多 8，死亡/复活/离场清空。`TestProjectileShooterDeathLeaveAndCaps`、`TestStatusPulsesBleedHealDeathCleanupAndForgetAuthor`、`TestLongLifecycleBowStatusProjectileBounds` 验证峰值/回落/无 goroutine 泄漏。

### 第三组：权威快照、消耗品确认与重启恢复

**Q1：为什么不在 60Hz tick 里同步查 Nakama 装备？**
A：tick 循环要求确定性且不能被网络阻塞。Nakama 生成带 `Revision` 的签名快照，Zone 后台 `Fetcher` 在独立 worker 做 HTTP（加入立即 + 周期刷新），结果通过线程安全队列交给 `Adapter.Step` 开头的单线程应用；`World.ApplyCombatSnapshot` 只做 O(1) 字段更新和版本检查。`TestZoneProcessBowDemo`/`TestCombatSnapshotProtocolJoinRefreshAndIsolation` 验证真实进程/UDP 下快照延迟不影响 tick，且旧版本不覆盖新版本。

**Q2：喝药怎么保证“不重复回血、不吞物、失败回滚”？**
A：提交时本地只预留充能与冷却，不立刻回血；发送带确定性 `event_id` 的 HMAC 签名 `zone_consume_item`。Nakama 在 OCC 内按 `event_id` 幂等扣 1 件；成功/重复响应才 `ConfirmConsume(true)` 应用 `potion_regen` 或体力恢复；确定 4xx 拒绝则 `ConfirmConsume(false)` 回滚充能与冷却且无效果。瞬时错误重试；`TestConsumeConfirmationProtocolAcceptedAndRollbackRetry` 用真实 UDP + 409 注入证明第一次拒绝不扣物、第二次成功只扣一次；Nakama 侧并发重复消费/余额不足回滚均有测试。

**Q3：重启堡垒为什么不重置占领/整合/重置周期？**
A：记录保存绝对 Unix 截止时间，加载时用 `tick_until/tick_since` 换算到新进程 tick；整合恢复把 `PhaseTick` 放在 `ends-consolidationTicks`，状态机在原始绝对 tick 结束；周期重置把 `LastResetTick` 换算回过去 tick，所以剩余时间延续而不是重新计时。守卫不存，按 owner/phase 重建新 net_id；存储 `expected_version` 让旧进程迟到写入冲突失败。`TestFortressPersistenceRestartDoesNotRegiftCycle` 对整合/队长重生/周期重置三条边界逐 tick 断言。
