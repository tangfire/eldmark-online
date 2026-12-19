# 聊天系统迁移（M6-2B）

分支 `m6/realtime-chat`，基线 `0e2826e`（main），TickFire 依赖 **v0.5.1 不变**。
本文是 M6-2B 的设计与对照记录：原版规则 → 当前实现 → 迁移方案 → 明确简化项。
执行细则见根目录 M6-2B-CHAT.md；好友/屏蔽/身份复用 SOCIAL_MIGRATION.md §6/§6.1/§6.2。

## 0. 范围与结论

本轮交付**真实游戏聊天**：附近（`/d`）、区域（`/z`）、跨区私聊（`/s`）、快捷回复（`/r`），
通过官方 Godot Nakama SDK 的**实时 WebSocket** 承载（新聊天连接），HTTP RPC 继续承担平台业务，
UDP（TickFire）继续承担实时战斗。**聊天权限全部由服务端判定**；附近名单来自 Go Zone 的
**权威位置快照**，绝不使用客户端上报坐标；任何环节都不在 60Hz 主循环里等待数据库/HTTP/社交服务；
不做"先广播再由客户端隐藏"的投递。

## 1. 原版规则盘点（social.md §1/2/5/10/12 + 源码）

### 1.1 通道与范围（§2，phase4 范围）

| 通道 | 命令 | 范围 | 本轮 |
|---|---|---|---|
| 附近 Say | `/d` `/decir` | 同阵营、同实例、发送者30米内（3D 含发送者） | ✅ |
| 区域 Zone | `/z` `/zona` | 同阵营、该进程中该实例的全部在场者（含发送者） | ✅ |
| 私聊 Whisper | `/s` `/susurrar name text` | 单个同阵营角色；phase6 起跨区（SOC-20） | ✅ 跨区 |
| 回复 Reply | `/r` `/responder` | 最近私聊对象（**客户端记忆**，服务端不存） | ✅ |
| 组队/战团/公会/Realm/Trade/Newcomers | `/g` `/b` `/gr` … | — | ❌（M6-2C/后续；服务端回"该频道暂不可用"） |
| 系统 System | — | 服务端下发（错误反馈、系统行） | ✅（RPC 错误→系统行；见 §8） |

- **跨 realm 绝不投递正文**（§1）：服务端构建收件名单时按阵营过滤，不在显示层过滤。
  敌对阵营的私聊与"离线"同文案（`"X" no está conectado`，不泄露存在性）。
- 空实例（Hollow）不聊天；本轮地图无此场景，记录为不变量。
- 命令大小写与重音不敏感（NameRules 比较键）；未知命令统一
  `Comando desconocido. Escribe /ayuda.`（不暴露未实现命令的存在）。

### 1.2 速率与重复（§5、§12.2，服务端、按角色）

| 桶 | 速率 | 突发 |
|---|---|---|
| 说话（附近/区域/无服务通道） | 1条/秒 | 5 |
| 私聊 | 1条/秒 | 3 |
| 私聊**新收件人** | 5个/分钟 | 5 |
| 重复文本 | 与上一条**已接受**文本相同（10秒内）且同收件范围 → 丢弃（公开通道共享检查；私聊按收件人计，5分钟内最近对话者不算新收件人） | |

- **先扣令牌再净化**（§12.2 修订后语义）：净化/空文本/无服务通道都消耗令牌。
- 丢弃时系统提示"语速过快/重复消息"，**至多每秒一条**；失败不产生投递。
- 本轮简化：原版"首10次丢弃免费、之后计 peer warning 直到踢出"的踢出联动**不迁移**
  （无 kick 通道；保留限速与提示本身）。见 §9。

### 1.3 文本规则（§5、§12.2；ChatText，共享净化）

上限：**255 字符、768 字节 UTF-8**。净化顺序（服务端投递前执行，客户端发送前执行同一函数）：

1. 剥离控制字符（C0/DEL/C1）、不可见格式（Cf：零宽/方向标记/软连字符/U+E0000…标签）、
   行/段分隔符、私用区、非字符与未分配码点、默认可忽略字符（Hangul填充、连接符、
   变体选择符除 U+FE0F 外）、U+FFFC/U+FFFD；制表符、换行、Unicode 空格与盲文空格 U+2800 → 空格；
