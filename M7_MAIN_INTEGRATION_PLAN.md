# M7-01 主分支集成清单（供审阅；本轮不执行合并）

## 1. 当前基线

| 项 | 值 |
|---|---|
| 仓库 | `tangfire/eldmark-online` |
| `main` 本地/远端 | `ccf08f42b2448f102b646fc8d78bf26c96b0afa4`（未改动） |
| 已验证功能基线 | `m6/player-combat` = `dd1fd92242c44f5990190d8dbe7c99d17ddf4c02`（未改动） |
| 本轮分支 | `m7/integration-delivery`（从 `dd1fd92` 创建，只推此分支） |
| 集成范围 | `ccf08f4..m7/integration-delivery`（与 main 相比 160+ 提交；`git diff --stat main..HEAD` 约 296 files, +105k/-740） |
| TickFire | `github.com/tangfire/tickfire v0.5.1`（module 依赖，无 replace/go.work；框架仓库未修改） |

## 2. 提交范围与阶段

- M7 提交（本分支新增）：`66a2695` 行尾/演示/PowerShell；`6d9f455` 堡垒异步持久化；`f07c363` 经济/快照一致性；`a735cbf` Godot 战斗桥接；`069b1f6` 堡垒 Nakama Storage 后端与实时验收脚本；`d724601` 最新负载矩阵；后续 G/H 文档与 CI 提交见 `git log --oneline dd1fd92..HEAD`。
- 更早的大范围（main 之后、本分支之前）：M6-1 多 Zone/切区/复制验收（TickFire v0.4.0）、M6-2 身份/好友/聊天/组队（v0.5.x）、M6-3 NPC 巡逻/导航/战斗/Boss/奖励、M6-4 玩家战斗/成长/持久化/背包/商人/组队 Boss/性能。
- 关键功能变化（相对 main）：
  1. Go Zone 玩家权威动作机/闪避/缓冲/连段/蓄力/格挡/交换/冲刺；完整伤害公式与 31 条 Godot 黄金向量。
  2. 权威投射物（普通/蓄力/散布、连续线段碰撞、薄墙/门/地板/胶囊/盾墙/格挡/友军穿透）与六技能、8 槽状态系统。
  3. Nakama 权威战斗快照（签名、等级/装备/护甲/消耗品、Revision 护栏）、确认式消耗品（预留/回滚/乱序 floor）、商人买/卖/回购、幂等键参数指纹、重复结算/任务提交不双发。
  4. NPC AI/导航/战斗/Boss/增援/尸体/换防/奖励链；堡垒状态机与异步持久化（File/Nakama Storage）。
  5. Godot `GoZoneTransport` 兼容桥接技能/状态 HIT、武器推断、箭矢显示、slowed 状态、预测保留与清理。
  6. 负载/弱网/故障注入/生命周期测试与指标拆分；WSL Linux `-race`；Nakama 插件构建。

## 3. 兼容性风险

- **协议**：TickFire wire DRAFT v1 仍冻结，但 M6-2A v3 SPAWN 增加 realm/flags；客户端/服务端必须同版本；旧 v1/v2 客户端被拒。Godot 新增的协议桥接不改变 wire 字节，但依赖 TickFire v0.5.1 的事件 seq/ACK 行为。
- **TickFire 版本**：main 早期的 v0.2.0/v0.3.0 与当前 v0.5.1 存在 API/行为差异（快照分片、事件 ACK/重传、JoinEvents）；不能只 cherry-pick 业务提交而不升级 module。
- **存档**：`CharacterState` 新增字段（Revision、InventoryRequests/ConsumedEvents/MerchantRequests、RequestFingerprints、Buyback/EconomyLog）均为 `omitempty`/可选；旧档可加载，旧档无指纹时重复键退化为 duplicate-only（不能检测换参数）；starter kit 由 3 件变为 5 件（新增红/蓝药）只影响新角色；新增 `eldmark_fortress` collection。
- **客户端**：Godot 4.7.2 + Nakama SDK；桥接的箭矢速度/owner/source、OwnState 缺失的体力/冷却/非 LIGHT 动作属估计/预测；真实权威显示需 TickFire 协议扩展（见差距附录）。
- **Docker/部署**：真实 Nakama 容器/PostgreSQL 落库、隔离 compose、双图形客户端尚未在本轮环境验证（Docker 守护进程无响应 rc=124）；仓库级 `.gitattributes` 新规则在旧克隆上需重新 checkout 或 `git add --renormalize` 才刷新已存在工作区，新克隆自动生效。
- **测试替身边界**：Nakama 生产处理器测试使用内存 OCC `fakeStore`；堡垒 Storage 客户端使用 HTTP 契约 fake；这些不是真实数据库，不能作为线上验证。

