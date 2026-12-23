# M7-01 中文源码精读：工程集成、异步持久化、一致性与客户端桥接

> 对应分支 `m7/integration-delivery`（基线 `m6/player-combat` `dd1fd92`，`main ccf08f4`）；TickFire v0.5.1 与两个 original 仓库只读未改。所有结论来自本分支代码与 `test-results/m7-01/20261223-145819/` 实际日志；Docker 真实容器/双图形验收仍 BLOCKED（rc=124）。

## 1. 阶段 A：干净检出与确定性行尾

- 根 `.gitattributes` 精确限定：`/testdata/*.json`、`/go-zone-server/internal/game/testdata/*.json`、`/nakama-server/internal/partywire/testdata/*.json` 用 `text eol=lf`，`*.sh` 用 `text eol=lf`；`godot-client/` 已有自己的 `.gitattributes`（`* text=auto eol=lf` + 二进制策略）。不全局改行尾、不修改用户 Git 配置、不重生成黄金值。
- 审计其他字节比较：Zone `TestStatusGoldenVector` 读 `testdata/party_status_v1.json`、`TestGoldenKillRewardVector` 读 `testdata/kill_rewards_v1.json`（`bytes.Equal(bytes.TrimSpace(...))`）；Nakama 侧只 parse 同文件；Godot fixtures 通过 JSON parse 或运行期同平台写入比较。修复前在全新 `core.autocrlf=true` 检出复现 CRC 失败（`A-prefix-crlf-fail.log` rc=1），修复后 true/false 新检出字节均 LF，黄金两项/演示/zone-game/nakama 全量 rc=0。
- `scripts/m6_4_demo.sh` 用 `run_stage` 捕获 `go test -v` 日志，逐项 `grep -Fq -- "--- PASS: <TestName> "`，拒绝 `no tests to run`、编译/测试失败；只打印 `t.Logf` 证据行；层标注明确（Nakama 处理器=内存 OCC 替身，party Boss=HTTP 契约 fake，不是真实 DB）。`scripts/m6_4_demo.ps1` 定位 Git Bash 并转发退出码；WSL 中直接 `bash scripts/m6_4_demo.sh`。

## 2. 阶段 B：60Hz 世界与堡垒存储 IO 解耦

**调用链（无 IO 的 tick 路径）**

```
World.Step(tick)
  └─ stepFortresses(tick)
  └─ FortressPersistence.Step(tick)
       ├─ processAcks(tick)        // 非阻塞排空 ackCh，更新 tracked/版本/冲突/退避
       └─ collect(tick, force)     // 计算 major/minor；按堡垒合并 pending 快照
            └─ dispatch()          // 仅当 inflight < Workers 且 jobs channel 有界，非阻塞发送
workerLoop() × Workers            // 固定 goroutine，不在帧内创建
  └─ store.PutFortress(id, clone(record), expectedVersion)
       └─ acks <- fortressWriteResult{Generation, Seq, entries, OK/Conflict/Err}
Flush(tick)/Close()
  └─ collect(force=true) + 限时循环 processAcks/collect(false)，直到 idle 或 FlushTimeout
```

**关键状态与语义**

- `fortressTracked`：`version`（最后确认版本）、`major`/`minor`（最后确认指纹）、`lastPutTick`、`pending`、`queuedSeq/Major/Minor`（最新已排队或在飞快照）、`inflightSeq`、`failCount`、`retryAtTick`、`conflict`。
- 不可变快照：`fortressSnapshot` 持有 `cloneFortressRecord` 深拷贝（deadline 指针独立），job/result 传递副本，不回读实时 `site.State`。测试在 worker 阻塞时改世界，store 收到的仍为旧快照。
- 采集：启动/未确认/owner/phase 变更立即保存；minor 变化仅在 `t - lastPutTick >= 3600` 时保存；同堡垒已有最新指纹相同快照时跳过；在飞期间世界前进则覆盖 pending（`Coalesced++`），不增加并发。
- 有界/背压：`jobs`/`acks` 容量 = `Workers`；pending 按不同堡垒上限 `MaxPending`，满时 `QueueFull++` 且保留脏状态下个 tick 重试；固定 worker，绝不每帧起 goroutine。
- 失败：`PutFortress` error → `PutFailed++`、`failCount++`、删除 pending、`retryAtTick = nowTick + base<<(n-1)` 上限 `RetryMaxTicks`；测试 120 个失败 tick 仅 3 次尝试（1/31/91），恢复后 tick211 成功；对比旧实现 120 次。
- 冲突：store 返回 `ok=false` 且记录与本次不一致 → `PutConflicts++`、`conflict=true` 停止继续写，陈旧实例永不覆盖新记录；若 store 返回记录与本次完全相同（超时后实际已提交的歧义提交）→ 视为成功并采用 store 版本。
- 旧 ack 隔离：result 携带 `Generation`/`Seq`；generation 或 seq 不匹配 → `StaleAcks++` 忽略；成功 ack 只更新快照携带的 major/minor/tick，世界若已前进下次 collect 继续建新快照。
- 启动读失败保护：`Load` 失败置 `loadFailed=true`，`Step` 直接返回、不生成初始写；必须显式重新 `Load` 成功后才恢复可写，绝不拿默认状态覆盖真实档。
- 限时关闭：`Flush` 默认 2s（可配），先强制提交最新状态，再等待 in-flight/pending；超时计入 `FlushTimeouts` 并返回错误。`Close` 先限时 Flush，再关 `stopCh` 并限时等待 worker；超时计入 `CloseTimeouts`。metrics `/metrics` 暴露 `game_fortress_persist_*` 全量指标。
- 测试证据：`fortress_persistence_async_test.go`（阻塞 channel、50ms 延迟、失败退避、陈旧 ack/合并、歧义提交、队列背压/多堡垒、关闭限时/正常 flush）；`B-game-tests.log`、`B-race-wsl.log`（WSL Linux `-race` game 23.8s）。

