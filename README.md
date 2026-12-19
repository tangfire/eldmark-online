# Eldmark Online

这是求职项目二，用真实 Godot Eldmark 客户端和内容验证 TickFire。

## 目标运行架构

- Godot 通过 Nakama SDK 做登录/匹配/角色数据，并取得短期进区 ticket。
- Godot 通过 UDP realtime 协议连接本项目的 Go Dedicated Zone。
- Go Zone 负责 Tick、玩家输入、移动、战斗和 Zone 实体的权威结果。
- 项目一的 tickfire 提供可复用的网络/Zone 运行基础。
- nakama-server/ 是 Nakama Go runtime 代码目录，提供账号/匹配/Zone allocation控制逻辑。

## 当前状态（只列已由测试验证的能力）

**Godot 图形客户端 E2E 已验证**（`bash scripts/m3_e2e.sh`，两份报告 `"ok": true`）。
脚本运行后会在本地忽略目录 `test-results/m3/` 生成截图和报告，这些证据不随公开 Git clone 下载：

- 两个真实 Godot 图形客户端经 Nakama device 登录 → `join_zone` RPC 取 zone
  endpoint + 30 秒 HMAC 票据 → `GoZoneTransport` UDP 接入 Go Zone。
- AUTH/WELCOME/READY/spawn、输入与快照（本地预测 + 服务器 input ack 确认序号 +
  远端插值）、近战命中（HIT 90，伤害飘字与假人血条截图）、LEAVE 与对端 despawn 同步。
- **断线自动重连**（`--auto-reconnect` / E2E 驱动默认开启）：断开后重新 device 登录、
  join_zone 取新票据、重建会话并收到权威 spawn/快照；图形 E2E 强制关闭 UDP 实测
  reconnect 6–8 秒（报告 `reconnected:true` + `04_reconnected.png`）。
- **网络扰动（图形客户端级）**：100ms RTT ±20ms 抖动、5% 丢包、3% 重复（seed=7，
  Go Zone `-impair-*` 注入）下双客户端 E2E 全链路通过（test-results/m3-impair/，
  本地生成，不入库）。Go bot 级另有 100ms+10%+5% 与 60ms±30ms 乱序链路测试。
- **地形高度对齐**：Go Zone 实体使用真实地图内院高度（y=10.2 平台，实测
  10.14–10.26），画面地面正常、预测校正从 100–235/局降到 0–27（architecture/SIMULATION.md）。
- **多 Zone 切区（M6-1）**：两个真实 Go Zone 进程（`vado_gris_a` 24700 / `vado_gris_b`
  24702，各自向 Nakama `zone_heartbeat` 注册、`/status` 暴露 tick/sessions/capacity）。
  双客户端图形 E2E（`scripts/m6_zone_switch_e2e.sh`，本地 `test-results/m6-zone-switch/`）
  实测：`handoff_save` 同 save_id 二次→`duplicate=true` 同回执 → `get_zones` 选 B →
  `join_zone(zone_id=B)` → **两次回滚探针**（票据翻转→B 拒、不可达端点→AUTH 超时，
  均恢复同一旧会话）→ 新区 AUTH/WELCOME/READY/spawn **之后**才向 A 发 LEAVE →
  observer 见 A 侧 DESPAWN → 切后 `get_profile/get_quests` 与切前逐字段一致 →
  B 内移动+攻击（input ack 前进、新 HIT）→ 双方互证在 B（`zone_switch_*` 报告键
  全 true、`zone_switch_target=vado_gris_b`）。Go bot 侧 `switch_test.go`4 项
  （全序列/重放/满载/旧区死亡）与控制面 live（`multizone_live_test.go`：注册、
  分配、kill→lost→restart→恢复）同绿；**TickFire v0.2.0 零改动**。
- **真实地图碰撞与移动（M6-1B，依赖 TickFire v0.3.0 协议 v2）**：
  `tools/export_collision_geometry.gd` 从场景导出版本化 `tickfire-collision v1`
  JSON（624 形状 + Terrain3D 高度场 321×321），Go `collision_geometry.go` 加载后
  **玩家与 NPC 共用同一套查询**（`World.Step`→`Char.Simulate` 同路径，城门按
  owner/broken/realm 挡人）。城墙按原版实测为**单面**（Godot 探针：四面墙外侧进
  一律停 ≈4.89m、内侧出全部穿出），Go 以前面门（front=-(v1-v0)×(v2-v0)）+面法线
  滑动复刻；视线改精确线段求交（0.5m 采样会跨过 x=0 处仅 ≈0.26m 的薄墙，导致
  NPC 隔墙永不放弃）。北坡/南坡真实爬上 y=13.55 步道；NPC lost-target/拴绳/LoS
  与移动同源。验收：5 路线逐 tick Go↔Godot parity、`TestKeepWallsOneSided`
  （8 条对齐 Godot 探针）、`TestFortressApproachRoute`；**m6 图形 RC=0**
  （全部键 true 含双 ramp 键 `zone_switch_ramp`/`zone_switch_ramp_seen`）、
  **m3 图形 RC=0**（npc 拴绳不回归）。未做（不宣称）：导航/寻路、逐接收者
  AOI 进出事件、增量复制。
