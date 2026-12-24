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
- **路线折线转向（`routeVia` / `NpcPatrolDepartDistance`，M6-3A；M6-3B 起仅
  用于无几何的平地模型）**：上游 `_steer` 在目标不「近」（<4 m 且高差 <1.2 m）
  时按导航网格路径点转向，所以守卫在 1.2 m 到达半径内提前停下休整后，下一段
  仍沿走道走。M6-3A 时 Go 切片没有寻路网格，直线切向下一路线点会在 2 m 宽的
  走道/坡道口切角掉到地面（第二次上行到 P1 在 z=17.6 休整后直线切向 P2 从坡道
  西缘跌落）——当时以 `patrolVia()` 选一个中间路线点临时修正（坡道/走道上先
  回到刚休整的路线点；院坝→高处先到路线首点；院坝→院坝直走；单向无抖动）。
  **M6-3B 起有真实碰撞几何时不再使用 `routeVia`**：`steer()` 走导航路径
  （见下节「M6-3B 服务端导航」）；`routeVia` 只作为平地模型（`Arena.Geometry ==
  nil`）的兼容路径保留。
- **M6-3B 服务端导航（`internal/game/nav.go`）**：对照原版
  `hfsm_brain.gd` 的 `_steer`（`DIRECT_DISTANCE=4.0`、`DIRECT_MAX_HEIGHT=1.2`、
  `REPATH_TICKS=45`、`REPATH_GOAL_DISTANCE=1.5`、`WAYPOINT_DISTANCE=0.8`、
  `_path/_path_tick/_path_goal/_path_index`，`_check_stuck` 时 `_path_tick=-1000`
  强制重算）与 `npc_navigation.gd`（导航网格 + 城门 link 按 owner/broken/realm
  过滤）。Go 切片没有 Godot 的 NavigationServer，因此在**同一份导出的碰撞几何**
  上生成确定性的可行走单元图并做 A*：
  - **单元层**：1 m 网格、8×8 单元/瓦片（8 m），按需构建并缓存（FIFO 上限
    256 瓦片）。每格枚举该 (x,z) 的所有可行走表面（高度场 + 法线 Y≥0.3 的盒顶
    面：院坝 ~10.2、坡道斜面、走道 13.55、箱顶），再用与 `SlideCapsuleEx`
    相同的推出规则（零速度）判定该层可站立；接触领域城门盒的层/边打 `gate`
    标记。走道下方的院坝地面也是一层（胶囊可站在走道板下方）。
  - **边**：相邻层的 8 邻接，要求高差 ≤ `NpcNavMaxStep=0.62 m`、沿边采样
    （正交 3 点、对角 4 点）地面连续（`FloorAt` 型查询与线性高度差 ≤0.30 m，
    无缺口/台阶）、**胶囊按两端较低层的脚高**（每 tick 先水平推再落地吸附的
    真实顺序）不碰撞；对角边额外要求两个正交邻格各有一层可衔接（禁止切角）。
    这正是修复 M6-3A 复核瞬移的关键：院坝 (5.5,-12) 与坡道格 (6.5,-12) 高差
    0.3 m 以内，但采样点胶囊在低处被坡道侧面推出 → 无边；返岗路径只能绕坡道
    两端（南端 z≈-10.5 或北端走道下方 z≈-18.5）。
  - **A***：八方向、octile 启发、`NpcNavMaxExpansions=4096` 上限、确定性平局
    规则（f→h→gx→gz→layer）；目标不可达时返回离目标最近的已探索节点（同原版
    navmesh 的「最近可达点」）并记一次 `NavFailures`。路径 ≤ `NpcNavMaxPathNodes`。
  - **直线检查与拉直**：`walkCheck(a,b)` 每 0.1 m 采样：胶囊在「上一脚高−0.04」
    不碰撞（领域门按当前 `GateBlocker` 与 NPC 的 `Side` 过滤；盒体除水平推出外
    还检测**顶棚**：盒在胶囊上方且穿透 > `NpcNavCapsuleSkin=0.08 m` 即阻挡，
    盒在下方视为地面/台阶；见 M6-3B.1）、地面在 `FloorSnap` 内可上台阶、不下落
    >0.40 m、不高于线高 0.30 m 以上、**相邻采样间地面上升 ≤ `NpcNavMaxStep`×
    采样距 + 0.02 m**（只允许从坡道脚进入坡道，禁止斜向踏上坡道侧面）；水平
    距离为 0 时不做捷径直接返回 true，仍走坡度上界与采样（同投影不同楼层不
    连通）。平滑用贪心最远可达跳点（≤32 格），只在 `walkCheck` 通过时跳，因此
    不会斜穿坡道侧或墙脚。`steer()` 的「近距直达」规则也先过 `walkCheck`：目标
    在墙/坡道另一侧时即使 <4 m 也走路径绕行。
  - **动态城门**：`steer()` 记录算路时的 `GateBlocker{Owner,Broken}`，变化即
    重算；边/层的 `gate` 标记在查询时按 `gateBlocksRealm(realm, gate)` 过滤
    （`blocks`：realm 0 永不被挡；broken 全通；owner 放行己方；中立关闭挡所有
    领域）。测试覆盖：中立关（realm0 通、realm1 堵）、owner1（r1 通、r2 堵）、
    破门后 r2 通；返岗途中破门 → 下一次思考看到门状态变化重算并穿门步行到家
    （0 强制复位）。
  - **预算与计数**：每次搜索只读内存（瓦片/边缓存），不读文件、不等网络；单次
    搜索上限 4096 次出队；`World` 原子计数 `game_nav_searches/failures/replans/
    teleports`、`game_nav_search_us_total`（`/metrics`），`/debug/npcs`（`-npc-debug`
    开启）每 tick 发布不可变 NPC 状态快照（net_id、state、target_id、route_index、
    stuck_count、path_len、pos）供验收脚本核对「同一守卫、同一目标」的状态时序。
  - **路径生命周期**：`enterState`（含 `arriveHome`）、`beginReturn`、死亡
    （`applyHit` 置 `Dead` 时）、`OnRespawn` 均清空路径；`beginReturn` 置新目标；
    重算条件（M6-3B.1）：无路径、目标移动 >1.5 m（`NpcRepathGoalDistance`）、
    城门状态变化、卡住清路径、路径末端离目标 >1.5 m；**目标未变时不按 45 tick
    定时重算**——平滑路径不是前缀稳定的，守卫刚切到下一个路点就重算会被拉回
    前一个捷径点（跨层测试中的往返振荡）。卡住检测（`checkStuck`）清空路径
    强制重算，`PATROL` 连续 3 次仍卡才跳过不可达点，`RETURN` 连续 3 次仍卡才
    强制复位（`NpcTeleports`，正常可达返岗必须为 0）。
  - **实测（M6-3B 红/绿与验收）**：`test-results/m6-3b/<run-id>/`；见 PROGRESS。

