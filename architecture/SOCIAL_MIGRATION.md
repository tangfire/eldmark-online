# 身份、阵营与社交迁移对照表（M6-2A）

分支 `m6/social-identity-friends`，基线 `ce12495`（main）。本文是 M6-2A §1.1 要求的
身份链对照：从账号、角色、显示名、世界、阵营、会话、Zone 到本区 net_id 逐项追到
代码，明确主键、唯一范围与生命周期，登记每条原版规则的实现/简化/跳过。
TickFire 侧缺口与发布计划见 §5；好友与屏蔽的数据模型见 §6。

## 1. 标识符清单（现状 → 目标）

| 标识 | 现状（代码位置） | 主键/唯一范围 | 生命周期 | 目标（M6-2A） |
| --- | --- | --- | --- | --- |
| **UserID**（平台账户） | Nakama session uid；`sessionUser(ctx)`（progression_rpc.go:60）贯穿所有 RPC | Nakama 账号全局 | 登录会话期；数据永久 | 不变。屏蔽按此维度生效（原版 §9.3：ignore = 账户级） |
| **CharacterID**（角色旧键） | 客户端拼 `"char-"+display_name`（nakama_flow.gd:77、e2e_driver 多处）；Storage 键 `progress:<cid>`，owner=user → 实际主键 **(user_id, character_id)**（progression_store.go） | 用户内唯一；**跨账号不唯一**（两个账号都叫 Ana → 同 cid） | 永久（角色存档） | **保持不变**：所有读写仍走 (user_id, character_id)，不做数据迁移。冲突面由 CharRef 解决（见 §2） |
| **CharRef**（全局角色引用，新增） | 不存在 | 全局唯一（crypto/rand 10字符 Crockford base32） | 与角色同寿命；首次建档生成、幂等回填 | `CharacterState.char_ref` 持久化 + 系统对象 `charref:<ref>`→{user_id, character_id} 反查索引（好友搜索、并发绑定见 §2.3）。**票据 cid 改带 CharRef**（Zone 会话键全局唯一） |
| **CharacterName**（显示名） | `CharacterState.name`；首建由 get_profile/join_zone 的 `character_name` 写入（progression_rpc.go:129-132） | **非全局唯一**（本切片不迁移原版 SOC-13 全局重名注册表） | 永久；当前无改名 | 只作展示与显示查询；**不作为身份键**。冲突：已存名与载荷名不一致 → 显式冲突错误（不静默改写）；空名允许一次补全（沿用现行为） |
| **RealmID（阵营）** | Zone 侧 `world.assignRealm(name)` **按入场顺序轮流分配**（world.go:230，key 是名字，值1..3含未开放的 Askarra）；Nakama 侧 `CharacterState.realm` 仅在首建时接受**客户端载荷值、无校验**（progression_rpc.go:131）；票据无 realm；Welcome/SPAWN 到客户端填 NONE | 见 §3 | 首次建档一次性持久化，之后只读 | **持久化角色阵营 = 唯一阵营来源**；Zone 按票据校验值建实体；客户端 Welcome/SPAWN 收到真实阵营 |
| **SessionID** | 两层：Nakama session token（HTTP）；Zone 会话 = tickfire Header.sessionId（u64，每连接） | Zone 内单调 | 连接期 | 不变。切区=新 Zone 新会话（M6-1 语义） |
| **ZoneID** | 票据 claim `zone` + 注册表（zone_registry.go）；Welcome.zone_id | 注册表内唯一 | Zone 进程生命期 | 不变。票据仍含 zone、一次性 nonce、过期（M6-1 语义保留） |
| **NetID（本区实体号）** | `World.NextNetID` 递增（world.go SpawnPlayer）；每 Zone 进程独立、重启归1 | **单 Zone 进程内**（跨区/重启不保） | 实体生命期 | 不变（实时模拟局部 ID）。客户端本人判定改用 SPAWN 自带标志（§5 缺口2），**禁止按名字判本人**；`realmByChar` 名字缓存随 assignRealm 一并移除 |

## 2. 角色身份：服务端验证与全局引用

### 2.1 唯一键与"同名不同账号"三缺陷

现状同一显示名的两个账号会产生三类事故，全部由 (1) cid 非全局唯一引起：