## 4. 合入前需要补齐的验证

1. Docker 恢复后运行 `wt-integration/scripts/m7_real_nakama_e2e.sh`（真实插件构建、PostgreSQL、`-fortress-store=nakama`、坏签名/冲突/重启恢复），以及既有 `scripts/m6_*_e2e.sh`（含 original/control 巡逻双图形、双图形战斗/换装/弓箭/状态/重连、导航验收）。
2. 在真实图形双客户端上验证 Stage D 桥接（箭矢显示/回收、技能反馈、slowed 图标、武器/HUD 更新、死亡/切区清理）；确认估计字段与真实服务端行为无视觉误导。
3. 运行完整 Godot 测试套件（本轮运行受影响套件全绿；完整 3,479 项未在本轮重跑）；Linux 完整 `-race` 与 `go test ./...` 已在离线副本通过，合入前在最新 HEAD 重跑一次。
4. 用真实 PostgreSQL 做旧存档兼容与并发 OCC 压测（sanitized copy），核对 `RequestFingerprints` 大小上限、Storage 版本号与 Nakama 插件版本记录。
5. 更新 release 版本记录（TickFire v0.5.1 / Go 1.23.2 / Godot 4.7.2 / Nakama 3.26.0 / 协议版本）。

## 5. 回退方案

- 当前所有工作仅在 `m7/integration-delivery`；`main`、`m6/npc-navigation`、`m6/npc-combat`、`m6/player-combat` 未改，可随时不合并。
- 若合入后需要回退：对合入提交做一次反向 revert（不改写 main 历史）；新增存档字段为可选字段，旧代码可忽略；新增 `eldmark_fortress` collection 不影响旧集合。避免在未备份情况下清库/回滚数据库。
- 运行开关：`-party-rewards` 默认 false（保持单杀者默认结算）；`-fortress-store` 默认 file/opt-in nakama；`-fortress-state`/`-nakama-addr` 可关闭对应后台功能。回退时可先关闭这些开关降低外部依赖影响。

## 6. 未交付/受限项（不随合入宣称）

- 真实 Nakama 容器/PostgreSQL 落库、隔离 compose 双图形客户端验收（Docker BLOCKED）。
- TickFire 协议扩展（STATUS/HEAL/投射物/OwnState 完整字段）需框架侧评审，本轮仅交付兼容桥接设计与测试，未修改框架。
- 原版完整护甲/词缀/升级/宝石/银行/制作/市场、完整任务目标/编辑器、账号登录/角色列表完整产品化、商业支付等。
- 生产容量承诺（本轮负载为同进程夹具/纯逻辑场景，样本 5s，不推算生产容量）。

## 7. 结论与建议

**暂不建议立即合并 main。** 分支在本轮可执行的离线层次已通过（演示、Go/Nakama 测试、Godot 受影响套件、WSL `-race`、插件构建、负载矩阵），但真实 Nakama/PostgreSQL 与双图形联机验收仍被 Docker 阻塞，且相对 main 变更面大（160+ 提交、296 文件、协议/TickFire 版本升级）。建议：Docker 恢复后完成第 4 节 1–3 项并用真实存档副本做兼容回归，再以普通 merge commit（非 force/非改写历史）合入；合入前保留本分支与历史 tag/版本记录。若需要先上线离线切片，可仅 cherry-pick 经审查的低风险文档/测试/固定种子修复，不建议直接整支合并。
