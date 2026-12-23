# M7-02 主分支集成清单与合并建议（不执行合并）

> 分支：`m7/integration-delivery`（只推此分支）；`main` / `origin/main` 保持 `ccf08f42b2448f102b646fc8d78bf26c96b0afa4` 未合并、未建 tag、未强推；TickFire `v0.5.1`、`eldmark-original`、`nakama-template-original` 与其他来源分支未改。
> 证据目录：`test-results/m7-02/20261223-172237/`（本机 Docker rc=124；真实 PostgreSQL/Nakama 验收在 GitHub Actions ubuntu-latest 实际执行并成功）。

## 1. 当前基线统计（相对 main，基于最终 HEAD 重新计算）

| 项 | 值 |
|---|---|
| 仓库 | `tangfire/eldmark-online` |
| `main` / `origin/main` | `ccf08f42b2448f102b646fc8d78bf26c96b0afa4`（未改） |
| 已验证功能基线 | `m6/player-combat` = `dd1fd92242c44f5990190d8dbe7c99d17ddf4c02`（未改） |
| M7-01 最终提交 | `b758e8d2784b889f8702275d2f182c3477f494e9` |
| M7-02 分支提交 | 见 `git log --oneline b758e8d..HEAD`：A `7430c39`/`cb287a8`；B `f67512b`/`805e173`/`b797f86`/`ba4673b`/`8c9964e`/`eeaffb3`/`edf19da`；C `aeae60b`/`9cfef47`；D `3ddcd6a`；端口/超时修复与文档交付见最终 HEAD |
| 差异统计 | `git rev-list --count main..HEAD`、`git diff --shortstat main...HEAD`（最终数字见 SUMMARY；`3ddcd6a` 时 175 commits / 321 files / +109836 / -974，M7-02 文档与脚本提交后略有增加） |
| TickFire | `github.com/tangfire/tickfire v0.5.1`（module 依赖，无 replace/go.work；框架未修改） |
| 运行时版本 | Go 1.23.2（zone）/ 1.23.5（nakama-server go.mod）；Nakama 3.26.0 插件；PostgreSQL 12.2-alpine；Godot 4.7.2；协议 DRAFT v1 + v3 SPAWN（ticket pv2） |

## 2. 提交范围与阶段

- **M7-02 新增（本分支）**：
  - A `7430c39` + `cb287a8`：PowerShell 入口 Git Bash 精确发现/校验/WSL 拒绝/空格路径/退出码 + 7 项自测；CI Windows clean checkout 非项目目录 PS 演示；Nakama CI 全模块 `./...`。
  - B `f67512b` → `edf19da`：GitHub Actions 隔离真实 PostgreSQL+Nakama 实库 job、堡垒/玩家探针、真实存储版本 hash 适配、精确字节签名、旧档 fixture、失败诊断；`b797f86` 串行包测试稳定 nav 计时用例。
  - C `aeae60b`：跟踪 `export_presets.cfg`（全量 Godot export 测试所需）；`9cfef47`：own LOADOUT 仅 Go 模式应用（修复 ENet 回归）+ 离线健康/治疗/死亡/重生/重置回放测试。
  - D `3ddcd6a`：独立 Zone/loadbot 进程 soak 工具、窗口对齐双时钟指标、live/projectile/status/process 指标、混合剑弓验收夹具。
- **M7-01（`b758e8d` 之前）**：`66a2695` 行尾/演示；`6d9f455` 堡垒异步持久化；`f07c363` 经济/快照一致性；`a735cbf` Godot 战斗桥接；`069b1f6` 堡垒 Nakama Storage 后端；`d724601` 同进程负载矩阵；`74d8d7c` 校招文档；`7747414` CI/门禁/生命周期；`b758e8d` party ticker stop 竞态。
- **更早（main 之后、M7 之前）**：M6-1 多 Zone/切区；M6-2 身份/社交/组队；M6-3 NPC 巡逻/导航/战斗/Boss；M6-4 玩家战斗/成长/持久化/背包/商人/组队 Boss/性能。

