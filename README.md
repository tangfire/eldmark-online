# Eldmark Online · Go Dedicated Zone + Nakama

> 当前开发分支：`m7/integration-delivery`（基线 `m6/player-combat` `dd1fd92`；`main` 仍为 `ccf08f4`，未合并）。
> 运行时依赖：TickFire `github.com/tangfire/tickfire v0.5.1`（未修改 TickFire / `eldmark-original` / `nakama-template-original`）。
> 最新验证：GitHub Actions 的 **真实 PostgreSQL + Nakama + 当前提交插件 + 独立 Go Zone** 集成任务已实际成功（https://github.com/tangfire/eldmark-online/actions/runs/51338219303 @ `edf19da`；后续提交同样成功）；Windows/Linux Go matrix、Golden、preflight、PowerShell 入口、Nakama 全模块与插件构建均通过；**完整 Godot 回归 8 分片 3613/3613 PASS**（0 失败/0 重复/0 跳过，`C-godot-final`）。本机 Docker 仍不可用（`timeout 15 docker version` rc=124），本机真实容器/双图形验收未运行，未用替身冒充。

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
- **背包/消耗品/商人**：物品定义/UID/槽位/容量/堆叠/拆分/合并/穿脱/销毁/幂等；药水“预留→Nakama 确认→生效”，确定拒绝回滚；服务器定价买/卖/回购（OCC/幂等/审计）；真实 PostgreSQL 并发购买（8 并发恰 5 成功/3 余额不足、同请求 1 应用/7 duplicate）。
- **NPC 与 Boss**：巡逻/导航/追击/攻击令牌/拴绳/重生、队长特殊攻击（sweep×2→不可格挡 crush）、半血增援、两命奖励链、尸体/换防。
- **堡垒与持久化**：占领/城门/队长/阶段截止时间；异步持久化（不可变快照、按堡垒合并、有界 worker、失败退避、版本冲突保护、限时 Flush/Close、启动读失败禁止覆盖真实档）；内存/本地文件/版本化 Nakama Storage 后端（真实请求以 Nakama 的 md5 版本哈希作为 CAS token，协议版本保存在对象 envelope 内保持单调）。
- **跨模块链**：进区→穿装→战斗→消耗→任务/XP/金币→升级→换装→切区→重连；重复请求/响应丢失/重启恢复/同名与多角色隔离；真实 Nakama/PostgreSQL 重启后全部数据读回。
- **Godot 表现桥接**：技能 HIT `16384+`/状态脉冲 `32768+` 原样进入 `CombatSource`；权威 HIT 推断武器并发出 `LOADOUT`（仅 Go 模式应用，避免覆盖原始 ENet 的 active/alt 槽位）；箭矢 SPAWN/DESPAWN 转为 `PROJECTILE` 事件并显示 quick/drawn/volley 样式；`bow_slowing_shot` 命中合成 slowed `STATUS`；Go 模式预测保留体力/冷却/非 LIGHT 动作；断线/切区清理临时状态；离线回放覆盖伤害/治疗/血条/死亡/重生/收包乱序/资源回收。

## 3. 真实验证层次（不混用）