2. 单遍剥离 BBCode 与游离方括号（`]` 吃掉最近 `[` 之后的内容）；
3. 剥离无字母前导的组合标记与同一字母上超过 **4** 个的连续标记；
4. 折叠重复空格、去首尾空格；
5. 每个字素簇（grapheme）截到 **5 个码点**（字母+4标记；覆盖 Thai U+0E33、Lao、旧谚文、肤色等非 M 类附加）。

**Unicode 计数口径（写明）**：255 按**码点**计（GDScript `String.length()` 与 Go
`utf8.RuneCountInString` 同为码点数——不是字素、不是字节）；768 按 UTF-8 **字节**；
字素截断按 UAX#29（Godot PCRE2 `\X`；Go 侧实现见 §7.3）。净化**幂等**（两次=一次）。
公共通道额外屏蔽链接（SOC-27，本轮：http/https/www形态子串，共享样例比对）。

### 1.4 屏蔽与聊天（§10、platform §9.3）

屏蔽按**账号**、静默：被屏蔽方的私聊被丢弃，且**从公开通道收件名单中移除**
（服务端过滤，客户端无从知晓）。解除后只影响**新消息**。已有 M6-2A 的
`isBlocked/blocksContain`（账户维度、覆盖对方换角色）直接复用——
**好友关系不能替代屏蔽检查**（曾是好友也可能被屏蔽）。

### 1.5 客户端（§12.3，迁移版已具备）

`ChatBox`（标签页/日志/输入行/淡出）、`ChatCommandParser`（纯函数解析）、`ChatLog`（200行）、
`ChatStyle`、`ChatInputHistory`（50条）均已在 `godot-client/scripts/client/chat/` 与
`scripts/shared/social/`（ChatText、ChatChannel）中。回车开行、`/` 预填、Esc 关闭不发送、
历史上下键、点外关闭、焦点转移关闭、打开时请求自由光标并**阻断游戏输入**（打字不移动不攻击）、
关闭后恢复——沿用现有实现与既有测试。`/r` 记忆最近私聊对象（收到或发出的私聊；**换角色清空**）。

## 2. 当前实现（迁移版）：已有与缺口

| 部件 | 状态 |
|---|---|
| ChatBox/Parser/Log/Style/History/ChatText/ChatChannel | ✅ 已迁移，UI 保留复用 |
| `NetClient.send_chat`（净化→ChatSend→transport） | ⚠️ 存在，但 **GoZoneTransport 丢弃聊天消息**（`go_zone_transport.gd` "Unsupported in the Go Zone slice"）——正式输入路径当前走不通 |
| `NetClient.chat_received` → ChatBox.add_message | ✅ 信号与消费已在（含 `_reply_target` 记忆） |
| 服务端任何聊天逻辑 | ❌ 不存在（Nakama 与 Zone 均无） |
| 聊天连接（实时 socket） | ❌ 不存在（客户端只有 HTTP 会话与 UDP 战斗连接） |
| Zone 在场上报/权威位置查询 | ❌ 只有进程级 `zone_heartbeat`（不能证明角色已入场） |

## 3. 目标架构与三者职责

```
Godot 客户端                          Nakama（单节点）                     Go Zone（每区进程）
────────────                         ───────────────                     ─────────────────
ChatBox.submit                        chat_send RPC（实时 socket 上）      每 tick 把 {CharRef→位置,阵营,
  → ChatCommandParser                   ├ 会话归属校验（ctx user+socket）   实例} 拷入 atomic 快照（Step 内
  → ChatText.sanitize（发送前）         ├ ChatText 净化（Go 移植）           只做定长拷贝，零 IO）
  → NetClient.send_chat                ├ 速率/重复/request_id 去重         后台 HTTP /chat_peers（HMAC）
    └→ ChatLink.send（Go在线模式）      ├ 收件名单：                         ← 同 tick 快照算30m 候选集
       socket.rpc_async("chat_send")    │  ·附近/区域 → 问 Zone 要候选      READY/LEAVE 经后台队列上报
  ← socket 推送（StreamSend 定向）      │  ·私聊 → 在线目录(CharRef→会话)   （HMAC 续期+超时清理）
  → NetMessages.ChatMessage            ├ 屏蔽/阵营过滤（服务端数据）
  → chat_received → ChatBox.add        └ nk.StreamSend(presences=明确集合)
```

