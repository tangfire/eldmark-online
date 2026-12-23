# M6-4 玩家战斗、成长与世界持久化架构

分支 `m6/player-combat`（基线 `a1d08cb`）在既有 NPC 战斗/堡垒/社交切片上接通玩家权威动作、投射物、状态与技能、背包装备消耗品、商人、跨模块链与堡垒持久化。TickFire v0.5.1 与两个 original 仓库均未修改。

## 1. 目录与职责

| 模块 | 关键文件 | 职责 |
|---|---|---|
| Go 规则/模拟 | `go-zone-server/internal/game/combat.go` | 输入→动作机（缓冲/连段/蓄力/格挡/闪避/技能/交换）、伤害公式、动作字节 |
| 玩家战斗数据 | `internal/game/player_combat.go`、`player_combat_data.go`、`npc_combat.go` | 由真实 Godot CombatCatalog 烘焙的武器/攻击/技能/状态/投射物/闪避表 |
| 世界与命中 | `internal/game/world.go`、`combat_snapshot.go`、`status_effects.go`、`ability_exec.go` | 每 tick 管线、`applyHitCore`、快照应用、状态系统、技能提交 |
| 投射物 | `internal/game/projectile.go`、`projectile_geometry.go` | AimRay/量化/飞行/连续线段碰撞/墙体盾墙/上限与隔离 |
| 堡垒持久化 | `internal/game/fortress_persistence.go` | schema 1 记录、tick↔Unix、守卫重建、版本化存储 |
| Zone→Nakama 后台 IO | `internal/combatsnap/contract.go`、`consume.go`、`internal/reward/reward.go`、`internal/control` | 签名快照/消耗请求、奖励结算、心跳；全部在 60Hz tick 之外 |
| Nakama 权威状态 | `nakama-server/progression.go`、`progression_store.go`、`combat_snapshot.go`、`inventory.go`、`inventory_rpc.go`、`merchant_rpc.go` | 等级/XP/金币/物品/装备/Revision、快照生成、库存/消耗/商人 RPC、OCC 重试 |
| 客户端适配 | `godot-client/scripts/client/net/go_zone_transport.gd` | 箭矢 SPAWN/DESPAWN 静默消费，HIT attack_id 映射（1..14） |
| 黄金向量 | `go-zone-server/internal/game/testdata/*.json`、`testdata/combat_snapshot_v1.json`、`consume_item_v1.json`、`kill_rewards_v1.json` | 跨语言/跨仓库契约 |

## 2. 输入、动作机与 OwnState/远端字节审计

- 输入位（`input.go`/`protocol`）：Jump/Sprint/Dodge/Primary/Block/Ability1..3/Interact/SwapWpn/AimLeft/Consum1..2/Substituted。`FromProtocol` 保留替代位；`Input.LookYaw/LookPitch` 与 Godot 量化一致。
- 动作字节 `CombatState.ActionByteAt`：`action | phase<<4 | step<<6`，step 对 LIGHT 为连段下标、对 ABILITY 为槽位 0..2 / 消耗品 3；`PhaseAt` 区分 windup/active/recovery。远端快照通过 `EntityRecords.Action` 下发。
- OwnState 可表达位置/速度/偏航/grounded/action/action_tick/combo_step/health/max_health/respawn/输入历史字段；**不能表达**移动效果槽（slow/root）、Buff/Debuff 列表、技能冷却剩余、part 级蓄力/缓冲细节。这些仅服务端权威（移速变化通过服务端模拟位置体现），属于冻结协议限制（不修改 TickFire）。
- 动作机与 Godot 逐 tick 一致：`player_combat_trace_test.go` 回放 760 tick 黄金轨迹，比较 action/action_tick/action_id/stamina/combo_step/buffered/primary_held/action_dir/cc_until/knockback/ability_ready/action_byte 与输出速度/缩放/lunge 等，逐字段一致。
- 清理：死亡（`ImposeDeath`/清状态/移动槽）、复活 `respawnBody`、离场 `RemoveEntity`（撤销箭矢/令牌/状态作者/贡献账本）、换区即离开旧区（新区独立世界）。

## 3. 伤害公式与默认兼容