- **复制验收与真实客户端路径（M6-1C，依赖 TickFire v0.4.0）**：
  Go e2e bot 升级为协议 v2（单包+分片同走 `SnapshotAssembler`、逐到达自动
  ACK、有界帧统计、冗余输入重发原按键位）；迟加入名册走 `zone.JoinEvents`
  定向投递（不再全量广播，A/B/C 重复 SPAWN 测试由失败转绿）；负载测试
  `-load-scene=courtyard|arena` 双场景，55/56/64 短测全过（30Hz、
  ctlDrop=0、56+ 每帧恰好2片 parts=2×sharded）+32/64×30s 长测报告；
  §4.164人完整性基线（0缺帧/0集合违规/1452B整帧）与 seeded 丢片/重复/乱序
  恢复（reorders=11 实证、不断流）；Godot 传输统一 `push_single`、有序事件
  播放（seq序交付 + 有界缓冲 + 丢弃跳过）、grounded 位贯通
  （`ENT_FLAG_GROUNDED` bit2 ↔ `FLAG_GROUNDED`）——12项注入测试全绿；
  **真实观察者** `scripts/replication_observer_e2e.sh`（1 Godot +63 Go bot +
  假人）：150/150 帧 records=64（>55 全分片）、distinct_ids=64、dup=0、
  moved_peers=63。m6/m3 图形回归双绿（m6 真实纠正66次/最大0.113m）。
- **玩家手动切区与回执收紧（M6-1A，TickFire v0.4.0 零改动）**：
  `handoff_save` 首存即把**不可变回执**与角色同版本提交，重放只读返回原
  回执（延迟到账的金币不再漏进回执、零额外写库；同 ID 换来源区/旧数据无
  快照 → 明确拒绝；保留窗口8条）——复现→修复证据
  `test-results/handoff-receipt/`。切区编排从 E2E 驱动提取为共享
  `ZoneSwitchFlow`（操作序号防并发/过期回调，阶段 saving→ticket→switching
  →done/failed），**Esc 菜单 "Zone switch"** 打开 `ZoneMenu`：当前区、
  每区在线数/容量/状态（live/draining/lost/full，自/满/停/失联禁用）、
  双击只触发一次、失败且旧区也死时提供重新登录/返回选区入口；
  `ZoneStateCompare` 按完整业务内容比对（物品六字段+装备位、任务进度——
  同数量换装备位、同任务 ID 改进度的反例测试锁定，查询失败≠空且一致）。
  验收：`m6_zone_switch_e2e.sh` **A→B→A 往返**（忙碌守卫、日奖励在切换
  窗口到账且回执保持到账前值、观察者看到同伴离开并一同返回）；
  `m6_handoff_matrix_e2e.sh` 四条失败路径（满员码8/失联码14/WELCOME 后
  无法加载回滚/旧区窗口内被杀→重新登录落到存活区）；
  `m6_manual_switch.sh` **无 E2E 角色的普通客户端**用真实输入事件走菜单
  完成两次切换（逐步菜单截图）。明细见根目录 TEST_RESULTS.md §M6-1A、
  architecture/MULTI_ZONE_MIGRATION.md §6。
- **角色身份/阵营与好友屏蔽（M6-2A，TickFire v0.5.0/v0.5.1）**：
  阵营不再由入场顺序分配——身份意图（名字+开放阵营各填一次、冲突显式不
  覆盖、旧档一次补全）+ 服务端全局 CharRef + 票据携带已校验 `rl`/`cr`
  （pv2）+ wire v3 SPAWN 携带 `realm` 与本人旗标（`SpawnFlagSelf`，不再按
  显示名判本人；WELCOME 不改线，本人 SPAWN 回填 `welcome.realm`）；
  `realm_identity_test` 红→绿（同角色跨区/换序/重启恒定侧）。好友/屏蔽为
  Nakama Go RPC + 服务端 Storage 单真相（规范 ref 对状态机+双边索引、
  账户级静默屏蔽、限速 1/2s 突发3、上限100/100、`sameRealm`/`isBlocked`
  供后续私聊/组队），**不用 Nakama Friends**（账户维度无法表达角色好友）。
  验收：`scripts/m6_social_e2e.sh` **SOCIAL_E2E=PASS**（三账号跨区真实
  会话全矩阵、真实限速下100+100封顶、普通玩家输入事件走完整好友窗口
  11张截图、探针对局期间同伴活在另一区）。