| 职责 | 归属 |
|---|---|
| 文本净化、速率、重复、去重、收件判定、屏蔽/阵营过滤、消息ID、发送时间 | **Nakama 服务端**（唯一裁决点） |
| 已入场事实、权威位置、30米距离、实例/代次、CharRef 持久 | **Go Zone**（客户端上报的 zone/位置/阵营一律不作权限事实） |
| 解析命令、发送前净化、`/r` 记忆、UI 展示、焦点与输入抑制 | **Godot 客户端** |
| 战斗/移动/快照 | TickFire UDP（**不引入聊天 opcode，不轮询数据库**） |
| 平台业务（登录、档案、好友RPC） | HTTP RPC（不变） |

**传输选择**：聊天需要服务端主动定向推送 → 官方 Godot SDK 的实时 WebSocket
（`create_socket_from` 复用登录身份、`connect_async`、`received_*` 事件）。
**投递原语**：`nk.StreamSend(mode, subject, subcontext, label, data, presences, reliable)`——
**调用前必须检查 presences 非空**：空集合在框架里代表向流全体广播，命中 §3 的
"不广播、不扩大名单"红线。绑定用 `StreamUserJoin/Leave/Kick` 管理流在场，
断线由 Nakama tracker 自动清离场（连接生命周期见 §5）。

## 4. 接口契约（实时 RPC）

### 4.1 上下文与最小联调（先证后用）

`chat_bind` 只接收**角色引用与进区关联信息**；账号与 socket 身份取自服务端上下文
（`RUNTIME_CTX_USER_ID` + `RUNTIME_CTX_SESSION_ID`，后者在 socket 发起的 RPC 中即
连接会话 ID——**按 M6-2B 要求先做最小联调证实**，echo 实测记录在 TEST_RESULTS，
再实现业务）。客户端**不能**指定发送者、位置、阵营或收件列表。

### 4.2 `chat_bind`

入：`{char_ref, zone_id, zone_gen}`（进区关联，仅作对照）。服务端：
1. ctx 取 user/session；`resolveOwnRef` 校验 char_ref 属于该账号（复用 M6-2A）；
2. 对照 **Zone 在场表**（§5）：该 char_ref 必须"已入场"于其报告的 zone/gen ——
   签票未入场/切换未完成/已离场 → 明确拒绝（区分态：`not_in_world` 等）；
3. 绑定：流在场 `StreamUserJoin(label=char_ref)`，同 char_ref 的**旧在场被 Kick**
   （重登/换角色/重连不遗留旧订阅）；绑定表 = 流在场本身（断线自动离场）。
回：`{ok, bound_gen}`。绑定只反映**服务端确认的事实**；旧区迟到离场报告
（带 zone/gen）只删除匹配记录，**不可撤销新区绑定**。

### 4.3 `chat_send`

入：`{request_id, channel, text, target?}`（私聊 target = CharRef 或名字）。
服务端管线（顺序固定）：
1. **先扣令牌**（§1.2 桶：说话/私聊；新收件人桶在解析出目标后）；
2. 会话→当前绑定（未绑定 → 拒绝"尚未进入世界"）；
3. `ChatText` 净化（Go 移植）+ 长度/空/控制符检查（失败=已扣令牌，不投递）；
4. `request_id` **有界去重**（同一绑定窗口内重复 → 直接返回首次结果，不二次投递）；
5. 重复文本检查（10秒、同收件范围）；
6. 收件名单（§6）→ 屏蔽/阵营过滤（服务端数据）；
7. 空名单 → **不调用 StreamSend**，返回可重试反馈（查询失败/缓存缺失同样）；
8. 生成 `{message_id, channel, 发送者公开信息(名字/CharRef/阵营), 清理后文本, 服务端时间}`，
   `StreamSend(reliable=true, presences=明确集合)`。