`ComputeDamageFull` 逐项移植 `damage_formula.gd`：`gross=base×chargeFactor×(crit?1.5:1)×damage_scale`；格挡减免可被减益扣减并计算体力消耗/破防部分吸收；`remaining=gross-absorbed`；`scaled=remaining×(1000+armor_ref)/(1000+armor)×(1-clamp(resistance,0,1000)/1000)`，四舍五入且最小 1。背刺为受害者身体朝向水平夹角严格大于 120°；物理/元素护甲参考 393/347；伤害类型 0..5。
默认 `CombatStats` 为 393/347、抗性 0、倍率 1.0、等级 1；无装备/旧存档保持既有数值。权威快照到达后由 Nakama 计算护甲（参考基础 + 装备护甲件）、武器目录 ID（sword_shield=6、bow=1）、等级与消耗品计数。

## 4. 投射物与权威发射

- 提交 tick：`World.Step` 第 2b 步 `processAbilityCommits` + `fireProjectiles`。攻击/技能仅在 `ActiveFrom/CastTicks` 提交一次；重击复制 `ChargeTicks`；速度 `projectile_speed × lerp(1, charge_speed_scale, f)`；扇形按 `(i-(n-1)/2)×spread` 绕 Y 旋转。
- 瞄准：`aimCanonical`（pivot 1.6、shoulder 0.6、camera v 0.1、muzzle 1.4）→ 敌对候选聚合 → 世界/地板射线截断 → 胶囊直接命中/12° 收敛；位置按 1cm、速度按 1cm/s 量化后飞行。
- 飞行：`stepProjectiles` 每 tick 用 `PositionAt(n)->PositionAt(n+1)` 连续线段；静态几何（盒/墙三角/圆柱/关闭门）与地板交点、盾墙 OBB 正面、敌对胶囊（0.4+投射物半径，高度+2r）。最小 fraction 优先，世界(0)<墙(1)<角色(2)；友军 `CanDamage=false` 直接穿过；闪避无敌在 `k` tick 忽略并记 `Ignored` 继续飞；正面格挡物理箭被挡；箭不触发招架/背刺暴击。首个 impact 结束投射物（reason 4），寿命 120 段/掉出 -100/上限驱逐/发射者离场 reason 5；per-shooter 8、per-zone 64、ID 60000..63999 隔离 600 tick。山墙/城门归属与结构倍率伤害复用 `projectileGateHit`。
- Wire：TickFire 事件没有投射物 kind，复用 `EventSpawn Name="arrow"` + `EventDespawn Reason=4/5`；Godot `GoZoneTransport` 记录 `_projectile_ids` 忽略该 SPAWN/DESPAWN，避免生成幽灵玩家实体；箭矢 HIT 仍带真实 attack_id（2/bow_quick、1/bow_drawn、16384+ability）。

## 5. 状态与技能执行器

- `Entity.Effects` 最多 8，按 status id 排序；`ApplyStatus` 按 REFRESH/STACK/STRONGEST 刷新/叠层/最强与到期=max；移速状态写入 `CombatState.MoveEffectIDs/Until`，`MoveSpeedFactor`/`Rooted` 进入 `ActionOutput` 改变真实移动；`StepStatuses` 先收集精确脉冲（bleed DOT / potion_regen HOT）再过期（同 tick 脉冲先于到期），死亡/复活清空，作者离场 `forgetStatusAuthor`。
- 伤害/治疗修饰：vulnerable/fortify/weakened/wounded/lifesteal/unstoppable 接入 `applyHitCore` 与 `HealEntity`；状态命中只在 impact 且存活时应用。
- 技能：提交自身状态/治疗、打断可打断施法（消耗品与 interrupt_on_damage 在读条阶段被打断回 NONE + 6 tick rearm，不扣物）；`resolveHits` 对技能近战（shield_bash 60 钝击不可格挡/眩晕 48/冷却 720；shield_rush 50/140° 范围/僵直 24/击退 6/霸体/冷却 960）做 sector 命中；`shield_wall` 通道期间 `IsBlockingChannel` 提供 180° 物理格挡与盾墙盒挡箭（破防眩晕中断），松手设置 1080 冷却。
- 网络边界：冻结协议无 STATUS/HEAL 事件，效果与冷却只在服务端权威状态生效；Hit 事件携带 16384+技能 ID。

## 6. 权威快照、背包消耗品与商人