| 层次 | 命令/位置 | 当前结果 |
|---|---|---|
| Go 规则/模拟单测、黄金向量、重放、性能、持久化 | `cd go-zone-server && go test -count=1 ./internal/game` | PASS（含 31 伤害向量、760 tick 动作机轨迹、重放/生命周期/异步持久化/性能） |
| Go 真实 UDP 协议与真实 `cmd/go-zone` 进程 | `cd go-zone-server && go test -count=1 ./internal/e2e` | PASS（闪避/弓箭/技能/组队 Boss/消耗确认/真实进程/堡垒 Nakama 后端/负载/弱网） |
| Nakama 生产 RPC 处理器 + 内存 OCC 存储替身 | `cd nakama-server && go test -count=1 ./...` | PASS（身份/进度/背包/商人/任务/聊天/组队/快照/消费/堡垒 Storage 契约） |
| **真实 PostgreSQL + Nakama + 当前提交插件 + 独立 Go Zone** | GitHub Actions job `Real Nakama + PostgreSQL (isolated Docker, current-commit plugin)`；`scripts/m7_real_nakama_e2e.sh`；证据 `B-real-success.log` | **PASS**（run `51338219303` @ `edf19da`，三个 job 全 SUCCESS；后续 `3ddcd6a` 同样 SUCCESS）。隔离 compose 项目/卷/网络、loopback 动态端口、当前提交插件构建。覆盖：堡垒首写/inspect/重启加载/更新/旧实例冲突/坏签名/PG+Nakama 同卷重启恢复；玩家账号/角色/装备/战斗快照/签名结算升级/商人买-卖-回购/消耗/任务/每日奖励/并发/幂等冲突/同名与同账号隔离/旧档（隔离临时 PostgreSQL 写入旧格式 fixture，读取与变更走真实 RPC）/重启读回与旧请求重放/回购持久化；真实 UDP `TestProgressionSettle/Verify` 击杀→真实 Nakama 结算/任务→重启核对。清理只移除本轮 compose 项目 |
| 真实 Nakama 容器（本机） | 同上脚本本地执行 | **BLOCKED**（本机 Docker 无响应 rc=124，`B-local-blocked.log` rc=2）；由 GitHub Actions ubuntu-latest 的 Docker 29.4.2/compose 5.1.3 实际验证 |
| 双图形客户端（原始/对照导航、双 Godot 战斗、截图） | 既有 `scripts/m6_*_e2e.sh` | **BLOCKED / NOT RUN**（本机 Docker 无响应；Godot headless 与事件回放 PASS；不把 headless 当真实图形联机） |
| Godot 全量分片回归（不是 184 项筛选） | `bash scripts/m7_godot_full_regression.sh`；`scripts/m7_godot_full_summary.py`；证据 `C-godot/` | **最终全量 8 shard / 272 文件 / 3613 项全部 PASS（0 失败、0 重复、0 跳过，elapsed sum 2393.78s）**。首轮 3612 项中 14 失败的修复过程保留：12 项因 `export_presets.cfg` 被旧 `.gitignore` 忽略缺失→跟踪后 export 15 项全 PASS；1 项 `test_net_processes` 冷启动时序 flake→shard 重跑 PASS；1 项 `test_progress_platform_loopback` 真回归→own LOADOUT 桥接仅 Go 模式应用后 PASS；新增健康/治疗/死亡/重生/重置回放测试（最终 3613 = 3612+1）。退出警告基线：ObjectDB/resource 泄漏 19 条、导航网格同步警告 111 次、deprecated interpolation 等（不视为失败，未在本轮修复） |
| Windows PowerShell 启动入口 | `powershell -NoProfile -ExecutionPolicy Bypass -File scripts\m6_4_demo.ps1`；`scripts/m7_ps_entry_selftest.ps1` | PASS（7 项替身/场景自测：WSL 在 PATH 首位、仅 WSL 拒绝、无 bash、含空格安装路径、仅 Git Bash、子进程非零、非项目目录；CI Windows clean checkout 在非项目目录执行并真实跑完 72 项演示；`A-ci-green.json`） |
| 独立进程负载与 10 分钟稳定性 | `bash scripts/m7_standalone_load.sh`；`scripts/m7_standalone_summary.py`；证据 `D/standalone_*`、`D/soak_16_610s` | 独立 `cmd/go-zone` 进程 + 独立 `cmd/m7-loadbot` 进程，窗口对齐重置双时钟 ring。16 客户端 60s PASS；32/56/64 各 1/1/2 次 >16.67ms（p99 1.0–1.7ms）；16 客户端 610s soak 5/36600 次 >16.67ms（0.014%，p99 710µs，max 63ms），严格 `over_budget_zero` 断言如实记 FAIL；其余稳定性指标有界（30.00Hz、0 丢事件、goroutine 9→9、内存有界）。详见 §3.1 与 `SUMMARY.md` |
| WSL Linux `-race` | 证据目录 `race-wsl-m7-02.sh` | 见 `SUMMARY.md` 最终门禁 |
| Nakama 插件构建（Linux 口径） | 证据目录 `nakama-plugin-wsl-m7-02.sh` | PASS（约 23 MB `backend.so`） |
| 性能/容量 | `scripts/m7_perf_matrix.sh`；`test-results/m7-01/.../perf/`（同进程夹具 11 场景）与 M7-02 独立进程报告 | 见 `SUMMARY.md`；同进程/独立进程夹具，均不是生产容量承诺 |