回（发送者）：`{accepted, message_id?, error?}` —— **RPC 受理 ≠ 对方已收到**：
受理只表示服务端接受了意图；实际送达以对端收到推送为准（无已读回执，见 §9）。
私聊**向发送者回显一次**（原版语义），回显走同一投递路径（只发给发送者自己的会话）。
错误反馈区分：目标不存在/敌对阵营 → **统一**"X no está conectado"类文案；
被屏蔽 → 同上静默文案（不公开屏蔽状态）；限速/重复/过长 → 各自文案（经系统行显示）。
**账号 ID、内部会话 ID、屏蔽状态一律不出现在任何回包**。

### 4.4 推送形状

对每个接收会话推 `ChatMessage`（JSON over StreamSend data）：
`{message_id, request_id?, channel, sender:{char_ref, name, realm}, target?, text, ts}`。
客户端转换为 `NetMessages.ChatMessage` 后走现有 `chat_received` → `ChatBox.add_message`
（`_reply_target` 记忆随之自然工作）。

## 5. 在场、连接生命周期与并发模型

### 5.1 Zone → Nakama 在场表（"已入场"的事实源）

- Zone 在 **READY/LEAVE** 时经**后台队列**（非 Tick 内同步 HTTP）上报
  `{char_ref, zone_id, zone_gen, state(in/out), ts}`，走现有控制面 HMAC 服务端认证
  （与 zone_heartbeat 同一套共享密钥体系）；周期**续期** + **超时清理**
  （Zone 进程死亡 → 与 heartbeat 的 lost 判定一致）。
- `zone_heartbeat` 只有进程级信息，**不**作为角色在场证明（M6-2B §0.3 明确）。
- **切换语义**：zone_gen 单调（每次进区 +1，由分配方/客户端携带并在 bind 时对照）；
  在场表写入带 compare：新 gen 覆盖旧 gen；**迟到的旧区 LEAVE（旧 gen）不匹配当前记录 → 忽略**，
  不撤销新区绑定。提交点原子更新活动路由：切换中（新 gen 未确认）发送 → 拒绝"切换中，稍后重试"；
  无法判定唯一来源 → 拒绝（不猜）。切换失败回滚 → 旧 gen 记录仍在（旧区未 LEAVE）→ 路由恢复。
- 服务重启：在场表为内存态，依赖 Zone 续期在超时窗口内重建；重建前发送 → 可重试反馈
  （**禁止沿用陈旧名单**）。

### 5.2 聊天连接（Godot）与连接代次

- **节点所有者 = 会话级**（OnlineMain/session 持有 `ChatLink`），**不是** NakamaFlow.join
  的临时节点：`NakamaFlow.join` 替换/释放 SDK 节点时，ChatLink 显式 close 并在新会话建立后
  重建（重连时机 = 会话建立后、进区 bind 前）。socket 断开 → 指数退避重连 → 重新 `chat_bind`。
- **连接代次 generation**：每次（重）建连接 +1；所有异步回调（RPC 回包、推送、重连定时器）
  捕获代次，代次不匹配 → **丢弃**（旧连接/延迟回调不得污染新会话）。
- **战斗隔离**：聊天连接独立于 UDP——故意断开聊天连接**不得**让战斗掉线（矩阵用例）；
  反之战斗切区不断聊天 socket（仅重新 bind）。
- 角色切换/重登：旧绑定随旧 socket 离场或被新 bind Kick；`/r` 记忆清空（客户端角色上下文变化时）。

### 5.3 并发模型（Zone 侧，红线）

- 位置快照：Tick 循环内把在场者 {char_ref, pos, realm, instance} **拷贝进 atomic 快照**
  （定长、≤64人、零分配或复用缓冲），后台 `/chat_peers` 只读快照计算——
  **绝不并发读写 World 内部 map，不在 Step 中等待任何远程 IO**。