- **好友名额与关系一致性（M6-2A.1，TickFire v0.5.1 不变）**：两个独立
  复现的越界（满员接受→101、并发双接受→101）先入红回归
  （`test-results/m6-2a1/capacity_before.txt`）再修复——`commitSocial`
  把 pair+双方索引+钉住的屏蔽表放进**一次 Nakama 单事务**（整批
  版本校验、失败整批回滚），提交前在内存模拟转换与双投影并做**双端
  上限校验**；删除写墓碑、屏蔽与接受靠版本互斥（无内存锁）。验收：
  **CAPACITY=PASS**（真库双 goroutine 末位名额恰一胜、文案区分
  friend-limit/rate-limit）、**PERSIST=PASS**（重启后100夹具读回）、
  只读审计报告超限/悬挂/漂移（不修复、不截断）。
  明细 TEST_RESULTS §M6-2A.1、SOCIAL_MIGRATION §6.2。
  明细见根目录 TEST_RESULTS.md §M6-2A、architecture/SOCIAL_MIGRATION.md。
- **实时聊天（M6-2B，TickFire v0.5.1 不变）**：六个真实图形客户端经
  正式输入框跑完整 §3 矩阵（`scripts/m6_chat_e2e.sh` →
  **CHAT_PHASE0=PASS + CHAT_MATRIX=PASS**，证据
  `test-results/m6-2b/run-20261219-093300/`）：附近29.9/30/30.1m 边界
  （收包入口断言）、区域不跨实例、跨区私聊+`/r` 回复（按 CharRef 寻址，
  同名角色不误达）、屏蔽覆盖附近/区域/私聊三通道且换角色后仍生效、
  同名不同账号共存（名字索引只落到后建者、回复绝不发给它）、切区
  成功+两个必败回滚探针+A→B→A 后聊天路由跟着已提交的区走、故意断开
  聊天连接不掉战斗、重连恰一次投递、限速/复读/空行/255 字上限、
  打字不驱动移动与攻击（`batch_hook` 线上断言，关窗后恢复）。
  并发性能：Tick p50≤0.53ms、p99≤1.85ms、零超预算，消息投递
  p50=10ms/p95=29ms（n=69），事件零丢弃。架构与简化清单见
  architecture/CHAT_MIGRATION.md、根目录 PROTOCOL.md。
- **聊天投递一致性（M6-2B.1，同分支）**：四个问题先锁红再修复
  （`test-results/m6-2b1/red_before_fix.log` 6 FAIL →
  `green_after_fix.log` 95 PASS/0 FAIL，Linux `go test -race` 0 数据竞争）：
  同 `request_id` 并发重试单飞合并（同 ID 同投递、扣一次令牌、投递不确定
  只回 code13 不重发）、在场上报带 `gen/seq` 整表把关（旧实例/重复/倒序
  报告抢不回也删不掉）、私聊目标必须在场（离区但 socket 存活统一拒收）、
  公共频道链接过滤接入真 RPC；重名按名字首发改为唯一才投递。实测每发送
  一次绑定索引+一批屏蔽读（n=1/16/64 → 读1次/索引2次/推送1次，
  1.06/1.07/1.62ms）。明细 TEST_RESULTS §M6-2B1、CHAT_MIGRATION §13。

**代码与单测**：