1. **互踢**：tickfire `actor.byCharacter[CharacterID]`（actor.go:499）以 cid 查重——
   两个 `char-Ana` 在同一 Zone 互相顶号；
2. **错认自己**：客户端 `spawn.is_yours = name == display_name`
   （go_zone_transport.gd:829）——同名时两个客户端都当自己的 SPAWN；
3. **社交歧义**：好友/屏蔽按名字解析会指错人。

目标：**票据 cid = CharRef（全局唯一）**，Zone 查重键天然唯一（满足 M6-2A 表
"进入框架的角色键必须全局唯一"，**零 TickFire 改动**）；Storage 仍用旧键；
社交一律按 CharRef 成对引用；本人判定用 SPAWN 标志位（§5 缺口2）。

### 2.2 CharRef 生成、回填与索引

- 生成时机：角色**首次需要它**的写路径内（get_profile 首建、join_zone 首建/补全），
  在 `mutateCharacter` 的 OCC 闭包里：`if s.CharRef == "" { s.CharRef = newRef() }`——
  冲突重读后旧值已存在则不再生成，**并发首次绑定天然幂等**（同角色最终只有一个 ref）。
- 旧档回填：已存在角色在下一次任一写路径时补生成（读路径不写：M6-1A 已保证
  readCharacter 不回写，回填只发生在真正提交的变更里）。
- 反查索引：`collection=eldmark, key=charref:<ref>`（系统 owner）→
  `{"user_id","character_id"}`。写序：**先写索引、后写角色**——索引先在则角色
  未绑时查询自愈（resolve 后回读角色校验 `char.ref == ref`，不符视为不存在）；
  角色写成而索引丢失的窗口由下一次角色写补写索引（幂等 upsert）。
- 旧数据异常：`char_ref` 已存在但索引缺失 → 补写；索引指向的角色 ref 不符 →
  **显式报告并拒绝使用该索引**（不静默覆盖）。

### 2.3 入口职责

| 入口 | 现状 | 目标 |
| --- | --- | --- |
| `get_profile`（progression_rpc.go） | 载荷 realm 仅首建接受、**无校验**；无 ref | 首建：name 补全 + **realm ∈ 开放集校验**（Vado 开 {1,2}，0=未设置）+ 生成 CharRef + 写索引；已存 realm≠0 时载荷不同 → 显式冲突错误（不覆盖）；realm=0 旧档 → 允许携带有效 realm 的**一次补全**（同样校验后持久化）；返回带 `char_ref` |
| `join_zone`（zone_rpc.go） | "MVP：无角色目录"——**直接签发载荷 cid/name**（zone_rpc.go:185-191），完全不读存档 | 读 (user, cid) 存档：不存在 → 按载荷 name+realm 走**同一条首建档路径**（校验+持久化+ref）；已存 → **只读存档的 name/realm/ref**（载荷 realm 仅在存档 realm=0 时作补全输入）；冲突（名/阵营不一致）→ 显式错误；签发 `ticketClaims{uid, cid: CharRef, name, realm, ...}` |
| Zone 验签（auth/ticket.go） | Claims 无 realm | Claims 增 `realm`（u8 语义，JSON `rl`）；verifier 校验 realm ∈ 可玩集合（1..3、非0）后放入 Identity |
| Adapter.Join（game/adapter.go） | `SpawnPlayer(who.CharacterName,…)` → assignRealm 入场序 | `SpawnPlayer(name, side=Identity带入的realm, …)`；side 非法（0/越界）→ Join 拒绝（框架 (EntityID,bool) false 路径） |
| get_profile **先于**首 join | E2E 驱动走此序（progression 阶段在切区前） | 首建落 profile（校验+ref）；后续 join_zone 只读 ✓ |
| join_zone **先于** get_profile | 普通客户端当前走此序（NakamaFlow.join 不读档） | join_zone 内完成首建/补全（同一校验函数）；之后 get_profile 只读 ✓。两序都覆盖测试 |

## 3. 阵营规则（原版 → 切片）