- 上报队列：Tick 只入队（无锁队列/通道），后台 goroutine 消费并 HTTP 上报。
- Nakama 侧：chat_send 在 RPC 协程执行（Nakama 自身不共享我们的 Tick）；
  对 Zone 的查询是**带超时的异步 HTTP**，失败 → 可重试反馈（不降级为广播、不缓存旧名单）。

## 6. 路由规则（收件名单，服务端构建、按阵营预过滤）

| 通道 | 名单 |
|---|---|
| 附近 | Zone `/chat_peers` 返回的同阵营同实例 ≤30m（**3D 含高低差**）候选 CharRef ∩ 已绑定会话；**含发送者**（回显一次） |
| 区域 | 同阵营、同实例的全部**已绑定**会话（含发送者）；**不跨实例/不跨区** |
| 私聊 | 在线目录：名字→CharRef（`charname` 索引，歧义要求 CharRef）→ 绑定会话；**跨区**；仅同阵营；含发送者回显 |

- 过滤顺序：阵营（敌对→统一离线文案）→ 屏蔽（双向账号级，**投递前即时生效**，
  批量/有效缓存避免每收件人一次同步 DB——本轮实现：一次读取双方相关账号的屏蔽表
  （M6-2A socialStorage），进程内 TTL 秒级缓存**仅用于同一消息内的多收件人**，
  屏蔽提交使缓存失效 → 下一条立即生效）→ 绑定存在性。
- **推送只发当前角色的连接**：绑定以 char_ref 为键、流在场以 session 为载体——
  同账号其他角色的会话不在 presences 内（矩阵用例8）。
- `/r`：客户端记忆（发出或收到的私聊对象）；换角色清空；服务端不存"最近对话者"。

## 7. 服务端文本与限流实现（Nakama/Go）

### 7.1 速率桶（按绑定角色）

说话桶1/s·5、私聊桶1/s·3、新收件人桶5/分钟·5（5分钟内最近对话者豁免，
双向修剪）；重复检查=10秒内与上一条已接受文本相同**且同收件范围**（公开共享、
私聊按收件人）。全部在**净化之前**扣令牌；丢弃回系统行文案，提示节流1条/秒。

### 7.2 去重与消息标识

- `request_id`（客户端生成，绑定内唯一）：有界 LRU（如512/绑定或全局1024+TTL），
  重复 → 返回首次结果（`message_id` 相同），**不二次投递**；
- `message_id`：服务端单调/时间戳+随机（全局唯一，接收端按 id 去重兜底）；
- 重试语义：RPC 超时重发同 request_id = 安全。

### 7.3 ChatText 的 Go 移植与共享样例

Godot 侧直接用现有 `ChatText`（PCRE2 表）。Go 侧按同一管线移植：

- 空格表、方括号单遍剥离、无前导标记/超4标记、重复空格折叠——**逐条等价实现**（纯码点逻辑）；
- 类别剥离（Cc/Cf/Co/Cs/Cn/Zl/Zp + FFFC/FFFD − FE0F）：Go `unicode` 包类别 + **DI（默认可忽略）
  显式码点表**（Hangul填充、GJ、VS除FE0F等，按 Unicode15 列出并注释来源）；
- 字素截断（`\X`）：Go 无 PCRE2 —— 用 UAX#29 字素簇库（`rivo/uniseg`，vendor 进插件）
  逐簇截5码点；**先跑长跑门控**（与原版一致：无 ≥5 个 >U+02FF 连续码点则跳过）；
- **共享样例**：`testdata/chat_sanitize.json`（输入→期望，含 zalgo/Thai/Lao/旧谚文/肤色/
  BBCode/空格/不可见字符/255边界/768字节边界/幂等对），Go 单测与 Godot 测试读**同一文件**
  双侧断言；口径写明：255=码点、768=UTF-8字节、截断=字素簇。
  若两侧个别样例存在不可消除的表差异 → **逐条记录差异与选择**（以服务端结果为投递权威）。

## 8. 客户端集成

