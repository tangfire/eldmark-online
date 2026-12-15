# go-zone-server — Eldmark Online Dedicated Zone

Eldmark Online 的 Go Dedicated Zone 服务端：60Hz 权威固定 Tick、自定义 UDP 应用协议、
移动/近战攻击/命中伤害/死亡重生的权威模拟，以及由 Nakama 控制面签发的短期 HMAC 进区票据验签。

行为基线来自 `eldmark-original`（只读参考）：移动常量、三段 light 连段、扇形命中几何与
延迟补偿回溯均按原版 GDScript 数值移植，简化部分见下文“与原版的差异”。

## 构建与测试

```bash
cd go-zone-server
go build ./...
go test ./...          # 单测 + 双客户端 UDP 端到端
go test -run TestFullChain -v ./internal/e2e/   # 端到端链路详细输出
```

## 启动

```bash
export ZONE_TICKET_KEY='shared-secret-with-nakama'
go run ./cmd/go-zone \
  -addr 127.0.0.1:24700 \
  -zone vado_gris \
  -tickrate 60 \
  -metrics 127.0.0.1:24701
```

可选功能域 flags：

```bash
  -npc                          # M5 courtyard bandit（NPC AI 切片）
  -npc-respawn=120s             # bandit respawn_base_s
  -fortress                     # M5 堡垒切片（capture/gate/garrison）
  -fort-gate-health=9000        # 城门血量（E2E 用100）
  -fort-capture-s=30s           # 单人占领时长（E2E 用8s）
  -fort-guard-respawn=180s      # 守卫补员（definition 默认180s）
  -fort-captain-respawn=300s    # 队长重生（definition 默认300s）
  -fort-passive-garrison        # 图形 E2E：守卫/队长不感知不攻击、血量100
```

metrics: `curl http://127.0.0.1:24701/metrics`（tick p50/p95/p99、快照/事件/输入计数、
票据拒绝、时钟粒度样本数等）。

端口约定：UDP 24700（旧 Zone 为 24600，不冲突）；metrics 24701。

## 协议（DRAFT v1，详见根目录 PROTOCOL.md）

- 26 字节小端 header：magic `EZ`、version、type、flags、sessionId、seq、ack、ackBits。
- CLIENT_AUTH（签名票据）→ SERVER_WELCOME / SERVER_REJECT；
  READY → spawn + 初始快照；INPUT_BATCH（tick 索引 + 冗余副本）→ SNAPSHOT（30Hz）；
  EVENT（有界重传）+ EVENT_ACK；PING/PONG；LEAVE。
- 客户端不上传坐标、血量、伤害或命中结果；身份只来自验签票据。

## 与原版的差异（诚实清单）

- 碰撞为简化模型：平地（内院 y=10.2，与客户端地形对齐）+ 竞技场边界墙
  （庭院 HalfX=20 通到西墙城门），无 Godot CharacterBody3D/斜坡/边缘/场景几何
  （architecture/SIMULATION.md 策略 B：服务器权威 + 有界预测）。
- 命中判定无视线（LOS）射线（空旷场地无阻挡物）；无格挡/招架/闪避/重击/投射物。
  NPC AI 已有 M5 切片（感知/仇恨/令牌/拴绳/重生；无巡逻路线、无 LoS 遮挡、无 Boss）。
- 伤害公式实现了结构但统计默认为 0（无护甲/抗性/暴击），即最终伤害 = 基础伤害。
- 玩家最大生命固定 100，未接进度系统（属性/装备公式未迁移）。
- 快照广播全部实体（无 AOI 兴趣管理；堡垒以 STRUCTURE 记录随快照携带，
  原版的 OBJECT_STATE 增量在客户端桥接层重建，见 architecture/FORTRESS_MIGRATION.md）。
- 堡垒切片（M5 第二域）：状态机/城门/占领/驻军/重生点/奖励触发已迁并三层验收；
  未迁 FortressPersistence、fort_* debug 命令、进入/离开可见集事件、逐阵营 HUD
  presence、Hollow 巡逻与队长特殊招式、approach_routes/scoreboard/battle_log；
  图形 E2E 用 `-fort-passive-garrison`（切片专用开关，原版无）。
- 本机（Windows VM）时钟粒度约 0.1–1ms，空载 tick 工作时长低于粒度会记为 0 样本
  （`tickfire_zone_tick_zero_samples`），percentile 只统计非零样本。

## 目录

- `internal/protocol`、`transport`、`internal/zone` 已抽取到项目一 **TickFire**
  （github.com/tangfire/tickfire，go.mod 以明确 tag `v0.2.0` 引用，
  不使用本地 replace）：线路编解码、UDP transport、输入队列、调度器、单写者 actor、metrics。
- `internal/game` — Eldmark 玩法适配（移动/战斗/世界状态/NPC/堡垒）+ `zone.Game` 适配器
  （`fortress.go` 状态机、`fortress_controller.go` tick 接线、`faction.go`、
  `respawn_rules.go`、`war_score.go`；迁移表 architecture/FORTRESS_MIGRATION.md）
- `internal/auth` — HMAC 票据签验与 `zone.AdmissionVerifier` 实现
- `internal/e2e` — 双客户端真实 UDP 端到端测试（含堡垒 wire 验收2项；
  双图形客户端验收见根目录 scripts/m3_e2e.sh）
- `cmd/go-zone` — 服务端入口；`cmd/ticket-verify` — 票据离线/在线验证工具