## 3. 当前版本真实通过的功能

1. **Windows 一键演示**：`bash scripts/m6_4_demo.sh` 与 `powershell -NoProfile -ExecutionPolicy Bypass -File scripts\m6_4_demo.ps1` 在干净检出、非项目当前目录、WSL bash 在 PATH 首位、Git for Windows 非默认/含空格路径等场景实际运行 72 项必需测试并输出 `M6_4_DEMO_OK`；缺依赖/零匹配/子进程失败非零退出。
2. **真实 PostgreSQL + Nakama + 当前提交插件 + 独立 Go Zone**（GitHub Actions `real-nakama` job，run `51338219303` @ `edf19da`，三 job 全 SUCCESS；`3ddcd6a` 同样成功）：
   - 堡垒：初始记录（schema 1/phase garrisoned/owner 0/gate 9000/captain alive）写入真实 Storage；重启 Go Zone 加载（loaded=1）；签名更新 v2 owner2 gate2600；旧实例 expected_version 冲突不覆盖；坏签名 401；PostgreSQL+Nakama 同卷重启后版本/记录保持；重启后 Go Zone 再次加载。
   - 玩家：两账号 × 每账号两角色同名隔离 + race/dupe；角色档案/起始物品/charref 唯一；穿/脱/重穿装备与权威战斗快照（武器 6、护甲 484/493、消耗 [3,2]）；签名 settle 3000XP/100G 升 3 级、重复不变 Revision、同 ID 换参 code9、坏签名 code16；商人服务端定价买/卖/回购、重复、冲突；签名消耗扣减/重复/冲突/坏签名；任务接取/前置/签名进度/重复事件/领奖/重复 code6/链式任务；每日奖励/重复 code6；同名不同角色/同 char_id 跨账号/同账号多角色隔离；旧格式档（隔离临时 PostgreSQL 写入 fixture）level 由 XP 重算、槽位规范化、charref 绑定、新消耗操作、重启持久；并发购买 8 不同请求恰 5 成功/3 余额不足、8 同请求恰 1 应用/7 duplicate；重启后全部 profile/charref/quests/旧档一致、旧幂等请求 duplicate/冲突仍 code9、重启前回购条目重启后可用；真实 UDP `TestProgressionSettle/Verify` 击杀→真实 Nakama 结算/任务→重启核对。
3. **Go 逻辑/协议**：闪避/动作机/伤害 31 黄金向量/投射物/六技能/8 槽状态/背包/商人/任务/堡垒异步持久化/重放/生命周期/弱网同种子重放；真实 UDP 协议与真实 `cmd/go-zone` 进程；Nakama 生产处理器（内存 OCC 替身）全量；WSL Linux `-race`。
4. **Godot headless / 离线回放**：技能 HIT 16384+/状态 32768+、武器 LOADOUT、箭矢桥接/样式/命中/过期回收/乱序重复/重置、slowed 状态、own LOADOUT（仅 Go 模式）+ 预测字段保留、自身 health/heal/death/respawn 快照与断线/切区清理；8 受影响套件 184 项 + 全量 8 分片 3612+ 项（首轮失败全部定位并修复/复测，最终结果见 SUMMARY）。
5. **负载/稳定性**：同进程夹具 11 场景（M7-01）全 0 超预算；独立进程 16 客户端 60s PASS（30.00Hz、0 超预算、CPU 4.53%、goroutine 9→9）；独立进程 32/56/64 与 16 客户端 610s soak 记录到极少数 >16.67ms 脉冲（见 §4 未通过项）。

## 4. 未完成 / 未通过 / 受阻项

