# 组队正式验收手册（M6-2C-NIGHT-02 Q，M6-2C-06 更新）

本手册是组队功能**实机验收的单一依据**（PARTY_MIGRATION §14 引用）。
M6-2C-05 起，headless 探针与限速探针已在**隔离 Compose 栈**上真实执行
（`scripts/m6_party_e2e.sh`：独立项目名/容器/卷/网络、动态空闲端口、
本分支源码构建插件并以签名心跳核验；`PARTY_E2E=PASS`、
`RATE_BURST=PASS`，证据 `test-results/m6-2c-05/<run-id>/e2e-real/`）。
图形双窗口部分由 `--party-live=<role>` 角色探针驱动，M6-2C-06 起由
`scripts/m6_party_live_e2e.sh` 可复跑地编排（隔离栈 + 两 Zone + 角色 +
`scripts/m6_party_live_summary.py` 按运行批次与构建号合并/判定），
证据 `test-results/m6-2c-06/<run-id>/l5/`（第五轮证据保留于
`test-results/m6-2c-05/20261220-221744/l5/`）。
**区分层次**：headless e2e 的跨区状态样本由探针端点提供；真实 Zone
采样（真实 Zone 进程的 HP/位置/在场）只在图形双区试跑中出现
（第五轮端口 25710/25712，M6-2C-06 由编排脚本动态分配）。

## 1. 双 Zone 组队演示（真实 Godot 客户端，`--party-live=<role>`）

**前置**（`scripts/m6_party_live_e2e.sh` 自动完成）：独立 Compose 项目
（动态空闲端口、无 container_name、postgres 仅内网、本分支插件+签名
心跳核验）、构建并启动 zone A/B（vado_gris_a/b）、经 RPC 预置
inviter↔third 好友关系；角色探针只通过服务端状态协调，全部操作走
**真实输入事件**（聊天框输入、Y/N/U/O 弹窗键、Esc/Friends/G 菜单）。

| # | 玩家操作 | 脚本角色 | 断言要点（验收项）|
|---|---|---|---|
|1| 两名客户端登录并进入各自 Zone | inviter(A)/invitee(B) + invitee-rejoin + third(A) | 全部进世界（1）|
|2| inviter `/invitar` → invitee 弹窗 N 拒绝 → 再邀 → 静候 60s 过期 → 再邀 Y 接受 | inviter/invitee | 弹窗显示**邀请者显示名**（绝不出现 `cr_` 内部编号）；拒绝无组队；过期后组队仍空（5）；接受后双方名册 2 人、皇冠在 inviter（2/3/4）|
|3| invitee 在 zone B、inviter 在 zone A | 双方 | 跨区成员仍在线、非 stale、zone 字段为对方区；HP/位置有效，连续状态帧序号与到达间隔给出采样窗口（2 Hz 以实测间隔为准）（7/8）|
|4| 邀请过期与断线：杀 invitee 进程 → 离线/过时分别采集 → 同设备重连恢复席位 | inviter + invitee-rejoin | **离线**（roster `online=false`）与**过时**（状态帧 `stale`）分别带时间与帧序号采集（10）；原位恢复（9）|
|5| third 入队 → inviter `/lider third` → third `/expulsar invitee` → inviter `/salir` | inviter/third/rejoin | ≥3 成员才可踢人/转让；被踢者视图清空；2 人队 `/salir` **即解散、双方视图皆空**（11/12/13）|
|6| `/g` 队伍聊天（真实聊天框输入）| inviter/invitee | 只有本队（含跨区）收到；**发送者本人也回显恰一次**（6）|
|7| 同区 `/compartir` → third 按 U 接受；跨区 `/compartir` → 无人收到 | inviter/third/invitee | 14：第三人收到**目标任务**的分享并接受（提示含显示名）；16：本人的 `get_quests` 记录 `state=active` 且**进度为零**（DTO 合法省略 `progress` 视为零；缺记录/错任务/非零进度判失败）；15：发送端得到协议成功 `{ok:true, offer_id}`，invitee 在 inviter 发出标记后的 30s 窗口内零投递（任何 RPC 错误不放行）|
|8| 好友菜单（Esc→Friends 可见 → 对好友按 G → "Invitar al grupo"）→ 对方 Y 接受 | inviter/third | 17：真实玩家菜单邀请+Y 接受，提示显示名；清理 `/salir` 解散 |
|9| 同名目标 `/invitar GraphSam`（两个同名角色在场） | inviter2 + sam1/sam2 | 18：服务端以歧义拒绝（文案 `party: target not found or ambiguous`；WS 上码恒为 7、HTTP 为 52，按文案判别），**两名同名角色均零弹窗**（任一方收到即 FAIL）|
|10| 每个弹窗关闭后移动输入验证 | 所有角色 | 19：输入/焦点恢复（`_prove_controllable`）|

