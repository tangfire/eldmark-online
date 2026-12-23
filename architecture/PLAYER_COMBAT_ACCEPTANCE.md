# M6-4 验收记录（A–P）

最终证据目录：`test-results/m6-4-night/20261222-185948/`。无 Docker 可用（`O-docker-probe.log`: timeout rc=124），涉及真实 Nakama 容器/数据库和双图形客户端的项明确标记 BLOCKED；其余用真实 Go Zone 进程 + UDP、Godot headless、Nakama 生产处理器 + 内存 fakeStore 验收。

| 阶段 | 状态 | 提交 | 真实测试/证据 | 分层说明 |
|---|---|---|---|---|
| A 复核与起点 | PASS | `e16907d` | `A-review-gap-tests.log`；`combat_review_test.go` 同 tick 致死/迟到命中/令牌/重复奖励 | Go 逻辑/真实 UDP 基线 |
| B 闪避 | PASS | `5641e6a` | `B-dodge-unit-tests.log`、`B-dodge-protocol.log`（真实 UDP 成功闪避 + 窗口外命中） | Go 逻辑 + 真实 UDP |
| C 缓冲/取消/冲刺/预测 | PASS | `a46fa09` | `C-buffer-swap-sprint-parity.log`（760 tick Go↔Godot 逐 tick 一致） | Go 逻辑 + Godot 黄金轨迹 |
| D 伤害公式 | PASS | `bd98b60` | `D-damage-crit-armor-tests.log`（31 黄金向量 + 背刺/护甲/抗性/边界） | Go 逻辑 + Godot 烘焙 |
| E 权威快照 | PASS（真实 DB BLOCKED） | `f11ee11` | `E-combat-snapshot-unit-tests.log`、`E-nakama-handler-tests.log`、`E-zone-e2e-tests.log`、`combat_snapshot_v1.json` | 生产处理器+内存存储 / 真实 UDP / 真实 cmd 进程快照拉取 |
| F 投射物/弓 | PASS | `c9db9a9` | `F-projectile-tests.log`；`TestZoneProcessBowDemo` 真实 `cmd/go-zone` 进程记录普通箭/满蓄力/北墙遮挡 launch/flight/hit/despawn | Go 逻辑 + 真实进程/UDP；Godot 仅 headless 传输单测 |
| G 状态与执行器 | PASS | `d783d6e` | `G-status-abilities-tests.log`（真实输入移速比/过期/冷却/多人眩晕/药水/打断） | Go 逻辑/规则输入；状态无 wire 事件（协议限制） |
| H 六技能 | PASS | `6f55112` | `H-skills-tests.log`（volley/evasive/rush/wall + 真实 UDP shield_bash） | Go 逻辑 + 真实 UDP（shield_bash） |
| I 背包/消耗品 | PASS（真实 DB BLOCKED） | `8cf88e1` | `I-nakama-inventory-tests.log`、`I-zone-tests.log`、`consume_item_v1.json` | Nakama 生产处理器+内存存储 / Go 确认回滚；真实 DB 未跑 |
| J 商人 | PASS（真实 DB BLOCKED） | `a5a4c53` | `J-merchant-tests.log` | Nakama 生产处理器+内存 OCC 存储；原版仅设计规则，子集参数已标注 |
| K 跨模块链 | PASS（真实 DB BLOCKED） | `6cccaee` | `K-nakama-chain-tests.log`、`K-zone-consume-protocol.log` | 生产处理器链（内存存储）+ 真实 UDP 消耗确认/拒绝重试 |
| L 堡垒持久化 | PASS（平台后端未接） | `c5e28da` | `L-fortress-persistence-tests.log`（记录/非法/故障/重启不重赠/陈旧写入/临时文件存储） | Go 逻辑 + 内存世界重建 + 本地临时文件；非 Nakama 实库 |
| M 组队 Boss/任务 | PASS（真实 DB BLOCKED） | `d91086c` | `M-party-boss-protocol.log`（两真实 UDP 客户端、掉线重连、两命、增援、默认单击杀对照） | 真实 UDP + HTTP 契约替身；任务链/日边界/重复领奖由 Nakama 单测与 K 链覆盖 |
| N 弱网/生命周期/性能 | PASS | `800acb7` | `N-perf-weaknet-lifecycle.log` | 逻辑单 tick/批均值；真实 Zone 负载指标见既有 e2e load 测试；本机 Windows 数据 |
| O 客户端/真实服务 | BLOCKED（Docker）/部分 PASS | — | `O-docker-probe.log` rc=124；`O-godot-go-suite.log` 26/26 PASS；真实 Zone 进程/UDP、Nakama 处理器、WSL race 均完成 | 真实容器、真实 DB 落库、双图形联机未运行，未伪造 |
| P 交付/文档 | PASS | 文档提交 | `scripts/m6_4_demo.sh`、`P-demo-run.log`、`P-race-wsl.log`、本文件、`M6_4_SOURCE_READING_CN.md`、PROGRESS/MATRIX/SIMULATION 更新 | 最终 gofmt/vet/build/全量/WSL race/Godot 套件见 SUMMARY |