| 项 | 状态 | 说明 |
|---|---|---|
| 真实双图形客户端（导航 original/control、双 Godot 战斗/Boss/奖励/装备/商人/消耗品/切区重连、截图） | **BLOCKED / NOT RUN** | 本机 Docker `timeout 15 docker version` rc=124；GitHub Actions 实库 CI 不含图形/Godot 客户端；headless 与离线回放不能替代真实双窗口验收。 |
| 独立进程 32/56/64 60s 与 16 客户端 610s soak 的严格 `over_budget_zero` | **FAIL（已如实记录）** | 32/56/64 各 1/1/2 次、soak 5/36600 次（0.014%）>16.67ms；p99 0.6–1.7ms，max 8.5–63.5ms（soak max 63ms > GC 总暂停 42.5ms，更像 Windows 宿主调度脉冲，非稳定复现瓶颈）；未放宽断言、未无依据优化；所有场景 30.00Hz/0 丢事件/0 输入拒绝/实体令牌队列 goroutine 内存有界。 |
| Godot 完整回归首轮 14 项失败 | **PASS（最终全量复跑 3613/3613）** | 12 项 export_presets 缺失→已跟踪并隔离 15 项 PASS；1 项 test_net_processes 冷启动时序 flake→shard1 重跑 401 PASS；1 项 own LOADOUT 误用 ENet→`9cfef47` 修复后 PASS；最终 `C-godot-final` 8 shard/272 文件/3613 项 0 失败、0 重复、0 跳过。 |
| 本机 Docker 真实容器 | **BLOCKED** | 同上；真实实库已由 GitHub Actions 完成。 |
| 原版内容未全迁 | 未迁 | 90 件护甲/词缀/升级/宝石/银行/制作/市场、完整任务目标/编辑器、账号/角色产品化。 |
| 冻结协议限制 | 兼容桥接/需扩展评审 | TickFire v0.5.1 无 STATUS/HEAL/投射物/OwnState 完整字段；Godot 箭矢 owner/source/speed、武器与缺失 OwnState 字段为估计/预测；见 `TICKFIRE_GAP_APPENDIX_M7.md`。 |
| 其它平台 Terrain3D | 未提供 | 仓库仅提交 Windows DLL；Linux/macOS 全量 Godot 回归未运行。 |

## 5. 数据库兼容性

- **真实 Nakama 3.26 + PostgreSQL 12.2 已验证**：角色集合 `eldmark` 单对象 OCC（`progress:<char>`，owner=用户，Revision 单调，RequestFingerprints 可选），堡垒集合 `eldmark_fortress`（`fortress:<id>`，runtime Storage 归属共享 zone-fortress 服务用户，storage version 为 md5(value)，插件以 value envelope 保存协议单调版本并以其 opaque version 做 CAS/`*` create）。
- **旧档兼容**：`format` ≤1；缺少 `char_ref`/`revision`/`fingerprints`/`buyback` 字段的旧记录可加载，身份补全、等级由 XP 重算、旧槽位规范化、无指纹重复键退化为 duplicate-only（不能检测换参）；真实 PG 旧格式 fixture + 重启读回已验证。
- **旧档/旧版本边界**：更老 `format>1` 拒绝（`ErrStaleState`）；新增字段均为可选/omitempty；`eldmark_fortress` 新集合不影响旧集合；持久化 envelope 对早前 raw-record 对象按 version=1 兼容读取并在下次写入升级。
- **未验证**：真实 DB 的长时间高并发 OCC 压测、`RequestFingerprints` 大档容量/归档、跨 PostgreSQL 版本升级、备份工具（pg_dump/restore）演练（本轮仅本地临时文件备份恢复与同卷 down/up）。

## 6. 协议与客户端兼容性

- **网络协议**：TickFire wire DRAFT v1 + v3 SPAWN；ticket pv2（zone/realm/charref/HMAC/单次 nonce/30s）；旧 v1/v2 客户端拒绝；Zone 与 Godot 必须同版本。
- **Godot 客户端**：M7-01 桥接不改变 wire 字节，只把 Go 事件翻译成既有 NetMessages；`9cfef47` 限定 own LOADOUT 仅 Go 模式应用，保留原始 ENet protocol-7 OwnState 行为；相关 `test_progress_platform_loopback`/`test_go_*`/`test_net_*` 通过。
- **估计 vs 权威**：权威 = 服务器 HIT/DESPAWN/金币/库存/Revision/快照坐标/生命/死亡/重生；估计/本地预测 = 箭矢 owner/source/speed、武器推断、Go 模式体力/冷却/非 LIGHT 动作；真实图形 UI 验收待 Docker 恢复。
- **Nakama RPC**：既有 RPC 兼容（新增 `fortress_state_load/get/put`；settle/consume/progress 签名规范不变；`ErrIdempotencyConflict`→code9）；`RequestFingerprints` 旧档无指纹兼容。