## 3. 阶段 C：经济/存储一致性

**幂等指纹**

- `CharacterState.RequestFingerprints map[string]string`（key=`scope:id`，scope=`inv`/`mer`/`consume`/`grant`），`idempotency.go` 用长度前缀 SHA-256 生成指纹；记录键列表裁剪时同步删除指纹；旧存档只有列表无指纹时退化为“重复但不比对”（duplicate-only），不会双扣。
- `inventory_op` 指纹含 op/容器/槽位/count/expected_uid；`merchant_buy` 含 merchant/item/count，`merchant_sell` 含 merchant/uid/count，`merchant_buyback` 含 merchant/buyback_id/count（动作在指纹中，同 ID 跨动作冲突）；`zone_consume_item` 含 user/character/item/count；`settle_combat` grant 指纹含 character/user/xp/gold。
- 同 ID 同参数：快路径 `peekCharacter` 返回 duplicate；同 ID 不同参数：返回 `ErrIdempotencyConflict` → RPC code 9，不写、不涨 Revision。
- 修复了一个实际 bug：`settle_combat` duplicate 路径原先调用 `readCharacter`（会走 mutate 增 Revision），改为 `peekCharacter` 只读；重复提交不再扰动版本。

**消耗品确认与快照乱序**

- `combatsnap.Consumer` 解析响应 `Revision`；`Adapter.QueueConsumeResultRevision` 把 `(eventID, accepted, duplicate, revision)` 入队，Step 前 `World.ConfirmConsumeWithRevision` 处理。
- `Entity.consumeRevisionFloor`：接受的确认把 Nakama Revision 记为下限。`ApplyCombatSnapshot` 先检查 `snap.Version < consumeRevisionFloor` 则拒绝，所以消费前抓取的旧快照（即使版本比当前 stats 新）不能把已扣药数量回写。
- `pendingConsumeSlotsFor(netID)`：未决消耗槽位在快照应用时保留本地预留，不被 pre-consume 或 post-consume 快照提前覆盖；确认后下一次权威快照对齐。
- `RemoveEntity` 调用 `dropPendingConsumesFor(netID)` 清理 pending/consumePre；离区/断线后的迟到确认返回 false 并计 `ConsumeStale`，不会作用于新角色/新世界。
- 测试：`consistency_c_test.go`（Scenario A pending 期间旧内容快照不覆盖预留；确认 revision12 后 revision11 被 floor 拒绝、revision12 应用一次；Scenario B 确认后迟到 pre 快照被拒绝；离区清理/重连快照对齐）；`consume_test.go` 新增 lost-response 500→duplicate 重试带 revision。

**商人/并发/多角色/重启**

- `consistency_c_test.go`（Nakama）：同 ID 换参数覆盖 inv/merchant buy/sell/buyback/consume/grant 全拒绝；响应丢失重试 duplicate 且 revision 不变；模拟重启（持久化 JSON 复制到新 fakeStore + 新 handler 闭包）后重复仍幂等、新请求可用、旧存档无指纹兼容；同账号两角色 + 另一账号同名角色经济/装备/快照隔离；8 并发不同 request 仅 5 成功/3 余额不足且零超支，8 并发同 request 恰 1 应用 7 duplicate。
- 注意：真实 PostgreSQL/Nakama 容器未运行（Docker BLOCKED），上述为生产 handler + 内存 OCC 替身与 JSON 持久化模拟；真实数据库事务由 Nakama Storage OCC 保证（与既有 progression 模式一致），待 Docker 恢复补测。

