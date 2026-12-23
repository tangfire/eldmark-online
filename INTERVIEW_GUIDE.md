# 面试指南：TickFire + Eldmark Online（Nakama + Go Dedicated Zone）

> 本指南已按 2026-12-23 M7-01 状态更新；旧的 M3/M4 数值/“未迁移”描述已失效，以本文件与 `M7_CAREER_DELIVERY_CN.md`、`M7_01_SOURCE_READING_CN.md`、`architecture/PLAYER_COMBAT*.md`、`test-results/m7-01/20261223-145819/SUMMARY.md` 为准。只描述实际实现与实测证据；Docker 阻塞的真实容器/双图形验收标为 BLOCKED，不伪造。

## 1. 三分钟与十分钟路线

- **3 分钟**：`M7_CAREER_DELIVERY_CN.md` §1（定位→Nakama/Go Zone/TickFire 分工→60Hz 无 IO/一致性两个难点→可验证性→边界）。
- **10 分钟**：同文件 §2（先跑 `bash wt-integration/scripts/m6_4_demo.sh`，再讲架构/调用链/一致性/异步持久化/客户端桥接/性能/限制）。
- 最短可复跑命令（无需 Docker）：

```bash
cd D:/FedLab04/eldmark-nakama-migration
bash wt-integration/scripts/m6_4_demo.sh          # 期望 M6_4_DEMO_OK
# Windows PowerShell:
powershell -NoProfile -ExecutionPolicy Bypass -File wt-integration\scripts\m6_4_demo.ps1
```

## 2. 架构与职责边界（被问到就这么讲）

- **Nakama（控制面 + 权威存档）**：device 账号/会话、角色身份/CharRef、等级/XP/金币、背包/装备、战斗权威快照、消耗品确认、商人、任务、聊天/组队、Zone 注册/票据、击杀贡献奖励与堡垒版本化 Storage。生产代码在 `wt-integration/nakama-server/`；测试用内存 OCC `fakeStore` 模拟 Storage 版本 CAS（**不是**真实 PostgreSQL）。
- **Go Dedicated Zone（实时面）**：60Hz 单写者 `World.Step`，输入队列、移动/真实地图碰撞、动作机、伤害、投射物、状态/技能、NPC AI/导航/战斗、堡垒、贡献/击杀奖励意图；外部队列/worker 只处理奖励结算、快照/消耗品、堡垒持久化，不在 tick 中做文件/HTTP/数据库 IO。代码在 `go-zone-server/`。
- **TickFire v0.5.1**：Zone actor、固定 Tick、UDP 传输、快照分片/assembler、事件 ACK/重传/有序交付、JoinEvents、metrics；通过 Go module `github.com/tangfire/tickfire v0.5.1` 使用，**未修改框架**，无 local replace/go.work。
- **Godot 客户端**：保留原场景/预测/插值/UI；`GoZoneTransport` 做原 `NetMessages` ↔ Go 协议翻译（含 Go 故障/版本兼容桥接）、`NakamaFlow` 登录/取票/角色。真实图形客户端回归在本轮受 Docker 阻塞，本轮完成了 headless 套件。

## 3. 高频问题与深入追问

完整版见 `M7_CAREER_DELIVERY_CN.md` §8；核心要点：