| 原版规则 | 位置 | 本切片实现 | 状态 |
| --- | --- | --- | --- |
| 账户绑定阵营：首建定 `account_realms`，之后 `realm_locked` | platform.md §4.4 步骤2 | **简化**：阵营按角色持久化（同账号多角色可各自阵营），开放集校验代替账户锁 | 简化，记录于此 |
| 开放阵营 `ELDMARK_OPEN_REALMS` | platform.md §4.4 | Nakama 侧常量 `{vardheim, solmarch}`（Vado 按原版；Askarra 不开放）；RealmCatalog 三阵营保留展示 | 适配 |
| 票据带 realm（"informative, claim decides"） | platform.md §5.1 offset25 | 票据 claim `rl`（服务端从存档读出签发，非客户端申报） | 适配（载体换 HMAC JSON） |
| Zone 校验 `claimed.realm` 否则 REJECT REALM | platform.md §5.2 | verifier 校验 ∈{1,2,3} 且非0；Adapter.Join 二次校验 side 可玩 | 适配 |
| WELCOME 带 claimed.realm | platform.md §5.2 | tickfire Welcome.Realm（§5 缺口3，v0.5.0） | 待实现 |
| 阵营决定：碰撞层、友伤、城门、复活点、占领 | client net_client.gd:1352/1876、world.go:374/514/607 | 全部改由**持久化阵营**驱动（Zone Side 来自票据；客户端 Welcome/SPawn 来自 Zone） | 待实现 |
| 未选阵营处理 | — | 新建必须给有效 realm 或0（0=旧档待补全，join_zone 时补）；两者都缺 → 拒绝进区并给明确错误 | 待实现 |

**旧数据迁移**（不静默覆盖）：
- `realm=0`：下一次带有效 realm 的 join_zone/get_profile 一次性补全并持久化；
  无有效 realm 的 join_zone → 显式拒绝（错误文案写明需要选择阵营）。
- `name=""`：沿用现有"首个带名请求写入"。
- 既有角色无 `char_ref`：首个写路径回填（§2.2）。
- 已有 realm（1/2）：**永远不被载荷覆盖**；载荷不同 → 冲突错误。

## 4. 双端身份判定（客户端）

| 现状 | 问题 | 目标 |
| --- | --- | --- |
| `welcome.realm = NONE`（go_zone_transport.gd:402） | net_client:1352 用 welcome.realm 建碰撞层、combat_feedback:568 做友伤预测、nameplates 着色——全按 NONE 走 | Welcome 携带票据同源的真实阵营（tickfire Welcome.Realm，§5） |
| `spawn.realm = NONE`（transport:828） | `set_realm_collision(NONE)`（net_client:1880）、投射物阵营（1898）错误 | SPAWN 事件携带该实体阵营（tickfire Event，§5） |
| `spawn.is_yours = name == display_name`（transport:829） | 同名不同账号双错 | SPAWN 事件 flags bit0=本人（tickfire Event，§5）；驱动选同伴同理由"非本人+非NPC"推导，不再依赖名字 |
| `_own_realm()` 读 `--realm` 旗标（e2e_driver:704） | 客户端申报值 | 改读 welcome.realm（Zone 确认值） |

## 5. TickFire 缺口（独立复现 → v0.5.0 发布）

按 M6-2A §1.6 的流程：先独立测试证明缺口 → 单独分支 → 通用接口（不含任何
Eldmark 阵营规则）→ 版本/字节预算/双端编解码/旧版兼容决策 → **先发 tag 再升依赖**。

| # | 缺口 | 证明方式（红→绿） | 通用设计 | wire 影响 |
| --- | --- | --- | --- | --- |
| 1 | `zone.Identity`（game.go:25）只有 uid/cid/name/zone——验证器拿到的额外已验数据**到不了** `game.Join` | `TestVerifiedAppDataReachesJoin`：verifier 返回 app-data，断言 Join 收到（现 API 无法表达 → 红） | `Identity.AppData []byte`：可选、只读、**框架限长 ≤512B**（超长拒绝），内容由游戏解释；verifier→session→Join 直通 | **无**（进程内，不进 wire） |
| 2 | SPAWN 事件（protocol.Event，codec.go:700-709）无阵营、无本人标志 → 客户端只能按名字猜 | `TestSpawnEventCarriesRealmAndSelfFlag`：编码→解码往返 + 黄金字节 | `Event.Realm uint8` + `Event.Flags uint8`（bit0=本人，余位保留0），**仅 EventSpawn 分支**追加（EncodeEvent 按 kind 分支，其他事件零增长） | SPAWN 事件 **+2B**；非 SPAWN 事件不变 |
| 3 | `protocol.Welcome`（codec.go:50）无阵营——客户端 t0 起没有经 Zone 确认的本人阵营 | `TestWelcomeCarriesRealm`：往返 + 黄金字节 | `Welcome.Realm uint8`，固定段 Yaw 之后、ZoneID 之前 **+1B** | Welcome **+1B** |
| 4 | 会话键全局唯一由游戏保证（cid 唯一性） | 由 §2 CharRef 解决（游戏侧），框架不变 | — | — |

