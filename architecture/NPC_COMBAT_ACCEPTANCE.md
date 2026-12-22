# M6-3C/3D 夜间连续开发验收文档

分支 `m6/npc-combat`；基线 `f8687779014315f9e91973e54c9577b7a96cba3a`
（`m6/npc-navigation` 保持原样）。证据目录：
`test-results/m6-3cd-night/20261222-223509/`（`CHECKPOINT.md`、`SUMMARY.md` 与各阶段日志）。

## 提交清单（阶段 → commit）

| 阶段 | 内容 | 提交 |
|---|---|---|
| A | 导航停滞检测链修复（90/300 tick、同目标重规划保留连击、吸附起点不算进展） | `4bfcaef` |
| B | 武器/动作数据对齐（导出器+黄金向量+表+切片偏差） | `f0511ef` |
| C | 普通 NPC 战斗接入 `World.Step`/动作机/命中防御/令牌/群体警报 + 真实 UDP 协议验证 | `9d9a902` |
| D | 队长 Boss `special_every=3`/sweep/crush/不可格挡/多目标/协议特殊攻击记录 | `81c780b` |
| E | 半血增援、尸体 300 tick、换防/重置/重新授权 | `cd44723` |
| F | 击杀→贡献→奖励→任务链（生产 sink + HTTP 契约替身 + Nakama 生产处理器内存测试）+ Godot Go 传输显示补齐 | `6aed540` |
| H | 确定性战斗时间线重放与首次偏离报告 | `00213c1`（H+I 同一推送） |
| I | 长周期一致性回归 + `RemoveEntity` 令牌清理修复 | `00213c1` |
| J | 性能场景（单 tick/批均值/CPU/GC/计数）+ 实时 Zone 负载对照 | `17353c9` |

## 验证结果（本机环境）

环境：Windows 10.0.26100、Go 1.23.2、Godot 4.7.2、WSL OracleLinux_9_1（Go 1.24.0/GCC 11.5.0）；
Docker 探测两次均 15s 超时 rc=124（`G-docker-probe.log`）→ 需 Nakama/Docker 的图形验收 **BLOCKED**。

- **Go 全量**（最终代码 HEAD `17353c9`）：`gofmt`（新增/改动文件无输出；仓库内部分旧文件
  既有 CRLF 差异未触碰）、`go vet ./...`、`go build ./...`、`go test -count=1 ./...`：
  auth 0.765s / control 1.150s / e2e 137.156s / game 6.648s / reward 1.966s 全绿。
- **WSL Linux `-race`**（HEAD 源码新副本 + vendor + 本地 tickfire 缓存 + fixtures/testdata/load，
  `J-race-wsl-final.log`）：`internal/game` ok 19.589s（game_rc=0）；`internal/e2e` ok 139.523s
  （e2e_rc=0）。
- **Godot headless**（`G-godot-*.log`）：go_transport 14/14、go_transport_npc 2/2、
  combat_animation 34/34、combat_feedback 32/32、npc 162/162、client_config 30/30。
- **真实 UDP 协议测试**（`C-protocol-tests.log`、`D-protocol-captain-special.log`）：
  - 轻击+格挡：HIT 70 slash attackID 6 → 持盾后 HIT 0 BLOCKED（剑盾减伤 1.0），自身血量 100→30 保持；
  - 重击蓄力：动作字节 0x01→0x03→0x02→0x12，命中 attackID 3 钝击 applied 100 LETHAL + DEATH 同 tick；
  - 玩家重击：HIT attackID 7 amount 306（180×1.7 满蓄），木桩血量 1；
  - 默认配置强盗：HIT attackID 3（bash）applied 100 LETHAL（默认随机分支实测）；
  - 队长特殊攻击：sweep(blocked,0)×2 → crush(attackID 1, blunt, applied 100 LETHAL)，
    CHARGE 采样→HEAVY 前摇 30 帧（≈60 tick）→命中，自身血量 100→0。
- **击杀/奖励链**（`F-kill-chain-tests.log`）：真实 `World.Step` 全流程（发现→ALERT/COMBAT→
  sweep/crush→增援→击杀→贡献→队伍意图→HTTP 契约替身→任务事件→玩家状态→尸体 300→新实体
  400→第二生命再结算→重复回调去重）；默认路径只付击杀者；差异贡献/低于阈值/未行动/离线/
  未知身份中止/奖励表/同名隔离/5xx 重试/部分任务写失败重试/4xx 独立/第二生命；全部 PASS。
- **Nakama 生产处理器（内存 fakeStore）**（`F-nakama-production-handler-inmemory-tests.log`）：
  settle 幂等+OCC、并发 settle、签名/golden、双账号同 CharacterID 分开结算、任务生命周期/
  领奖原子性共 10 项 PASS（**不是真实数据库持久化**）。
- **重放/一致性**（`H-replay-determinism.log`、`I-lifecycle-consistency.log`）：
  1700 tick 时间线重放逐 tick 完全一致（含 crush/sweep/死亡/出生/尸体/令牌/增援）；
  扰动一次 PRIMARY 按压在 tick 21 精确报出实体状态与输入；四轮轮换/重置循环不变量全部成立，
  goroutines 2→2。
