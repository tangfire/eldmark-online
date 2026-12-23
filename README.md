# Eldmark Online · Go Dedicated Zone + Nakama

> 当前开发分支：`m7/integration-delivery`（基线 `m6/player-combat` `dd1fd92`；`main` 仍为 `ccf08f4`）。
> 运行时依赖：TickFire `github.com/tangfire/tickfire v0.5.1`（未修改 TickFire / `eldmark-original` / `nakama-template-original`）。
> 最新离线验证：Go Zone/Nakama 全量测试、Godot headless 受影响套件、WSL Linux `-race`、Nakama 插件构建均通过；真实 Nakama/PostgreSQL 容器与双图形客户端验收受本机 Docker 守护进程无响应（`timeout 15 docker version` rc=124）阻塞，未用替身冒充。

## 1. 项目是什么

Eldmark Online 是一个用真实 Godot 动作游戏内容验证 **Nakama 控制面 + Go Dedicated Zone 实时面** 分工的联机服务端项目：

- **Godot 客户端**保留原版预测、插值、动画、战斗反馈、HUD 与资源；只把传输层替换为 `GoZoneTransport`（UDP 到 Go Zone）并保留 `NakamaFlow`（登录、角色、取票）。
- **Nakama Go runtime**（`nakama-server/`）负责账号/角色身份、等级/XP/金币、背包/装备、战斗权威快照、消耗品确认、商人、任务、组队/聊天、Zone 注册与票据签发、奖励结算与堡垒版本化存储。
- **Go Dedicated Zone**（`go-zone-server/`）负责 60 Hz 单写者权威模拟：输入队列、移动与碰撞、动作机、伤害、投射物、状态/技能、NPC AI/导航/战斗、堡垒、击杀贡献与异步外部 IO。
- **TickFire v0.5.1** 提供 Zone actor、固定 Tick、UDP 传输、快照分片/重组、事件 ACK/重传、metrics 等运行骨架。

```text
Godot Client ──HTTP/WS──> Nakama (accounts, progression, inventory, merchant, quests,
   │                       party/chat, join_zone ticket, authoritative snapshots)
   │  UDP (frozen TickFire v0.5.1 wire: DRAFT v1 + v3 SPAWN)
   ▼
Go Dedicated Zone (60 Hz single-writer World.Step)
   ├─ movement/collision, action machine, damage, projectiles, statuses/abilities
   ├─ NPC AI/navigation/combat, fortress state machine
   └─ background workers only: reward settler, snapshot/consume fetcher,
      fortress persistence (bounded async workers + coalescing/backoff)
```

### TickFire 与 Nakama 如何分工

| 关注点 | 归属 | 说明 |
|---|---|---|
| 账号、角色身份、存档、等级/装备/背包/金币/任务/社交 | Nakama Go runtime + Storage | 服务端唯一真值；客户端只提交意图 |
| 进区票据、Zone 注册与分配 | Nakama RPC + HMAC 票据 | Zone 验签、防重放、票据带已校验角色身份 |
| 60 Hz 输入→移动→战斗→快照/事件 | Go Zone + TickFire actor | 单写者、确定性 seeded RNG、固定 Tick |
| 奖励/消耗确认/快照/堡垒持久化等外部 IO | Go Zone 后台 worker | 不进 `World.Step`；异步回执在 Step 前应用 |
| 快照分片/事件 ACK/重传/metrics | TickFire v0.5.1 | 冻结协议，不为游戏功能私改框架 |

## 2. 已实现且有真实运行证据的玩法

- **动作与战斗**：轻击连段、重击蓄力/取消、格挡/招架/破防、闪避（27t、无敌 `[3,18)`、4.5m、300 体力）、输入缓冲/交换/冲刺、体力、背刺暴击/护甲/抗性完整伤害公式、延迟补偿回溯。
- **投射物与技能**：普通箭/满蓄力箭、连续线段碰撞（薄墙/门/地板/胶囊/友军穿透/闪避/格挡/盾墙）、`bow_quick/bow_drawn`、六个原版技能（`bow_volley`、`bow_slowing_shot`、`bow_evasive_shot`、`shield_bash`、`shield_rush`、`shield_wall`）。
- **状态系统**：8 槽 REFRESH/STACK/STRONGEST、精确脉冲/过期/死亡清理/作者移除、减速/定身/易伤/吸血等真实模拟影响。
- **权威成长与装备**：Nakama 签名 `zone_combat_snapshot`（等级、两武器槽、护甲、消耗品计数、Revision）；Zone 异步拉取/周期刷新，版本/身份护栏拒绝旧快照。
- **背包/消耗品/商人**：物品定义/UID/槽位/容量/堆叠/拆分/合并/穿脱/销毁/幂等；药水“预留→Nakama 确认→生效”，确定拒绝回滚；服务器定价买/卖/回购（OCC/幂等/审计）。
- **NPC 与 Boss**：巡逻/导航/追击/攻击令牌/拴绳/重生、队长特殊攻击（sweep×2→不可格挡 crush）、半血增援、两命奖励链、尸体/换防。
- **堡垒与持久化**：占领/城门/队长/阶段截止时间；异步持久化（不可变快照、按堡垒合并、有界 worker、失败退避、版本冲突保护、限时 Flush/Close、启动读失败禁止覆盖真实档）；内存/本地文件/版本化 Nakama Storage 后端。
- **跨模块链**：进区→穿装→战斗→消耗→任务/XP/金币→升级→换装→切区→重连；重复请求/响应丢失/重启恢复/同名与多角色隔离。
- **Godot 表现桥接**：技能 HIT `16384+`/状态脉冲 `32768+` 原样进入 `CombatSource`；权威 HIT 推断武器并发出 `LOADOUT`；箭矢 SPAWN/DESPAWN 转为 `PROJECTILE` 事件并显示 quick/drawn/volley 样式；`bow_slowing_shot` 命中合成 slowed `STATUS`；Go 模式预测保留体力/冷却/非 LIGHT 动作；断线/切区清理临时状态。