### M6-3B.1 跨层导航修复与同层语义（2026-12-22，分支 m6/npc-navigation）

复核发现同一水平投影的上下层（院坝 y≈10.24 与走道 y=13.55，高差 3.31 m）被
导航误连：`walkCheck` 在水平距离近零时直接返回 true、平滑把 17 节点压成 2 点、
`PATROL` 只看水平距离在 tick 1 就推进路线索引。修复：

- **同层语义**：`NpcSameFloorTol = NpcNavMaxStep = 0.62 m`（一条导航边能上/下的
  最大高差，超过即在另一层）。用于巡逻到点（`horizontalDist ≤ 1.2` 且
  `|Δy| ≤ 0.62`）、路点推进（`< 0.8` 且同层）、返岗到点（`≤ 1.5` 且同层）、
  `loseTarget` 的「岗位附近」判定（`PostRadius` 且同层）、近战令牌/挥击/绕圈
  （目标必须同层；跨层时改为 `steer` 走坡道接近）。不是硬编码坐标或本轮实验
  阈值，而是由网格步高上限导出的同层判据。
- **`walkCheck`**：去掉零水平距离直接 true；坡度上界（0.62×max(1,dist)）先拒绝
  同投影跨层；采样循环的终点高差 0.45 m 仍保留。新增**相邻采样地面上升上界**
  （0.62×采样距+0.02 m）：斜向从院坝踏上坡道侧面（一步 0.25 m）不再被当作
  可行走，坡道只能从坡道脚进入（那里坡面与地面齐平、逐 0.1 m 上升 ≤0.05 m）。
  否则平滑捷径虽然从格心看合法，但守卫在 0.8 m 路点切换半径内提前转向会在
  坡道较高处撞上侧面。
- **胶囊顶棚**：`navCapsuleBoxBlocked` 用与 `capsuleBoxPush` 相同的线段-盒
  最近点迭代，但垂直主导接触不再一律忽略：盒在胶囊上方（推力向下/线段穿过
  盒体）且穿透 >0.08 m 判为阻挡，盒在下方（静止在坡面/走道、在 `FloorSnap`
  内踏上坡道脚）视为地面。由此坡道低半段下方净空不足 1.8 m 的院坝位置在
  采样时即被拒绝（网格层枚举的 1.8 m 净空过滤与之一致）。
- **`snapNode`**：垂直吸附半径从 1.2 m 收紧到 `NpcSameFloorTol=0.62 m`，起终点
  只会吸附到一步之内可达的楼层（同投影的另一层 3.3 m 远，不会混层）。
- **重算**：见「路径生命周期」——取消目标不变时的 45 tick 定时重算，消除
  路点切换处的往返振荡；目标移动/门变化/卡住/路径末端不足仍触发重算。
- **回归**（`nav_height_test.go`，`nav_return_test.go` 补 480 tick 期限断言）：
  `TestNavStackedFloors` 南北两侧：层枚举 2 层、`walkCheck` 上下/近似同投影
  均拒绝、同层零距离通过、双向路径 ≥3 节点且全程 `walkCheck` 通过并经过坡道
  带（10.8<y<13.3）、新世界重复路径逐节点相同；守卫在下层以路线点 1 为
  `PATROL` 目标：北侧 tick 385 / 南侧 tick 397 实际走到上层（y≈13.51/13.53）
  才推进索引，0 跳变、0 复位、0 卡住、0 失败；反向（走道→院坝 P0）tick 283
  到院坝才推进。`TestNavHeightUnreachableGoal`：20 m 高空无层可吸附 → 无路径
  并计 1 次失败。`TestNpcChaseAcrossFloors`：院坝→走道（tick 259 命中，守卫
  在坡道顶 y=13.18 同层语义内）、走道→院坝（tick 247）、移动目标（玩家沿走道
  移动 5.5 m，守卫重规划 2 次，tick 301 在走道命中），均 0 跳变/复位/卡住/
  失败且经过坡道带。
- **计时与指标（M6-3B.1 §C）**：本机 Go 1.23.2 Windows 的 `time.Now` 步进约
  508.7 µs（实测 2000 次 20 µs 忙等仅 1 次非零，非零值 508.7 µs），因此
  tickfire 的 `time.Since` tick 统计把 8332/8385 个 tick 记为 0 样本、178 次
  寻路的累计耗时导出为 0——**是时钟分辨率伪影，不是零开销**。修复：
  `timer_windows.go` 直接读 `QueryPerformanceCounter`（实测 100 ns 分辨率，
  `timer_other.go` 用 `time.Since`），`NavPath` 用它计时并记录
  `game_nav_search_us_total/us_max/zero_samples`；`Adapter.Step` 用同一时钟
  记录每 tick 耗时环形缓冲（4096）与累计计数，导出 `game_tick_samples/
  zero_samples/mean_us/p50_us/p95_us/p99_us/max_us`；`Geometry.NavStats`
  导出瓦片/单元/边构建数（冷缓存）。tickfire 的 `tickfire_zone_tick_*` 保持
  原样（不改 TickFire），其零样本按上述伪影解释。
### M6-3B.2 坡道入口转向与导航进度检测（2026-12-22，分支 m6/npc-navigation）

复核扩大起点范围后发现：从北走道下层 (6.9,10.24,-18.5) 出发的守卫 10000 tick
仍未到上层（累计移动 357.158 m、搜索 22 次、0 失败/0 卡住/0 复位）；两批定向
起点（南北各 56 与各 75，共 262）仅 63/112 与 70/150 通过。

