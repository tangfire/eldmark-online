# 模拟实现策略与误差处理（Go Zone ↔ Godot 客户端预测）

本文件记录 Go 服务端模拟与 Godot 客户端预测的一致性策略、实测数据和接受的误差。
movement.go、trajectory_test.go 与 TEST_RESULTS.md 引用本文件。

## 策略 B：简化碰撞 + 有界预测校正（当前实现）

Go Zone 不运行 Godot CharacterBody3D。当前采用：

- **地面高度必须对齐真实地图**（2026-12-14 修正）：vado_gris 的 Terrain3D 实测高度——
  堡垒内院是 y=10.14–10.26 的平台（±20 m 内），外圈草地 y≈5.2，出生点标记 y=6.25，
  塔的碰撞只存在于 y>12。Go Zone 早期把一切放在 y=0（策略 B 的最初实现），导致
  实体和相机位于地形表面以下 5–10 m：地面背面被剔除成灰空、客户端物理与服务器
  权威 y=0 每个快照互相拉扯（实测 corrections 100–235/局）。现用
  `game.VadoCourtyard()`（FloorY=10.2、±16 m 保持在平台上）+ `game.VadoSpawns()`/
  `VadoDummyPos()`（y=10.2）；`Arena.FloorY` 参数化，单测仍用 y=0 的
  `DefaultArena()`。轨迹一致性测试的世界同样在 y=0，两端一致，不受影响。
- **碰撞**：平地（y=FloorY）+ 轴对齐边界墙，不做三角网格/斜坡/场景 prop 碰撞
  （塔、栅栏等 fort 碰撞未建模：玩家可穿过塔基范围，属已知简化）。
  Godot 引擎物理的 floor snap 语义在 Go 侧显式复刻：
  `computeGrounded` 只在「上一 tick 仍在地面」时按 `FloorSnap=0.35 m` 吸附
  （台阶下沿），跳跃滞空中途绝不吸附——无条件吸附会让跳跃提前最多 0.35 m 落地
  （轨迹测试曾实测提前 3 tick / 0.34 m，已修复）。
- **权威与校正**：服务端权威决定移动合法性、命中与伤害；客户端 `ClientPrediction`
  以服务器状态回滚重放 pending inputs，误差超过阈值时经 `CorrectionSmoother`
  平滑吸收。**不追求逐位一致，追求有界误差**：单次校正距离阈值
  `CORRECTION_REPORT_DISTANCE = 0.001 m`，超过即计入 `corrections` 指标
  （图形 E2E 报告 `corrections` 字段实测记录；高度对齐后应接近 0）。
- **不声称** GDScript↔Go 轨迹逐位相同；也未把该策略外推到未实现的斜坡/碰撞体
  （未迁移内容见 PROGRESS.md 边界清单）。

## 跨语言轨迹一致性（已实测）

固定输入轨迹黄金测试，两端回放同一份 795 tick 输入（`tests/fixtures/`）：

- 输入：`godot-client/tests/fixtures/trajectory_v1.inputs.json`
  （Go 生成器 `internal/game/trajectory_test.go -update-inputs`，
  含跑动/转身/横移/后退/冲刺/跳跃/斜向/ yaw 环绕边界）。
- Godot 侧真值：`godot --headless --path godot-client -s res://tools/dump_trajectory.gd`
  ——用**真实的** `PlayerCharacter.simulate`（客户端预测同一份代码）逐 tick 转储
  `trajectory_v1.states.json`。
- Go 侧回放：`go test ./internal/game/ -run TestTrajectoryParity`，
  `CharState.Simulate` + `RestOutput`，逐 tick 对比。

**实测结果（2026-12-14，795 tick ≈ 13.3 s）**：

| 指标 | 实测 | 断言边界 |
|---|---|---|
| 最大位置误差 | **0.001 m**（恒定：Godot 刚体停在碰撞余量 y=0.001，Go 为 y=0） | 0.01 m |
| 最大 yaw 误差 | **0.000000 rad** | 0.005 rad |
| grounded 不符 tick | **0** | ≤6（着地过渡容忍） |
| prev_buttons / last_input_tick / coyote / jump_buffer 不符 | **0**（要求逐 tick 相等） | 0 |

覆盖的动作段：静止 → 直跑 → 移动中 180° 转身 → 横移 → 后退 → 冲刺 →
跳跃（含空中位移与落地）→ 斜向 90° 转身 → 原地转身到 yaw 环绕点 →
跨越 yaw 0 的环绕边界。

## 误差处理决策

1. **恒定 1 mm 地面偏移**：接受，不修。来源是 Godot 碰撞余量，方向已知、
   不随时间增长，远低于任何可感知阈值；强行对齐会把 Go 的 y=0 语义复杂化。
2. **瞬态偏差**（当前轨迹中没有超过 1 mm 的）：由预测校正吸收；校正次数与
   最大校正距离进 E2E 报告，可回归对比。
3. **超出平地模型的几何**（斜坡、场景碰撞体）：未迁移。迁移时按本文件流程
   扩展轨迹（新增 fixture 段），先量化误差再决定是否需要更精细的碰撞移植；
   在此之前预测校正策略保持不变。

## NPC AI（M5 切片：仇恨/攻击/拴绳/重生）

实现位置：`internal/game/npc.go`（NpcBrain 状态机）+ `world.go`（Step 第0步合成
输入、令牌表、警戒广播、伤害台账/免疫、按 respawn_base 重生）。**TickFire 零改动**：
NPC 全部在 adapter 的 `zone.Game` 实现内，minimal-zone 未涉及。

数值逐项对照上游（bandit_swordsman.tres / npc_definition.gd / hfsm_brain.gd /
attack_tokens.gd），测试见 TEST_RESULTS.md §M5。切片简化（如实记录）：

- **无 PATROL/导航**：状态机为 REST→ALERT→COMBAT→RETURN；移动为直奔目标/桩
  （平地直线），无寻路网格。
- **视线**：平地庭院没有内部遮挡物，LoS 恒为真——只保留半径+锥角+听觉；
  上游的物理射线遮挡未迁（有墙场景时需补）。
- **攻击**：NPC 按共享轻击出拳（windup12/伤害90、扇形2.6m/100°），未迁
  npc_guard 武器表（windup0.45s、伤害85、heavy/block 0.15 概率）。
- **尸体**：死亡后保留到重生（上游300t 后移除尸体）。
- **PostRadius=10m**：失去目标后「离桩10m 内原地歇息、之外回桩」是切片近似
  （上游按路线/驻守点概念，未公布半径）。
- **免疫**：RETURN 归途不可选中/不受击（= 上游 protected_until），到家满血。
- **图形端血条**：实体记录不含 max_health，客户端按100 上限量化——NPC(1000/200)
  血条显示偏满，以 DEATH/RESPAWN 事件为准。
- **e2e 测试定义覆盖**：集成/图形测试用 HP200、攻击间隔3s、重生2s（上游原值
  由单测锁定），避免单 bot 对局超出合理时长。

## 再生成命令

```bash
# 1) 修改输入模式后（或首次）：
cd eldmark-online/go-zone-server
go test ./internal/game/ -run TestTrajectoryParity -update-inputs
# 2) 重新转储 Godot 真值：
godot --headless --path ../../godot-client -s res://tools/dump_trajectory.gd
# 3) 对比（必须两个 fixture 一起提交）：
go test ./internal/game/ -run TestTrajectoryParity -v
```
