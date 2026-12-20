# 组队正式验收手册（M6-2C-NIGHT-02 Q，M6-2C-05 更新）

本手册是组队功能**实机验收的单一依据**（PARTY_MIGRATION §14 引用）。
M6-2C-05 起，headless 探针与限速探针已在**隔离 Compose 栈**上真实执行
（`scripts/m6_party_e2e.sh`：独立项目名/容器/卷/网络、动态空闲端口、
本分支源码构建插件并以签名心跳核验；`PARTY_E2E=PASS`、
`RATE_BURST=PASS`，证据 `test-results/m6-2c-05/<run-id>/e2e-real/`）。
图形双窗口部分由 `--party-live=<role>` 角色探针驱动（见 §1）；
证据目录 `test-results/m6-2c-05/<run-id>/l5/`。

## 1. 双 Zone 组队演示（≥2 名真实 Godot 客户端）

**前置**（`scripts/m6_party_e2e.sh` 自动完成的部分）：Docker 起
postgres+nakama（ZONE_TICKET_KEY）、清空 eldmark 存储、构建并启动
zone A/B（vado_gris_a/b）、`go vet`+组队包测试门禁。

| # | 步骤 | 执行方 | 断言/观察 |
|---|---|---|---|
|1| 客户端1（同阵营）登录 → 进入 zone A，`/invitar` 邀请客户端2 | 机器人（e2e 驱动）| 客户端2 弹出邀请卡，**invite_id 与服务端一致**；被屏蔽者零邀请 |
|2| 客户端2 `/g` 接受（或弹窗 Y）| 机器人 | 双方 PartyHUD 出现名册，顺序=资历序，队长皇冠在发起者头上 |
|3| 客户端2 加入 **zone B**（跨区）| 机器人 | 客户端1 的2Hz 状态帧仍含客户端2（zone 字段=B），切区期间 stale 标记、回来后清除 |
|4| 敌对阵营客户端3 尝试 `/invitar` | 机器人 | 统一"不可用"拒绝，零邀请（敌对对照组）|
|5| `/expulsar` 踢出 → `/lider` 转让 → `/salir` | 机器人 | 被踢者收到空名册（本地清空）、队长皇冠随 `leader_changed` 移动、剩1人解散。**安排足够成员：≥3 名客户端**（踢出后仍有可转让对象；2 名时踢出即只剩1 人，转让无目标）|
|6| 断线（杀客户端进程）≤5min → 重连 | 机器人 | 席位保留（离线变灰）→ 重连恢复；>5min → 席位按离队清理 |
|7| `/g` 队伍聊天 + `/invitar` 邀请后接受任务分享 | 机器人 | 只有本队收到（含跨区成员）、发送者回显一次；分享弹窗接受后**自己的任务栏从0开始** |
|8| 观察项：名册推送顺序、重复推送、乱序帧 | **人工观察** | 画面无闪烁、无幽灵队员、状态平滑（blend500ms）|

**未由机器人补足、必须人工观察的**：邀请弹窗的键位体验（Y/N 与 UI 焦点）、
名册皇冠/离线变灰的视觉、2Hz 位置滑动是否平滑、系统行文案是否与原版一致。

## 2. 聊天 attempt10 · 稳定限速验收设计

**保留**：真实 UI 逐键输入链（打字→回车→服务端判定→回显）用于功能验收。

**限速专项改为两条独立证据**（帧率不得再影响结论）：

1. **可控时钟 Go 测试**（已实现、已通过）：
   `nakama-server/chat_rate_burst_test.go::TestChatTalkBucketWithInjectedClock`
   —— 注入 `chatRates.now`，钉死桶数学：t0 突发5过第6拒(code8)、
   +1s 恰补1（第7过第8拒）、+4s 补4、长空闲后满桶。**8 条跨>3s 的
   突发在规则上本来就会被补令牌放行——它不构成稳定反例**，验收以桶
   数学+拒绝码+恢复为准。