- `ChatLink`（新，`scripts/client/chat_link.gd` 或 client/ 下）：持有 SDK socket 节点
  （`NakamaClient.create_socket_from` + `connect_async`），绑定 OnlineMain 会话，
  代次管理，`send(channel, target, text, request_id)`（socket.rpc_async chat_send）、
  推送监听（`received_channel_message` → 过滤本流 topic → 解析 → 转 `NetMessages.ChatMessage`
  → `chat_received.emit`）、断线重连退避、`bind(zone_id, zone_gen)` 在进区/切区完成后调用。
- `NetClient.send_chat`：**Go 在线模式**（存在 ChatLink 且已绑定）→ 交给 ChatLink
  （返回 true=已受理，异步失败经系统行反馈）；原版/离线模式 → 现有 transport 路径不变。
  ChatBox.submit/焦点/输入抑制**零改动**（正式输入框路径不变）。
- 系统反馈：ChatLink 收到 RPC 错误 → `ChatBox.add_system_text(本地化文案)`；
  服务端系统行（限速/重复提示）经推送 channel=system → add_message。
- 焦点交接（矩阵14）：聊天行打开时既有 `set_input_blocked`+光标释放已保证打字不移动不攻击；
  **好友窗口/游戏菜单与聊天行互斥**沿用 UIRoot 栈（聊天行属 HUD 层，开窗时关行、开行时关窗
  ——与现状一致，验收覆盖）。

## 9. 明确简化与未迁移（诚实清单）

| 项 | 处理 |
|---|---|
| 聊天历史持久化/30天留存/举报证据 | ❌ 不迁移（无存储；仅客户端 ChatLog200行） |
| 禁言/制裁/踢出联动（首10次免费丢弃→peer warning→kick） | ❌ 不迁移（无 kick 通道）；限速与提示保留 |
| 组队/战团/公会/Realm/Trade/Newcomers 通道与命令 | ❌ M6-2C 及以后；服务端回"该频道暂不可用" |
| GM 命令、`/ignorar` 等服务端社交命令（走 GM 通道） | ❌（屏蔽已有 UI/RPC；`/amigo` 等不迁移） |
| 客户端语言过滤词库 | ❌ 不迁移（服务端净化保留；原版为可选客户端过滤） |
| NOTICE code3 系统通道协议（原版 protocol8） | ⚠️ 简化：系统行以 channel=system 的 ChatMessage 或 RPC 错误承载（客户端 add_system_text/add_message），不引入 NOTICE 编码 |
| 已读回执 | ❌ 无（**发送确认/送达/已读**三者：RPC accepted=受理、推送到达=送达、已读不存在——文档声明） |
| 聊天正文与票据进日志 | ❌ 正文不进服务端常规日志（仅计数/结果），票据本就不进日志 |
| 多 Nakama 节点 | ⚠️ 单节点假设（流在场与绑定表为节点内存态）；跨节点需分布式流——超出本轮，记录 |
| 2h 新号限制 `/reino` 等 | 不适用（通道未迁移） |

## 10. 验证计划（映射 M6-2B §3 矩阵）

1. **共享净化样例**（§7.3）双侧单测；速率/重复/去重单测（模拟存储+假时钟）；
   路由单测（30m 边界29.9/30/30.1+高低差、阵营、实例、空名单不广播、查询失败可重试）。
2. **Zone**：快照线程安全（race 不可用→顺序断言+后台查询与 Step 并发的专项测试）、
   `/chat_peers` HMAC、READY/LEAVE 上报与 gen 语义、切换/迟到离场单测。
3. **live（真实 Nakama/PostgreSQL + 真实 Go Zone）**：`scripts/m6_chat_e2e.sh`，
   每轮独立 `test-results/m6-2b/<run-id>/`，只清本次进程：
   四账号 A/B（同阵营同区）、C（敌对同区）、D（同阵营跨区）；
   距离边界、区域不跨实例、跨区私聊+回复、屏蔽/解除/换角色、同名歧义、
   当前角色私聊隔离、A→B→A 切区路由、切区失败恢复、聊天断线战斗不掉、
   重连无重复订阅/重复消息、限速/非法/重复、打字不攻击。
   **负向断言在消息接收入口**：先收允许探针 → 发被过滤消息 → 再收允许探针，
   记录有界等待与收包入口计数（不用 UI 截图证明过滤）；至少2个真实 Godot 图形客户端
   走正式输入框，其余用真实网络测试客户端（Go bot/脚本 socket）。