**版本决策**：wire 变更 → `protocolVersion 2→3`（tickfire 常量、eldmark
`auth.ProtocolVersion`、Godot `NetProtocol.PROTOCOL_VERSION` 三处同步）；v2↔v3
互拒（沿用 v1↔v2 语义与测试模式）；黄金向量两侧更新；PROTOCOL.md 记录
"同仓双侧同步升级、无已部署外部客户端，v2 客户端被 v3 Zone 拒绝"的取舍。
**字节预算**：Welcome +1B、SPAWN 事件 +2B，快照记录布局零变化（M6-1C 的
1186/1452B 预算断言不受影响）。发布 **tickfire v0.5.0**（新字段=向后兼容的
API 增量 + wire 版本升位），CI 全绿后 eldmark 升依赖。

## 6. 好友与屏蔽数据模型（原版规则 → 切片）

原版实现基线：**屏蔽（ignore）已实现**（platform.md §9.3：账户级、静默、
上限100、服务端过滤 whispers/邀请/邮件）；**好友仅设计未实现**
（social.md §10：上限100、同阵营、按接受成对；social.md §5：邀请限速
1/2s、突发3、至多5个待处理）。

| 原版规则 | 实现决策 | 说明 |
| --- | --- | --- |
| 好友按角色、上限100、同阵营 | **Nakama Go RPC + 服务端 Storage**（不用 Nakama Friends） | 评估：Nakama Friends 是**账户维度**（add=双向邀请、无独立 accept/reject），无法无损表达"A 的新角色不继承另一角色的好友"；实时 socket 无好友事件。单真相层、并发语义自控（见下） |
| 屏蔽按账户、上限100、静默 | **同一套 Go RPC + Storage**（账户维度索引） | 与好友同层避免双写漂移；所有读/写/通知在 RPC 内过滤（被屏蔽方的申请在服务端被拒且不产生可见信息） |
| 关系键 | **规范排序的 (CharRef_a, CharRef_b)** 唯一键 + `state`（pending_ab/pending_ba/accepted）+ `rev` 修订号 | Storage 条件写（version OCC）维护双边索引与上限；反向同时申请 → 后到者按既定状态机收敛为 accepted；重复接受幂等（同状态写 no-op）；屏蔽与接受竞争 → 屏蔽胜（写入方先校验屏蔽表） |
| 索引 | 角色：`social:friends:<ref>` → 请求/好友列表（含对方 ref/name/realm 摘要）；账户：`social:block:<uid>` → 被屏蔽账户列表（含触发时的对方角色 ref/名，仅显示输入过的名，同原版） | 上限在写入点计数检查（>100 拒绝，错误码明确） |
| 限速 | 进行中邀请/请求计数（≤5 pending）+ 每 actor 时间窗（1/2s，突发3）——Nakama runtime 进程内计数（单实例切片） | 原版 §5 同值 |
| 跨阵营 | 申请时校验双方 realm 相等（读当前角色存档），不同 → 显式错误且**不泄露对方信息** | 原版"敌人显示为不在线"的细化：本切片返回通用拒绝 |
| 通知 | 变更提交成功后才提示；客户端 **HTTP 刷新**（窗口打开/操作后重读权威列表） | Nakama 实时通知接入标为**未完成**（socket 无好友事件；记录于矩阵） |
| 后续复用 | 提供 `same_realm(a_ref,b_ref)` 与 `is_blocked(uid_a,uid_b)` 查询 RPC/内部函数，供 M6-2B 私聊权限、M6-2C 组队邀请直接调用 | 不做聊天/组队/公会 |

