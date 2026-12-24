# TickFire v0.6.0 技术评审：事件批量编码与批量确认

> 状态：**提案 / 仅评审文档，不修改 TickFire**。M7-04 保持 TickFire `github.com/tangfire/tickfire v0.5.1` 只读；本文件用于决定是否在独立 TickFire 仓库开发 v0.6.0。
> 关联证据：`test-results/m7-04/<run-id>/B/`（64 客户端 random/burst/stagger 诊断、逐 tick wire 分解）、`test-results/m7-03/20261223-224424/C/npc_64_diag1024_60s/`（M7-03 基线）、`TICKFIRE_GAP_APPENDIX_M7.md`。

## 1. 问题与 v0.5.1 基线

M7-03/M7-04 持续 NPC 64 客户端场景（6 个 Hollow Guard，HP12000，respawn 4s，北院连通区；真实 UDP 64 客户端混合剑弓）暴露两类压力：

- **4 个超预算 tick**（1045/2406/3432/3575）：同 tick 诊断 `activity_span` 18.71/22.77/26.04/17.38ms，其中 transport.Send 循环 16.61/20.33/23.71/15.70ms（约 89–91%），单次 Send 0.09–0.21ms；tick3432 `activity=26.04ms` ↔ TickFire `max=26.16ms`。游戏/Adapter 仅 0.6–1.4ms、snapshot prep 0.2–0.4ms、最大未观测 gap ≤0.20ms。
- **control 队列丢弃**：普通 `ControlDrops` 448–1472 次/60s，`ControlDropsCritical=0`（关键 AUTH/READY/LEAVE 未丢）；`events_dropped=0`、快照 30.00Hz、客户端 30Hz 快照全部到达。

v0.5.1 冻结语义（`zone/actor.go`）：

- 每个世界事件按 session 逐个调用 `enqueueEvent` → `sendEvent`：`MsgEvent(0x12)`，26B Header + event 载荷。
- 每个 event 分配 per-session `Seq`，`pendingEvts` 按 session 顺序追加；`retransmitEvents` 每 `EventRetransmitTicks=6`（100ms）重发，最多 `EventMaxSends=30`（约 3s），超限 `events_dropped`。
- 客户端每收到一个 `MsgEvent`（含重传）回一个 `MsgEventAck(0x13)`；`ReadLoop` 把 ACK 送入容量 1024 的 `controlCh`，`drainControl` 每 tick 最多 `ControlDrainMax=256` 条；满则 `ControlDrops++`（ACK/Ping/未知控制），`EventsAcked` 仅按被精确匹配的 seq 计数。
- 结果：64 客户端 × 一次世界事件 = 64 个 UDP 包 + 最多 64 个 ACK；一个 tick 突发 28 个世界事件时，1856 次 UDP Send（1792 event + 64 snapshot）→ 客户端下一 tick 可能回 ~1792 个 ACK，超过 `controlCh`/drain 预算，导致普通 control drop。

M7-04 应用侧核查与实测（64 客户端 60s 诊断，`test-results/m7-04/20261224-130754/B/`）：