- **性能**（`J-combat-perf.log`、`J-live-zone-load.log`/JSON）：7 场景批均值 0.90–50.68 µs/tick，
  单 tick p95 ≤ 113.7 µs，max ≤ 432.9 µs（巡逻首次寻路），**0 超预算**；实时 Zone 8 bot
  arena 5s：p50/p95/p99/max = 505/774/1047/1047 µs，over_budget=0，CPU 0.3s，堆 3.6MB。
  未发现可复现超预算尖峰，故无依据不做优化重写。

## 受阻项（Docker）

`docker version` / `docker ps` 均 15s 超时（`G-docker-probe.log`）。未执行：
- `scripts/m6_npc_patrol_e2e.sh` 的 `OBSERVE_MODE=original` / `control`（需独立 Compose+Nakama）；
- 双图形客户端战斗验收与真实 Nakama 持久化；
- 脚本/探针的图形部分改动（本轮未改 e2e 脚本与检查器）。
替代覆盖：Go 协议 e2e（真实 UDP actor）、Godot headless 传输/动画/反馈/NPC/配置套件、
生产处理器内存测试、WSL `-race`、本地 Zone 负载测试。

## 复跑命令

```bash
# 1) 战斗/队长/增援/生命周期/奖励链/重放/性能（release）
cd wt-integration/go-zone-server
go test -count=1 -run 'TestNpcCombat|TestCaptain|TestFordCaptain|TestRealmCaptain|TestReinforcement|TestCorpse|TestFortressReinforcements|TestFortressOwnerChange|TestLifecycle|TestKillChain|TestCombatTimeline|TestCombatPerfScenarios' -v ./internal/game
# 2) 真实 UDP 协议测试（自起进程内 zone，无需 Docker）
go test -count=1 -run 'TestNpcCombatProtocol|TestPlayerHeavyChargeProtocol' -v ./internal/e2e
# 3) 全量 + vet + build
go vet ./... && go build ./... && go test -count=1 ./...
# 4) 实时负载（真实 UDP bot + actor 指标）
go test -count=1 -run '^TestZoneLoad$' ./internal/e2e -load-clients=8 -load-duration=5s -load-warmup=2s -load-scene=arena -load-report=/tmp/load.json
# 5) Godot headless（本机 Godot 4.7.2）
"../.tools/Godot_v4.7.2-stable_win64.exe" --headless --path ../godot-client -s res://tests/run_tests.gd -- --filter=go_transport
# （另：combat_animation / combat_feedback / npc / client_config）
# 6) WSL Linux race（示例脚本见证据目录 race-wsl.sh，需本地 tickfire 模块缓存）
wsl -d OracleLinux_9_1 -- bash /mnt/d/.../test-results/m6-3cd-night/20261222-223509/race-wsl.sh
```

## 明早演示命令

**当前可直接运行（无 Docker）**：
1. `cd wt-integration/go-zone-server && go test -count=1 -v -run 'TestNpcCombatProtocol' ./internal/e2e`
   —— 终端会打印真实 UDP 协议记录：`protocol light+block`（HIT 70→BLOCKED 0、血量 100→30）、
   `protocol heavy`（CHARGE→HEAVY、attackID 3、applied 100 LETHAL + DEATH）、
   `protocol player heavy`（306、木桩血 1）、`protocol default config`（默认强盗命中）、
   `protocol captain special`（sweep×2 被挡 → crush 不可挡 applied 100 LETHAL、前摇 30 帧）。
   预期画面：无图形窗口，仅终端 PASS 与上述时间线日志（每个测试约 2–8 秒）。
2. `go test -count=1 -v -run 'TestKillChainFullBusinessFlow' ./internal/game` —— 打印
   `full chain: firstDeath=... secondDeath=... firstEvent=... secondEvent=...`。
3. Godot headless 测试命令（上节）预期 `Resumen: N pruebas, todas correctas`。

**需要 Docker/Nakama（当前 BLOCKED，恢复后）**：
1. `cd wt-integration/nakama-server && docker compose -f docker-compose.yml up -d --build`
   （确认端口/卷隔离，仅使用本轮 Compose 项目名，勿清理用户其他容器）；
2. `cd wt-integration && scripts/m6_npc_patrol_e2e.sh`（`OBSERVE_MODE=original` 与 `control`
   各用独立 `E2E_RESULTS`，预期 `NPC_PATROL=PASS`）；
3. 图形客户端战斗演示：Godot 4.7.2 启动 `godot-client`，参数
   `-- --nakama=<host>:<port> --device-id=demo-1 --name=Demo --realm=vardheim --zone=vado_gris`
   （两个客户端，一人攻击哨兵/队长），预期看到 NPC 轻击/重击蓄力/格挡/受击掉血飘字、
   队长 sweep/crush 前摇动画、半血增援、击杀奖励与尸体 300 tick 后消失。