**游戏内入口**：现有 SocialMenu（G 键准星菜单）保留为"对目标的快捷动作"；
新增窗口（从 GameMenu/HUD 进入，UIWindow + 注册 UIRoot，复用 BLOCK/焦点策略）
显示：本人 CharRef+阵营、发出/收到的请求、好友列表、已屏蔽列表；输入框
（LineEdit）走既有 `is_text_input_focused` 中性输入——打字不挥刀（social.md
同款机制，chat_box 先例）。原版本地模式（无 Nakama）保留：窗口显示不可用。

### 6.1 实现落地（M6-2A 实测差异与交付物）

- **载荷约定**：所有带参与方的 RPC 用 `{actor_ref, char_ref}`——`actor_ref`
  是"当前操作角色"，服务端 `ResolveCharRef` 后**必须等于会话用户**（载荷
  不可信）；`char_ref` 是动作对象。`social_find` 用 `{name | char_ref}`，
  `social_list` 只用 `{actor_ref}`。
- **限速位置**：token bucket 在**幂等检查之后**、上限检查之前——重发同一
  pending、以及 unknown/blocked/enemy 拒绝不消耗令牌；只有"新的邀请"计数
  （social.md §5 的 invitations 语义）。进程内 per-account，时钟可注入
  （单实例切片，§6 原文）。
- **并发原语**：Nakama 存储写必须是 **JSON 对象**（core_storage.go：合法
  JSON 且首字符 `{`），裸字符串被拒——`charname:` 索引值因此包一层
  `{"ref": ...}`，单测 fake 同样强制该校验（曾漏到 live 才暴露，已回归
  锁定）。关系写用 CAS：存在→读到的 version，不存在→`"*"`（Nakama 的
  if-not-exists 哨兵，并发 create 被拒后重读重放）——双向同时申请因此
  **确定收敛为 accepted**，不依赖时序运气。
- **屏蔽细节**：屏蔽先写账户索引再删 pending（屏蔽胜）；已存在的好友关系
  不因屏蔽解除（屏蔽=静默过滤，is_blocked 供 M6-2B 过滤）；解除**不**
  自动恢复旧申请（§原文）。被屏蔽方的申请返回统一 `player not found`
  （code5，文案与真不存在完全一致），两侧列表**零残留**（单测断言）。
- **查询复用**：`sameRealm(refA, refB)` 与 `isBlocked(uidA, uidB)` /
  `blocksContain` 已作为内部函数交付并单测（M6-2B 私聊权限、M6-2C 组队
  邀请直接调用）。
- **窗口**：`FriendsWindow`（Esc 菜单 Friends 按钮 → UIRoot MODALS 层，
  POLICY_WINDOW）——查找（名字或 `cr_` 引用）、Add friend、**Block**
  （搜索结果行，账户级所以敌人也可屏蔽）、行内 Accept/Decline/Cancel/
  Remove/Unblock、**Refresh**（§6 的 HTTP 刷新按需化）；已知服务端错误
  经 `LocalizeSocial` 以英文原文为 msgid 走 L10n（es.po 全量翻译，
  msgfmt 通过）。输入焦点由 UIRoot BLOCK 策略接管（打字不挥刀），
  Esc 关窗后恢复移动/攻击（探针 `_prove_controllable` 实测）。
- **验收自动化**：`TestSocialLive`（三账号+跨区持有会话的全矩阵）、
  `TestSocialLiveLimits`（真实限速下的100好友/100屏蔽封顶）、
  `TestSocialLiveRestartPersist`（容器重启读回）、`TestSocialHoldProbePeer`
  （探针对局期间 B 在另一区保持在线）+ 图形 `SocialProbe`
  （`scripts/m6_social_e2e.sh` 编排，普通玩家输入事件走完整窗口流程）。
- **未接入（按 §6/§7 记录）**：Nakama 实时好友/通知 socket 事件——窗口
  以 HTTP 刷新（打开/每操作后/Refresh 按钮）为准；邀请过期未迁移；邮件/
  公会/举报不在本阶段。

### 6.2 名额与关系一致性（M6-2A.1 实现）