4. **回归**：好友末位并发+故障注入、身份/切区/战斗/NPC/堡垒、快照复制64人、
   Godot 新增用例+完整4分片（基线3548）、聊天并发下 Tick 延迟与消息投递延迟观察
   （人数/消息量/数据源版本/失败记录）。

## 11. 实现要点与偏差（as-built，m6-2b-chat 验收实录）

验收（`scripts/m6_chat_e2e.sh`，CHAT_PHASE0=PASS + CHAT_MATRIX=PASS，
`test-results/m6-2b/run-20261219-093300/`）暴露并固化了以下与设计稿的差异：

- **在场表上报地址与监听地址分离**（`-presence-addr`）：Nakama 跑在 Docker 里，
  127.0.0.1 的 metrics 地址对容器不可达——每个 say 都会 `zone routing unavailable`。
  Zone 默认仍监听 `127.0.0.1`（本地脚本不变），上报地址可单独指定；
  验收脚本双栈监听 `:2470X` 并上报 `host.docker.internal:2470X`（已实测容器可达）。
- **快照在 Join/Leave 内发布**（而非只在 Step 末）：READY 通知的 roster 必须已含
  新加入者，否则快速 `chat_bind` 与首个周期 beat 竞态、看到空世界。
- **单设备语义是模板基线**（session_events.go 的 SessionStart Kick）：同账号第二个
  socket 连接会强制下线较早的那个。聊天按此语义收敛——被踢方收到 code101 通知
  → **不自动重连**（回抢会踢掉新主人形成互踢），系统行提示；意外断线仍走有界
  退避重连（5次后放弃并提示）。M6-2B.1 §2.2 起分类只认**通知邻近的关闭**
  （`is_revocation`：关闭时刻距 kick 通知 <3s），曾用过的"连接后8秒内断开即视为
  被踢"启发式已删除——它会把正常早断当成顶号、阻断合法重连（详见 §13）。
  验收中同账号第二角色的窗口因此是**先后串行**：旧连接先主动放手、
  新连接完成后再放开旧的。
- **`/r` 与活动私聊按 CharRef 寻址**：名字索引是"后写者胜"，同名角色出现后
  按名字回复会落到另一个人；投递 JSON 本就带 `sender/target.char_ref`，
  客户端记住 CharRef（显示仍用名字），服务端 `resolveWhisperTarget` 原生支持 `cr_` 前缀。
- **打字禁用输入的证明走线而非走位**：`NetClient.batch_hook` 观察每个上行
  InputBatch——聊天行打开时 buttons/move 必须全零，关窗后攻击按钮必须重新上行。
  任何"走两步证明恢复"的写法都会让角色撞上主楼单面墙的口袋（z=-4 出口被
  实心假人与单面墙夹住），验收实测踩过。
- **距离边界的站位由双方出生点联合决定**：走廊仅38.7m、主楼墙面单面且 x=0 无门，
  29.9/30/30.1 只在"对侧两端"可达；A 按自己与 ChatB 的出生点（都未走动时）
  决定 ChatB 站哪端并写入协调文件，四种出生组合全覆盖。
- **投递目标可见性**：`chat_send` 成功后记录 StreamSend 的目标 session 列表
  （验收期定位过"送达了但发送方客户端没记录"——根因是切区重建会话对象后
  驱动的 `chat_received` 连接失效，现随会话重建幂等重连）。

## 13. M6-2B.1 as-built（聊天投递一致性与切区路由，m6-2b1-chat-consistency）

执行依据根目录 M6-2B1-CHAT-CONSISTENCY.md；四个问题先锁红
（`test-results/m6-2b1/red_before_fix.log`，6 FAIL）再修复
（`green_after_fix.log`，95 PASS/0 FAIL）。要点：

