# 多 Zone 与切区 迁移表（M6-1 切片）

日期：2026-12-15（初稿）/ 2026-12-16（实现与验收完成）　分支：`m6/multi-zone-handoff`　TickFire 依赖：**v0.2.0（本切片零改动）**
原版依据：`eldmark-original/docs/platform.md`（enter/ticket 一次性 claim、zone 实例
注册与5s心跳/30s lease、容量与 FULL 失败面）、`networking.md`（进区序列
HELLO→claim→WELCOME→CLIENT_READY、`MSG_HANDOFF=0x31` 仅 phase 6 预留）、
`world.md` §6.1（过 pass→平台存状态并发票→连目标区，**设计未实现**）、
`scripts/server/platform/`（handoff_ticket 52B、zone_platform 注册/心跳、
character_saver (lease_id,seq) 幂等）。

状态：**移植**（规则等价）/ **适配**（载体改变）/ **简化**（切片裁剪，逐项注明）/
**跳过**（本阶段不做）。**本切片不是完整 MMO 分片系统**——只有两个本地 Zone
实例的客户端驱动切区。

## 0. 阶段前盘点（现状）

| 项 | 现状（本阶段之前） |
|---|---|
| Zone 进程 | 单实例单进程：`cmd/go-zone`（`-addr 127.0.0.1:24700`、`-zone vado_gris`），直建 Actor，**未用 TickFire Manager** |
| 进区 | `join_zone` RPC 静态单 zone 配置（env `ZONE_ID/HOST/PORT`），签发 HMAC 票据（`uid,cid,name,zone,iat,exp,n,pv`）；Zone 侧 `AdmissionVerifier` 校验签名/过期/zone/pv + NonceCache 一次性 |
| 进区序列 | 客户端 `NakamaFlow.join` → rpc `join_zone` → `GoZoneTransport` AUTH→WELCOME→（READY 后）SPAWN/快照；LEAVE=0x21 已有 |
| 角色状态 | M5-3/4 单对象 `eldmark/progress:<character_id>`，**所有权威状态本就在 Nakama Storage**（Zone 不持有权威角色数据） |
| Zone 状态上报 | 仅 Prometheus `/metrics`（sessions/tick 分位），**无 JSON status、无向 Nakama 注册/心跳** |
| 切区 | **无任何实现**；客户端断线走 auto_reconnect（重跑 join_zone 同一静态 zone） |
| TickFire | v0.2.0：Manager 多 zone/DrainZone、SetDraining、AdmissionVerifier、Metrics.Snapshot 均已有；`ZoneAllocator` 接口定义但无调用方（DR-003）；**无 session transfer（不需要，客户端驱动切区）** |

## 1. 原规则 → 切片实现映射