- 逐 tick 线缆诊断（`/debug/tick-diag` 的 `wire` 段）显示 `event_first_sends = drained_by_kind 总数 × in-world recipients`：random 轮首发送 291392 = drained 4553 × 64，重传 0；burst 轮首发送 310208 = drained 4847 × 64，重传 237973 == loadbot 重复事件 237973 == 额外接收 237973；stagger 轮首发送 293120 = drained 4580 × 64，重传 128 == 重复 128。**未发现应用侧重复广播**；首发送与重传已分开计数，ACK 到达 291392/548181/293248 与客户端实际回 ACK 一致（`acks_in`，旧版 `events_acked` 不含重复 ACK）。
- 普通 64 客户端场景主要事件为箭矢 SPAWN/DESPAWN 与 HIT（random drained：spawn 1617/despawn 1618/hit 1114/death 69/kill 69/respawn 66；burst 首发送：spawn 100544/despawn 100416/hit 78912/death 9792/kill 9792/respawn 10752）；每 tick 事件数在弓箭齐射/技能相位重合时集中，事件数×客户端数线性放大发送调用。
- 三种射击相位对照（同一 64 客户端、6 NPC、60s 夹具）：
  - **random**（错开填充，接近常规）：**PASS**，over=0，control_drops=0，critical=0；首发送 291392/重传 0；`send_calls` event 291392 + snapshot_part 230592；max_send_calls/tick 2558、max_first/tick 2500；TickFire p50/p95/p99/max=2275/5215/7397/12396µs；窗口内慢 tick 98（如 tick3660 activity 12.53ms、send 10.24ms、1024 次调用），尚未超 16.67ms 预算。
  - **burst**（所有客户端同 tick 齐射）：**FAIL**，over=117，control_drops=237973，critical=0；首发送 310208/重传 237973（重传字节 12553495）；`send_calls` event 548181 + snapshot 229824；max_send_calls/tick 8448、max_first 8384、max_retransmit 7360；TickFire p50/p95/p99/max=1597/13269/28747/79326µs，快照 29.92Hz；重传与 ACK 洪泛形成反馈放大（control 队列丢弃 ACK → 100ms 后重传 → 每副本再回 ACK）。
  - **stagger**（按客户端均匀错开）：**FAIL**，over=1，control_drops=128，critical=0；首发送 293120/重传 128；TickFire p50/p95/p99/max=2838/6068/8438/16792µs，30.00Hz。
  - 结论：64 客户端严格 `over_budget_zero`/`control_drops_zero` 在 burst/stagger 均 FAIL，random 仅代表常规相位下通过；不因 random 通过而放宽整体结论，也不因 burst 失败归咎于应用重复广播。
- 应用侧无法在不改变协议/客户端表现的前提下合并/丢弃事件（每个 SPAWN/DESPAWN/HIT 都被 Godot 客户端消费）；本轮不做“增大队列/降低负载/少发事件/关可靠”的表面修补，保留 64 客户端严格 `over_budget_zero`/`control_drops_zero` 的失败证据。若要在 64 客户端（尤其 burst）满足严格预算，需要框架层事件批量编码与批量确认。
- 观测缺口：TickFire v0.5.1 只导出 `ControlDrops` 总数，不区分被丢弃的非关键控制消息类型（ACK/Ping/未知），无法从 Zone 侧证明 237973 次丢弃全部为事件 ACK；已通过“重传数==客户端重复事件数==ACK 入站数与事件到达数一致”间接验证，v0.6 建议按类型细分控制丢包计数。

## 2. v0.6.0 目标与非目标

目标：

1. 在保持每事件可靠性与顺序语义的前提下，将同一 tick 对同一 session 的多事件合并到少量 UDP 数据报，显著降低 Send 调用和每事件 Header 开销，从而压低 `tick` 发送耗时。
2. 支持批量 ACK，把每 tick 的 ACK 控制消息数量从“事件数 × 客户端数”降到“每客户端每批 1 条”，消除 v0.5.1 `controlCh` 溢出的主因。
3. 提供 v3 老客户端透明回退；v3 与 v4 客户端可共存同一 Zone。
4. 保持 TickFire 单写者 tick、固定 Tick、无阻塞 IO 边界；不改变 Eldmark 游戏规则/事件含义。

非目标：不修改可靠性模型为不可靠；不引入 per-event 压缩算法（可选 zstd 留后续）；不改变快照分片协议；不改变 Nakama 控制面 RPC；不把 TickFire 改造成通用消息总线；v0.6 不承诺跨版本回放字节兼容（只保证 v3 客户端在线兼容）。

## 3. 建议协议扩展

### 3.1 新消息类型

- `MsgEventBatch = 0x15`（Zone → Client）：一次发送同一 session 的一个或多个 `protocol.Event`。
- `MsgEventAckBatch = 0x16`（Client → Zone）：确认一个 batch 内的所有事件 seq（或显式 seq 列表）。

Header 复用 v0.5.1 既有 26B 布局（`Magic/Version/Type/Flags/SessionID/Sequence/Ack/AckBits`），不改变 Header 格式；协议版本通过 Header.Version 协商（见 §7）。

`MsgEventBatch` payload 建议：