## 4. 阶段 D：Godot 客户端战斗表现桥接（不改 TickFire）

**传输层 `go_zone_transport.gd`**

- `_attack_id_for`：`zone_attack_id >= 0x4000` 原样返回，复用客户端 `CombatSource` 编码（0x4000|ability id、0x8000|status id）；六个技能 16385..16392、状态脉冲 32769..32778 直接到达 `CombatFeedback`/`CombatText`；攻击 1..14 仍按名称映射。
- `_weapon_for_source`/`_infer_loadout`：从权威 HIT source 推断武器（bow quick/drawn、bow ability→bow；sword attack/shield ability→sword_shield），对玩家（own/remote）发一次 `LOADOUT`；NPC 保留 SPAWN 名称表。
- `_emit_arrow_spawn`：Go 箭矢 SPAWN 只有 origin/yaw/realm/tick。transport 用最近 snapshot 位置匹配 2.5m/1.5m 内射手，按 snapshot 动作字节 + 推断武器估算：
  - LIGHT bow → `bow_quick`、45 m/s；HEAVY/CHARGE bow → `bow_drawn`、`projectile_speed*charge_speed_scale`（满蓄估计）；ABILITY 槽0..2 → 对应 ability id 与 `projectile_speed_mps`；未知射手 → source NONE/45 m/s。
  - 生成原协议 `EntitySpawn.for_projectile`（owner/realm/def arrow/source/volley_index/origin/velocity）交给 `ProjectileWorld`；`volley_index` 按同 tick/射手递增。DESPAWN reason4/5 转为原 `EntityDespawn` IMPACT/EXPIRED；重复/迟到 projectile id 60000..63999 静默忽略。
  - `_reset_session` 清空 `_projectile_ids`、`_last_entities`、`_weapon_by_net`、`_last_own`、`_own_weapon_catalog_id` 等，断线/切区不残留旧状态。
- `_maybe_emit_slowing_status`：`bow_slowing_shot` 的 HIT（非 blocked/lethal）合成原 `STATUS APPLIED slowed`，until_tick=hit.tick+status.duration_ticks；`StatusTracker`/`StatusIcons` 直接消费；其它状态 v0.5.1 无 wire 依据不伪造。
- `_build_own_state`：使用推断武器生成 `CombatState`；LIGHT 的 attack_id 由武器 `light_ids` 取（bow→bow_quick），不再固定 sword_light。
- `ProjectileWorld`：`visual_style(source)` 区分 quick/drawn/volley/ability/unknown（颜色/长度/金属度），`_sync_node` 把 scale 合并进 `Basis.looking_at(...).scaled(scale)`，避免 `global_transform` 覆盖缩放；保留 impact/expiry 回收与 predicted rejected 逻辑。
- `NetClient._apply_own_loadout`：own LOADOUT 更新本地 `combat.weapon_id/alt` 并清旧武器 ability_ready；`ClientPrediction._preserve_go_combat_fields` 在 Go 模式 reconciliation 时保留 OwnState 缺失字段（stamina/regen、combat_flags、cooldowns、charges、move effects、buffered）与非 NONE/LIGHT 的预测动作字段；服务器位置/速度/血量/死亡仍校正。明确标记：这些是本地预测/估计反馈，不是权威命中或权威冷却。
- 测试（`tests/test_go_combat_d.gd` 4 项 + 既有套件）：技能/状态 HIT ID 映射、LOADOUT、slowed 合成/阻塞/致命不合成、箭矢 quick/drawn/volley/未知/impact/expired/重复/乱序/重置、ProjectileWorld 样式/回收、own LOADOUT + prediction 保留。`D-godot-*.log` 全绿（test_go_ 30，projectile_world 8，combat_feedback 32，combat_animation 34，net_client 35，status_icons 6，ability_input 2，hud_combat 37）。真实双图形联机因 Docker BLOCKED。

## 5. 阶段 E：堡垒 Nakama Storage 后端

- Nakama `fortress_state.go`：集合 `eldmark_fortress`，key `fortress:<id>`，`PermissionRead/Write=0`，系统 owner；RPC：
  - `fortress_state_load {zone_id,ts,sig}` → `{entries:[{fortress_id,record,version}]}`
  - `fortress_state_get {fortress_id,ts,sig}` → `{found,entry}`
  - `fortress_state_put {fortress_id,record,expected_version,ts,sig}` → `{ok,conflict,entry}`
  -  canonical 签名：`fortress_load|zone|ts`、`fortress_get|id|ts`、`fortress_put|id|expected|ts|sha256(record)`；±300s 时间窗；坏签名/非法版本/非对象 record 拒绝。
  - `nkFortressStorage` 用 `StorageRead/StorageList/StorageWrite` 的 Version 做 CAS；冲突时读回当前 entry 返回 `ok=false`；生产 RPC 注册在 `main.go`。