| 原规则 | 位置 | 切片实现 | 状态 |
|---|---|---|---|
| `POST /v1/characters/{id}/enter` 选实例：`LastZoneID` 优先→entry zone→channel 最少负载，满/无→503 `zone_unavailable` | platform.md §、enter.go:176-222 | `join_zone` 扩展可选 `zone_id`：**注册表内选目标**（显式指定或缺省=最少负载，平局按字典序），未知→码5、满→码8、失联/不可用→码14；注册表为空时回退静态 env 配置（存量脚本/测试兼容） | **适配**（平台 REST→Nakama RPC；LastZoneID/entry-zone 策略→最少负载） |
| zone 实例注册 `POST /internal/v1/zone-instances` +5s 心跳（players/characters）+3×失联标 `lost`；区侧2×失联即 fenced | platform.md §、zone_platform.gd:255,372,425、service.go:87-91 | Zone 进程启动即注册、每2s `zone_heartbeat` RPC（HMAC `ZONE_TICKET_KEY` 签名 + 服务账号 device-auth，同 settle 通道模式）；Nakama 内存注册表 **3×周期未见→lost（不参与分配）**；区侧不 fence（简化） | **适配**（同语义换 Nakama RPC 载体；fence 跳过） |
| endpoint 只能来自 enter 响应 `{zone:{zone_id,host,port}, ticket, expires_in_s:10}` | enter.go:19-47、platform.md:628-636 | `join_zone` 响应既有 `zone_id/host/port/protocol_version/sim_version` + 新增 `get_zones` 查询（id/endpoint/protocol/sessions/capacity/status） | 适配（字段等价） |
| 票据一次性：平台 claim 事务 `consumed_at`；区侧30s重放窗；10s 有效期 | store.go:205-227、ticket_auth_provider.gd:30,81-84、tickets.go:25 | Zone 侧 **NonceCache 一次性**（M5 已有）+ exp 短 TTL（默认30s、下限5s，配置项）；无平台 claim 事务（单 zone 校验即终局） | **简化**（一次性语义保留在 Zone 校验层） |
| 进区序列 HELLO(ticket)→平台 claim→WELCOME→CLIENT_READY | net_client.gd:1511、zone_sessions.gd:207-319 | 既有 AUTH→WELCOME→READY→SPAWN 序列不变；切区=**对新 Zone 重复同一进区序列**（networking.md:69-71 原文即此语义） | 移植 |
| **切区 handoff：`MSG_HANDOFF=0x31` reserved(phase 6)、`DespawnReason.HANDOFF=3` 未用；world.md §6.1 "平台存状态并发票→连目标区" 仅设计** | net_protocol.gd:105,230、world.md:299-320 | **本切片首次实现**：客户端驱动四步——① `handoff_save`（幂等保存回执）→ ② `join_zone(zone_id=B)` 取目标票 → ③ 对 B AUTH→WELCOME→SPAWN → ④ 对旧 A 发 LEAVE。顺序保证新区就绪后才离开旧区 | **适配**（原版未实现的设计落成客户端序列；Zone 间零直连） |
| 切区前保存：checkpoint60s/critical/最终保存；`(lease_id,seq)` 幂等，同 seq 同体→duplicate | character_saver.gd:17-33、store.go:97-101 | `handoff_save` RPC（client 意图 + `save_id` 幂等键）：OCC 读改写记回执，**同 save_id 重放返回同一回执、零状态分歧**；权威状态本就逐写落库，本步是切区屏障+回执 | **适配**（lease/seq→save_id；checkpoint 体系→逐写落库+切区屏障） |
| 容量：`max_players_per_channel` + 两处 FULL 检查 | zone_sessions.gd:75-81,204-307 | 分配时查注册表 `sessions<max`；AUTH 时 TickFire `MaxSessions` 兜底（竞态时 RejectFull） | 移植（双层检查同原版） |
| 目标区不可用/满→503 `zone_unavailable`；claim 超时→UNAVAILABLE；重复用票→TICKET 拒且不可重试 | enter.go:184-221、zone_sessions.gd:324-329、online_main.gd:1104 | 分配 RPC：未知 zone→码5、满→码8、lost/不可用→码14、参数错→码3；Zone AUTH 拒：Replay/Expired/WrongZone/Version→码16；**切区重复**：同 save_id 幂等回执、同票重放 Zone 拒（nonce）、已就绪后再取票=新票新会话（旧会话被同角色踢旧逻辑收敛为单实体，广播 DESPAWN） | **适配**（错误面等价、载体换 gRPC 码） |
| 旧区实例丢失→lease_lost 不保存丢身体/其余 kick+最终保存 | zone_sessions.gd:336-377 | **旧 Zone 断开**：注册表标 lost 停止分配；已在新区的会话零影响（权威状态全在 Nakama）；未完成切换的客户端由 auto_reconnect 重试分配 | **简化**（无 lease 吊销广播） |
| 一进程一 zone 一 channel，UDP 默认24600，多进程 `--port` | networking.md:65-76 | 两个本地进程：`vado_gris_a`（UDP 24700/metrics 24701）、`vado_gris_b`（UDP 24702/metrics 24703） | 移植（端口号沿用本仓惯例） |
| 心跳带 characters+lease 续约、响应 revoked/mutes | platform.md:871 | 心跳只带状态/容量（`zone_id,endpoint,protocol,tick,sessions,max,state`），无 lease/吊销 | **简化** |
| zone 注册鉴权：每 zone token + host 白名单 | platform.md:837-843 | `zone_heartbeat` 用共享 `ZONE_TICKET_KEY` HMAC 签名体 + 服务账号会话（与 settle 同一信任模型，不新增密钥） | **适配** |

## 2. 数据与通道（切片）