- Nakama `CharacterState` 单一存储对象 + `Revision`（每次 OCC 提交递增）+ 有界幂等键列表。`zone_combat_snapshot` 使用 `ZONE_TICKET_KEY` HMAC 验证，读取不写（peekCharacter）。
- Zone `combatsnap.Fetcher` 有界后台 worker：加入立即取，周期刷新；结果经无锁 queue 在 `Adapter.Step` 前应用。`ApplyCombatSnapshot` 按 (netID,user,char,charref) 匹配并按 Version 拒绝旧/重复快照，更新 Stats、武器槽（SetDualWeapon）与消耗品充能；Step 中零 HTTP/等待。
- 背包：`inventory.go` 实现槽位规范化、容量、堆叠合并、拆分（新 UID）、移动/交换、穿脱、销毁、绑定/等级/槽位校验与 request_id 幂等；`equip_item`/`unequip_item`/`inventory_op`。
- 消耗品：喝药提交时本地保留充能+冷却，发送带 `event_id` 的签名 `zone_consume_item`；Nakama OCC 删除 1 单位并按 event_id 幂等；只有确认成功才应用 potion_regen/体力恢复；确定 4xx 拒绝回滚充能与冷却且不产生效果；瞬时错误后台重试；超时后保留日志/计数并等待权威快照校正（不伪造成功）。
- 商人：`merchant_buy/sell/buyback` 服务器算价、绑定/已装备/零价值校验、最后 10 条回购按售出记录单价、request_id 幂等 + OCC 重试 + EconomyLog 审计；仅游戏金币。

## 7. 堡垒持久化

`FortressPersistence` 记录 schema 1（owner/phase/phase_ends_at_unix/captain_alive/captain_respawn_at_unix/gate_health/capture_realm/capture_progress/last_reset_at_unix）。`FortressUnixOf=now+ceil((t-tick)/60)`，`TickUntil/TickSince` 反向；恢复时 `PhaseTick=ends-consolidationTicks` 保证状态机在绝对截止 tick 精确转换，重启不重赠周期。恢复先退役全部旧守卫/增援（新 net_id、清令牌/贡献/旧箭矢）再按 owner/phase 重建守卫；GARRISONED 立即生成队长，其他阶段等待 `CaptainRespawnTick` 或整合结束。存储接口 `FortressStore`（Memory/File）；`expected_version` 拒绝陈旧写入者；读写失败保留 pending 以便恢复；主进程 `-fortress-state <path>` 在开端口前 Load、Step 后保存（major 立即、minor 每 60s）、关闭 Flush。

## 8. 已知边界

- TickFire 协议冻结：无 STATUS/HEAL/投射物专用事件/客户端权威状态扩展；Godot 端不渲染箭矢/状态图标/技能命中特效（箭矢事件静默消费，HIT 数值仍到达）。
- 原版完整 90 件护甲表、属性/词缀/升级/宝石、完整物品数据库未迁移；商人价格/道具为最小切片参数（已标注）。
- 真实 Nakama 容器/数据库持久化与双图形验收因 Docker 守护进程无响应（rc=124）BLOCKED，本轮用 Nakama 生产处理器 + 内存 OCC 存储、HTTP 契约替身与真实 Go Zone 进程/UDP 验收。
- 堡垒持久化存储为内存/本地临时文件版本化存储，不是 Nakama 平台后端；跨进程平台 HTTP 同步未接。

## 9. M7-01 工程集成与交付（分支 `m7/integration-delivery`）