## 7. 测试证据与门禁

- **GitHub Actions**：A run `51299156170` @ `cb287a8`（Windows+Ubuntu 成功，含 PS selftest、干净检出非项目目录 PS 演示、Nakama 全模块、Linux 插件、性能矩阵）；B run `51338219303` @ `edf19da` 与 `3ddcd6a`（含 Real Nakama+PostgreSQL 实库 job 成功）；失败迭代日志 `B-ci-fail*.log` 保留。
- **本机 Docker**：rc=124；`B-local-blocked.log` 记录 `scripts/m7_real_nakama_e2e.sh` 本地返回 rc=2 BLOCKED；未伪造。
- **真实实库证据**：`B-real-success.log`（full 岗位日志，含所有 PASS 行：堡垒/玩家/真实 UDP progression/重启）。
- **Godot 全量**：`C-godot/`（首轮 8 shard 日志 + `full-summary.json`/`initial-full-summary.txt`）、`C-godot/rerun-shard-{1,2,3}-of-8.log`、隔离回归日志、`C-godot-final/`（修复后最终全量）与 `full-summary.txt`；统计脚本 `m7_godot_full_summary.py`。基线退出警告：ObjectDB/resource 泄漏 19 条、导航网格同步警告 111 次、deprecated interpolation 等（分 shard 记于汇总；不视为失败，未新引入代码相关警告）。
- **独立进程负载**：`D/standalone_{16,32,56,64}/summary.json`、`D/soak_16_610s/summary.json` 及 `*.log`、原始 `zone-metrics-{start,end}.txt`、`bot.json`。
- **最终门禁**：见 `SUMMARY.md`（最新 HEAD 的演示、preflight、golden 26、两模块 vet/build/全量、WSL race、Nakama 插件构建、Godot 最终全量、最终 CI run 链接）。

## 8. 性能数据摘要（非生产容量承诺）

- M7-01 同进程夹具（2s 暖机+5s 窗口，11 场景）全部 0 超预算、快照 30Hz/客户端、窗口交付比 1.000；高分辨率 game_tick 与 TickFire 时钟分列（详见 M7-01 SUMMARY）。
- M7-02 独立 `cmd/go-zone` + `cmd/m7-loadbot` 进程（60s 窗口，同一窗口重置双 ring）：16 客户端 game_tick p50/p95/p99/max=240/425/587/7560µs、0 超预算、CPU 4.53%；32/56/64 p99=998/1587/1702µs、p95=867/1376/1518µs、CPU 11.2/24.4/31.7%，各出现 1/1/2 次超预算；10min soak 16 客户端 p99=710µs、5/36600 超预算、CPU 7.05%、goroutine 9→9、事件 141600 全 ack、0 drop、快照 292800/30Hz。
- 结论：稳定瓶颈未发现（典型与 p99 远低于 16.67ms；超预算为孤立尾脉冲），因此未做无依据优化；不将任何 60s/10min 样本外推生产承载量；如后续需要生产容量，应使用独立负载机、长时间多轮 profile（Go pprof/ETW）与 Linux 运行器复测。

## 9. 集成风险