- Go `internal/fortressstore.NakamaStore` 实现 `game.FortressStore`：HTTP 设备认证会话 + 签名 RPC；实现 GET/LOAD/PUT；失败返回 error 交给 FortressPersistence 的异步退避；共享黄金向量 `testdata/fortress_state_v1.json` 双端校验。
- 主程序 `-fortress-store=file|memory|nakama`：`nakama` 使用 `-nakama-addr`/`-nakama-server-key` + `ZONE_TICKET_KEY`，仍挂在同一异步 `FortressPersistence` 边界上；Flush/Close 有界并记错误日志。
- 测试：Nakama `TestFortressStateGoldenVector` + `TestFortressStateHandlers...`（创建 v1、陈旧实例冲突不覆盖、重启读回 v2/写 v3、坏签名/过期/非法/存储失败）；Go `TestFortressStoreGoldenVector`、`TestNakamaStore...`、`TestNakamaStoreWithFortressPersistenceAsyncAndRestart`、真实 `cmd/go-zone` 进程 `TestZoneProcessFortressNakamaStorageWriteAndRestart`（first put_ok 1 → restart loaded 1 → 不重复写）。`scripts/m7_real_nakama_e2e.sh` + `m7_real_nakama_probe.py` 准备隔离真实容器验收，本次 Docker rc=124 未执行，明确 BLOCKED。

## 6. 阶段 F：负载与性能测量口径

- `load_test.go` 扩展 `-load-scene=courtyard|arena|npc|fortress`；报告新增高分辨率 `game_tick`（Adapter.TickTiming，`monotonicNanos`/QPC，累计 4096 环）与 `world`（实体/投射物/状态/攻击/命中/死亡/重生/寻路）及窗口快照交付比；TickFire `tick_percentiles` 保留并单独说明 time.Now 粒度导致低负载零样本。
- `scripts/m7_perf_matrix.sh` 可复现 8/16/32/56/64 courtyard、arena/npc/fortress、逻辑 perf、存储故障与弱网；结果与分析见 `M7_CAREER_DELIVERY_CN.md` §4。

## 7. 只读框架差距（摘要）

详见根目录 `TICKFIRE_GAP_APPENDIX_M7.md`：TickFire v0.5.1 无投射物/STATUS/HEAL 事件、OwnState 字段不足、无直接事件重传计数、README 与 v0.5.1 API 示例存在版本漂移、Windows time.Now 粒度需高分辨率时钟辅助；本次未修改框架，均已以兼容桥接/测试/文档记录。

## 8. 代码级面试追问（附答案要点）

1. **FortressPersistence 中 `queuedSeq`、`inflightSeq` 与 ack 的关系？** 答：创建快照即分配单调 seq 写 `queuedSeq`，dispatch 时设为 `inflightSeq`；ack 只接受 generation 且 seq==inflightSeq；若期间世界更新产生了更新的 pending 快照（queuedSeq 更大），旧 ack 成功只推进版本，不清掉新 `queuedSeq`，下一次 dispatch 用新版本写新快照。
2. **为什么消费确认需要 Revision floor，而不是只靠快照版本比较？** 答：实体当前 `Stats.Version` 可能落后于已提交的消费 Revision；一个消费前抓取但版本更高的快照（例如别的突变产生 R+1）会通过 `snap.Version >= Stats.Version` 检查并回写旧消耗品计数。floor=R+1 拒绝它，直到同版本或更新快照到达。
3. **`Merge/coalesce` 下如果 `PutFortress` 失败，pending 里更新的快照怎么办？** 答：`handleAck` 失败时删除该堡垒 pending 并把 `queuedSeq=0`、置 backoff；世界状态仍是最新真值，退避结束后 `collect` 从世界重新生成快照，不会用失败/旧快照覆盖，也不会无退避每帧重试。
4. **怎么证明 Godot 箭矢不是“仅本地特效”？** 答：箭矢 SPAWN/DESPAWN 来自服务器事件 lane（有序/去重/ACK），HIT 伤害/attack_id 由服务器权威产生；`test_go_combat_d.gd` 断言投影事件解码后的 PROJECTILE/EntityDespawn 来自 transport；同时文档明确速度/owner/source 是估计，真实精度需协议扩展。