> 证据日志位于迁移根 `test-results/m7-02/<run-id>/`（被 `.gitignore` 忽略，不随 clone 下载）；本轮 run-id 见 `SUMMARY.md`。

### 3.1 M7-02 独立进程负载结果（Windows 10.0.26100，i7-13650HX 14C/20T，Go 1.23.2）

每个场景启动独立 `cmd/go-zone -npc -fortress -fortress-store file -join-loadout mixed -acceptance-control` 进程与独立 `cmd/m7-loadbot` 进程（真实 UDP，每客户端 ~60Hz 输入，自动 ack；测量窗口开始前通过 `/debug/window/reset` 同时清空 TickFire ring 与高分辨率 Adapter ring，保证两个时钟分位数是同一测量窗口；`game_tick` 用 QPC/单调时钟，`tickfire` 用 `time.Now`）。

| 场景 | 窗口 | 判定 | game_tick p50/p95/p99/max (µs) | TickFire p50/p95/p99/max (µs, 含零样本) | 超预算 | 动作/行为（窗口） |
|---|---|---|---|---|---|---|
| standalone_16 | 60s | **PASS** | 240.4 / 425.0 / 586.7 / 7560.5 | 528 / 1041 / 1224 / 9143（zero 1795） | 0 | 攻击 582、命中 70、投射物 402/398/4（发/命中/过期）、状态 6、死亡 13、重生 11、快照 28800、CPU 4.53%、GC 115 |
| standalone_32 | 60s | **FAIL**（over=1） | 616.6 / 866.5 / 998.1 / 8482.6 | 1145 / 2493 / 3297 / 24813（zero 28） | 1 | 攻击 1196、命中 65、投射物 844/829/15、状态 4、死亡 6、重生 6、快照 57600、CPU 11.17%、GC 264 |
| standalone_56 | 60s | **FAIL**（over=1） | 1030.1 / 1375.9 / 1586.7 / 22141.8 | 2740 / 5272 / 6680 / 24459（zero 0） | 1 | 攻击 2079、命中 34、投射物 1457/1419/39、状态 1、死亡 7、重生 6、快照 100800、CPU 24.35%、GC 556 |
| standalone_64 | 60s | **FAIL**（over=2） | 1147.6 / 1518.3 / 1701.7 / 23618.1 | 3537 / 6206 / 8107 / 30584（zero 0） | 2 | 攻击 2397、命中 100、投射物 1691/1669/23、状态 5、死亡 1、重生 3、快照 115200、CPU 31.69%、GC 676 |
| soak_16_610s | 610s（总运行 >10min） | **FAIL**（over=5） | 394.2 / 579.0 / 709.9 / 63453.0 | 594 / 1174 / 1631 / 63576（zero 4878） | 5 / 36600（0.014%） | 攻击 6066、命中 274、投射物 4236/4116/119、状态 18、死亡 29、重生 23、快照 292800、事件 141600 全部 ack/0 dropped、CPU 7.05%、GC 869、goroutine 9→9、end heap 4.87MB、entities 22/NPC 5、fortress pending 0 |