## 运行分层口径

- **Go 逻辑测试**：`go test ./internal/game`（含黄金向量、重放、生命周期、性能、持久化）。
- **生产处理器**：`go test .`（nakama-server，真实 RPC handler + 内存 OCC fakeStore，并非真实 Nakama 进程/数据库）。
- **真实 UDP 协议**：`go test ./internal/e2e`（本地真实 UDP socket + in-process zone actor 或真实 `cmd/go-zone` 子进程）。
- **Godot headless**：`Godot_v4.7.2 -s res://tests/run_tests.gd -- --filter=test_go_`（26/26）。
- **真实图形客户端 / 真实 Nakama 容器**：Docker 无响应，O 阶段 BLOCKED，未运行。
- **性能**：`TestCombatPerfScenarios`（单 tick p50/p95/p99/max、100-tick 批均值、超预算、资源）；Windows 本机，非生产容量承诺。
- **Linux Race**：WSL OracleLinux_9_1 副本 `go test -race`（见 `P-race-wsl.log`）。

## M7-01 验收补充（分支 `m7/integration-delivery`，证据 `test-results/m7-01/20261223-145819/`）

| 阶段 | 状态 | 提交 | 真实结果/证据 |
|---|---|---|---|
| A 新检出/行尾/演示 | **PASS** | `66a2695` | 修前 CRLF 失败复现（`A-prefix-crlf-fail.log` rc=1）；`.gitattributes` + 强化演示 + PowerShell；autocrlf true/false 新检出均 LF，黄金两项/演示/zone-game/Nakama 全量 rc=0（`A-*.log`）。 |
| B 堡垒异步持久化 | **PASS** | `6d9f455` | 不可变快照/有界 worker/合并/退避/冲突/歧义提交/读失败禁写/限时 Flush-Close/指标；50ms 延迟 tick p99 3.1µs/max 15.4µs vs 同步 50.6965ms；120 失败 tick 3 次写 vs 120；game 全量 + WSL `-race` PASS（`B-*.log`）。 |
| C 经济/存储一致性 | **PASS（真实 DB BLOCKED）** | `f07c363` | 幂等参数指纹（inv/merchant/consume/grant 同 ID 换参 code9）、settle duplicate 只读、consume Revision floor/pending 槽保护/离区清理、丢失响应/重复/重启/多角色/并发；Nakama 全量 + zone 单元 + 真实 UDP 消耗确认 PASS（`C-*.log`）。真实 PostgreSQL 未运行。 |
| D Godot 战斗表现 | **PASS（headless；真实双图形 BLOCKED）** | `a735cbf` | HIT 16384+/32768+ 直通、武器 LOADOUT、箭矢 PROJECTILE 桥接/quick-drawn-volley 样式/回收/乱序重复重置、slowed 状态合成、own LOADOUT + Go 预测保留；新 4 项 + go_ 30/projectile_world 8/feedback 32/animation 34/net_client 35/status_icons 6/ability_input 2/hud_combat 37 全绿（`D-godot-*.log`）。 |
| E 真实存储/联机 | **BLOCKED（Docker rc=124）/ 离线部分 PASS** | `069b1f6` | Docker 探测 rc=124（`E-docker-probe.log`）；离线完成 Nakama 堡垒 Storage RPC+契约、Go 客户端+异步持久化集成、共享黄金向量、真实 `cmd/go-zone` 进程写入/重启、双 UDP 组队 Boss、隔离脚本就绪（`E-*.log`、`E-real-nakama-script.log` rc=2）。真实 DB/双窗口未运行。 |
| F 最新性能/容量 | **PASS（同进程夹具，非生产容量）** | `d724601` | 8–64 courtyard、arena 32/64、npc 16/32、fortress 16/32 全部 0 超预算、快照 30Hz/客户端、窗口交付比 1.000；高分辨率 game_tick 与 TickFire 时钟分列；弱网 56 客户端/同种子重放/存储故障 PASS（`perf/load_*.json`、`perf/F-*.log`）。 |
| G 交付文档 | **PASS** | 见后续文档提交 | README、主分支集成清单、3/10 分钟路线、中文源码精读、简历/问答、TickFire 只读差距附录、迁移矩阵/进度/架构文档更新；不合并 main。 |
| H 自动化/门禁 | **PASS（最终门禁见 SUMMARY）** | 见后续提交 | CI/跨平台/干净环境/旧档/备份恢复/长生命周期/最终 gofmt-vet-build-全量-race-Godot-插件构建；结果见 `SUMMARY.md`。 |