- **同 request_id 并发重试单飞**（chat_send.go）：注册表键 = (uid, CharRef,
  request_id)，owner 跑一次完整管线（扣限流令牌、路由、投递），waiter 阻塞在
  `entry.done` 上复用同一结果；指纹（频道|目标|正文）冲突返回明确 code3；
  三态 running / done(msgID) / done(err) / uncertain——StreamSend 失败为
  **投递结果不确定**，绝不再发，复跑得到 code13（换新 request_id 重试）。
  界：4096 总量、128 inflight、5min TTL，进行中的项永不淘汰。
- **在场顺序不靠时间戳**（chat.go + go-zone-server presence.go）：上报载荷带
  `gen`（Zone 进程实例，ConfigurePresence 时 UnixMilli，重启必更大）与 `seq`
  （实例内单调名册序号，每次 beat 递增）；Nakama 在动任何记录前整表把关——
  旧实例、重复、倒序整表拒绝（空表也不能删/续）。跨区接管走控制面：
  join_zone 签票写 `chatCharAuth`（签票≠入区），只有授权 Zone 的名册首次
  认领才算正式接管；旧区迟到报告抢不回，A→B→A 需 B 再签票。HMAC 规范串
  两端黄金向量钉死（`chatpresence|zone|addr|ts|gen|seq|refs`）。
- **私聊准入**：目标必须有新鲜 `chatPresenceOf` 记录（离区即统一"不在线"，
  收件端零正文）；Zone 候选名单 ∩ 在场 ∩ 绑定 ∩ 屏蔽；慢查询 queryChatPeers
  返回后**再核发送者绑定会话**（防换角色 socket）。
- **同名按名字首发只在唯一时**：名字路径只扫**活名册**（名字索引不参与），
  `chatRefFacts` 缓存（名字/服务器/uid 不变，每 ref 永久一次存储读）；
  同服+未屏蔽过滤（不泄露敌对/屏蔽）；0 个→统一 not-found，1 个→投递，
  >1 个→errChatWhisperAmbiguous（提示用角色码或好友列表，code3）。
  旧测试"同名 Twin 投最后登记者"改为"同名必须显式寻址"。
- **公共频道链接过滤接入真 RPC**：sanitize 之后 `chatHasLink(cleaned)` →
  say/zone 拒绝（code3、零推送）；私聊按原版豁免（正向对照）。
- **状态竞态**（chat_filter.go）：chatTalkState 五个方法全部自带锁；
  chatPruneRates 先快照 ref 再按 registry→state 锁序逐个复核 isIdle；
  锁序 registry→state 成文，state 方法永不再取 registry 锁。
- **断线分类**：模板在 SessionStart Kick 时同步发通知、goroutine 250ms 后再断
  （Close() 会取消发送队列，同 tick 断开会丢通知）；ChatLink
  `is_revocation(kick_notice_ms, now)` 只认 3s 窗口内的通知邻近关闭——
  8s 连接时长启发式已删；非通知关闭=暂态 → 有界退避重连（5 次后提示）。
- **客户端 message_id 会话内去重**：NetMessages.ChatMessage +message_id
  （仅客户端，不入网）、ChatLink `_seen_ids` 上限256、开链清空；
  验收按 回调数/唯一 ID 数/UI 展示数 三方对账。
- **每发送一次绑定索引 + 一批屏蔽读**：`ReadSocialBatch`/`readBlocksBatch`
  （真实存储=一次 nk.StorageRead），queryChatPeers 后建一次
  `chatBindingIndex`（发送者复核 + 全部收件人共用）。实测 n=1/16/64 →
  block_reads=1、binding_lists=2、pushes=1、elapsed≈1.06/1.07/1.62ms。
- **60Hz Tick 无远程 IO**：Zone 侧 /chat_peers 只读原子快照；聊天查询全部在
  Nakama RPC goroutine，Tick 零等待（回归见 TEST_RESULTS §M6-2B1）。

## 12. TickFire 边界

TickFire v0.5.1 **零改动**：聊天不经 UDP、不加 opcode、不在 Tick 里轮询数据库。
若联调发现框架通用能力不足（例如定向推送需要框架配合）——先独立测试复现缺口、
再设计通用扩展、另支发布；**Eldmark 聊天业务绝不进框架**（同 M6-2A 的 AppData 流程）。