口径与结论：所有场景客户端 30.00Hz 快照、零快照客户端 0、inputs_rejected=0、events_dropped=0、control_drops=0、fortress 写失败/队列满=0；soak 中实体/NPC/投射物/令牌/队列/goroutine/内存未增长。32/56/64 与 10min soak 的极少数 >16.67ms 脉冲（p99 仍 0.6–1.7ms，max 63ms 远大于 GC 总暂停 42.5ms，更像 Windows 宿主调度/抢占或宿主后台活动）使严格 `over_budget_zero` 断言 FAIL；本轮未放宽断言、未在无稳定 profile 证据下优化；不把这些 60s/10min 数据外推为生产容量。

## 4. 快速开始（无需 Docker）

前置：Go 1.23+；Godot 4.7.2 仅 Godot headless 测试需要；PowerShell 入口需要 Git for Windows（Git Bash）。

```bash
# 最短可复跑演示（Nakama 生产处理器 + 真实 UDP/真实 cmd/go-zone 进程 + 规则/持久化 + 堡垒 Nakama 存储客户端）
bash scripts/m6_4_demo.sh
# 输出 M6_4_DEMO_OK；会逐个校验必需测试真实执行（零匹配/缺文件/失败即非零）

# Windows PowerShell 入口（自动通过 git.exe 定位 Git Bash，拒绝 System32\bash.exe WSL 启动器，
# 校验 uname 为 MINGW/MSYS/CYGWIN，支持非默认/含空格安装路径，转发子进程退出码）
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\m6_4_demo.ps1
# 入口行为自测（临时替身，不改 PATH/系统配置）
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\m7_ps_entry_selftest.ps1
```

### 4.1 Godot / Terrain3D 1.0.2 原生依赖准备（全新检出必需，不提交二进制）

- **来源与版本**：`godot-client/addons/terrain_3d/plugin.cfg` 为 `version="1.0.2"`；官方发布 `Terrain3D v1.0.2-stable`（2026-05-19，<https://github.com/TokisanGames/Terrain3D/releases/tag/v1.0.2-stable>，资产 `Terrain3D_v1.0.2-stable.zip`）。`terrain.gdextension` 声明各平台原生库路径与 `terrain_3d_init` 入口。
- **校验清单**：`godot-client/addons/terrain_3d/terrain3d_bins.sha256` 记录平台/相对路径/SHA256（Windows x86_64 debug/release DLL、Linux x86_64 debug/release `.so`、macOS debug/release framework 二进制；与 1.0.2 上游副本逐字节一致）。`bin/` 保持被 Git 忽略，不强制提交第三方二进制，也不修改全局忽略规则。
- **准备（任选合法本地来源：解压官方 zip 后的目录，或含 `addons/terrain_3d/{plugin.cfg,bin/}` 的 Terrain3D 1.0.2 源码/发布目录）**：
  ```bash
  # 例：从官方 Terrain3D_v1.0.2-stable.zip 解压目录导入（脚本自动识别 addons/terrain_3d/bin 或 bin/）
  bash scripts/prepare_terrain3d.sh --source=/path/to/Terrain3D-1.0.2-stable
  bash scripts/prepare_terrain3d.sh --check     # 校验已安装版本/描述文件/全部 SHA256
  # 之后首次导入与测试：
  ../../.tools/Godot_v4.7.2-stable_win64_console.exe --headless --path godot-client --import
  ```
- **行为**：源目录若带 `plugin.cfg` 必须为 `1.0.2`；缺失文件、版本不匹配、SHA256 不符（错误版本/损坏）一律非零退出且不写半成品；`--check` 缺失/损坏时返回非零并提示准备命令。图形/Godot 验收前运行 `bash scripts/m7_preflight.sh --graphics` 会把缺失/无效依赖判为 MISS；不带 `--graphics` 的默认 preflight 与离线 Go 服务端演示（`m6_4_demo.sh` / `m6_4_demo.ps1`）在缺少 Godot/DLL 时仍可运行（仅 WARN，明确标注 Godot BLOCKED）。`m6_preflight.sh` 也会通过同一脚本核对原生库。