- **根因（提前转向到不可走直线）**：`steer()` 在守卫进入当前路点 0.8 m
  （`WAYPOINT_DISTANCE`）内即推进 `pathIndex`，但平滑路径只保证「节点→节点」
  的直线通过 `walkCheck`，不保证「0.8 m 半径内任意实际位置→下一节点」可走。
  对 x=6.9 的路径 `[..., (5.5,10.24,-10.5), (6.5,10.506,-11.5 坡道脚),
  (6.5,13.42,-17.5 坡道中), ...]`：tick 205 在 (5.525,-11.105)（距坡道脚路点
  1.05 m）推进到坡道脚，tick 217 在 (5.898,10.245,-11.248) 距坡道脚 0.65 m
  且 `|Δy|=0.26 ≤ NpcSameFloorTol` 又推进到坡道中节点；从 (5.898,-11.248) 到
  (6.5,13.42,-17.5) 的直线在 z≈-12.3 处以 0.65 m 台阶跨上坡道侧面（`walkCheck`
  地面上升上界拒绝、真实胶囊被坡道侧面向外推），守卫被推回后在坡道脚西侧绕圈；
  因为一直在移动（90 tick 位移 >0.5 m），`checkStuck` 从不计数，且目标未变不
  重算路径（`replans=0`）。x=7.0 的相邻起点之所以成功，是因为其切换点到下一
  节点的直线恰好在坡道东缘 z≈-11.6（坡面高出地面 0.30 m ≤ FloorSnap）处踏上
  坡道；对照实验只把 `NpcWaypointDistance` 改为 0.25 m 即 262/262 通过、x=6.9
  在 tick 421 到达（16.389 m），印证是提前转向而非寻路错误。
- **修复（小步改动，无坐标特判）**：
  1. `steer()` 计算路径后从 `pathIndex = 0`（吸附起点节点）开始沿路径走，
     不再跳过起点节点直接冲向 `path[1]`（平滑验证的是从起点节点出发的段）。
  2. 推进到下一节点前用与平滑相同的 `walkCheck` 验证**当前位置→下一节点**的
     直线（`w.navDirectOK(pos, next, realm)`，含城门/楼层语义）；不可走则保持
     当前路点继续靠近（保留坡道脚/转向节点），到达后再转向。
  3. 节点到达兜底：`nodeArrivalEps = 0.5 × RunSpeed × ChaseSpeedScale ×
     ThinkIntervalTicks/60`（标准守卫 0.2125 m，即两次思考之间最远行走距离的
     一半）；当守卫在节点附近但出边被 `walkCheck` 判为更严（网格边仅由
     `edgeCheck` 验证）时，仍保证推进，避免卡在节点上。路点切换距离保持原版
     `WAYPOINT_DISTANCE=0.8`，不引入速度/转角相关的魔数半径。
  4. `think()` 开头按本次计划重置 `wantsMove`（`walkTo`/追击/绕圈置 true），
     原地挥击不再被误判为受阻移动。
- **导航进度检测（`checkNavProgress`，轻量、无额外 A*）**：`checkStuck` 只看
  90 tick 净位移，绕圈时永远不触发。新增：存在路径且计划要求移动时，记录到
  当前路点的距离在「上一次有效进展」时的值 `navBestDist` 与该时刻
  `navBestTick`；距离需在 `NpcNavNoProgressTicks=300` tick 内至少再缩短
  `NpcNavProgressMin=0.5 m` 才算有效进展（正常绕障暂时远离目标不算失败，只
  看是否接近当前路点）。超时无进展：`navStallCount++`、`game_nav_stalls`
  计数、清空路径（下一次 `steer` 做一次有界重算，检测器本身不跑 A*）；连续
  `NpcNavStallMax=3` 次无进展且无任何路点推进 → 复用 `MAX_STUCK` 的有界恢复
  （COMBAT→RETURN、PATROL 跳过该路线点并计 `game_patrol_stuck`、RETURN 置
  `stuckCount=MAX_STUCK` 触发既有的 RETURN 强制复位）。路点推进、目标变化
  （>1.5 m）、状态切换/返岗/重生会重置计数；同一目标的重复重算保留计数。
  检测只针对**沿路径行进**的计划（`steer` 返回路径节点时置 `navFollowing`；
  战斗中原地挥击或绕圈等待令牌不属于导航停滞）；`TestNavSearchBudgetAndCost`
  在 `-race` 下只报告时间预算（-race 插桩约 4-6 倍慢，warm 2.1 ms vs release
  0.34 ms），行为断言保留。
  `/metrics` 新增 `game_nav_stalls`，`/debug/npcs` 快照新增 `nav_stalls`。