**仍未机器化、保留人工观察的**：名册推送顺序与重复推送的视觉抖动、
2 Hz 位置滑动是否平滑、系统行文案与原版一致性（数据与输入路径已由
上述真实窗口脚本覆盖）。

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
   实测（数字以 `e2e-real/rate.json` 为准）：突发8→**5放行、3拒**
   （`first_refusal_ms`=242）→+3.5s **恢复发送成功**（`recovery_ms`
   =3759）→ 放行6条**各回显恰一次**、被拒零投递、`peer_queries=6`；
   服务端规则未做任何放宽。

**服务端限流规则保持原样**（1/s、突发5、公开频道链接禁令、重复行10s），
不为通过验收而放宽；"未触发"绝不记为"已通过"。

## 3. 证据与判定

- 每次运行：`test-results/m6-party-e2e/run-<时间戳>/report.txt` +
  probe JSON + 客户端日志；`PARTY_E2E=PASS|FAIL|BLOCKED` 写入 report。
- `--dry-run`：语法/注册/向量/Go 门禁检查，零进程启动（当前全绿）。
- `tools/probe_journey.gd`（组队旅程探针）的**11 个具名用例**是实际
  契约（由 `tests/test_party_probe.gd` 的注册表钉死：缺项/重名即红），
  逐用例记录实际接收方：

  | # | 用例 | 断言要点 |
  |---|---|---|
  |1| `bind_both` | 两个真实会话 chat_bind 成功（真实 CharRef，来自 join_zone 票据）|
  |2| `invite_and_roster` | 邀请→接受（回显 target_ref）→ 双方名册 2 人、队长=inviter |
  |3| `cross_zone_status` | A∈zone-a、B∈zone-b：双方都收到含两区 zone 字段的状态帧（真实拉取链：presence query_addr→探针端点→代次门→合帧→WS 推送）|
  |4| `presence_renewal_keeps_both` | 每区按全量名册续租（全量替换）后双方仍可 bind，`applied=false` 不算成功 |
  |5| `party_chat_echo` | `/g` 文本**发送者也回显恰一次**、对方收到一次 |
  |6| `reconnect_restore` | B 断线重连 + chat_bind + `party_snapshot`（带 actor_ref）恢复 2 人名册 |
  |7| `same_party_before_share` | 分享前双方快照视角一致（同队同区）|
  |8| `cross_zone_share_reaches_nobody` | 跨区分享：须为真实 offer（无空 offer_id），双方均零接收（同区门）|
  |9| `zone_return_full_roster` | B 返区：旧区全量报 `[B]` 移除、新区全量报 `[A,B]`；负向 bind 旧区必失败 |
  |10| `share_same_zone_progress` | 同区分享带 title → 接受 → B 的 `get_quests` 出现该任务（进度从 0）|
  |11| `leave_clears_both_views` | B `/salir`：**2 人队即解散，双方视图皆空**（用例排最后）|

- 真实模式的其余 BLOCKED 条件（端口占用、缺依赖、栈/区不健康、
  探针缺失）照旧——**绝不伪造 PASS**。

**M6-2C-05 实测**（`e2e-real/`，隔离栈、本分支插件、真实双 Zone 进程）：
`PARTY_E2E=PASS` —— 上表 **11 个具名用例**在真实 Nakama/WS 上全过，
报告经脚本校验（run_id 匹配、非零用例、无重名、result 枚举、
**recipients 集合相等**、`ok:true`）。该次运行插件构建自 `d5bba79`，
探针 Zone 端口 25700/25702；跨区状态样本由**探针端点**提供（非真实
Zone 采样）；图形双区在 25710/25712 上另跑（真实 Zone 采样见 §1 与
第五轮 l5 证据）。

**M6-2C-06 实测**：`scripts/m6_party_live_e2e.sh` 复跑 §1 全部 19 项
（真实窗口、真实双 Zone），`scripts/m6_party_live_summary.py` 按
run_id + build 合并各角色报告并判定（FAIL/BLOCKED/缺项/缺角色/旧
run_id/版本不符均使总结论非 PASS；合法重复不算冲突）。证据
`test-results/m6-2c-06/<run-id>/l5/`（角色报告、双侧 client.log、
截图、summary.json，及按次归档的 Nakama 双区在场日志）。