- **真实双图形未验收**：最大风险项；Go/ENet/Godot 桥接只在 headless/回放/实库 HTTP/UDP 层验证，图形渲染、输入手感、截图与双窗口完整旅程仍待本机 Docker 恢复后验收。
- **变更面大**：相对 main 约 175+ 提交、320+ 文件、+110k 行（含协议 v3、TickFire v0.5.1、Nakama 插件、Godot 桥接、全量 Godot 配置），应作为整体评审与合并，不建议随意 cherry-pick。
- **真实 Nakama Storage 语义**：堡垒依赖 runtime Storage 归属 RPC 调用者（共享 zone-fortress 设备用户）与 value-hash 版本；若未来改为系统 owner 或换 Nakama 版本需重新核对 `core_storage.go` 行为；客户端可写自有 collection 对象的通用问题建议后续以记录完整性校验/命名空间隔离加固（本轮未改，验收旧档 fixture 使用隔离 PG SQL 而非客户端写入）。
- **环境依赖**：Terrain3D 仅 Windows DLL；Godot 全量在 Windows headless；CI 未运行 Godot 全量（耗时/引擎依赖），仅本地证据；性能受 Windows 宿主调度影响存在孤立超预算脉冲。
- **CI 成本/时长**：`real-nakama` job ~6–10 分钟、Go Windows 全量 ~6 分钟（`-p 1`）；GitHub Actions 首次运行后需观察 runner 缓存与配额。

## 10. 回退方案

- 当前所有工作仅在 `m7/integration-delivery`；`main`、`m6/player-combat`、`m6/npc-navigation`、`m6/npc-combat` 与 TickFire/两个 original 未改，可随时不合入。
- 若合入后需要回退：在 main 上对 merge commit 做一次反向 revert（不改写历史）；`CharacterState` 新增字段均为可选，旧代码可忽略；`eldmark_fortress` 新 collection 可保留（不参与旧代码路径）；`export_presets.cfg` 为独立配置可保留。
- 运行开关：`-party-rewards` 默认 false；`-fortress-store` 默认 file/显式 nakama；`-nakama-addr` 为空时关闭 settle/snapshot/zone heartbeat；M7-02 验收夹具 `-join-loadout`、`-acceptance-control` 默认关闭，可整体不传入；`real-nakama` job 仅推 `m7/integration-delivery` 时运行，可在 workflow 中移除。
- 数据库回退：不要无备份清库；堡垒记录 envelope 对旧 raw-record 可读，若需回滚插件仅需保留新集合数据并回退代码；真实 postgres 12.2 镜像版本固定。

## 11. 合并建议与 GO / NO-GO

**NO-GO（暂不合并 main，留给用户判断）。**

理由：
1. **GO 的方面**：离线与可自动化的真实层次已通过——PowerShell 一键入口（本机+CI Windows）、真实 PostgreSQL+Nakama+当前插件+独立 Go Zone 完整实库验收（GitHub Actions run `51338219303`@`edf19da`、`3ddcd6a` 三次 job 全 SUCCESS）、两模块全量/黄金/race/插件构建、Godot 全量分片首轮失败全部修复并复跑、独立进程负载/10min soak 记录完整且稳定性有界。
2. **NO-GO 的阻塞项**：真实双图形客户端与双窗口完整联机验收（original/control 导航、双 Godot 战斗/奖励/装备/商人/消耗品/切区重连、版本一致截图）因本机 Docker 不可用 **BLOCKED / NOT RUN**；Godot 最终全量已 3613/3613 PASS；最新 HEAD 最终门禁以 `SUMMARY.md` 核对；独立进程 32/56/64 与 soak 存在严格 `over_budget_zero` FAIL（虽为稀疏尾脉冲）。
3. **解除条件**：恢复 Docker 后执行 `scripts/m7_real_nakama_e2e.sh`（本机复核）、既有 `scripts/m6_*_e2e.sh` 双图形验收、检查/归档截图与退出码；确认 `C-godot-final` 全绿并复核最终 HEAD CI；随后以普通 merge commit（非 force/非改写历史）合入 main，并保留本分支与版本记录（TickFire v0.5.1 / Go 1.23.2 / Godot 4.7.2 / Nakama 3.26.0 / PG 12.2 / 协议 DRAFT v1 + v3）。