- **回归**（`nav_waypoint_test.go`、`observe_spot_test.go`）：
  - 复核两批 262 个起点全部通过（nearby 北 56/56、南 56/56；intermediate 北
    75/75、南 75/75；每侧断言样本数，不静默跳过）：每个起点都在 1500 tick 内
    到达上层（|Δy| ≤ 0.62、y ≥ 13.0、水平 ≤1.3 m），0 跳变、0 复位、0 卡住、
    0 失败、0 进度停滞，最大到达 tick 439（北）/445（南），最大累计移动
    17.24 m，每个场景 1 次寻路；北侧 x=7.5 / x=7.0 / x=6.9 到达 tick
    421 / 415 / 415（累计 16.37 / 16.15 / 16.16 m），手工路点对照 659 tick；
    0.25 m 副本对照为 262/262、x=6.9 tick 421 / 16.389 m（行为相近，正式方案
    不改原版 0.8 m 切换距离且不依赖固定小半径）。
  - 镜像与双向：南北镜像在 x∈{6.5,6.9,7.0,7.5,8.5} 上下行均通过且 x=6.9 两侧
    到达 tick 相同；同起点两次新世界逐 tick 位置完全一致（确定性）。
  - 追击速度转角：x=6.9/7.0 南北四组，追到走道目标 tick 283–289，经坡道带
    81 采样，0 停滞/卡住/复位/失败。
  - 巡逻速度 0.25/0.45/0.85：x=6.9 分别 tick 733/415/235 到达上层，0 停滞。
  - 进度检测单测：绕圈每 300 tick 触发 1 次停滞并清路径（不调用 A*）、3 次后
    PATROL 跳过/COMBAT 转 RETURN/RETURN 置强制复位条件；推进路径与「先短暂
    远离再接近」不误报；`wantsMove=false` 不触发。
  - 控制组观察点：`TestKeepObservationSpotNotInterfering` 玩家站在 keep 内
    (2,1) 6000 tick：无守卫进入 ALERT/COMBAT、无守卫以玩家为目标、最近守卫
    8.68 m、两条巡逻路线照常完成，证明该观察点不干扰巡逻（Docker 阻塞时控制
    组联机验收的离线依据）。
  - 原 6.4 m 返岗回归（forced homeTick=97）、跨层回归（上行 tick 421/427、
    下行 283）、城门/破门返岗、8 段真实几何巡逻（偏差北 0.45/南 0.98 ≤1.6）、
    换防/重生/不可达用例全部保持通过。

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
  | 1 P0→P1 | (7, 13.6, -18.77) | 516 | 685 | (6.93, 13.54, -17.75) | 0.40 | 10.24..13.54（上坡）|
  | 2 P1→P2 | (-12, 13.6, -18.77) | 906 | 1591 | (-10.89, 13.55, -18.67) | 0.36 | 13.54..13.55 |
  | 3 P2→P1（折返）| (7, 13.6, -18.77) | 876 | 2467 | (5.91, 13.55, -18.70) | 0.22 | 13.55 |
  | 4 P1→P0 | (7, 10.25, -7) | 504 | 2971 | (7.03, 10.24, -8.07) | 0.45 | 10.24..13.55（下坡）|
  | 5 P0→P1（折返后第二次上行）| (7, 13.6, -18.77) | 624 | 3595 | (6.87, 13.50, -17.67) | 0.37 | 10.24..13.50（上坡）|
  | 6 P1→P2 | (-12, 13.6, -18.77) | 906 | 4501 | (-10.93, 13.55, -18.67) | 0.40 | 13.50..13.55 |
  | 7 P2→P1（折返）| (7, 13.6, -18.77) | 666 | 5167 | (5.88, 13.55, -18.70) | 0.22 | 13.55 |

  （M6-3B 导航路径下的实测；hollow_south 镜像一致，仅 leg4 最大偏差 0.63。到达
  距离阈值 1.2 m + 0.35 m 容差；「最大偏差」是相对腿起点→目标点直线段的水平
  偏差（导航路径的拉直段与格子中心折线），故 ≤0.63 m；走道腿 2/3/6/7 的 y 范围
  必须落在 [13.0, 14.2]。单元测试另覆盖：无路线/单点不动、两点/三点折返次序
  与首站、休息边界 180..420 与休息朝向、巡逻中威胁→ALERT→COMBAT 且保留索引、
  受击立即 COMBAT、重生回到首站、同种子逐 tick 重放一致、不可达点跳过 +
  `PatrolStuck`、换防后新驻军同岗位同路线、被动驻军不动；导航专项见
  `nav_test.go`/`nav_return_test.go`。）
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

- **导航**：M6-3B 起有真实碰撞几何时使用 `nav.go` 的单元图 A* + 拉直（见
  上节「M6-3B 服务端导航」）；原版 Godot 的 NavigationServer 烘焙 navmesh 与
  NavigationLink 未逐字节移植，领域门以盒子层/边标记 + `GateBlocker` 过滤
  等价实现；平地模型（无几何）仍为朝目标直线。不可达点由 `checkStuck` 有界
  恢复（`PATROL` 跳过、`RETURN` 超时/3 次卡住才强制复位）。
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

## M6-3C/3D：NPC 武器、动作机、格挡、队长 Boss、增援与尸体（2026-12-22/23，分支 `m6/npc-combat`）

> 本节取代上方 M5/M6-3A 段中“NPC 按共享轻击出拳、未迁 npc_guard 武器表、尸体保留到重生、
> 图形端血条按 100 上限量化”等旧简化描述。详细设计/对照/协议边界见
> `architecture/NPC_COMBAT.md`，验收与复跑见 `architecture/NPC_COMBAT_ACCEPTANCE.md`，
> 中文精读与 20 题见 `architecture/SOURCE_READING_COMBAT.md`。

- **数据对齐**：`tools/export_npc_combat.go` 从原版 `.tres` 导出
  `testdata/npc_combat_v1.json`；`npc_combat.go` 的 npc_guard（slash 85/bash 150）、
  npc_hollow（swipe 70/slam 160）、npc_captain（sweep 110/crush 300 不可格挡）、
  sword_heavy（180 蓄力 1.7×）与规则/形状/目录 ID 1..10 由 `TestNpcCombatGoldenVectors`
  逐字段锁定，切片保留差异（血量/感知/拴绳等）由 `TestNpcCombatSliceDeviations` 记录。
- **动作机**（`combat.go`）：轻击连段、按住 8 tick 转重击蓄力（min/max/静默取消/早松手等待 min）、
  电平格挡+6 tick 招架窗+30 tick 冷却、力竭（1/tick 回复、>300 退出）、僵直/眩晕/死亡、
  动作字节 `action|phase<<4|step<<6` 复制到远端记录；`FromProtocol` 保留 `BtnSubstitut`，
  修复静默客户端被当作真实按住导致满蓄重击的问题。
- **命中与防御**（`world.go`）：LIGHT/HEAVY 共用回退预算与 `SectorHitsCapsule`，新增近战
  视线 `meleeLineOfSight`（脚+1.4m→脚+0.9m 静态几何/城门遮挡）；`applyHitAt` 依次
  免疫→阵营→不可格挡→招架（正面锥、真实边沿）→格挡（物理、正面锥、减伤/体力/破防眩晕）→
  伤害公式（蓄力、暴击/背刺函数已备但切片未启用实际暴击）→僵直+击退（霸体有效帧豁免）→
  死亡（DEAD 动作、DeathTick、令牌/路径/计划清理、事件与结算钩子）。HIT 带 `HitFlags`
  （critical/blocked/parried/guard_break/lethal/...）与目录 `AttackID`；applied 上限与
  木桩全量口径分离。