- `go-zone-server/`：固定 60Hz Tick、UDP 协议、移动、近战三段连段、命中伤害、
  死亡/重生、HMAC 票据验签/防重放（跨 socket 重放拒绝、同地址握手幂等）、
  `-impair-rtt/jitter/loss/dup/seed` 扰动注入、**可重复负载测试**（TestZoneLoad，
  5s 暖机 + 全窗口 tick 分位数（样本环按窗口容量预分配、覆盖断言）、暖机/窗口/进程累计三层指标分开、CPU/内存/网络 JSON 报告）；
  **M5 功能域**：NPC AI 切片（感知/仇恨/令牌/拴绳/重生）、堡垒/城门/占领切片
  （状态机+城门+驻军+重生点+奖励，architecture/FORTRESS_MIGRATION.md）、
  **角色进度与持久化**（60级曲线/装备/货币/幂等 OCC + Zone HMAC 结算，
  architecture/PROGRESSION_MIGRATION.md）、**任务系统切片**（服务端意图+
  Zone 权威事件推进+原子领取，architecture/QUEST_MIGRATION.md），各配 Go 单测
  + wire/live 集成 + 双图形客户端 E2E（堡垒/progression/quests 均
  attacker/observer ok=true；`scripts/m5_progression_e2e.sh` 含
  Nakama/PostgreSQL 重启恢复，任务 completed 重启后保持）；
  `go test ./...` 全绿（含双 bot 端到端、扰动、超时重连、负载、轨迹一致性）。
  见 go-zone-server/README.md。
- `nakama-server/`：`join_zone` 签票 RPC（黄金向量与 Go Zone 验签端互锁）。
  端口：HTTP 8450 / realtime 8449 / console 8451。
- `godot-client/`：上游 c622418 副本 + Nakama SDK（addons/com.heroiclabs.nakama）、
  GoZoneTransport（含 AUTH 重传、事件乱序去重）、NakamaFlow、E2E 驱动；
  **GDScript↔Go 固定输入轨迹一致性**（795 tick，最大位置误差 0.001m，
  `tools/dump_trajectory.gd` + `internal/game/trajectory_test.go`）；
  上游测试套件回归见根目录 TEST_RESULTS.md。

**未验证/未完成（不作为已交付宣传）**：崩溃后重连的 UI 提示文案（重连流程已实现）、
NPC 的巡逻/寻路/heavy-block、
堡垒持久化与进入/离开事件通知（FortressPersistence/fort_* 命令）、任务/社交迁移、
存档的 lease/seq 信封与60s checkpoint（切片为单对象 OCC 即写即存）、
聊天/队伍/好友、任务完整目标类型与编辑器、完整装备系统、大规模自动扩缩、
`-race`（无 C 编译器）。上游基线在根目录 eldmark-original/（只读）。

**M6-1B/M6-1C 审计状态（起点2026-12-16，根目录 M6-1B-MOVEMENT-AUDIT.md、
M6-1C-REPLICATION-ACCEPTANCE.md；现均已解决）**：
审计起点上 Go Zone 与 Godot 物理在**坡道/墙体/堡垒/箱子**分叉、64人实体复制
整帧退化为0记录——**碰撞对齐已在 M6-1B 阶段B/C 完成**（上文能力条目），
复制在阶段D（TickFire v0.3.1）与 M6-1C（依赖 v0.4.0 + 真实观察者）复测合格；
本仓库依赖现为 **tickfire v0.4.0**。仍不以 tick/FPS PASS 宣称复制可用——
复制合格的证据是逐帧实体集合与分片字节断言（TEST_RESULTS §M6-1B 阶段D、
§M6-1C）。

## 启动（控制面 + Zone）

```bash
# 1. Nakama（需要 Docker；ZONE_TICKET_KEY 必填，须与 Go Zone 一致）
cd nakama-server
ZONE_TICKET_KEY='dev-zone-ticket-key' docker compose up -d --build

# 2. Go Zone
cd ../go-zone-server
ZONE_TICKET_KEY='dev-zone-ticket-key' go run ./cmd/go-zone

# 3. 取票并验证（Nakama server key 默认 defaultkey）
# curl -s -X POST 'http://127.0.0.1:8450/v2/account/authenticate/device?create=true' \
#   -H 'Authorization: Basic ZGVmYXVsdGtleTo=' -H 'Content-Type: application/json' \
#   -d '{"id":"dev-device"}'   # 取 token
# curl -s -X POST 'http://127.0.0.1:8450/v2/rpc/join_zone' \
#   -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
#   -d '"{\"character_id\":\"char-1\",\"character_name\":\"Ana\"}"'   # 取 ticket
go run ./cmd/ticket-verify -key "$ZONE_TICKET_KEY" -connect 127.0.0.1:24700 "$TICKET"
```

### 玩家聊天步骤（M6-2B）

1. 按上面的顺序起 Nakama 与 Go Zone（两个区时再起一个 Zone，`-zone vado_gris_b`、
   端口24702/24703）。
2. 起图形客户端进区：`../.tools/Godot_v4.7.2-stable_win64.exe --path . --
   --nakama=127.0.0.1:8450 --device-id=dev-1 --name=Ana --realm=vardheim --zone=vado_gris_a`
   （第二个玩家换 `--device-id`/`--name` 即可）。