## 3. 真实验证层次（不混用）

| 层次 | 命令/位置 | 当前结果 |
|---|---|---|
| Go 规则/模拟单测、黄金向量、重放、性能、持久化 | `cd go-zone-server && go test -count=1 ./internal/game` | PASS（含 31 伤害向量、760 tick 动作机轨迹、重放/生命周期/异步持久化/性能） |
| Go 真实 UDP 协议与真实 `cmd/go-zone` 进程 | `cd go-zone-server && go test -count=1 ./internal/e2e` | PASS（闪避/弓箭/技能/组队 Boss/消耗确认/真实进程/堡垒 Nakama 后端/负载/弱网） |
| Nakama 生产 RPC 处理器 + 内存 OCC 存储替身 | `cd nakama-server && go test -count=1 .` | PASS（身份/进度/背包/商人/任务/聊天/组队/快照/消费/堡垒 Storage 契约） |
| 真实 Nakama + PostgreSQL 容器 / 双图形客户端 | `scripts/m7_real_nakama_e2e.sh`、既有 `m6_*_e2e.sh` | **BLOCKED**：Docker 无响应（rc=124）；脚本与负例已就绪，恢复后补跑 |
| Godot headless | `Godot_v4.7.2 --headless --path godot-client -s res://tests/run_tests.gd -- --filter=test_go_` 等 | PASS（`test_go_` 30 项；受影响套件 projectile_world/combat_feedback/combat_animation/net_client/status_icons/ability_input/hud_combat 全绿） |
| WSL Linux `-race` | `scripts`/证据目录 `P-race-wsl.log`、`B-race-wsl.log` | PASS（game/combatsnap/reward/control/auth/e2e） |
| Nakama 插件构建（Linux 口径） | WSL `CGO_ENABLED=1 go build --trimpath --mod=vendor --buildmode=plugin` | PASS（约 23 MB `backend.so`） |
| 性能/容量 | `scripts/m7_perf_matrix.sh`；`test-results/m7-01/.../perf/` | 见 `M7_CAREER_DELIVERY_CN.md` 性能节；同进程测试夹具，不是生产容量承诺 |

> 证据日志位于迁移根 `test-results/`（被 `.gitignore` 忽略，不随 clone 下载）；本轮证据目录 `test-results/m7-01/20261223-145819/`。

## 4. 快速开始（无需 Docker）

前置：Go 1.23+；Godot 4.7.2 仅 Godot headless 测试需要；PowerShell 入口需要 Git for Windows（Git Bash）。

```bash
# 最短可复跑演示（Nakama 生产处理器 + 真实 UDP/真实 cmd/go-zone 进程 + 规则/持久化 + 堡垒 Nakama 存储客户端）
bash scripts/m6_4_demo.sh
# 输出 M6_4_DEMO_OK；会逐个校验必需测试真实执行（零匹配/缺文件/失败即非零）

# Windows PowerShell 入口（内部定位 Git Bash）
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\m6_4_demo.ps1
```

## 5. 运行测试

```bash
# 1) Go Zone 全量（Windows 原生；e2e 约 3 分钟）
cd go-zone-server
go vet ./...
go build ./...
go test -count=1 ./...

# 2) Nakama 生产处理器全量（内存 OCC 替身，不是真实数据库）
cd ../nakama-server
go vet ./...
go test -count=1 .

# 3) Godot headless（Go 传输/战斗表现/投射物/反馈/动画/状态/HUD）
cd ../godot-client
../../.tools/Godot_v4.7.2-stable_win64_console.exe --headless --path . \
  -s res://tests/run_tests.gd -- --filter=test_go_
# 其他受影响套件：--filter=test_projectile_world / test_combat_feedback /
# test_combat_animation / test_net_client / test_status_icons /
# test_ability_input / test_hud_combat

# 4) 最新版本负载矩阵（8/16/32/56/64 客户端 + arena/npc/fortress + 故障/弱网）
bash scripts/m7_perf_matrix.sh

# 5) 干净环境自检 / 黄金向量总门禁 / 性能基线对比 / CI
bash scripts/m7_preflight.sh
bash scripts/m7_golden_check.sh
python scripts/m7_perf_compare.py --base <baseline-dir> --current <current-dir>
# GitHub Actions: .github/workflows/ci.yml (ubuntu-latest + windows-latest:
# preflight, golden, demo, zone/nakama vet+build+full tests, Linux plugin build+perf)
```