- **NPC 决策**（`npc.go`）：`plannedAttack` 一次决定保留到执行/取消（BLOCK/HEAVY/SPECIAL/LIGHT），
  `attacksDone` 在 `startAttack` 自增；`trackAttack` 攻击结束释放令牌并按 gap 排下次；
  令牌表 `try_claim` 已持有即续期；`closeIn`（reach-0.5）/`circle`（环距/死区/横移翻转）；
  跨层目标走导航追击；`receiveAlert`/`alertNpcGroup`（按 Family 组、Boss 喊话 60m、
  lose 半径≥60）；`RemoveEntity` 清理令牌表（阶段 I 修复）。
- **队长 Boss**：两类队长 `special_every=3`、heavy/block 概率 0；每第三次攻击为
  crush（60 tick 前摇、12 有效、不可格挡、多目标各结算一次、墙/跨层过滤、被打断仍计数、
  死亡新生命重置）；协议前摇由 `EntityRecord.Action` 的 CHARGE(0x03)/HEAVY(0x02) 承载，
  真实 UDP 测试记录到两次被格挡 sweep 后的完整 crush（applied 100 LETHAL + DEATH）。
- **增援与生命周期**：Ford Captain 生命 ≤50% 且组内存活同伴时每条命一次召唤 2 名 Hollow
  （半径 3.5m、角度 `TAU*i/2+0.5`、种子 `900001+total*7919`、同阵营、立即警报目标、
  存活上限=count、独立于固定岗）；Realm Captain 无配置；`arriveHome` 回血不重新授权；
  `retireDefenders` 撤走增援，周期/完整中立重置重建驻军并恢复授权。尸体 `CORPSE_TICKS=300`
  移除（DESPAWN）并与重生时钟分离：≤300 同体复活、>300 到期由 `pendingSpawns` 生成新实体；
  贡献账本/令牌/增援登记/记录/迟到名单同步清理。
- **击杀→奖励→任务**：`World.InstallKillRewardSink` 抽取生产接线（默认单击杀者路径保持原样，
  `-party-rewards` 仍默认关闭）；显式组队路径走贡献账本→资格→`KillMembers`→
  `BuildKillIntents` 签名→`Settler` 后台 HTTP（401/5xx 重试、4xx 丢弃、grant 与 quest 独立）；
  全业务链测试覆盖单人/多人/差异贡献/不资格/离线/未知身份/重复回调/第二生命/奖励表/同名隔离/
  重试/部分任务失败，Nakama 侧以生产处理器+内存 fakeStore 与 HTTP 契约替身分层验证
  （真实 Nakama 持久化因 Docker 不可用为 BLOCKED）。
- **Godot 客户端**：GoZoneTransport 记忆 SPAWN `max_health` 量化 `health_q`；按 NPC 显示名
  发 `LOADOUT` 使用既有 npc_*_clips；HIT `attack_id` 1..10 按名映射到客户端
  `CombatCatalog`；远端动作字节继续由 `combat_animation_layer.update_remote` 消费。
  `OwnState.Action` 仍 0/1；TELEGRAPH 事件 TickFire 未定义，仅动作字节前摇，扩展设计见文档。
- **验证**：Go 全量（auth/control/e2e 137.2s/game 6.6s/reward 2.0s）、WSL Linux `-race`
  （game 19.6s、e2e 139.5s）、Godot headless（go_transport 14、go_transport_npc 2、
  combat_animation 34、combat_feedback 32、npc 162、client_config 30 全过）、真实 UDP 协议
  5 项、确定性重放 1700 tick、四轮生命周期不变量、性能 7 场景 0 超预算 + 实时负载 8 bot
  arena 5s p99 1047µs。Docker 两次探测 15s 超时 rc=124 → 图形/Nakama 验收 BLOCKED。

## M6-4 实测更新（2026-12-22/23，分支 `m6/player-combat`）

- 策略沿用 **B 简化碰撞 + 有界预测校正**，并扩大与真实 Godot 目录的黄金对照：`player_combat_v2.json`（目录/武器/技能/状态/投射物/闪避）、`player_combat_trace_v1.json`（760 tick 动作机逐字段）、`damage_formula_vectors.json`（31 条公式向量）、`combat_snapshot_v1.json`、`consume_item_v1.json`。Go 测试 `TestPlayerCombatGoldenCatalog`/`TestPlayerCombatTraceParity`/`TestDamageFormulaGoldenVectors` 逐项比对。
- 移动效果 slow/root 通过 `CombatState.MoveEffectIDs/Until` 进入 `ActionOutput.SpeedFactor/Rooted` 与真实 `CharState.Simulate`；`TestStatusSlowRootRealMovementAndExpiry` 实测 60 tick 位移比 ≈0.6、root 不移动、until 边界恢复；`TestBowSlowingShotRealInputSlowMovementExpiryAndCooldown` 用真实技能输入触发。
- 投射物 AimRay/量化/弹道与连续线段碰撞：普通 45m/s 与蓄力 70m/s 均被 4cm 薄墙阻挡；`TestZoneProcessBowDemo` 真实 `cmd/go-zone` 进程记录 launch/flight/hit/despawn。
- 弱网输入重放：固定种子 8% 丢包、12% 延迟/乱序、5% 重复，1700 tick 逐 tick 重放一致；扰动后首次偏差精确报告（`TestWeakNetSeededReplayFirstDivergence`）。
- 性能实测（逻辑层 Windows 本机，60Hz 预算 16666µs，见 `N-perf-weaknet-lifecycle.log`）：弓齐射+减速场景单 tick p50≈1.3µs/p95≈2.7µs/p99≈4.1µs/max≈25.4µs、100-tick 批均值≈2.0µs/tick；剑弓组队 Boss p50≈1.1µs/p95≈2.2µs/p99≈4.2µs/max≈270.1µs、批均值≈2.2µs/tick；全部场景 0 超预算（`N-perf-weaknet-lifecycle.log`，单次运行数字）。不将逻辑层数字冒充真实图形联机或生产容量。
- 已知协议边界：TickFire 冻结协议无 STATUS/HEAL/投射物专用事件与客户端移动效果/buff 字段；箭矢复用 SPAWN("arrow")/DESPAWN(4/5)，Godot GoZoneTransport 静默消费；状态/冷却仅服务端权威生效。Docker 无响应（rc=124），真实 Nakama 容器/数据库与双图形验收 BLOCKED。