```
u8  count                      // 1..MaxBatchEvents
repeat count:
  u32 seq                      // 保留 per-session 稳定事件序号
  u32 tick
  u8  kind                     // 与 v0.5.1 EventKind 相同
  ... 原有 Event 载荷           // HIT/DEATH/KILL/RESPAWN/SPAWN/DESPAWN 布局不变
```

可选优化：若同一 batch 中 seq 连续，payload 可用 `u32 firstSeq + count` 省略逐事件 seq；但首批建议**每事件显式携带 seq**（便于选择性丢包/乱序/跨 tick 重传与调试），后续再评估压缩。

`MsgEventAckBatch` payload 建议：

```
u8  count                      // 1..MaxAckBatch（≤128）
repeat count: u32 seq
```

或等价的 `(firstSeq, bitmap)` 形式；推荐首批用显式 seq 列表（实现简单、wrap-safe、可表达乱序/空洞重传确认）。单条 ACKBatch 不跨数据报丢包语义：若 ACKBatch 包丢失，服务端未收到任何确认，事件按 v0.5.1 重传规则重发（见 §5）。

### 3.2 MTU 与最大事件数量

- `protocol.MaxDatagram = 1200` 保持不变；安全装配约束：`HeaderSize(26) + batch header(1 count) + Σ eventRecordBytes ≤ 1200`。
- 定义 `MaxBatchEvents = 64`（count u8 上限内的保守值；实际按编码字节上限提前切批）；定义 `SafeEventBytes = MaxDatagram - HeaderSize - 1 = 1173`。
- 单个事件编码超过 `SafeEventBytes`（例如超长名字）时，该事件单独走旧 `MsgEvent` 发送并计入 `oversize_single_events` 指标，不截断、不丢事件。
- 编码器提供 `EncodedEventSize(ev) / EncodeEventBatchPayload` 保证不越 MTU；任何 batch 编码失败不发送半包，事件保留在 pending 队列并计入错误指标（不静默丢失）。

### 3.3 事件序号、顺序与重传

- 每个 session 的 `nextEventSeq` 语义保持不变（uint32、跳过 0、wrap 安全）；事件 append 到 `pendingEvts` 的顺序即世界事件顺序。
- `enqueueEvent` 把事件加入 pending 后不立即单发，而是按 session 聚合到本 tick 的 batch（`flushEventBatches(tick)`）；batch 内事件按 seq/append 顺序，客户端 playout buffer 仍按 seq 顺序交付应用，保持现有 `_next_event_seq` 与 skip-gap 语义。
- **分批发送**：对每个 session，将本 tick 新事件按 `MaxBatchEvents` 与 `SafeEventBytes` 贪心切批；每批一个 `MsgEventBatch`；同一个事件只在一个首批包中（不会跨批重复首发送）。
- **重传**：沿用 per-event `sentTick`/`sends` 记录，但重传时同样按 session 聚合为 `MsgEventBatch`（可能包含不同 tick 的旧 seq）；`EventRetransmitTicks=6`、`EventMaxSends=30` 默认保持；重传批对事件顺序无额外要求（playout 按 seq 排序），客户端对重复 seq 去重并重发 ACK。
- **选择性确认**：服务端 `handleEventAckBatch` 精确匹配 pending 中每个 seq 并删除；未知/重复/已过期 seq 幂等忽略；`EventsAcked` 按实际删除的唯一条目计数（不因重复 ACK 重复计数）。继续接受旧 `MsgEventAck`（单 seq），便于迁移/混合场景。
- **混合事件类型**：一批可含不同 kind；客户端按顺序 `_deliver_event_dict`/playout；SPAWN 的 recipient-self flag 仍在 per-session 复制时设置（与 v0.5.1 相同）。

### 3.4 逐事件 ACK 与批量 ACK 兼容性

