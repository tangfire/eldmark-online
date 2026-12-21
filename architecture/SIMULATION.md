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

## NPC AI（M5 切片：仇恨/攻击/拴绳/重生；M6-3A 增：巡逻/堡垒守卫路线）

实现位置：`internal/game/npc.go`（NpcBrain 状态机）+ `world.go`（Step 第0步合成
输入、令牌表、警戒广播、伤害台账/免疫、按 respawn_base 重生）+ `patrol_routes.go`
（M6-3A：场景导出的路线与岗位）+ `fortress_controller.go`（按岗位生成守卫并带入
路线）。**TickFire 零改动**：NPC 全部在 adapter 的 `zone.Game` 实现内。

数值逐项对照上游（bandit_swordsman.tres / npc_definition.gd / hfsm_brain.gd /
attack_tokens.gd），测试见 TEST_RESULTS.md §M5。

### M6-3A 巡逻（REPOSO ↔ PATRULLA）

- **状态机**：`REST(0) → PATROL(1) → ALERT(2) → COMBAT(3) → RETURN(4)`（与上游
  `HfsmBrain.State` 同序）。`REST` 时朝向 `restYaw`；有 ≥2 点路线且
  `tick >= restUntil` 进入 `PATROL`；`PATROL` 每 6 tick 思考：先 `reactToThreat`
  （视线/听觉/受击窗口 → `ALERT`，受击直接 `COMBAT`），再朝 `route[routeIndex]`
  以 `patrol_speed_scale`（默认 0.45，队长 0.4）行走；水平距离 ≤ **1.2 m**
  （`ARRIVE_DISTANCE`）判到点：`advanceRoute()`（**端点折返** `routeDir=±1`），
  休息 `180..420 tick`（`PATROL_REST_TICKS`）并令 `restYaw = 到达朝向`，回到
  `REST`。无路线或单点 = **固定岗**，永不离开岗位。
- **每 NPC 状态与静态数据分离**：路线（`route []Vec3`）来自场景导出、只读；
  当前点/方向/休息截止/休息朝向/卡住计数属于该 NPC 的 brain。`OnRespawn` 按
  「新 brain」复位（`routeIndex=0, routeDir=+1, restUntil=0, restYaw=出生朝向`）。
- **威胁/脱战**：`PATROL` 与 `REST` 共用 `reactToThreat`（`scan` + 最近受击）；
  `COMBAT` 失去目标沿用切片 `PostRadius` 规则：离桩 ≤ `PostRadius` 就地
  `arriveHome`（满血、`restYaw=到达朝向`、`restUntil=rand(180..420)`、回 `REST`
  后按**保留的 `routeIndex`** 续巡）；否则 `RETURN` 归桩，到达/超时/卡住则
  `arriveHome`。`routeIndex` 在战斗/归途期间**不清零**（与上游一致），只有
  重生才回到首站。
- **卡住检测与不可达恢复**（`checkStuck`，上游 `_check_stuck`）：每 90 tick 检查
  「计划在移动却前进 < 0.5 m」；连续 3 次：`COMBAT` → `RETURN`；`RETURN` →
  瞬移回桩（上游同款）；**`PATROL` → 跳过不可达点**（`advanceRoute` + 休息）并
  记 `World.PatrolStuck()`（metrics `game_patrol_stuck`）——上游靠导航网格绕行，
  Go 切片没有寻路网格，这是**有界恢复**而非静默重试。
- **路线折线转向（无导航网格的替代，`routeVia` / `NpcPatrolDepartDistance`）**：
  上游 `_steer` 在目标不「近」（<4 m 且高差 <1.2 m）时按导航网格路径点转向，
  所以守卫在 1.2 m 到达半径内提前停下休整后，下一段仍沿走道走。Go 切片没有
  寻路网格，直线切向下一路线点会在 2 m 宽的走道/坡道口切角掉到地面——活体验收
  首次运行就抓到了：第二次上行到 P1 在 z=17.6（距 P1 1.17 m）休整，随后直线
  切向 P2 从坡道西缘跌落，之后沿地面在走道下方「巡」完整条路线。修复：
  `patrolVia()` 在离开 `REST` 进入 `PATROL` 时选一个中间路线点——
  （a）在坡道/走道上（`y > NpcPatrolHighY=12.5`）：先回到刚休整的路线点
  （`routeIndex - routeDir`，折返两端都成立），距该点 ≤ 0.35 m 后再去下一
  目标点；（b）在院坝且目标点在走道上：先走到路线首点（坡道脚），沿坡道中轴
  上行，不再斜穿到走道板下方；（c）院坝→院坝：直走。`routeVia` 是单向状态
  （不按距离来回切换），所以不会在阈值附近抖动；`enterState` 复位为 −1。
  到达半径仍为上游的 `ARRIVE_DISTANCE=1.2 m`，休息时长/朝向/折返索引不变。
