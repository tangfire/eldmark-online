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

- 碰撞为简化模型：平地（y=0）+ 竞技场边界墙，无 Godot CharacterBody3D/斜坡/边缘/场景几何
  （architecture/SIMULATION.md 策略 B：服务器权威 + 有界预测）。
- 命中判定无视线（LOS）射线（空旷场地无阻挡物）；无格挡/招架/闪避/重击/投射物/NPC AI。
- 伤害公式实现了结构但统计默认为 0（无护甲/抗性/暴击），即最终伤害 = 基础伤害。
- 玩家最大生命固定 100，未接进度系统（属性/装备公式未迁移）。
- 快照广播全部实体（无 AOI 兴趣管理）。
- 本机（Windows VM）时钟粒度约 0.1–1ms，空载 tick 工作时长低于粒度会记为 0 样本
  （`tickfire_zone_tick_zero_samples`），percentile 只统计非零样本。

## 目录

- `internal/protocol`、`transport`、`internal/zone` 已抽取到项目一 **TickFire**
  （github.com/tangfire/tickfire，开发期以 go.mod `replace ../../tickfire` 本地引用，
  发布时改为明确 tag）：线路编解码、UDP transport、输入队列、调度器、单写者 actor、metrics。
- `internal/game` — Eldmark 玩法适配（移动/战斗/世界状态）+ `zone.Game` 适配器
- `internal/auth` — HMAC 票据签验与 `zone.TicketVerifier` 实现
- `internal/e2e` — 双客户端真实 UDP 端到端测试
- `cmd/go-zone` — 服务端入口；`cmd/ticket-verify` — 票据离线/在线验证工具