- v0.5.1 语义是“每到达一个 MsgEvent 就 ACK 该 seq（含重传副本）”；v0.6 的 v4 客户端对 `MsgEventBatch` 内**每个收到的事件 seq** 回一个 `MsgEventAckBatch`（同一数据报内的 seq 合并为一条控制消息；重传副本也包含在当次 ACKBatch 中）。因此：
  - 语义等价：每个实际收到的事件（含重传副本）仍被确认；没有“整批一个 bit”导致部分丢包无法确认的问题（UDP 数据报要么整包到达要么丢失）。
  - 若客户端收到一个已交付 seq 的重传（乱序/ACK 丢失），仍发送 ACKBatch；服务端按精确 seq 匹配，幂等。
  - 可配置：v4 客户端对小于阈值（如 1 个事件）的批次仍可发单个 ACK 或 ACKBatch（建议统一 ACKBatch 简化；服务端同时支持 `MsgEventAck` 与 `MsgEventAckBatch`）。
  - 指标分离：`EventsAcked`（唯一事件确认数）、`EventAckMessages`（单 ACK 数）、`EventAckBatchMessages`（批 ACK 数）、`EventsAckedInBatches`、`ControlDrops`、`ControlDropsCritical` 分开导出；旧 v3 客户端仍走单 ACK 路径。

若希望进一步减少控制消息，可把 ACK 合并延迟到每 2 tick（仍 ≤100ms）；但首批建议**收到即发一个 ACKBatch/批**，保持“ACK 丢失由重传+重 ACK 恢复”的现有可靠性证明，不引入额外等待。

### 3.5 发送队列与背压

- 每 session pending 事件保留顺序队列；新增明确上限：`MaxPendingEventsPerSession`（默认 2048）与 `MaxPendingBytesPerSession`（默认 256 KiB，按 `EventWireSize` 估算），超限策略必须定义且可观测：
  - 建议：超限时拒绝新入队（不丢既有可靠事件）并计 `EventsQueueRejected`；若持续超限达到阈值，断开该 session（`KickOverflow`，防止内存无限增长），UI 可重连；
  - 不回退到“静默丢事件”；`events_dropped` 仍在超过 `EventMaxSends` 时计数（语义不变）。
- 每 tick 发送预算：单 session 最多发送/重传 batch 数配额（如 `MaxBatchesPerTickPerSession = 4`，避免一次 tick 编码无限 pending），超出留到下一 tick；新增 `EventBatchDeferred` 指标。默认 64 事件/批 ×4 批/tick 足以覆盖当前游戏事件率；若 pending 积压，优先按 seq 顺序发送，避免饥饿。
- `controlCh` 背压：v0.6 除 batch ACK 外，建议把 `ControlDrainMax` 与 `ControlQueueSize` 改为可配置但默认保持兼容值（1024/256）；不通过简单增大队列掩盖问题。批量 ACK 后每客户端每 tick 最多 1 条 ACK 控制消息（64 客户端 ≈64 条/tick），远低于 drain 256；若未来多事件多批仍超，可按 session 合并 ACK seq 列表。

### 3.6 兼容性与老客户端回退

- **协议版本**：wire `Header.Version` 升至 4；`ReadLoop` 在 AUTH 阶段接受 Version 3 或 4（非法版本仍 `RejectVersion`/bad datagram），session 记录 `negotiatedVersion`。WELCOME/REJECT 等响应使用 session 的协商版本；v3 session 后续只收 v3 `MsgEvent`/`MsgSnapshot`；v4 session 收 `MsgEventBatch`/`MsgEventAckBatch`（以及不变快照格式）。
- **v3 客户端**：完全走既有逐事件发送/单 ACK 路径，不需要升级即可连接；性能保持 v0.5.1 基线，不因 v4 代码路径改变字节/时序。
- **v4 客户端**：`GoZoneTransport` 新增 `_on_event_batch`，将 batch 内事件依次 ACKBatch + 走现有 `_event_buffer`/playout；收到 v3 单事件仍兼容（混合/回退）；按 WELCOME/协商版本决定 ACK 形式或同时支持单/批 ACK 接收。
- **快照/输入/其他消息**：MsgSnapshot/MsgSnapshotPart/MsgInputBatch/Auth/Welcome/Reject/Ready/Leave/Ping/Pong 布局不变；`MaxDatagram` 仍 1200；v3/v4 快照可互通。
- **黄金/回滚**：保留 v3 协议 fixture/测试；v4 新消息 golden vectors 提交到 TickFire；Eldmark 侧同时保留 v3 回退开关（客户端/Zone 配置可强制 v3 做 A/B）。