## M7-01 实测更新（2026-12-23，分支 `m7/integration-delivery`）

- **异步堡垒持久化**：`World.Step` 只生成不可变快照、按堡垒合并入 pending、处理回执；固定 worker 执行 `FortressStore` IO，失败按 tick 指数退避、版本冲突停止陈旧写入、启动读失败禁写、`Flush/Close` 限时；注入 50ms 延迟 `World.Step` p99≈3.1µs/max≈15.4µs（同步基线 50.6965ms），120 失败 tick 3 次写尝试（同步 120）。Nakama Storage 后端（`fortress_state_load/get/put`，Storage Version CAS + HMAC + ±300s）通过生产处理器契约 fake、Go HTTP 客户端、真实 `cmd/go-zone` 进程写入/重启验证；真实 PostgreSQL 仍因 Docker rc=124 BLOCKED。
- **一致性**：幂等键参数指纹覆盖 inventory/merchant/consume/grant；`settle_combat` 重复路径只读；消费确认 Revision floor 拒绝旧快照回写、pending 槽防覆盖、离区清理；快照与确认乱序/重复/丢失响应/重启/并发测试见 `consistency_c_test.go` 与 `C-*.log`。
- **Godot 桥接**：技能 HIT 16384+/状态 32768+ 原样进 `CombatSource`；权威 HIT 推断武器 LOADOUT；箭矢 SPAWN/DESPAWN 合成原协议 PROJECTILE 事件并显示 quick/drawn/volley 样式；`bow_slowing_shot` 合成 slowed STATUS；Go 模式预测保留 OwnState 缺失字段；估计/预测与权威边界记录在 `TICKFIRE_GAP_APPENDIX_M7.md`。
- **性能口径**：`TestZoneLoad` 8/16/32/56/64 courtyard、arena/npc/fortress 场景全部 0 超预算、快照 30Hz/客户端、窗口交付比 1.000；高分辨率 `game_tick` 与 TickFire `time.Now` 分位数分列（Windows 亚毫秒零样本），同进程夹具不推算生产容量。

## M7-02 实测更新（2026-12-23，分支 `m7/integration-delivery`）

- **真实 Nakama/PostgreSQL 已验证**（GitHub Actions ubuntu-latest）：真实 PostgreSQL 12.2 + Nakama 3.26 + 当前提交插件 + 独立 `cmd/go-zone -fortress-store=nakama`。发现并修正：Nakama runtime Storage 对象归属 RPC 调用者（共享 zone-fortress 服务身份）；Nakama storage version 为 `md5(value)`（插件以 envelope `{version,record}` 保存协议单调版本，opaque version 作为 CAS token，create 用 `"*"`）；探针 put 的签名必须针对嵌入 `record` 的精确字节。实库覆盖堡垒首写/重启加载/更新/旧实例冲突/坏签名/同卷重启恢复与玩家完整经济/旧档/并发/重启（run `51338219303` @ `edf19da` PASS）。
- **Godot 全量回归**：8 分片实际执行 3612 项（272 文件），首轮 3598 过、14 失败；修复 `export_presets.cfg` 跟踪（12 项）、ENet own LOADOUT 仅 Go 模式应用（1 项真回归）、`test_net_processes` 时序 flake（重跑通过），新增自身 health/heal/death/respawn/断线切区重置回放测试；最终复跑见 `SUMMARY.md`。Terrain3D 仅 Windows DLL，Linux 全量未运行。
- **独立进程负载（M7-02 §D）**：独立 Zone + 独立 bot 进程，窗口起止同时重置 TickFire ring 与高分辨率 Adapter ring，使两个时钟分位数严格对应同一窗口；`/metrics` 新增 live entities/NPC/projectile/status 与 process CPU/goroutine/heap/GC，输出 `scripts/m7_standalone_summary.py`。Windows 本机结果：16 客户端 60s 0 超预算、p99 586.7µs；32/56/64 60s p99 998/1587/1702µs、各 1/1/2 次 >16.67ms；16 客户端 610s soak 36600 ticks、5 次超预算（0.014%）、p99 709.9µs、max 63.5ms、0 丢事件、goroutine 9→9、堆 4.9MB、实体 22/NPC 5 有界。极少数尾脉冲更像 Windows 宿主调度（max 63ms > GC 总暂停 42.5ms），不是稳定瓶颈；未放宽 `over_budget_zero` 断言、未做无依据优化、不外推生产容量。
- **PowerShell**：Git Bash 从全部 PATH `git.exe` 推导 + uname 类型校验 + 空格路径/缺依赖/子进程退出码测试；CI Windows clean checkout 非项目目录实际跑通 72 项演示。

## M7-03 实测更新（2026-12-23，分支 `m7/integration-delivery`）