## 5. 运行测试

```bash
# 1) Go Zone 全量（Windows 原生；e2e 约 3 分钟；CI 用 -p 1 避免跨包计时噪声）
cd go-zone-server
go vet ./...
go build ./...
go test -count=1 -p 1 -timeout 600s ./...

# 2) Nakama 生产处理器全量（内存 OCC 替身，不是真实数据库）
cd ../nakama-server
go vet ./...
go test -count=1 ./...

# 3) Godot headless 过滤套件（需先按 §4.1 准备 Terrain3D 1.0.2 原生库并 --import）
cd ../godot-client
../../.tools/Godot_v4.7.2-stable_win64_console.exe --headless --path . \
  -s res://tests/run_tests.gd -- --filter=test_go_
# 完整回归：8 分片（全部 test_*.gd），自动汇总发现数/去重/失败/警告
cd ..
M7_GODOT_OUT=../test-results/m7-02/<run-id>/C-godot-final bash scripts/m7_godot_full_regression.sh

# 4) 独立 Zone + 独立机器人固定窗口负载（16/32/56/64 与 10min soak）
M7_LOAD_OUT=../test-results/m7-02/<run-id>/D M7_LOAD_LABEL=standalone_16 \
  M7_LOAD_CLIENTS=16 M7_LOAD_WARMUP=15s M7_LOAD_DURATION=60s bash scripts/m7_standalone_load.sh
# 10 分钟混合负载：M7_LOAD_LABEL=soak_16 M7_LOAD_CLIENTS=16 M7_LOAD_WARMUP=20s M7_LOAD_DURATION=610s

# 5) 干净环境自检 / 黄金向量总门禁 / 性能基线对比 / 完整 Godot 回归脚本
bash scripts/m7_preflight.sh
bash scripts/m7_golden_check.sh
python scripts/m7_perf_compare.py --base <baseline-dir> --current <current-dir>
# GitHub Actions: .github/workflows/ci.yml (ubuntu-latest + windows-latest:
# preflight, golden, demo, Windows PowerShell selftest+demo, zone/nakama vet+build+full tests,
# Linux plugin build+perf matrix; 另有 Real Nakama + PostgreSQL 隔离实库 job，仅在推送
# m7/integration-delivery 时运行，上传脱敏 summary artifact)
```

跨平台/自动化补充：`scripts/m7_golden_check.sh` 跨两模块运行 26 项黄金/向量测试；`scripts/m7_perf_compare.py` 输出各报告高分辨率 p99/max/超预算/快照 Hz 并可选回归阈值；`TestOldSaveCompatibilityM7`、`TestFortressFileBackupRestoreDrill`、`TestFortressAsyncLongLifecycleRotations` 覆盖旧档、临时存储备份恢复与多轮异步换防。

Linux/WSL：`go test -race` 在独立副本运行（`race-wsl-m7-02.sh`）；Nakama 插件构建使用 `CGO_ENABLED=1 go build --trimpath --mod=vendor --buildmode=plugin -o backend.so`。

## 6. 启动真实联机

### 6.1 受信任的 GitHub Actions 隔离实库验收（本机 Docker 不可用时的真实执行路径）

`.github/workflows/ci.yml` 的 `real-nakama` job 在 `ubuntu-latest`（运行器自带 Docker）上执行 `bash scripts/m7_real_nakama_e2e.sh`：

- 独立 compose 项目 `m7real-<ts>-<pid>`、独立项目卷/网络、PostgreSQL 不发布端口、仅 loopback 动态端口；
- 从当前提交构建 Nakama 插件（`nakama-server/Dockerfile`，`--mod=vendor --buildmode=plugin`），真实 PostgreSQL 12.2-alpine + Nakama 3.26.0，独立 `cmd/go-zone -fortress-store=nakama`；
- 临时测试设备/角色（无生产密钥/数据库/用户数据），失败/超时由脚本非零退出；退出时仅清理本项目容器/卷/进程；
- 只上传脱敏 `summary.txt`（artifact `real-nakama-summary-<sha>`）。