1. **为什么不用 Nakama Match 做 60Hz？** 职责边界（动作模拟 vs 控制面/存档）；未做同机 benchmark，不宣称性能绝对优势（`FRAMEWORK_CHOICES.md`）。
2. **60Hz 怎么不被 IO 拖慢？** `World.Step` 只做不可变快照/合并/回执；固定 worker 有界队列；失败指数退避、版本冲突保护、限时 Flush/Close、读失败禁写保护；50ms 慢写注入下 tick p99 3.1µs/max 15.4µs（同步基线 50.6965ms），120 tick 失败仅 3 次写尝试（同步基线 120）。
3. **经济/消耗品一致性怎么保证？** Nakama OCC + Revision + 幂等键参数指纹（同 ID 换参数 code 9 拒绝）；`settle_combat` duplicate 改只读 `peekCharacter` 不涨 Revision；消耗响应 Revision 设快照下限，pending 槽位防旧快照覆盖；确定 4xx 回滚，离区清理 pending。边界：已扣药但回复永久丢失且无 outbox 时依赖周期快照校正，不能虚假承诺“绝不吞物”。
4. **Go↔Godot 动作机一致性？** 760 tick 黄金轨迹逐字段对比、31 条伤害向量、投射物量化/连续碰撞一致；`M6_4_SOURCE_READING_CN.md` 有真实调用链/状态图/时序。
5. **Go 冻结协议下客户端怎么显示战斗？** 技能 HIT 16384+/状态 32768+ 直通 `CombatSource`；权威 HIT 推断武器 LOADOUT；箭矢复用 SPAWN/DESPAWN 合成 PROJECTILE 事件并显示 quick/drawn/volley 样式；`bow_slowing_shot` 合成 slowed STATUS；OwnState 缺失字段用客户端预测保留并明确标为预测/估计；真实权威显示需协议扩展（`TICKFIRE_GAP_APPENDIX_M7.md`）。
6. **负载数字怎么读？** 区分纯逻辑、真实 UDP 同进程夹具、真实独立进程、图形观察者；区分高分辨率 `game_tick` 与 TickFire `time.Now`（Windows 亚毫秒零样本）及批均值；报告样本/零样本/超预算/CPU/内存/GC/网络/实体/快照完整率；不推算生产容量。
7. **为什么 Docker 阻塞不算完成？** 真实容器/PostgreSQL 与双图形验收必须真实运行；本轮完成生产处理器+内存替身/HTTP 契约 fake/真实 `cmd/go-zone` 进程/Godot headless/WSL `-race`/插件构建，并明确 BLOCKED，未用替身冒充。

## 4. 当前实测数据（可引用；截至 M7-01）

- 演示：`scripts/m6_4_demo.sh` 输出 `M6_4_DEMO_OK`；新检出 `core.autocrlf=true/false` 均通过。
- Go Zone：`go test ./...` 全绿（game 约 6s、e2e 约 3min 含真实进程/负载/弱网）；Nakama `go test .` 全绿（约 3.5s）。
- Godot headless：`test_go_` 30、`test_projectile_world` 8、`test_combat_feedback` 32、`test_combat_animation` 34、`test_net_client` 35、`test_status_icons` 6、`test_ability_input` 2、`test_hud_combat` 37 全绿。
- Linux：WSL OracleLinux_9_1 副本 `go test -race` 全绿；Nakama 插件构建 `backend.so` 约 23 MB。
- 负载（同进程夹具，8–64 客户端，5s 窗口）：全部 `over_budget=0`，快照 ~30.0–30.1Hz/客户端，窗口快照交付比 1.000；64 客户端 courtyard 高分辨率 tick p50/p95/p99/max=68.7/146.9/381.0/498.8µs，arena 64=500.8/739.5/1178.7/1711.6µs；具体表格与样本/零样本/CPU/内存见 `M7_CAREER_DELIVERY_CN.md` §4。
- 真实图形客户端/真实 Nakama 容器：**BLOCKED**（Docker rc=124），无本机 M7 截图；`godot-client/docs/screenshots/` 是上游参考图，不能配新功能说明。

## 5. 源码阅读路线

1. `wt-integration/README.md`（当前分支、架构、快速开始、限制）
2. `wt-integration/architecture/PLAYER_COMBAT.md` + `PLAYER_COMBAT_ACCEPTANCE.md`
3. `M6_4_SOURCE_READING_CN.md`（M6-4 玩家战斗/成长/持久化中文精读）
4. `M7_01_SOURCE_READING_CN.md`（M7 行尾/异步持久化/一致性/Godot 桥接/堡垒 Storage/负载）
5. `go-zone-server/internal/game/world.go` → `combat.go` → `projectile.go` → `status_effects.go` → `fortress_persistence.go`
6. `nakama-server/idempotency.go` → `inventory_rpc.go` → `merchant_rpc.go` → `progression_rpc.go` → `fortress_state.go`
7. `godot-client/scripts/client/net/go_zone_transport.gd` → `projectile_world.gd` → `net_client.gd` → `client_prediction.gd`
8. `TICKFIRE_GAP_APPENDIX_M7.md`（只读差距与扩展建议）