3. 进区后按 **Enter** 打开聊天输入行，输入并回车：
   - `/d 文本`（或 `/decir`）附近：同阵营同实例30米内（含自己回显一次）；
   - `/z 文本`（或 `/zona`）区域：同阵营同实例全体；
   - `/s 名字 文本`（或 `/susurrar`）私聊：支持跨区；按名字首发只在
     当前在线名册中**唯一**时投递，重名（两个同名角色都在线）时零投递
     并提示改用角色码或好友列表（M6-2B.1）；被屏蔽/离线/敌对统一回
     “不在线”；
   - `/r 文本`（或 `/responder`）回复上一个私聊对象（按记住的 CharRef，
     换角色后清空）。
4. 再按 Enter（空行）或 Esc 关闭输入行——关窗后移动与攻击立即恢复。
   限速（公开1/s突发5、私聊1/s突发3、新收件人5/分钟、10秒复读）与
   255 字上限都在服务端执行，超限会收到系统行提示。

## 图形 E2E 与压力/扰动测试

```bash
# 双 Godot 图形客户端验收（截图/报告写入本地 test-results/，被 git 忽略，
# 不随 GitHub clone 下载；用此命令重新生成）：
ZONE_TICKET_KEY='m3-e2e-key-2026' bash scripts/m3_e2e.sh

# 同上 + 网络扰动（100ms RTT ±20ms 抖动、5% 丢、3% 重、seed=7）：
ZONE_TICKET_KEY='m3-e2e-key-2026' ZONE_IMPAIR_RTT=100ms ZONE_IMPAIR_JITTER=20ms \
  ZONE_IMPAIR_LOSS=0.05 ZONE_IMPAIR_DUP=0.03 ZONE_IMPAIR_SEED=7 \
  E2E_RESULTS="$PWD/test-results/m3-impair" bash scripts/m3_e2e.sh

# M6-1 多 Zone 切区（Nakama --build + Zone A/B + 控制面 live 测试 + 双客户端
# A→B→A 往返；报告/日志//status 快照/截图写入 test-results/m6-zone-switch/）：
ZONE_TICKET_KEY='m6-e2e-key-2026' bash scripts/m6_zone_switch_e2e.sh
# 仅控制面 live 测试（需 compose 已起、ZONE_TICKET_KEY 一致）：
cd go-zone-server && MULTI_ZONE_E2E=1 NAKAMA_HTTP=127.0.0.1:8450 \
  ZONE_TICKET_KEY='m6-e2e-key-2026' go test -count=1 -v -run TestMultiZoneLive ./internal/e2e/

# M6-1A 失败矩阵（四个真实客户端场景：满员8/失联14/WELCOME后无法加载/
# 旧区窗口内被杀→重新登录；证据 test-results/m6-handoff-matrix/）：
ZONE_TICKET_KEY='m6-matrix-key-2026' bash scripts/m6_handoff_matrix_e2e.sh

# M6-1A 普通玩家手动切区（无 --e2e 角色：MenuProbe 用真实输入事件走 Esc 菜单
# 完成 A→B→A；菜单截图+报告写 test-results/m6-manual-switch/）：
ZONE_TICKET_KEY='m6-manual-key-2026' bash scripts/m6_manual_switch.sh

# M6-2A 好友与屏蔽全量验收（三账号矩阵→真实限速100/100→重启读回→跨区
# 持有会话→普通玩家 --social-probe 走完整窗口；证据 test-results/m6-social/）：
ZONE_TICKET_KEY='m6-social-key-2026' bash scripts/m6_social_e2e.sh

# M6-2B 实时聊天验收（phase0 最小联调 + 六图形客户端完整 §3 矩阵；
# 每轮独立 test-results/m6-2b/<run-id>/，保留前次输出）：
bash scripts/m6_chat_e2e.sh

# Go Zone 负载（报告写 test-results/load/*.json）：
# 分位数覆盖整个测量窗口；口径分层见根目录 TEST_RESULTS.md §m4.3
cd go-zone-server
go test ./internal/e2e/ -run TestZoneLoad -v -load-clients=32 -load-duration=15s -load-warmup=5s
go test ./internal/e2e/ -run TestZoneLoad -v -load-clients=64 -load-duration=30s -load-warmup=5s \
  -load-report=../../../test-results/load/load_report_64x30s.json

# GDScript↔Go 轨迹一致性（改输入模式后按 architecture/SIMULATION.md 再生成）：
go test ./internal/game/ -run TestTrajectoryParity -v
```