**复现的两个缺陷（修复前，`test-results/m6-2a1/capacity_before.txt`）**：
① A 满 100 时 B 申请、A 接受 → request/accept 均 nil、A=101（容量只查了
发起方、accept 完全不查）；② A=99 时 B、C 同时申请，两个 goroutine 同时
接受 → 双 nil、A=101（两笔不同 pair 共享 A 的索引，单 pair 版本控制护不
住最后一个名额）。

**统一原子提交（`commitSocial`/`commitPairChange`，social_store.go）**：
- 每次尝试按**固定排序键序**读取整组对象（pair + 双方索引 + 被钉住的
  双方屏蔽表），在内存里模拟关系转换与**两边投影**，对转换后的状态做
  **双端上限校验**（任一侧 Friends≥100 拒绝、模拟结果 >100 拒绝、
  Outgoing>5 拒绝、屏蔽表双向复核），全部通过才构造写集。
- 写集一次 `nk.StorageWrite` 批量提交 = **Nakama 单事务**
  （core_storage.go `StorageWriteObjects → ExecuteInTxPgx`）：任一对象
  版本不符整批回滚；存在用读到的 version CAS、新建用 `*` 条件建；
  版本冲突→**重读整组并重新计算**（有界重试）。限速闸门在提交之前，
  内部重试不重复扣令牌。
- **删除 = 墓碑**：pair 写 `{"rev":N}`、索引写空对象（与旧的“记录缺失”
  读法兼容，不清库）；投影用**空关系状态**模拟（修复前用未转换的
  accepted 记录模拟删除，导致索引写被跳过——实测 pair 已墓碑而索引
  残留）。
- **屏蔽与接受的顺序**：request/accept 把双方屏蔽表**钉进同一事务**——
  屏蔽先提交则接受方版本冲突→重读→按屏蔽拒绝；接受先提交则屏蔽重读
  到 accepted→保留既有好友语义（屏蔽只静默、不解除好友）。全程无内存
  锁，纯存储 CAS，**多实例安全**（这些不变量不依赖单实例假设）；
  屏蔽自己也带 pair 版本（杀 pending 与并发接受互斥）。
- 幂等优先：重复请求/重复接受在上限校验**之前**短路（满员时对已成立
  关系的重复接受仍成功）；被拒的申请不产生任何写入（无单向好友、无
  幽灵占位），失败方的 pending 保留可撤销。

**对外响应（§3）**：`social_list` 的 `blocked` 改为公开视图
`{ref, name}`——持久化的 `blockEntry.UserID` 保留供服务端账号匹配，
但 JSON 响应断言不含 `user_id`（单测+live 双重断言）；解除、重登按
公开 ref 正常工作。

**只读审计（§20）**：`auditCharacterSocial` 报告（绝不修复）超限数量、
悬挂关系（索引有、pair 缺失/状态不符）与投影漂移（单侧反向引用缺失）；
超限档案**完整读出**（不截断）、只能手动逐个删除收敛。索引驱动——
双侧索引都缺失的关系需要键空间扫描，超出本切片（已记录）。

**证据分层**：模拟存储（单测：双反例红→绿、50 轮并发末位名额、
失败注入回滚、并发屏蔽/接受/删除合法态、审计三类缺陷）与真实
Nakama/PostgreSQL（`TestSocialLiveCapacityRace`：真实限速夹具、
接受期/申请期容量拒绝文案区分、真实双 goroutine 末位竞争恰一胜、
重启读回）两种口径；串行与并发均覆盖。

## 7. 简化与未迁移（诚实清单）

- 账户级阵营锁（`account_realms`/`realm_locked`）→ 按角色开放集校验（§3）。
- 全局重名注册表（SOC-13 `character_names`）→ 不迁移；唯一性由 CharRef 承担，
  显名冲突仅在同角色内显式报错。名字黑名单/改名/删除恢复窗 → 未迁移。
- 租约、单账号单角色在线（platform §5.3 character_busy）→ 未迁移（M6-1 已记录
  简化为 Zone 顶号）。
- 好友的邀请过期（原版无好友实现，社交.md §3 邻近规则60s过期为组队）→
  本切片 pending 不过期、由拒绝/删除清理；记录差异。
- Nakama 实时好友通知 → HTTP 刷新先行（§6）。
- 邮件、公会、举报、制裁 → 不在 M6-2A（矩阵继续列）。