- **有界 Tick 诊断**：`TickDiagnostics`（默认关闭，`-tick-diag` 显式开启；`-tick-diag-slow` 默认 8ms、`-tick-diag-max-slow` 默认 256）在慢 tick 时记录同一 tick 的 `adapter_start/end_mono_ns`、`activity_span_ns`、`adapter_step_ns`、`world_ns` 与 11 个 World 阶段（npc_inputs/movement/history/ability_fire/resolve_hits/projectiles/statuses/lifecycle/fortresses/persist/finalize）、`unattributed_world_ns`、DrainEvents 调用/事件数、snapshot prep（OwnState/EntityRecords 次数与 max）、transport Send 次数/字节/总耗时/max、最大未观测 gap、inputs/entities/npcs/projectiles/statuses/clients、nav 搜索/失败/停滞/耗时 delta、GC 次数/累计 pause、goroutine、heap；`GET /debug/tick-diag` 返回 summary+有界 slow 环；诊断路径只在显式启用时安装（`World.diag==nil` 生产零改动）。
- **导航失败分类与回放**：`findPath` 返回 `(path, reached, reason, expansions)`；原因 `start_snap_failed`/`goal_snap_failed`/`search_budget_exhausted`/`unreachable`/`path_too_long`；World 原子计数导出 `game_nav_fail_start_snap/goal_snap/budget/unreachable/path_too_long` 与 `game_nav_searches/failures/replans/stalls`，并保留 64 条 `NavFailureRecord` 环（tick/from/to/realm/reason/expansions/gate_blocked）供 `/debug/nav-failures` 与 `TestNavFailureReplay` 回放。`loseTarget` 增加 `game_npc_target_lost`；新增 `game_live_npcs_engaged`、`game_npc_combat_ticks`、`game_npc_deaths/respawns`、`game_player_deaths/respawns`、`game_npc_reinforcements`。
- **回放结论（真实 Vado 几何）**：自然 610s 窗口 61/61 记录精确复现；61 条 `goal_snap_failed` 全部为目标高于地面 0.65–1.51m（> `NpcSameFloorTol=0.62`，目标跳跃中），吸附到最近地板层后 61/61 可达；自然 16 的 45 条 `unreachable` 与 NPC 持续负载夹具中的 `search_budget_exhausted` 经无界 BFS 证实为目标/起点落在中心 8×8m keep 塔楼内部的 60 格孤立导航分量（尖塔 concave one-sided 墙：内部可走出、外部不可进入，属既有地图结构），不是可达路径被误拒；持续 NPC 场景 `goal_snap` 吸附后全部可达（npc16 53/53、npc32 60/60、npc64 62/62）；stalls=0、teleports=0。验收夹具 `-load-npcs` 已从 `VadoDummyPos`（z=-6，环上有 2 点落入孤立 room）移到北院 `(0,10.2,-11)` 主连通区（默认关闭，不影响正式世界）。
- **持续 NPC 负载对照**：验收专用 `cmd/go-zone -dummy=false -load-npcs 6 -load-npc-hp 12000 -load-npc-respawn 4s -load-npc-radius 3.5` 在 `(0,10.2,-11)` 生成 6 个 Hollow Guard（HP/感知60/全向/拴绳60/RespawnTicks4s），`cmd/m7-loadbot -aim=nearest` 寻敌战斗；`/metrics` 每秒采样形成 `world_series`（live_npcs/engaged/deaths/respawns/reinforcements/target_lost/nav counters）。固定机器（Windows 10.0.26100，i7-13650HX 14C/20T，Go 1.23.2）60s：16/32 客户端 **PASS**（over=0；alive/engaged=1.0；16 无 NPC 死亡，32 NPC 死/生 5/5；p99 5196/5619µs）；64 客户端 **FAIL**（over 2 + control_drops 768；但 NPC 6/6 全程存活、engaged_frac=1.0、30.00Hz、events_dropped=0、NPC 死/生 11/11、p99 1661µs/max 8498µs）。64 有界诊断（`-tick-diag-slow 6ms -tick-diag-max-slow 1024`）：4 个超预算 tick 1045/2406/3432/3575 与 diag `activity>=16.67ms` 4 条一一对应（activity 17.38–26.04ms，send 15.70–23.71ms/1024–1856 次/单次 max 0.09–0.21ms，adapter 0.61–1.38ms，snapshot prep 0.22–0.37ms，gap 0.01–0.20ms，events_drained 30–56）；tick3432 activity 26.04ms ↔ TickFire max 26.16ms。主导瓶颈是事件突发时 O(clients×events) 的逐客户端 UDP Send 循环（箭矢 SPAWN/DESPAWN 与 HIT 广播），无 GC/锁/调度归因证据；未改冻结 TickFire/事件语义、未放宽断言；建议 16/32 并发或后续协议级批量/合并事件评审。
- **自然 610s 诊断**：16 客户端 `-npc -fortress -fortress-store file -join-loadout mixed -acceptance-control -tick-diag -tick-diag-slow 6ms`：PASS over=0，p99 727µs/max 5939µs，30.00Hz、events 144112/acked 144080/dropped 0；34 条慢记录中 32 条是 0→16 客户端加入期正常 60Hz 间隔（gap≈16ms、adapter/world/send<0.7ms、窗口外），窗口内仅 2 条：tick2391 activity 6.30ms（movement 5.77ms 首次寻路）与 tick26776 activity 6.73ms（send 5.64ms/40 calls max 3.61ms），均低于预算。
- **真实实库 L2b**：独立 `cmd/go-zone` 进程 + 两个真实 UDP 客户端（真实登录/真实 starter 背包装备/真实票据/真实战斗/3 击杀/真实 KillRewardSink 结算与任务/重启读回）在 GitHub Actions Real job（`1217d07`，run `51368401828`）PASS；控制面修复：`join_zone` 注册表全失联返回 UNAVAILABLE（码14）而非空 zone 票；本机 Godot headless `GoZoneTransport` 探针连独立 Zone PASS（`snapshot_tick=464`），真实双图形双窗口仍 BLOCKED/NOT RUN。

## M7-04 实测更新（2026-12-24，分支 `m7/integration-delivery`）