```
Zone 进程（×2，各一独立 Actor/UDP/metrics；角色权威数据不落 Zone）：
  启动 ──POST zone_heartbeat(state=live, sessions, max, tick, endpoint, protocol)──► Nakama
  每2s ──同上──► Nakama 内存注册表 {zone_id → record, last_seen}
  3×未见 ──► state=lost（不参与分配）
  GET /status（metrics 端口旁，JSON）──► {zone_id, protocol, tick, sessions, max, endpoint, draining}
                                        （需求8：记录每 Zone Tick/连接数/容量）

Nakama RPC：
  get_zones      (client) 查询注册表：[{zone_id, host, port, protocol_version,
                  sessions, max_players, status}] —— 只读
  join_zone      (client) 分配：payload 可选 zone_id（切区显式指定；缺省=
                  注册表最少负载；注册表空→静态 env 回退）。响应含
                  zone_id/endpoint/protocol_version + 一次性短期 HMAC 票据
  handoff_save   (client 意图) 切区前幂等保存：{character_id, save_id, from_zone}
                  → OCC 写回执，同 save_id 幂等；返回权威状态快照（level/xp/gold/
                  quest 计数）供切区后比对
  zone_heartbeat (server-to-server, HMAC) 注册/心跳（服务账号 device-auth）

客户端切区序列（driver `_run_zone_switch_phase` 权威步骤，Zone A → Zone B）：
  1. handoff_save(save_id, from_zone=A) ×2          → 第1次 duplicate=false、
     第2次 duplicate=true 且 level/xp/gold 回执逐字段相同（幂等屏障）
  2. get_profile/get_quests 快照（切前基线）
  3. get_zones → 选另一个 status=live 的 zone（单 zone 运行则整段跳过，
     m3/m5 兼容：报告键保持 false）
  4. join_zone(zone_id=B)                           → 票B（zone claim=B）
  5. 回滚探针（两次注定失败的切换，必须回滚到同一会话）：
     a. 票面翻转一字节 → B 拒（REJECT）→ abort 恢复
     b. 不可达端点127.0.0.1:9 → 传输层10s AUTH 超时 → connection_failed
        → disconnected → abort 恢复
  6. begin_zone_switch：暂存旧会话（信号摘除、节点改名 Old*）→ 新建
     Transport/Controller/Entities/NetClient → AUTH(票B) → WELCOME(zone_id=B)
     → READY → SPAWN/快照
  7. 只在新 spawn 成功后（_on_local_spawned 内）才对旧 A 发 LEAVE →
     旧会话延迟释放（one-shot disconnected +2s 兜底）
  8. 断言：zone_id=B、自有 SPAWN 计数增长、快照增长、旧会话节点已释放、
     get_profile/get_quests 与切前逐字段相同
  9. B 内移动+攻击一次（input ack 前进、_hits 增长）→ 截图10_zone_switch.png
 10. 等对方客户端进入 B（互证可达，任一顺序）→ observer 见 A 侧 DESPAWN
```

**客户端侧配套**：
- `--zone=<id>` 参数（`ClientConfig.from_args`）→ `join_zone` 载荷带 zone_id；
  两客户端都显式指定 A，避免最少负载把 observer 先放进 B。
- Zone 实例别名 `ZoneCatalog.INSTANCE_ALIAS`（`vado_gris_a/b → vado_gris`）：
  场景路径与查询走同一份数据。
- 断线重连粘滞 `config.zone_id`（切到 B 后的重连回 B）。
- 失败回滚 `_abort_zone_switch`：释放新会话、恢复旧 refs/节点名/信号/config，
  旧会话从未 LEAVE → 无双实体；信号处理器内一律 `call_deferred`（节点不能
  在自身信号发射中被释放）。

**一致性不变量（需求6）**：
- 切区顺序（新就绪→旧 LEAVE）保证完成态**只有一个 Zone 持有效实体**；切换窗口内的短暂双存在是客户端序列的中间态，崩溃时两侧都由会话超时/重连收敛到单实体。
- 角色数据零迁移：权威状态逐写在 Nakama Storage，`handoff_save` 只是屏障+回执。
- 奖励零重复：grant_id 含 zone 与 tick（`kill:<zone>:<tick>:<id>`），Nakama `SettledGrants` 幂等；切区不产生新奖励路径。

## 3. Zone 表（切片2个）

| zone_id | UDP | metrics/status | 场景 | max_players |
|---|---|---|---|---|
| `vado_gris_a` | 127.0.0.1:24700 | 127.0.0.1:24701 | vado_gris（主，存量脚本迁移到此 id） | 32 |
| `vado_gris_b` | 127.0.0.1:24702 | 127.0.0.1:24703 | vado_gris（第二实例，切区目标） | 32 |

## 4. 测试（实际落地，需求5/6/7/8）