跨平台/自动化补充：`scripts/m7_golden_check.sh` 跨两模块运行 26 项黄金/向量测试；`scripts/m7_perf_compare.py` 输出各报告高分辨率 p99/max/超预算/快照 Hz 并可选回归阈值；`TestOldSaveCompatibilityM7`、`TestFortressFileBackupRestoreDrill`、`TestFortressAsyncLongLifecycleRotations` 覆盖旧档、临时存储备份恢复与多轮异步换防。

Linux/WSL：`go test -race` 在独立副本运行（见证据目录 `race-wsl.sh`）；Nakama 插件构建使用 `CGO_ENABLED=1 go build --trimpath --mod=vendor --buildmode=plugin -o backend.so`。

## 6. 启动真实联机（需要可用 Docker）

```bash
# 1) 启动 Nakama + PostgreSQL（工作区约定端口 HTTP 8450 / realtime 8449 / console 8451）
cd nakama-server
ZONE_TICKET_KEY='<shared-secret>' docker compose up -d --build

# 2) 启动 Go Zone（按需启用战斗/堡垒/持久化/快照/奖励）
cd ../go-zone-server
ZONE_TICKET_KEY='<shared-secret>' go run ./cmd/go-zone \
  -zone vado_gris -addr 127.0.0.1:24700 -metrics 127.0.0.1:24701 \
  -nakama-addr 127.0.0.1:8450 -nakama-server-key defaultkey \
  -fortress -fortress-store nakama -party-rewards

# 3) 两个真实 Godot 客户端
godot --path ../godot-client -- --nakama=127.0.0.1:8450 --device-id=dev-a --name=Ana
godot --path ../godot-client -- --nakama=127.0.0.1:8450 --device-id=dev-b --name=Boris
```

**当前本机 Docker 不可用**，因此真实容器/数据库/双图形验收未运行；`scripts/m7_real_nakama_e2e.sh` 使用独立 compose 项目、独立卷/网络、动态端口，验证真实插件、Go Zone `-fortress-store=nakama` 写入/重启加载、签名更新/旧版本冲突/坏签名拒绝以及 PostgreSQL 重启后恢复。恢复 Docker 后先跑它，再跑既有 `scripts/m6_*_e2e.sh`。

## 7. 当前限制与未完成项

- **Docker 阻塞**：真实 Nakama/PostgreSQL 落库、隔离 compose 联机、双图形客户端完整闭环未实测（不伪报）。
- **冻结协议限制（TickFire v0.5.1）**：无 STATUS/HEAL/投射物专用事件；Godot 侧箭矢/武器/状态为兼容桥接/估计（权威命中与 DESPAWN 仍来自服务端）；OwnState 无体力/冷却/完整动作字节，客户端预测保留的体力/冷却/非 LIGHT 动作是本地预测 UI，不是服务器权威字段；真实服务端权威显示需要兼容协议扩展（见 `TICKFIRE_GAP_APPENDIX_M7.md`）。
- **原版内容未全迁**：90 件护甲/词缀/升级/宝石/银行/制作/市场等；商人/任务/奖励为已标注的最小切片；堡垒平台后端已接 Nakama Storage，但真实容器验收待 Docker。
- **性能口径**：`TestZoneLoad` 为同进程机器人 + 同进程 Zone + 真实 UDP；`TestCombatPerfScenarios` 为纯逻辑；均不是生产容量承诺，未用不足样本推算生产容量。
- **Godot 全量套件**：本轮运行受影响套件（见上）；完整 3,479 项回归未在本轮重跑。

## 8. 文档索引

- `architecture/PLAYER_COMBAT.md`、`architecture/PLAYER_COMBAT_ACCEPTANCE.md`：玩家战斗/成长/持久化架构与验收。
- `architecture/M6_4_SOURCE_READING_CN.md`：M6-4 中文源码精读（调用链/状态图/时序/版本一致性/重启恢复/面试问答）。
- 根目录 `M7_CAREER_DELIVERY_CN.md`：3 分钟/10 分钟路线、架构/时序图、性能报告、脱敏验收摘要、简历草案、高频问答、截图索引。
- 根目录 `M7_MAIN_INTEGRATION_PLAN.md`：主分支集成清单（基线/提交范围/风险/验证/回退/建议，不执行合并）。
- 根目录 `M7_01_SOURCE_READING_CN.md`：M7 工程集成/异步持久化/一致性/客户端桥接/负载源码精读。
- 根目录 `TICKFIRE_GAP_APPENDIX_M7.md`：TickFire 只读差距与兼容性附录。
- 根目录 `PROGRESS.md`、`MIGRATION_MATRIX.md`、`architecture/SIMULATION.md`：进度、迁移矩阵与模拟架构（含历史记录）。
- `godot-client/docs/screenshots/` 是上游美术/参考截图，**不是** M7 验收截图；M7 离线证据为日志/JSON/headless 测试。