### 3.7 指标与可观测性

新增/区分指标（TickFire Metrics + Eldmark `/metrics`）：

- `tickfire_zone_event_batches_sent`、`event_batch_events_sent`、`event_batch_bytes_sent`、`event_batch_encode_errors`、`event_batch_oversize_single`、`event_batch_deferred`；
- `tickfire_zone_event_first_sends` / `event_retransmit_sends`（按事件计数，非仅批次数）；
- `tickfire_zone_event_ack_messages` / `event_ack_batch_messages` / `event_acks_in_batches`；
- `tickfire_zone_events_queue_rejected`、`kick_overflow`；
- 现有 `EventsSent/EventsAcked/EventsDropped/ControlDrops/ControlDropsCritical` 语义保持并单列 v3/v4。
- 逐 tick 诊断扩展（Eldmark 已有 wire 分解）增加 batch 数/批内事件数/ACK 批数，便于同 tick 归因。

## 4. TickFire v0.6.0 实现切分（评审后执行）

1. `protocol`：新增 `MsgEventBatch=0x15`、`MsgEventAckBatch=0x16`，编码/解码、最大事件/MTU 校验、golden vectors；`Version` 协商策略与 `DecodeHeader` 可选版本白名单。
2. `zone.Session`：记录协商版本、batch 相关队列/计数；pending 上限与拒绝/踢出路径。
3. `zone.Actor`：`fanoutEvents` 改为 per-tick per-session 收集→`flushEventBatches`；`retransmitEvents` 分批；`handleEventAckBatch`；`drainControl`/`pushControl` 接收新 ACK 类型且计入 non-critical；指标导出。
4. `zone.Metrics`：新增批次/ACK/拒绝指标，保持旧字段兼容。
5. `protocol` 文档 + `architecture/IMPLEMENTATION_GAP.md` 更新；不修改 v3 消息布局。
6. Eldmark 适配（独立仓库提交）：`godot-client/scripts/client/net/go_zone_transport.gd` 处理批次解码/ACKBatch；保持 `GoZoneTransport` 测试与全量 Godot 回归；Go Zone `-tick-diag` wire 分类区分 batch；验收脚本新增 v4 场景与 v3 回退对照。

## 5. 测试与性能基线

TickFire 单元/协议测试（v0.6）：

- 编解码往返/MTU 边界：0/1/2/63/64/65 事件；混合 HIT/SPAWN/DESPAWN/SPAWN 长名；恰好 1200B 与超限切分；oversize 单发。
- ACK/重传：单事件 ACK 与 ACKBatch 混合；重复/乱序/未知/wrap seq；丢带 ACK 后重传直至 ack；选择性丢一个事件后仅重传该 seq；ACKBatch 丢失后完整重传；EventMaxSends 丢弃计数；events_dropped 语义不变。
- 顺序：同一批内 seq 顺序、跨批/重传乱序到达客户端 playout 顺序；v3/v4 session 共存同 Zone（v3 收 MsgEvent，v4 收 MsgEventBatch）。
- 队列/背压：MaxPendingEvents/Bytes 拒绝与 KickOverflow；每 tick batch 配额延迟与恢复；无静默丢事件。
- 兼容性：v3 客户端连接/快照/事件/ACK 全回归；header version 非法拒绝；Welcome/Reject 版本协商。

性能基线（固定机器同配置，Windows 10.0.26100 i7-13650HX，Go 1.23.2；对比 M7-04 64 客户端持续 NPC 60s）：