- **A 行尾/演示**：根 `.gitattributes` 精确锁定共享/Zone/partywire 黄金 JSON 与 `*.sh` 为 LF（不全局改行尾、不改用户 Git 配置）；全新 `core.autocrlf=true/false` 检出字节均 LF，黄金两项/演示/zone-game/Nakama 全量 rc=0。`scripts/m6_4_demo.sh` 逐项校验必需测试真实 PASS（零匹配/缺文件/失败即非零），打印可核对值并标注内存存储/HTTP 替身；`scripts/m6_4_demo.ps1` 提供 PowerShell 入口。
- **B 异步堡垒持久化**：`FortressPersistence` 从同步存储 IO 改为不可变快照 + 固定 worker + 有界 `jobs`/`acks` + 按堡垒合并 pending + 指数 tick 退避 + 版本冲突停止陈旧写入 + 歧义提交幂等采纳 + `loadFailed` 禁写保护 + 限时 Flush/Close；`/metrics` 暴露 `game_fortress_persist_*`。注入 50ms 存储延迟时 `World.Step` p99 3.1µs/max 15.4µs（同步基线 50.6965ms），120 失败 tick 仅 3 次写尝试（同步 120）；慢写/阻塞/失败恢复/满队列/易主/旧回执/关闭/重启均有回归，WSL `-race` 通过。
- **C 一致性**：`RequestFingerprints`（SHA-256 参数指纹）覆盖 inventory/merchant buy/sell/buyback/consume/grant，同 ID 换参数 code 9 拒绝；修复 `settle_combat` duplicate 走只读 `peekCharacter`（不再涨 Revision）；消耗确认携带 Nakama Revision，`consumeRevisionFloor` 拒绝旧快照回写，pending 槽位防快照覆盖，`RemoveEntity` 清理 pending/consumePre；生产处理器 + 内存 OCC 测试覆盖丢失响应/重复确认/乱序/断线切区/同 ID 换参/并发购买/任务重复提交/多角色与同名隔离/模拟重启/旧档兼容。
- **D Godot 表现桥接**：`GoZoneTransport` 将技能 HIT 16384+ 与状态脉冲 32768+ 原样送入 `CombatSource`；权威 HIT 推断玩家武器发 `LOADOUT`（own/remote）；箭矢 SPAWN/DESPAWN 合成原协议 PROJECTILE EntitySpawn/EntityDespawn（owner/source/speed 估计），`ProjectileWorld` 区分 quick/drawn/volley 样式并正确 impact/expiry 回收；`bow_slowing_shot` 命中合成 slowed STATUS；`NetClient` 应用 own LOADOUT，`ClientPrediction` Go 模式保留 OwnState 缺失字段；`_reset_session` 清理临时状态。Godot headless 新增 4 项 + 受影响套件全绿；真实双图形联机因 Docker BLOCKED。
- **E 堡垒 Nakama Storage 后端**：`nakama-server/fortress_state.go` 提供 `fortress_state_load/get/put` 签名 RPC（`eldmark_fortress` 系统集合、Storage Version CAS、±300s、冲突返回当前 entry）；`internal/fortressstore.NakamaStore` 实现 `game.FortressStore` 并接入异步持久化；共享 `testdata/fortress_state_v1.json`；真实 `cmd/go-zone` 进程 `-fortress-store=nakama` 对 HTTP 契约 fake 首次写入 v1/重启 loaded=1；`scripts/m7_real_nakama_e2e.sh` + `m7_real_nakama_probe.py` 为隔离真实容器验收（本次 Docker rc=124 未执行，BLOCKED）。
- **F 负载**：`TestZoneLoad` 增加 npc/fortress 场景，报告高分辨率 `game_tick` 与 TickFire `time.Now` 分位数分列，并记录实体/投射物/状态/攻击/命中/死亡/重生/寻路/快照交付比；8/16/32/56/64 courtyard、arena 32/64、npc 16/32、fortress 16/32 全部 0 超预算、快照 ~30Hz/客户端、窗口交付比 1.000（同进程夹具，不推算生产容量）；`scripts/m7_perf_matrix.sh` 可复跑。
- **边界**：Docker 真实容器/PostgreSQL/双图形验收 BLOCKED；TickFire v0.5.1 无 STATUS/HEAL/投射物/OwnState 完整字段，Godot 估计/预测字段已标注，精确权威显示需协议扩展（`TICKFIRE_GAP_APPENDIX_M7.md`）。

## M7-02 实现补充（分支 `m7/integration-delivery`）

- **锻造真实持久化**：Nakama `fortress_state_load/get/put` 的 `nkFortressStorage` 以 `storedFortressValue{version,record}` 为 Storage value：协议 `version` 保持单调 int64，Nakama 的 `md5(value)` 版本仅作 CAS token；创建使用 `Version:"*"` 防并发覆盖，冲突读取最新 entry 返回 `ok=false`；旧 raw-record 对象按 version=1 读取并在下次写入升级。真实 PostgreSQL/Nakama 同卷重启与旧实例冲突已由 GitHub Actions `real-nakama` job 实测（run `51338219303`）。
- **客户端 own LOADOUT 边界**：原始 ENet 的 own `LOADOUT` 是 slot-order 武器对且不含活动槽位，活动槽由 protocol-7 OwnState 携带；`net_client.gd` 仅对 `GoZoneTransport` 的推断 own LOADOUT 调用 `_apply_own_loadout`，避免覆盖第二槽激活状态（修复 `test_progress_platform_loopback` 回归）。
- **独立进程验收夹具**：`cmd/go-zone -join-loadout mixed` 仅显式启用时把合成 CombatSnapshot 经真实快照应用路径赋给 joining 玩家；`-acceptance-control` 仅显式启用时暴露 `POST /debug/window/reset` 同步清空 TickFire 与高分辨率 Adapter ring；默认生产路径不变。