- **存活统计口径修正（A）**：`World.publishLiveStats` 原先把未清理的尸体也计入 `live_npcs`；M7-04 改为仅统计 `!e.Dead` 的存活 NPC，并分列 `game_npc_registered`（注册实体含尸体）、`game_npc_corpses`（死亡待清理尸体）、`game_live_npcs`（存活）、`game_live_npcs_engaged`（存活且 `NpcCombat`）；新增每 tick 累计 `game_npc_ticks_total`、`game_npc_alive_any_ticks`、`game_npc_corpse_ticks` 与 17 桶存活直方图 `game_npc_alive_ticks_0..15`/`16plus`，验收脚本据此区分“始终至少一名存活”“每 tick 全部配置 NPC 存活”“有交战 tick 比例”，不再用 1 s 采样推断每帧存活；同体复活、新实体补员、堡垒换防/增援/撤走/尸体清理均有用例（`npc_alive_stats_test.go`、独立复核 `review_alive_test.go`）。
- **线缆级事件/ACK 诊断（B）**：逐 tick 记录 drained 事件类型、首发送/重传（按 `(session,event seq)` 判定，携带真实 26B Header 字节）、扇出收件人数、发送调用/字节按消息类型、入站消息与 ACK 到达数；`game_live_npcs` 等存活指标同上；`tickfire_zone_control_drops_critical` 与普通 `ControlDrops` 分列；loadbot 增加 ACK/重复事件计数与 `random|burst|stagger` 发射相位。64 客户端 60s 实测证明应用侧 `first_sends == drained × recipients` 无重复广播；burst 下 `重传数 == 客户端重复事件数 == 额外 ACK 入站`，根因是 TickFire v0.5.1 逐事件×逐客户端 UDP Send 与 control 队列/重传反馈放大（详见 `TICKFIRE_v0.6.0_EVENT_BATCHING_REVIEW.md`）。
- **同 Tick 寻路慢搜索追踪与有界退避（B）**：`/debug/nav-slow` 有界环记录每次慢搜索的 tick、触发 NPC/状态、目标/状态/落地/Y、起终点、reason/reached/expansions/路径长度、瓦片缓存 tiles/builds/evictions/cell/edge、门状态与耗时；与 `/debug/tick-diag` 按 tick 关联 World 阶段、send、未观测 gap、GC/goroutine。M7-04 16 客户端 610s 诊断（`B/npc_16_610s_diag`，优化前）实测：4350 次搜索/2710 次失败（`goal_snap` 2059 + `search_budget` 651），663 条慢搜索（651 条 4096 展开预算耗尽，全部 `npc_state=3` 交战、目标 grounded、目标落在 keep 内部/出生点 `(0,-4)` 的孤立导航分量；其中 5 条伴随瓦片冷构建，预热期 tick823 冷构建 83 tile/5106 cell 耗时 57.3ms、窗口内单次最高 26.1ms），慢搜索总耗时约 4.01s/610s；同 tick 对齐：tick28114 两次预算搜索 31.9ms ↔ activity 32.5ms/world 32.3ms/npc_inputs 32.1ms，tick23868/24308/24318/24302/24320 均与 activity 24.5–33.7ms 对齐（16 条与 tick-diag 慢记录匹配），这些 tick GC 为累计计数、max_unobserved_gap ≤0.4ms；该诊断轮 over_budget=30 中仅 6 个 tick 直接对应慢导航搜索，其余为宿主/调度/Send 尖峰（如 adapter 外 36–49ms、单次 UDP Send 20ms、history 32ms）；同一轮 `inputs_rejected=98844` 经查是 loadbot 在宿主卡顿后持续发送已消费 tick（旧 harness 节流缺陷，正式客户端有 tick 同步），已让 loadbot 落后时按 snapshot lead 追赶（不降低 60Hz 批频率/事件/可靠性）。
- **有界失败退避**：steer 层记录失败搜索的 goal/gate/retry tick；同 goal/gate 重复失败时等待 `NpcNavFailBackoffTicks=60 + netID%60`（1–2s，按 NPC 错峰）再重试，期间保留已有 partial path（无路径时维持原直走行为）；目标移动 >1.5m、垂直变化 >0.62m（跳跃落地/切层）、门状态变化或成功搜索立即清除/重试；`game_nav_fail_backoffs` 记录跳过次数。回归：`nav_backoff_test.go` 覆盖落地立即重试、预算耗尽有界重试+恢复、破门立即重试、360 tick 重试频率上界；`TestNavWaypointAllStarts`（262 起点）、跨层追击、环形停滞检测、破门返家均通过。60s 诊断对照：优化前 16 客户端 searches=398/failures=230；30 tick 调参档 237/96/backoffs=144；终态 60 tick 档 16/32/64 客户端诊断 searches=320/256/170、failures=112/80/56、backoffs=182/100/68、budget 搜索 32/12/10（原 398/351/231 搜索中的 budget 42/50/8，goal_snap 由 188/189/118 降至 80/68/46）；单次 4096 展开预算搜索热缓存约 4–8ms，首次冷瓦片构建 82–88 tile 约 16–20ms（预热/窗口各见 1 次），仍是 60s 诊断轮 1–2 个超预算的原因之一（另一类为宿主调度/Send 脉冲），严格断言 FAIL 保留详见 `SUMMARY.md`。
- **终态 16 客户端 610s 正常模式**（`D/npc_16_610s`）：搜路 2832/失败 991（goal810+budget181）/backoffs=1700/stalls=0（对比 M7-03 soak 4577/2770：搜索 -38%、失败 -64%）；严格 **FAIL over_budget_zero=8/36600 (0.0219%)**、game p50/p95/p99/max=219.2/421.9/625.5/29138.9µs、TickFire 539/1299/4209/30039µs、30.00Hz、events 212400 全 ACK/0 dropped、control_drops=0、inputs_rejected=0；NPC 存活统计：alive_any=1.0、全配置存活 30385/36600=0.8302、尸体 tick 6215=0.1698、engaged=1.0，NPC 死/生 27/27、玩家 582/586；正常模式无同 tick 诊断，8 个超预算 tick 保留未归因。终态 16 客户端 610s 诊断模式（`D/npc_16_610s_diag`）：**FAIL over_budget_zero=4/36601 (0.0109%)**，game p50/p95/p99/max=277.8/506.6/723.0/40997.6µs、TickFire 558/1567/3092/64150µs、30.00Hz、events 213232 全 ACK/0 dropped/control_drops=0/retrans=0/inputs_rejected=0；寻路 searches=2660/failures=1003（goal800+budget203）/backoffs=1643/stalls=0；窗口 203 条 4096 展开预算慢搜索耗时合计 1.036s（旧 4.012s）、单次最高 11.285ms（旧 26.097ms）、无寻路 tick 达到 16.67ms；4 个超预算 tick 全为非寻路：3 个 adapter 外宿主暂停 21.79/41.00/22.08ms（world 0.24–0.27ms、nav_delta=0、gap≤0.01ms）与 tick25171 单次 UDP Send 63.12ms（send 63.87ms、TickFire 64.15ms）；GC 累计 418/pause 13.70ms、goroutine 8→8、CPU 8.38% 单核。严格失败保留。