| 指标 | v0.5.1 基线（M7-04 复测，64 客户端 60s 诊断） | v0.6 目标（验证后填写） |
|---|---|---|
| 64 客户端 Send calls / tick max | random 2558（event 2500+snapshot）、burst 8448（首发送 8384+重传 7360 重叠）、stagger 2509 | 预期 ≤ 2×clients + snapshot（每 session 1 批+分片），目标 ≤ 192 |
| 64 客户端 Send 耗时 / 超预算 tick | random over=0（慢 tick send 10.24ms/1024 调用）；burst over=117（TickFire max 79.3ms）；stagger over=1 | 目标 over_budget=0（≤16.67ms，含余量） |
| 普通 ControlDrops / critical | random 0/0、burst 237973/0、stagger 128/0 | 目标 0 / 0（ACKBatch ≤64/tick） |
| 首发送/重传/扇出 | random first 291392/retx 0；burst first 310208/retx 237973；stagger first 293120/retx 128；first == drained×64，无应用重复广播 | 首发送事件计数不变；batch bytes 降 26B Header/event |
| 快照/事件/业务指标 | 30.00/29.92/30.00Hz、events_dropped=0、NPC 6/6 存活+交战、临界控制丢弃 0 | 不退化 |
| 真实 16 客户端 610s | v0.5.1 优化前诊断（`B/npc_16_610s_diag`）：事件 195600 全 ACK、重传 0、ACK 入站 195600、events_dropped=0、control_drops/critical=0；TickFire p50/p95/p99/max=600/1739/6832/49241µs，over=30（仅 6 个直接对应 A* 预算搜索 16–32ms，其余为宿主调度/单次 UDP Send 20ms 等脉冲，非逐事件发送瓶颈；send 调用 max 216/tick）。loadbot tick 同步修正 + 有界寻路退避后的终态复测见 `test-results/m7-04/<run>/SUMMARY.md` | 不退化、严格断言 |

验收门槛：v0.6 实现后，同一 64 客户端随机/集中/错峰三轮与 16 客户端 610s 复测；**不得以放宽 `over_budget_zero`、`control_drops_zero`、减少事件/目标/降低频率换绿**；若 batch 仍不能解决，保留 v0.5.1 失败结论并继续定位。M7-04 不改 TickFire、不做未经实现验证的“预期通过”声明。

## 6. Eldmark 客户端适配范围

- **必须适配**：`godot-client/scripts/client/net/go_zone_transport.gd`（`_handle_datagram` 分发 `MSG_EVENT_BATCH=0x15`；`_on_event_batch` 解码逐事件；ACKBatch 发送；发送时 `_send_event_ack` 或新增 `_send_event_ack_batch`；保持 `GoProtocol` 常量/编码与 `NetMessages` 转换；`event_apply_gaps`/playout 语义不变）。
- **需要测试**：`test_go_transport_event_order.gd`、`test_go_transport_snapshot_path.gd`、`test_go_combat_d.gd`、`test_go_transport_npc.gd`，新增 batch 乱序/重复/丢包/ACKBatch 丢失/混合 v3 回退测试；全量 Godot 分片回归（`m7_godot_full_regression.sh`）在受支持平台重跑。
- **不需要改**：游戏玩法脚本、场景、预测/插值、HUD/动画、Nakama 控制面、存档格式、`NetClient` 输入/快照路径（batch 只在事件接收/ACK 层扩展）；`m7_local_zone_probe`/loadbot 增加 v4 选项用于验收。
- **版本标识**：客户端/服务端记录 negotiated protocol version（v3/v4）、TickFire commit/tag（v0.6.0）与 Godot 版本；README/验收摘要注明 v3 回退与 v4 默认策略；v4 上线前保留强制 v3 开关。

## 7. 结论与建议

- **本轮（M7-04）**：不修改 TickFire；64 客户端严格 `over_budget_zero` / `control_drops_zero` 在 burst（117/237973）与 stagger（1/128）FAIL，random 相位 0/0 通过但不足以覆盖集中齐射；根因证据为同一 tick 诊断（Send 循环占 activity 约 90%，burst 时重传反馈放大），非 GC/锁/调度，应用侧无重复广播、loadbot 与正式 Godot 客户端 ACK 行为一致（每个到达事件含重传都回 ACK）；Eldmark 侧完成逐 tick/窗口事件扇出、批次/首重传/ACK/入站 wires 观测与 `ControlDropsCritical` 分离。
- **建议**：在独立 TickFire 仓库按本提案实现 v0.6.0 并以本文测试/性能门槛评审；批准前不合并/不发布；v0.6 验证通过后，Eldmark 在同批提交中适配客户端 v4 与 v3 回退，重新执行 16/32/64 60s 与 16 610s 全套严格断言，再更新容量声明。