2. **独立已绑定 WS 突发探针**（M6-2C-05 已真实执行，**RATE_BURST=PASS**）：
   `godot-client/tools/rate_burst_probe.gd` —— **真实创建并 join_zone 的
   角色**（CharRef 来自票据 claims，chat_bind 查角色存档，设备名拼造
   会被拒）、自签 chat_presence 指向探针**自建的端点**（该端点带签名
   应答 `/chat_peers`：`chatpeers|ref|channel|ts`、±60s——Nakama 在容器
   内按 presence query_addr 拨 zone 路由，127.0.0.1 不可达会全数
   `zone routing unavailable`）、SAY 频道（与图形输入链同走 talk 桶）、
   连发8条唯一文本逐条记录 `sent_ms/delta_ms/code/message`。
   **WS 判拒须知**：Nakama 的 socket pipeline 把一切 runtime code 恒替
   为 `RUNTIME_FUNCTION_EXCEPTION(7)`（pipeline_rpc.go），因此按服务端
   文案（`Hablas demasiado rápido.`，或一秒节流吞掉的空行——唯一文本
   排除了重复行这条同样可空的路径）判定，绝不能只看 code。
   本轮实测：突发8→**5放行、3拒**（首拒248ms）→+3.5s **恢复发送成功**
   （3766ms）→ 放行6条**各回显恰一次**、被拒零投递、`peer_queries=6`；
   服务端规则未做任何放宽。

**服务端限流规则保持原样**（1/s、突发5、公开频道链接禁令、重复行10s），
不为通过验收而放宽；"未触发"绝不记为"已通过"。

## 3. 证据与判定

- 每次运行：`test-results/m6-party-e2e/run-<时间戳>/report.txt` +
  probe JSON + 客户端日志；`PARTY_E2E=PASS|FAIL|BLOCKED` 写入 report。
- `--dry-run`：语法/注册/向量/Go 门禁检查，零进程启动（当前全绿）。
- `tools/party_probe.gd`（组队旅程探针）已在 M6-2C-03 落地，按脚本
  契约记录8 个用例的实际接收方：

  | # | 用例 | 断言要点 |
  |---|---|---|
  |1| `bind_both` | 两个真实会话 chat_bind 成功（真实 CharRef，来自 join_zone 票据）|
  |2| `invite_and_roster` | 邀请→弹窗路径接受（回显 target_ref）→ 双方名册2 人 |
  |3| `cross_zone_status` | A∈zone-a、B∈zone-b：双方都收到含两区 zone 字段的2Hz 状态帧 |
  |4| `party_chat_echo` | `/g` 文本只回显给对方 |
  |5| `reconnect_restore` | B 断线重连 + chat_bind + party_snapshot 恢复2 人名册 |
  |6| `leave_clears_both_views` | B `/salir` → 自己空名册、A 名册剩1 |
  |7| `cross_zone_share_reaches_nobody` | 跨区分享：提议零接收者（同区门）|
  |8| `share_same_zone_progress` | B 回到 A 的区 → 分享提议带 title → 接受 → B 的 `get_quests` 出现该任务 |

- 真实模式的其余 BLOCKED 条件（端口占用、缺依赖、栈/区不健康、
  探针缺失）照旧——**绝不伪造 PASS**。

**M6-2C-05 实测**（`e2e-real/`，隔离栈、本分支插件、真实双 Zone 进程）：
`PARTY_E2E=PASS` —— 上表旅程经 `tools/probe_journey.gd` 的 **11 个具名
用例**在真实 Nakama/WS 上全过（`bind_both`、`invite_and_roster`、
`cross_zone_status`、`presence_renewal_keeps_both`、`party_chat_echo`、
`reconnect_restore`、`same_party_before_share`、
`cross_zone_share_reaches_nobody`、`zone_return_full_roster`、
`share_same_zone_progress`、`leave_clears_both_views`），报告经脚本
校验（run_id 匹配、非零用例、无重名、result 枚举、**recipients 集合
相等**、`ok:true`）；用例名由 `tests/test_party_probe.gd` 的注册表钉死
（缺项/重复即红）。跨区状态帧走真实拉取链：presence `query_addr` →
容器内 Nakama 拉探针端点 → 代次门 → 合帧 → WS 推送。
图形窗口层的 `--party-live` 结果见 `l5/summary.json`（本轮随附）。