### 6.2 本地真实联机（需要可用 Docker）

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

本机 Docker 仍无响应；恢复后先运行 `scripts/m7_real_nakama_e2e.sh`（隔离实库闭环）与既有 `scripts/m6_*_e2e.sh`（双图形 original/control 导航、双 Godot 战斗/奖励/商人/消耗品/切区重连）。

## 7. 当前限制与未完成项

- **双图形客户端**：本机 Docker 不可用，真实双窗口/图形联机与截图本轮未运行（**BLOCKED / NOT RUN**）；Godot headless 全量回归与离线回放已完成；GitHub Actions 真实数据库验收**不能替代**真实图形联机。
- **Docker 本机**：`timeout 15 docker version` rc=124；真实容器验收在 GitHub Actions 上完成并取得成功证据。
- **冻结协议限制（TickFire v0.5.1）**：无 STATUS/HEAL/投射物/OwnState 完整字段；Godot 侧箭矢/武器/状态为兼容桥接/估计（权威命中与 DESPAWN 来自服务端）；OwnState 缺失的体力/冷却/非 LIGHT 动作为本地预测 UI，需要兼容协议扩展（见 `TICKFIRE_GAP_APPENDIX_M7.md`）。
- **原版内容未全迁**：90 件护甲/词缀/升级/宝石/银行/制作/市场等；商人/任务/奖励为已标注的最小切片。
- **性能口径**：同进程夹具（M7-01 11 场景）与独立进程夹具（M7-02）均不是生产容量承诺，未用短时窗口推算生产承载量。
- **Godot/Terrain3D 原生依赖**：Terrain3D 1.0.2 的原生库**不在 Git 中**（根 `.gitignore` 的 `**/bin/` 忽略 `godot-client/addons/terrain_3d/bin/`），跟踪的是 `terrain3d_bins.sha256` 清单与准备脚本 `scripts/prepare_terrain3d.sh`；干净检出必须先从合法本地 Terrain3D 1.0.2 来源准备并校验（见 §4.1）。缺库/版本/校验不符时 Godot 图形与 Terrain3D 测试明确 BLOCKED 并给出错误，离线 Go 服务端演示不受影响；全量回归在 Windows + Godot 4.7.2 headless 执行；退出时引擎存在既有的 ObjectDB/resource泄漏与导航警告（记录于 `C-godot/` 汇总，不视为测试失败，也未在本轮修复）。

## 8. 文档索引

- `architecture/PLAYER_COMBAT.md`、`architecture/PLAYER_COMBAT_ACCEPTANCE.md`：玩家战斗/成长/持久化架构与验收。
- `architecture/M6_4_SOURCE_READING_CN.md`：M6-4 中文源码精读。
- 根目录 `M7_CAREER_DELIVERY_CN.md`：3 分钟/10 分钟路线、架构/时序图、性能报告、脱敏验收摘要、简历草案、高频问答、截图索引。
- 根目录 `M7_MAIN_INTEGRATION_PLAN.md`：主分支集成清单（基线/提交范围/统计/风险/验证/回退/GO-NO-GO，不执行合并）。
- 根目录 `M7_01_SOURCE_READING_CN.md`：M7-01 工程集成/异步持久化/一致性/客户端桥接/负载源码精读。
- 根目录 `TICKFIRE_GAP_APPENDIX_M7.md`：TickFire 只读差距与兼容性附录。
- 根目录 `PROGRESS.md`、`MIGRATION_MATRIX.md`、`architecture/SIMULATION.md`：进度、迁移矩阵与模拟架构（含 M7-02 更新）。
- `godot-client/docs/screenshots/` 是上游美术/参考截图，**不是**本轮真实图形验收截图；M7-02 离线证据为日志/JSON/headless 测试。
