# TickFire 只读差距与兼容性附录（M7-01）

> 范围：仅阅读与对比，不修改 TickFire 仓库或其 main/v0.5.1 标签。Eldmark module 依赖 `github.com/tangfire/tickfire v0.5.1`，无 `replace`/`go.work`；Go 侧验证使用 v0.5.1 与已有 module cache。

## 1. 版本基线与 README 差异

- 任务书基线：TickFire `main` 与 `v0.5.1` 指向 `7122d83`；Eldmark `go.mod` 固定 `v0.5.1`。
- TickFire README 中仍保留 **v0.2.0 时期示例/描述**（简单 Zone/协议示例、旧 local replace 用法等），实际 v0.5.1 已包含：sharded snapshot（`MsgSnapshotPart`/assembler）、逐事件 ACK/重传/去重、`zone.JoinEvents` 定向入场名册、事件序列/ack、每会话控制队列与指标等。读 README 示例时应以 `go doc`/v0.5.1 源码为准，不能把 README 版本号当成当前 API 版本。
- Eldmark 代码对 v0.5.1 的使用方式：`zone.Actor` + `zone.Game`/`zone.TickVerifier` 接口（Eldmark 适配器）、`transport.ListenUDP`、`protocol` 快照/事件结构、`zone.Metrics`、`testkit/netsim`（测试用）；没有依赖本地路径或修改过的 fork。

## 2. Eldmark 当前依赖的 v0.5.1 能力（已验证）

- 固定 Tick actor、输入队列/lead 窗口/替代输入、单写者 Step。
- UDP 传输与 DRAFT v1 二进制协议、快照分片与客户端/机器人 assembler、事件 seq/ACK/重传/去重/有序交付。
- 事件类型覆盖 Eldmark 需要的 SPAWN/DESPAWN/HIT/DEATH/KILL/RESPAWN 等；`EntityRecord` 的 `action` 字节可承载远端动作机字节。
- `Metrics.Report` 提供 tick 分位数、零样本、超预算、lag resets、快照/事件/输入/控制队列丢弃等；`ResetTickPercentiles`/`SetTickWindow` 支持窗口统计。

## 3. 只读审计发现的框架能力缺口（Eldmark 侧以兼容桥接/文档处理，未改框架）

1. **事件种类/字段不足（冻结协议）**
   - 无 `STATUS`/`HEAL`/投射物专用事件。Eldmark 现状：箭矢复用 `SPAWN("arrow")` / `DESPAWN(reason 4/5)`，Godot transport 合成原协议 PROJECTILE 事件；`bow_slowing_shot` 从权威 HIT attack id 合成 slowed STATUS；药水回复/其它 Buff/Debuff 在 Godot 侧无权威事件可还原。
   - 箭矢 SPAWN 不带 owner/velocity/projectile_def/source/volley_index/harmless；Eldmark 用最近 snapshot 位置/动作字节+推断武器估算，HIT/DESPAWN 仍权威；精确回放需扩展字段（建议在服务端协议预留兼容扩展字段，不侵占保留位）。
   - `OwnState.Action` 仅 legacy 0/1（NONE/LIGHT），无 weapon/alt_weapon、stamina、cooldowns、charges、movement effects、完整 action_id/phase；Godot 在 Go 模式下只能保留本地预测字段做估计 UI，服务端权威显示需扩展 OwnState 或等价事件。
2. **可观测性缺口**
   - 无直接的事件重传次数（retransmits）计数器；现有 `EventsSent/EventsAcked/EventsDropped` 不能直接区分首发送达与重传次数。Eldmark 报告中以 `EventsAcked/EventsDropped/ControlDrops`、快照 parts/sharded、机器人 received/sent 比例近似，未伪造 retransmit 数字。
   - TickFire `Report` 的 tick 分位数使用 `time.Now()`；在 Windows 上亚毫秒 tick 会被记为 0（`TickZeroSamples` 接近窗口 tick 数）。Eldmark 增加 Adapter 级高分辨率 `game_tick`（QPC/`monotonicNanos`），并在报告中与 TickFire 分位数分列；这是消费者侧补偿，不改变框架。
   - 无按会话输入队列深度/事件队列字节数的分位数/水位指标（仅累计丢弃/覆盖）；容量分析只能结合外部测试。
3. **协议/版本能力**
   - v0.5.1 没有面向游戏自定义事件/快照字段的通用扩展协商机制（Eldmark 用既有 SPAWN/DESPAWN 兼容字段 + 版本号 v3，且不改 TickFire）；若未来需要 STATUS/HEAL/投射物/OwnState 扩展，需框架提供向后兼容能力协商与 golden 测试入口，并保留 v0.5.1 回退行为。
   - README/文档版本示例与 v0.5.1 源码存在漂移（见 §1），建议框架侧更新 README 版本与示例，补充能力矩阵（快照分片/事件 ACK/JoinEvents/metrics 时钟差异）。

## 4. 兼容性结论与建议

- Eldmark 不要求修改 TickFire 即可完成本轮离线功能与测试；所有缺口均以“兼容桥接 + 明确估计/预测标注 + 最小协议扩展设计/测试 + 文档”处理，未欺骗性宣称权威显示。
- 后续若恢复框架演进，建议优先顺序：
  1. 可选的自定义事件类型/字段（保留现有 v0.5.1 行为与回退）；
  2. OwnState 可选项（武器/体力/冷却/完整动作字节/charges），客户端按能力协商启用；
  3. 事件重传/队列水位指标与时钟参数（允许注入高分辨率时钟）；
  4. 更新 README 至 v0.5.1 并附版本兼容矩阵。
- 以上仅为只读建议，本轮未修改 TickFire 任何文件或标签。