- **Nakama 单测**（`nakama-server/zone_registry_test.go` 等，`go test` 全绿）：
  注册表显式/最少负载分配（平局字典序）、3×心跳失联→lost（可注入时钟）、
  黄金心跳向量（与 zone 侧 `internal/control/heartbeat_test.go` 跨仓同钉）、
  `handoff_save` 同 save_id 幂等与缺参拒绝、错误码映射（未知5/满8/不可用14/参数3）。
- **Zone 单测**（`internal/control/heartbeat_test.go`）：心跳签名输入形状、
  确定性与密钥敏感性、跨仓黄金向量。
- **双 Zone UDP E2E（Go bot）**（`internal/e2e/switch_test.go`，4 测试）：
  `TestZoneSwitchHandoff`（A→B 全序列 + 观察方 DESPAWN + /status tick/
  sessions/capacity 断言 + 重复切换收敛单实体）、`TestZoneSwitchTicketReplayAndWrongZone`
  （同票重放→nonce 拒、A 票进 B→zone 拒）、`TestZoneSwitchTargetFull`
  （max=1 RejectFull、sessions≤1）、`TestZoneSwitchOldZoneDies`（A 死后 B 会话
  与输入快照不受影响）。
- **控制面 live 测试**（`internal/e2e/multizone_live_test.go`，门控
  `MULTI_ZONE_E2E=1` + `NAKAMA_HTTP` + `ZONE_TICKET_KEY`）：起两个真实
  `cmd/go-zone` 进程（自带心跳 reporter 与 /status）→ 注册可见 → /status 断言
  （zone id/tick/sessions/max/draining/endpoint）→ 显式/最少负载/未知分配 →
  handoff_save 幂等 → 真实会话使 sessions=1 → kill→lost→join 拒→同端口重启
  →重新注册→join 恢复。测试自身用 `mz_live_a/b` 端口24710-24713，与图形脚本的
  `vado_gris_a/b` 不抢注册表记录。
- **双客户端图形 E2E（真实 Godot）**（`scripts/m6_zone_switch_e2e.sh`）：
  compose 起 Nakama（--build 新 RPC）+ Zone A（24700/24701，m3 同款 npc/fortress
  切片）+ Zone B（24702/24703，dummy）→ 跑上面的控制面 live 测试 → 两个真实
  Godot 客户端（都 `--zone=vado_gris_a`）走完整 m3 旅程（fortress/progression/
  quest/reconnect）→ 双方执行 `_run_zone_switch_phase`（save 屏障、双回滚探针、
  A→B 切换、切后状态比对、attacker 切后战斗、peer 互证）→ 报告/日志//status
  快照/截图落 `test-results/m6-zone-switch/`（git 忽略），grep 全部报告键。
- **报告键**（`e2e_driver` `_base_report`，两角色均带）：`handoff_dup`、
  `zone_switched`、`zone_switch_target`、`zone_switch_state_match`、
  `zone_switch_rollback`、`zone_switch_combat`（仅 attacker）、`zone_switch_peer`；
  单 zone 运行时除 `zone_switch_target` 空串外全部 false（跳过不误报）。
- **Godot 全套回归**：4 分片基线 3,479（与切换改动无关的既有套件）。

## 5. 明确不做（防过度宣称）

聊天/队伍/好友、任务完整目标类型与编辑器、完整装备系统、崩溃恢复 UI、
FortressPersistence、**大规模自动扩缩**、Zone 间直连/实体迁移/状态转发、
channel 池与 LastZoneID 回访策略、lease/seq 保存协议与平台 claim 事务、
zone fence（失联拒新）、session transfer API、跨区组队/交易、
`arrival` 到达点与 `FLAG_HANDOFF`、多于两个 Zone 的编排。**两个本地 Zone
的切换不是完整 MMO 分片系统。**

## 6. M6-1A（2026-12-17）：回执收紧、玩家手动切区与失败矩阵

承接 M6-1（本文档 §1–4），把切区从"E2E 驱动编排的能力"变成**普通玩家
可用的功能**，并修掉 handoff_save 回执的重放分歧。TickFire **v0.4.0 零改动**
（未发现需要框架侧修复的通用缺口）。验收证据见根目录 TEST_RESULTS.md §M6-1A。

### 6.1 handoff_save 不可变回执（nakama-server/zone_control.go）

- 首次 save_id：`HandoffReceipt{save_id, from_zone, level, xp_total, gold,
  quests_active, quests_completed, updated_at}` 与角色**同一存储版本**提交
  （新字段 `handoff_receipts`，与旧 `handoff_saves` 同步限8条、`omitempty`
  兼容旧数据）。