- **路线数据来自真实场景**：`godot-client/tools/export_patrol_routes.gd` 读
  `vado_gris.tscn → Fuerte → vado_gris_fort.tscn` 导出
  `testdata/vado_patrol_routes.json`（go:embed，`patrol_routes.go` 校验
  format/version）。坐标对照（堡垒节点位于世界 `(0, 10.2, 0)`、无旋转，局部
  加 `(0, 10.2, 0)` 即世界）：

  | 标记 | 场景局部 | 世界 | 说明 |
  |---|---|---|---|
  | PatrolNorth1 / South1 | (7, 0.05, ∓7) | (7, 10.25, ∓7) | 院坝地面 |
  | PatrolNorth2 / South2 | (7, 3.4, ∓18.77) | (7, 13.6, ∓18.77) | 走道（顶面 y=13.55）|
  | PatrolNorth3 / South3 | (-12, 3.4, ∓18.77) | (-12, 13.6, ∓18.77) | 走道近城门端 |
  | HollowSpawner1 | (-14, 0.05, -14) | (-14, 10.25, -14) | **固定岗**（朝西 yaw=+π/2）|
  | HollowSpawner2 | (-14, 0.05, 14) | (-14, 10.25, 14) | **固定岗** |
  | HollowSpawner3 | (12, 0.05, -12) | (12, 10.25, -12) | 路线 **hollow_north** |
  | HollowSpawner4 | (12, 0.05, 12) | (12, 10.25, 12) | 路线 **hollow_south** |

  出生器朝向 `Basis(UP, π/2)` → yaw=+π/2（面向城门 −X）；中立 Hollow 与占领方
  Garrison 用**同一组岗位与同一路线**（原版 `npc_spawner_system.gd`：驻军从
  同一批 post 出、同一条巡逻路线）。旧切片把 4 个守卫手选在法阵周围
  `(-4.5,±5)/(-12.5,±6)` 且不绑定岗位——M6-3A 改为场景真实岗位；`-fort-passive-garrison`
  （图形 E2E 用的雕像模式）仍让守卫原地不动。
- **真实几何验证**（`TestPatrolRealGeometryNorthSouthRoutes`，VadoArena）：北/南
  守卫从东侧岗位出发 → 院坝点 (7, 10.25, ∓7) → 经 `RampaNorte/Sur` 坡道登上
  走道（y=13.55）→ 走到 (−12, 13.6, ∓18.77) → **折返**回 (7, ∓18.77) → 下坡回
  院坝点 → **折返后第二次上行** → 再走完整条走道；8 段（两个折返周期）全部走通、
  每次到走道点都在 y≈13.55、卡住事件 0。日志（hollow_north，60 Hz；hollow_south
  镜像一致）：

  | 段 | 目的点 | tick 数 | 到达 tick | 到达位置 | 最大偏差 | y 范围 |
  |---|---|---|---|---|---|---|
  | 0 岗位→P0 | (7, 10.25, -7) | 168 | 169 | (7.73, 10.24, -7.73) | 0.00 | 10.24..10.26 |
  | 1 P0→P1 | (7, 13.6, -18.77) | 558 | 727 | (7.01, 13.55, -17.80) | 0.89 | 10.24..13.55（上坡）|
  | 2 P1→P2 | (-12, 13.6, -18.77) | 924 | 1651 | (-10.93, 13.55, -18.75) | 0.68 | 13.55 |
  | 3 P2→P1（折返）| (7, 13.6, -18.77) | 924 | 2575 | (5.82, 13.55, -18.77) | 0.89 | 13.55 |
  | 4 P1→P0 | (7, 10.25, -7) | 528 | 3103 | (6.98, 10.24, -8.02) | 0.90 | 10.24..13.55（下坡）|
  | 5 P0→P1（折返后第二次上行）| (7, 13.6, -18.77) | 672 | 3775 | (7.00, 13.46, -17.59) | 0.89 | 10.23..13.46（上坡）|
  | 6 P1→P2 | (-12, 13.6, -18.77) | 930 | 4705 | (-10.93, 13.55, -18.75) | 0.90 | 13.46..13.55 |
  | 7 P2→P1（折返）| (7, 13.6, -18.77) | 720 | 5425 | (6.04, 13.55, -18.77) | 0.89 | 13.55 |

  （到达距离阈值 1.2 m + 0.35 m 容差；「最大偏差」是相对腿起点→目标点直线段的
  水平偏差，含出发时先回上一路线点的那 ≤1.2 m 折线，故 ≤0.9 m；走道腿
  2/3/6/7 的 y 范围必须落在 [13.0, 14.2]。单元测试另覆盖：无路线/单点
  不动、两点/三点折返次序与首站、休息边界 180..420 与休息朝向、巡逻中威胁→
  ALERT→COMBAT 且保留索引、受击立即 COMBAT、重生回到首站、同种子逐 tick 重放
  一致、不可达点跳过 + `PatrolStuck`、换防后新驻军同岗位同路线、被动驻军不动。）
- **一次实际定位过程（面试可复述）**：第一次把岗位改到场景坐标后，`TestGuardPostsFromScene`
  报「guard posts = 5」——原因不是坐标而是过滤器：`Fuerte` 下的出生器含
  `FordCaptainSpawner`（npc_id=ford_captain），我的 `fort == Fuerte` 条件把它也
  当成守卫岗位（`VadoFortressLayout.GuardPosts` 变成 5 个 → `spawnMissingGuards`
  会多刷一个守卫）。定位：对比导出 JSON 的 `spawners` 列表（5 个 fort 出生器：
  4 个 hollow + 1 个 ford_captain）与 `VadoGuardPosts()` 长度；修复：按
  `npc_id == "hollow"` 过滤。第二个失败 `restYaw = 0.000` 同理是测试自身：第一次
  PATROL→REST 发生在首站 A（出生点就是 route[0]，yaw 0），不是到达 B 的那次——
  把断言限定在到达 B 的休息段后通过。

切片简化（如实记录）：

- **无寻路网格**：移动为朝目标直线（`_steer` 的路径分支未迁）；真实路线的
  直线段恰好沿坡道/走道可走（上表）；不可达点由 `checkStuck` 有界恢复。
- **`PATROL` 6 tick 思考**：上游 `calm_interval` 默认即 6 tick；切片 REST 沿用
  30 tick 的平静 LOD（上游 `NEAR_THINK_INTERVAL_TICKS` 只在 LOD 判定为远处玩家
  时使用），故休息结束后的起步最多延迟 0.5 s。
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