## M7-02 验收补充（分支 `m7/integration-delivery`，证据 `test-results/m7-02/20261223-172237/`）

| 阶段 | 状态 | 提交 | 真实结果/证据 |
|---|---|---|---|
| A Windows PowerShell 启动入口 | **PASS** | `7430c39`、`cb287a8` | 修前命中 `C:\Windows\System32\bash.exe`（WSL rc=127）；改为 `git.exe` 推导 Git Bash、拒绝 System32/SysWOW64、`uname -s` 校验 MINGW/MSYS、支持非默认/含空格路径、转发退出码；`m7_ps_entry_selftest.ps1` 7 项临时替身全 PASS；真实非项目目录 PS 演示 72 项 `M6_4_DEMO_OK`；GitHub Actions run 51299156170（Windows+Ubuntu）SUCCESS，含 Windows clean checkout 非项目目录 PS 演示与 Nakama 全模块 `./...`。 |
| B 真实 PostgreSQL + Nakama + 插件 + 独立 Go Zone | **PASS（GitHub Actions 实库；本机 Docker BLOCKED）** | `f67512b`…`edf19da`、`b797f86` | 隔离 compose/卷/网络、loopback 动态 TCP/UDP 端口、当前提交插件；修复真实环境差异：runtime Storage 属主=调用者（共享 zone-fortress 身份）、storage version=md5(value)（envelope 保存单调协议版本+opaque CAS/create `*`）、put 精确嵌入字节签名、旧档 fixture 隔离 PG SQL 写入而读写走真实 RPC。run `51338219303` @ `edf19da` 三 job 全 SUCCESS（后续 `3ddcd6a` 同）：堡垒首写/inspect/重启加载/更新/冲突/坏签名/PG+Nakama 重启恢复；玩家 6 角色装备/快照/结算升 3 级/商人买-卖-回购/消耗/任务/每日奖励/并发 8→5+3 与同请求 1+7/旧档/隔离/重启读回/重复与冲突/回购持久；真实 UDP progression settle/verify。证据 `B-real-success.log`（失败迭代 `B-ci-fail*.log`、本机 `B-local-blocked.log` rc=2）。 |
| C Godot 全量回归与离线回放 | **PASS（最终全量 3613/3613，0 失败/0 重复/0 跳过）** | `aeae60b`、`9cfef47` | 8 shard/272 文件/3612 项（非 184 筛选）；12 项 export 测试因 `export_presets.cfg` 被忽略缺失→跟踪后 export 15 项 PASS；`test_net_processes` 首轮冷启动时序 flake→shard1 重跑 401 PASS；`test_progress_platform_loopback` 真回归（own LOADOUT 误用于 ENet）→仅 Go 模式应用后 PASS；新增健康/治疗/死亡/重生/断线切区重置回放测试；Terrain3D 仅 Windows DLL 已核对；退出警告基线（ObjectDB/resource 泄漏 19 条、导航同步警告 111 等）记录于 C-godot 汇总。 |
| D 独立进程负载/稳定性 | **16 PASS；32/56/64 与 10min soak 严格 over_budget 断言 FAIL（如实记录）** | `3ddcd6a` + 端口/超时修复 | 独立 `cmd/go-zone` + `cmd/m7-loadbot`，`-join-loadout mixed`、`/debug/window/reset` 对齐双时钟 ring；16 客户端 60s：p50/p95/p99/max=240/425/587/7560µs、0 超预算、30Hz、CPU 4.53%、goroutine 9→9；32/56/64 60s：p99 998/1587/1702µs，各 1/1/2 次 >16.67ms；16 客户端 610s soak：36600 ticks、5 次超预算(0.014%)、p99 710µs/max 63.5ms、0 丢事件、goroutine 9→9、堆 4.87MB、实体 22/NPC 5 有界。未放宽断言、未外推生产容量。 |
| E 交付 | **GO 项通过 / 总体 NO-GO（暂不合并 main）** | 见 `M7_MAIN_INTEGRATION_PLAN.md` | README/迁移矩阵/集成清单/架构与验收文档更新；真实双图形客户端因本机 Docker rc=124 **BLOCKED/NOT RUN**；不合并/不建 tag/不强推。 |