- 重放：**只读**返回存储回执（`duplicate=true`，业务字段逐项相同、零写库）；
  当前状态（延迟到账的金币等）绝不进入回执。相同 save_id 换 from_zone →
  gRPC 9；旧数据有 ID 无快照 → gRPC 9（不伪造）；窗口外 ID = 新保存。
- 复现→修复证据：`test-results/handoff-receipt/before_fix.txt`（金币0→重放
  变7 + 额外写库）→ `after_fix.txt`（8项全绿：重放只读、并发同键恰好一次
  提交、OCC 冲突重读、重启读回、8条窗口边界、延迟奖励四断言）。

### 6.2 共享切区流程与玩家入口（godot-client）

```
ZoneSwitchFlow（scripts/client/zone_switch_flow.gd）——菜单与 E2E 同一路径：
  begin_flow（操作序号，同一时刻一次切换；过期 op 的 begin/await 一律作废）
  → save_barrier（同 save_id 两次回执逐字段相同，含 updated_at）
  → list_zones（派生 current/full/switchable）
  → request_ticket → begin_switch → await_switch（20s 超时→abort 回滚）
  → 阶段信号 saving/ticket/switching/done/failed
ZoneMenu（ui/zone_menu.gd，Esc 菜单 "Zone switch" 入口）：
  当前区 + 每区 id/在线数/容量/状态（live/draining/lost/full，自/满/停/失联禁用）
  + 逐行切换按钮（忙碌期全部禁用，双击只触发一次）+ 阶段反馈文案；
  失败且旧区也死（客户端状态死 或 注册表非 live）→ "Retry"（重新登录：
  注册表判定后去掉死区 pin 再分配）/ "Back"（返回选区）入口。
OnlineMain：WELCOME 后无法加载目标区=中止切换并恢复旧会话与 zone_id
  （不再整会话 _fail）；旧会话释放回调绑定实例（2s 兜底定时器/迟到
  disconnected 不会误删下一次切换的旧会话）；自动重连补可见"连接中"提示。
ZoneStateCompare（zone_state_compare.gd）：完整业务内容比对
  （character_id/level/xp/gold/bag + 每件物品 uid/def/count/container/slot/
  bound + 装备映射 + 每任务 quest_id/state/progress/complete），快照带
  ok/error 通道——查询失败绝不等于"空且一致"；反例测试锁定同数量换装备位、
  同任务 ID 改进度两类差异。
```

### 6.3 验收矩阵（真实客户端）

- `scripts/m6_zone_switch_e2e.sh`（回归增强）：双客户端 A→B **→A 往返**——
  attacker 忙碌守卫实测拒绝第二次 begin、日 commission 在切换窗口内到账
  （回执保持到账前值、状态差恰为 claim 数字）、`10b_zone_return.png`；
  observer 先看到同伴离开 B（`zone_switch_return_peer_left`）再一同回 A。
- `scripts/m6_handoff_matrix_e2e.sh`（新，角色 `switchfail`）：四条失败路径
  ——目标满（join_zone 码8）、目标失联（kill→lost→码14）、目标区客户端无法
  加载（WELCOME 后中止回滚）、黑盒端点+**切换窗口内杀死旧区**（注册表判死后
  走重新登录入口落到存活区）。票据翻转 REJECT 由 m6 主脚本的回滚探针覆盖。
- `scripts/m6_manual_switch.sh`（新，`--menu-probe`）：**不带 E2E 角色**的
  普通客户端，MenuProbe 只用输入事件（Esc、指针点击、键盘回退）走真实菜单
  完成 A→B→A，逐步截图（02_*_menu / 03_*_zone_list / 04_*_switching /
  05_*_result / 06_*_moved）+ 报告。
- Go 侧：`E2E_ZONE_ID` 让外部 bot 为矩阵占用限员区；`switchfail` 报告键
  `switch_fail_{ok,reason,code,session_usable,relogin,zone_before,zone_after}`。

### 6.4 边界（沿用 §5，M6-1A 未改变）

仍是两个本地 Zone 的客户端驱动切区，不是完整 MMO 分片系统；切换窗口内的
短暂双会话与进程中断由会话超时/重连收敛；回执只证明 Nakama 已提交的数据，
不证明旧 Zone 后台奖励队列已清空（延迟到账用例单独断言）。
