# M6-2C.1 · 组队业务核心（PARTY_MIGRATION）

2026-12-19，分支 `m6/party-core`（自已验收 main `ccf08f4` 创建）。本阶段只交付
**纯 Go 的组队业务核心**：`nakama-server/internal/party/` 包、测试与本文档。
不做 Nakama RPC、不做实时推送、不做 Godot 接线、不写 TickFire；聊天验收分支
`fix/chat-delivery-consistency`（ae5aab0）原样保留，本阶段不合并、不打 tag。

依据：`eldmark-original/docs/social.md` §3、§5、§12.4（SOC-06/SOC-22）、
`eldmark-original/scripts/server/social/party_manager.gd`（原版实现）、
`godot-client/scripts/shared/social/party_rules.gd`（共享常量）、
`godot-client/scripts/client/party/party_state.gd`（客户端契约）、
`M6-2C1-PARTY-CORE.md`（本阶段任务书）。

## 1. 原版规则（对照表）

| 规则 | 原版值 | 出处 |
| --- | --- | --- |
| 最大人数 | 5（`PARTY_MAX_SIZE`） | social.md §3、party_rules.gd |
| 阵营 | 仅同阵营；敌对/不存在统一回“no está conectado”，不通知对方、不留邀请 | §12.4、party_manager.gd `invite()` |
| 邀请有效期 | 3600 tick = 60 秒 | §12.4、`INVITE_TTL_TICKS` |
| 每人未决邀请上限 | 5 份（发出方向，含隐藏） | §12.4、`MAX_PENDING_PER_INVITER` |
| 邀请限速 | 每 2 秒补 1、突发 3；超限提示“Invitas demasiado rápido.”（提示节流与洪水警告属聊天层） | social.md §5 |
| 谁能邀请 | 任意成员；无队者首次被接受时建队（避免空队） | §12.4 |
| 队长权限 | 仅队长踢人（`/expulsar`）与转让（`/lider`） | §12.4 |
| 队长退出 | 最早加入的剩余成员接任 | §3、`_remove_member()` |
| 解散 | 剩余不足 2 人即解散，清反向索引并通知剩余成员 | §12.4 |
| 接受时的清理 | 接受者其它未决邀请全部取消；若因此建队，邀请者的未决邀请也取消（在队者不持有未决邀请） | §12.4、`respond()` |
| 已满员 | 接受时队伍已满 → “El grupo está completo.” | §12.4 |
| 断线（原版 phase4 脚本） | **直接离场**（`on_peer_left`），邀请其发出/收到的全部取消 | party_manager.gd |
| 断线（文档目标 SOC-22） | **保留席位 5 分钟**，期间仍占名额 | social.md §3 “Reconnection” |
| 跨区 | 原版 phase4 不跨区；文档目标为跨区组队（SOC-22） | §12.4 Out of scope 注 |
| 屏蔽 | 目标忽略邀请者账号 → **隐藏邀请**：邀请者看到正常“已邀请”，对方零邀请、无法接受、到期也不暴露（§9.3） | party_manager.gd `hidden` |
| 展示顺序 | 名单按加入先后（资历序），队长为其中一人 | party_state.gd |
| 结果呈现 | 文本走聊天系统通道；`PARTY_INVITATION`/`PARTY_ROSTER` 变化时推送 | §12.4 |
| 2Hz 状态、队伍频道、经验/任务共享 | 属后续阶段（本阶段不做） | §3.1、§12.4 |

## 2. 与原版的差异与本阶段决策

| # | 决策 | 原版 | 本实现 | 理由 |
| --- | --- | --- | --- | --- |
| D1 | 成员唯一键 | peer 引用 + 名字查找 | **CharRef**；显示名/net_id/ZoneID 不作键 | 任务书 §2.1；名字只由接入层解析后传入 |
| D2 | 账号与名字 | peer 对象携带，核心内到处传 | **核心不持有账号 ID、不持有显示名**；屏蔽事实由调用者预解析成布尔 | 账号只用于权限与屏蔽（D1）；名字解析（唯一重名规则）复用聊天层的 ref 缓存，属接入层 |
| D3 | 断线模型 | 直接离场 | **真实离线保留席位 300 秒**（占名额），到期按离队处理；切区与仅聊天断线**不离队**（显式 no-op 命令建模） | 文档目标 SOC-22；任务书 §2.5 |
| D4 | 队长离线 | 不存在（断线即离场） | 离线宽限期内**保留队长**，主动离队或宽限到期才触发继任 | 任务书 §2.5 建议，写入合同并测试 |
| D5 | 邀请失效时机 | 只有断线才清邀请；accept 时不校验上下文 | **成员关系任何变更（入队：接受建队或加入他队；离队：离队/踢出/宽限到期/解散）都主动撤销该角色发出的邀请**；接受时再校验“原组队上下文”（见 D6）作为兜底 | 任务书 §2.2“邀请人退队/换队”的明确结果；目标 UX 是及时收到撤销而非按下去才失败；入队也撤销使“邀请上下文=邀请人当前队伍”成为恒定不变量 |
| D6 | 原组队上下文 | 无：邀请人在队外接受会**新建队**（旧邀请串入新队） | 邀请记录 `CtxPartyID`（0=当时无队）；接受时邀请人当前队伍必须与之一致，否则 `ErrInviteStale` 拒绝 | 任务书 §2.2/§2.3“避免旧邀请串入新队”；本条是与原版行为的**有意偏离** |
| D7 | 接受时的屏蔽复检 | 不复检（只有邀请时的 hidden） | 接受/拒绝时重验双向屏蔽，命中 → 撤销邀请 + `ErrNoInvitation`（与“无邀请”不可区分，静默） | 任务书 §2.3“接受时重新验证屏蔽”；不向任何一方暴露屏蔽 |
| D8 | 邀请者屏蔽目标 | 不检查 | `ErrTargetUnavailable`（与敌对/离线同码） | 与本仓聊天私聊的双向屏蔽一致；邀请者自己知道屏蔽，无泄露 |
| D9 | 目标短暂离线 | 断线即清掉发给它的邀请 | 未决邀请只受 60 秒 TTL 约束（离线期间仍可被重连后接受） | 与 D3 同源：会话不再是“全有全无”；TTL 已给上界 |
| D10 | 请求幂等 | 无（可靠通道+自然去重） | 所有变更命令带可选 `RequestID`；成功结果在有界去重表（TTL 120s、上限 4096、Expire 清理）内**原样重放**（`Replayed=true`、零事件）；同 ID 不同内容 → `ErrRequestConflict` | 任务书 §2.3“重复请求不得重复建队/加成员/产生重复事件” |
| D11 | 名册版本 | 无 | 每次成员/队长变更 `Revision` 单调递增；事件与快照携带 | 任务书 §2.6；供重连拉取与乱序丢弃 |
| D12 | 快照 | 查询返回内部引用（duplicate 数组，元素仍是同一 peer） | 返回**深拷贝只读视图**（无 map、无账号 ID、无内部 slice 别名） | 任务书 §2.6“不能反向修改内部状态”（有专门测试） |
| D13 | 时钟 | 调用方传 `now_tick` | Manager 持有可注入 `Clock`；单测用假时钟推进，不 sleep | 任务书 §3/§4 |
| D14 | 过期执行 | 每 tick 扫描（`step()`） | 同样由调用方周期调用 `Expire()` 扫描；**核心零 goroutine**（不为每份邀请/离线起定时器） | 任务书 §3“不为每一份邀请创建长期存在的 goroutine” |
| D15 | 限速位置 | 每连接 `ChatPeerState` 的桶 + 洪水 strike | 核心内按 **CharRef** 的令牌桶（1/2s、突发3）；提示节流与 strike 由接入层处理（核心只返回 `ErrRateLimited`） | 任务书 §2.2；按角色而非按连接（重连不重置，略严于原版） |
| D16 | 错误与文案 | 全部西班牙语文案 + notify 回调 | **可枚举错误码 + 结构化事件**，核心零文案；文案由接入层按错误码/事件渲染 | 任务书 §3“不靠文案分支” |
| D17 | 踢离线成员 | phase4 不存在（断线即离场） | 允许（直接释放名额）；事件对离线接收者由调用方跳过 | D3 的自然推论 |
| D18 | 名字同名 | 名字归一化 key 查找（最后写入者胜的索引隐患） | 核心只见 CharRef，重名角色天然是不同键；名字→CharRef 解析在接入层（沿用聊天唯一重名规则） | 任务书 §2.1、§4“同名不同 CharRef” |

**未偏离的部分**：首接受建队、在队者不持有未决邀请（接受时清对方未决）、容量/上限/
自邀/重复邀请等全部校验的语义与顺序、队长=最早加入者、解散阈值、隐藏邀请的对外
表现、限速先于目标查找（超限也不泄露目标状态）——均按原版逐条实现（见 §3.3 顺序）。

## 3. 当前设计

### 3.1 包结构

```
nakama-server/internal/party/
├── types.go            # CharRef/ID 类型、常量、错误码、事件、Facts、Result、快照
├── clock.go            # Clock 接口与真实时钟
├── manager.go          # Manager：全部命令、Expire、Snapshot、Stats、不变量检查
├── manager_test.go     # 功能/边界/时钟/快照测试
└── concurrent_test.go  # 通道同步启动的并发竞争测试（每场景50轮）
```

模块路径 `github.com/heroiclabs/nakama-project-template/internal/party`（`internal/`
保证只有本模块可导入，为接入层预留边界）。

### 3.2 数据模型

- `CharRef string` — 成员与邀请目标的唯一键。
- `PartyID / InviteID uint64` — 单调分配的稳定 ID。
- `Party`：`ID`、`Members []*Member`（**加入先后序**）、`Leader CharRef`、
  `Revision uint64`（每次成员/队长变更 +1，初始1）。
- `Member`：`CharRef`、`State`（`Active` / `Offline`）、`SessionGen`（当前会话代次）、
  `OfflineGen`、`OfflineSince`（time.Time）；**加入先后就是 `Members` 切片的
  位置**（只尾部追加、删除走剪切，`members[0]` 永远是最早加入的剩余成员）。
  **不存账号、不存名字、不存 Zone。**
- `Invite`：`ID`、`Inviter`、`Target`、`CtxPartyID`（发起时邀请人的队伍，0=无队）、
  `ExpiresAt`、`Hidden`（目标屏蔽了邀请者）。
- 反向索引 `partyByMember map[CharRef]*Party`（同一角色至多一队的强制点）、
  计数 `pendingByInviter map[CharRef]int`（含隐藏，O(1) 上限检查）。
- 状态只经一个互斥区修改（§4）。

### 3.3 命令、错误与校验顺序

命令（全部为 `Manager` 方法，返回 `Result`）：

| 命令 | 语义 |
| --- | --- |
| `Invite(actor, target, InviteFacts, reqID)` | 发出邀请（清扫→限速→目标校验→建单） |
| `Respond(actor, inviter, inviteID, accept, RespondFacts, reqID)` | 接受/拒绝**指定邀请**（按 InviteID 定位，M6-2C1A B）；**先消费邀请再校验**（同原版） |
| `Leave(actor, expectParty, reqID)` | 主动退队；`expectParty≠0` 时绑定预期队伍（M6-2C1A A.3） |
| `Kick(actor, target, expectParty, reqID)` | 队长踢人（允许踢离线成员；可绑定） |
| `TransferLeader(actor, target, expectParty, reqID)` | 队长转让（可绑定） |
| `OnZoneSwitch(actor)` | **no-op**：切区不离队（显式建模，返回 OK、零事件、不清扫） |
| `OnChatDisconnect(actor)` | **no-op**：仅聊天断线不离队（同上） |
| `OnOffline(actor, sessionGen, reqID)` | 真实离线：进宽限、占名额，返回 `Ticket`（代次+队伍+席位+到期时刻） |
| `OnReconnect(actor, sessionGen, reqID)` | 重连：先清扫本队到期席位，再取消宽限恢复 Active |
| `ExpireOffline(ticket)` | **迟到的超时回调**：绑定校验（队伍/席位/代次/到期时刻）不匹配即 `ErrStaleTicket`，绝不移除已重连角色；**自身不做任何清扫** |
| `Expire()` | 周期性兜底清扫：过期邀请、宽限到期（按离队处理）、去重表与限速桶；返回待投递事件 |
| `Snapshot(actor)` | **纯读**（不产生事件）：队伍（ID/Revision/队长/资历序成员+在线态）+ 可见未决邀请（过期者从视图过滤） |
| `Stats()` | 计数（建队/邀请/接受/拒绝/过期/踢出/限速/隐藏/离线/重连…） |

错误码（枚举，逻辑不依赖文案）：`OK`、`ErrRateLimited`、`ErrTargetUnavailable`
（不存在/敌对/离线/邀请者屏蔽目标——**同一码**）、`ErrSelfInvite`、
`ErrInviterPartyFull`、`ErrTargetInOwnParty`、`ErrTargetInOtherParty`、
`ErrAlreadyInvited`、`ErrTooManyPending`、`ErrNoInvitation`（无邀请/隐藏/屏蔽复检/
ID 不匹配）、`ErrInviteStale`（原组队上下文失效/邀请者不存在）、`ErrAlreadyInParty`、
`ErrPartyFull`、`ErrNotInParty`、`ErrNotLeader`、`ErrNotMember`、`ErrKickSelf`、
`ErrAlreadyLeader`、`ErrAlreadyOffline`、`ErrAlreadyOnline`、`ErrStaleTicket`、
`ErrNotDue`（回调早于到期）、`ErrRequestConflict`（同请求 ID 不同内容）、
`ErrStaleSession`（迟到的旧代次离线/重连——**零副作用**）、
`ErrPartyMismatch`（绑定的 expectParty 已不是该角色的队伍）。

**Invite 校验顺序**（对齐原版，超限不泄露目标状态）：
**过期邀请清扫（前缀）** → 去重 → 限速桶 → 目标存在/在世/同阵营（统一不可用）→
自邀 → 邀请者队伍满（**先清扫本队到期席位**——到期宽限不占名额）→
目标已在队（区分“在你的队/在别的队”）→ 重复邀请 → 未决上限 → 建单（Hidden=
目标屏蔽邀请者时静默：**邀请者仍收到 OK、零事件投递给目标**）。

**Respond 校验顺序**（同原版的“先消费再校验”，失败的接受也消耗邀请；唯一
不消费的出口是“邀请者不在世界”——一次瞬时的在场缺口不能毁掉邀请，D9）：
去重 → **过期邀请清扫（前缀）** → 按 **inviteID** 定位（不存在/接收者或邀请人
不符/隐藏 → `ErrNoInvitation`，静默）→ 拒绝分支
（消费 + `InviteCancelled(Declined)` 给邀请者 + OK）→ 邀请者角色不存在
（消费 + `ErrInviteStale`）→ 邀请者不在世界（**不消费** + `ErrNoInvitation`）
→ **消费** → **清扫接受者本队到期席位** → 双向屏蔽复检（命中=消费后
`ErrNoInvitation`，静默）→ 接受者已在队 → 同阵营 → **清扫邀请者本队到期席位**
→ **Ctx 校验**（清扫后重读）→ 容量 → 执行。
拒绝的事件只发给邀请者（接受者自己的提示框由接入层在 RPC 返回时本地关闭，
不发回声事件）。

**迟到命令的三重防线**（M6-2C1A）：
1. **邀请身份**：Respond 必须携带 `InviteID`（且入幂等指纹）——过期/撤销/换队
   后重建的同对邀请拥有新 ID，旧点击（即使从未到达）无权触碰它；
2. **队伍绑定**：Leave/Kick/TransferLeader 可携带 `expectParty`——解散重建后
   旧命令返回 `ErrPartyMismatch`，零副作用；
3. **会话代次与票据**：旧代次的 OnOffline/OnReconnect 返回 `ErrStaleSession`
   （零状态/事件/版本/计数变化）；`Ticket` 绑定 `CharRef+PartyID+SeatID+DueAt`
   四元组，代次被复用（踢出再入队、跨队同代次）也无法提前移除新席位。

### 3.4 事件（结构化，核心零文案）

`Event{Kind, PartyID, Revision, InviteID, Inviter, Target, Subject, NewLeader,
Reason, Recipients []CharRef}` —— 每条事件标明**接收角色、队伍 ID、版本、类型**；
由命令返回（`Result.Events`），调用方**解锁之后**再投递（核心不发网）。

- `InviteCreated` → 仅目标（隐藏邀请不产生）
- `InviteCancelled` + `Reason ∈ {Declined, Expired, JoinedParty, Left,
  Kicked, OfflineExpired, PartyDisbanded}`（入队撤销用 `JoinedParty`；
  成员关系终止撤销复用该次终止自己的原因）：
  - `Declined` → 邀请者（“X 拒绝了”）；
  - `Expired` → 邀请者 + 可见时的目标（隐藏只通知邀请者，同原版）；
  - `JoinedParty` → 被加入者本人（其未决邀请全部失效；建队时也作用于
    邀请者，且两者的**已发出**邀请一并失效，D5）；
  - `Left`/`Kicked`/`OfflineExpired`/`PartyDisbanded` → 每份邀请的目标
    （邀请人的成员关系终止，D5）。
- `MemberJoined` → 全体成员（含新成员）；`MemberLeft` + `Reason ∈ {Left, Kicked,
  OfflineExpired}` → 变更后的剩余成员（`Kicked` 时**含被踢者**，由调用方跳过离线者）；
  `LeaderChanged` → 全体；`PartyDisbanded` → 解散时的剩余成员；
  `MemberOffline` / `MemberReconnected` → 其余成员。
- 需要推 `PARTY_ROSTER` 的时机（接入层）：`MemberJoined/MemberLeft/LeaderChanged/
  PartyDisbanded`；邀请类事件推 `PARTY_INVITATION`。

### 3.5 时钟与过期

`Clock interface { Now() time.Time }`，构造时注入（默认真实时钟）。单测注入假时钟
并 `Advance`，**不 sleep**。语义：邀请在 `now >= ExpiresAt`（创建+60s）时过期
（恰好60 秒即过期，59.999 秒仍在）；离线席位在 `now >= OfflineSince+300s` 时按
离队处理（299 秒重连存活、300 秒到期）。

**业务截止时间与清扫解耦**（M6-2C1A A——截止时间不依赖 `Expire` 是否准时）：

- 每条命令在自己持锁期间读取一次 `Clock.Now`，先执行**惰性清扫**再做业务判断：
  过期邀请按创建序**前缀**清扫（O(过期数)，依赖单调时钟）；容量/名册相关命令
  额外清扫**所触碰队伍**的到期席位（O(≤5)）。因此过期邀请不能被接受/拒绝、
  不能阻塞重新邀请、不占未决名额；到期席位不能复活、不占名额、不阻碍继任。
- **清扫事件必须投递**：惰性清扫产生的 `InviteCancelled(Expired)`、
  `MemberLeft(OfflineExpired)`、继任与解散事件全部挂到该命令的 `Result.Events`，
  **即使命令本身被拒绝也照常返回**（`failWith`）——调用方对失败结果同样要投递
  事件，恰好一次（后续 `Expire` 找不到已清对象，不会重复）。
- **幂等窗口同理**：`replay` 在读表时就按 `RequestIDTTL` 判龄，过期即删即失效
  ——未清扫也不重放；窗口内的重放返回原回执、**零新增事件**，绝不复活过期业务。
- **`Snapshot` 是纯读**：不改状态、不产生事件（无可吞之物）；过期邀请从视图
  过滤（与 Respond/Invite 所见一致），**已到期但尚未被清扫的席位仍显示为离线
  成员**，直到下一条命令或 `Expire()` 清扫——名册对客户端是“与下一次清扫最终
  一致”。两条过期路径因此等价：`命令先 vs Expire 先` 终态、计数、事件多重集
  完全一致（有专门的双顺序边界测试）。
- 复杂度记录：每条命令 O(过期邀请前缀 + 所触队伍 ≤5)，不做全表扫描；
  `Expire()` 仍是全量兜底（按队伍 ID 升序，确定性）。

### 3.6 快照只读性

`Snapshot` 返回值类型全部为值类型 + 每次新建的 slice（`[]MemberSnapshot`、
`[]InviteSnapshot`），**不含 map、不含账号 ID、不含内部指针**；调用方修改返回值
后再次快照/内部状态必须不变（有专门测试 `TestSnapshotIsolation`）。

## 4. 并发模型

- **单进程单互斥区**：`Manager.mu` 覆盖每条命令的完整校验+变更，一个短临界区
  跨队伍覆盖所有不变量（`partyByMember` 是“同一角色至多一队”的唯一强制点——
  两个队伍争抢同一人必须在同一个锁下裁决，不能按单队加锁）。
- **临界区内无 IO**：不发网、不读库、不格式化文案、不 sleep。外部事实（阵营、
  在世、屏蔽、邀请者是否存在）由调用者在**进入临界区之前**解析进 `Facts` 传入；
  事件在返回值里带回，由调用者**解锁之后**投递。
- **测试替身**：`Facts` 即替身契约——将来由接入层（Nakama RPC）负责：从社交存储
  （账号屏蔽批量读，复用聊天的 `ReadSocialBatch` 模式）、在场表（`chatPresenceOf`
  模式）与角色存储（存在性/阵营）在**每次调用前即时**取数并填入 `Facts`；
  文档在 §7 标注该职责。核心只消费事实，不判断事实的新鲜度（调用者责任）。
- **零常驻 goroutine**：不为邀请/离线起定时器；全部过期走命令内惰性清扫、
  `Expire()` 兜底扫描与 `ExpireOffline` 回调（调用方持有 ticket，可选）。
- **会话代次与票据绑定**（M6-2C1A C）：代次是**可信会话来源**（Nakama session）
  提供的单调事实，客户端自报数字不作权威。`OnOffline` 记录代次并返回
  `Ticket{CharRef, Gen, PartyID, SeatID, DueAt}`——`SeatID` 是 Manager 内
  **每次离线唯一**的席位标识；`ExpireOffline` 在锁内核对“角色仍在该队、
  仍离线、票据四元组与当前席位完全一致、实际离线起点+300s 等于票据到期”，
  任一不符即 `ErrStaleTicket` **零变更**——代次被复用（踢出再入队、不同队伍
  同代次）也无法提前移除新席位。迟到的旧代次 OnOffline/OnReconnect 返回
  `ErrStaleSession`（零状态/事件/版本/计数变化）；**同代次重复消息幂等**
  （AlreadyOffline/AlreadyOnline 专码、零变更）；**新代次即使成员已 Active
  也推进绑定**（返回 `AlreadyOnline` 但代次前移，之后旧代次的离线通知即失效）。
  新成员入队时代次为 0（未绑定），首次 OnOffline/OnReconnect 完成绑定。
- **不变量检查**：`checkInvariants()`（仅测试用）在每个用例收尾校验：
  队伍 2..5 人、队长在名单内、资历序递增、`partyByMember` 与名单双向一致、
  同一 CharRef 至多一队、未决邀请的 (邀请者,目标) 对唯一、在队者不持有未决邀请、
  计数器与实际一致、Revision 单调。

## 5. 已实现功能（对照任务书20项）

1. ✅ `Manager`（单进程，等价于任务书的 PartyManager）
2. ✅ 成员数据模型（CharRef 键、状态、代次；加入序=切片位置）
3. ✅ 邀请（含限速、上限、隐藏、Ctx）
4. ✅ 接受与拒绝（原子复验：身份/阵营/屏蔽/上下文/容量/在队状态）
5. ✅ 邀请 60 秒超时（恰好 60s 边界语义）
6. ✅ 每邀请人最多 5 份未决（含隐藏）
7. ✅ 每队最多 5 人（邀请时与接受时双重检查）
8. ✅ 同阵营与账号屏蔽规则（统一不可用码 + 隐藏邀请 + 接受时双向复检）
9. ✅ 队长权限（踢人/转让仅队长）
10. ✅ 踢出队员（含踢离线成员）
11. ✅ 转让队长（自转让/非成员/非队长各有明确错误）
12. ✅ 队长退出后自动继任（最早加入的剩余成员）
13. ✅ 成员不足 2 人自动解散（清反向索引、发事件）
14. ✅ 断线后 5 分钟保留（占名额，到期按离队）
15. ✅ 重连恢复与旧回调失效（代次 Ticket + `ErrStaleTicket`）
16. ✅ 跨 Zone 切换保留队伍（`OnZoneSwitch` no-op；核心根本不含 Zone 字段）
17. ✅ 请求幂等与队伍版本号（RequestID 去重重放 + 冲突检测 + Revision）
18. ✅ 业务事件（§3.4，含接收角色/队伍 ID/版本/类型，解锁后投递）
19. ✅ 可注入时钟（单测不等待 60s/300s）
20. ✅ 状态只读快照（深拷贝、无内部别名，有污染测试）

## 6. 未实现与限制（诚实清单）

- **单 Nakama 节点临时队伍**：状态全在进程内存，**进程重启即全部解散**
  （重连的玩家会拿到“不在队伍中”的空快照）。
- **多实例部署不支持**：两个 Nakama runtime 各持一份 Manager 会把同一角色裁决进
  不同队伍；横向扩容前必须把队伍状态外置（数据库/单点会话）。本阶段明确按
  **单节点**交付。
- 不含：Nakama RPC 绑定、WebSocket 推送、`PARTY_ROSTER/INVITATION/STATUS` 线格式、
  名字→CharRef 解析、限速提示文案与洪水 strike、2Hz 状态、队伍聊天频道、
  经验/任务共享、Godot `PartyState/HUD` 接线、持久化。
- 核心不存显示名/账号：接入层必须能在投递时解析（聊天层 `chatRefFacts` 同款缓存）。
- `Expire()` 的调用频率由接入层保证（建议 1s ticker）；本核心不自证调用周期。

## 7. 后续接入步骤（M6-2C.2，待聊天验收合入后）

1. **Nakama RPC**：`party_invite/respond/leave/kick/leader/...` 处理器 →
   会话取 CharRef → **调用前**解析 `Facts`（社交存储批量读屏蔽、在场表判在世、
   角色存储判存在与阵营——全部在临界区外）→ 调 `Manager` → 把 `Result.Events`
   在解锁后编码成 `0x4D/0x4E` 推送、按错误码渲染系统行文案。
   **注意**：调用方对**失败结果同样要投递 `Result.Events`**（惰性清扫事件），
   不能只在 `Code==OK` 时投递（M6-2C1A A）。
   **invite_id 端到端传递**（M6-2C1A B）：
   - 服务端 → 客户端：`EventInviteCreated` 与 `InviteSnapshot.ID` 携带
     `invite_id`；`PARTY_INVITATION` 线格式必须含该字段（大整数走 JSON
     字符串或整型字段，避免浮点精度丢失）。
   - 客户端 → 服务端：`party_respond` 请求体必带 `invite_id`（接受与拒绝都带）
     ——UI 的“接受/拒绝”按钮关闭的是**它弹出的那张邀请卡**，卡片上保存
     `invite_id`，提交时原样回传；服务端按 ID 定位，旧卡片（过期/已撤销/
     被新邀请替代）一律 `ErrNoInvitation`。
   - 队伍操作同理：`party_leave/kick/leader` 建议携带客户端当前显示的
     `party_id`（服务端 `expectParty` 绑定），旧窗口的迟到按钮返回
     `ErrPartyMismatch`；`PartyID`+`Revision` 用于推送判旧，单靠显示名或
     发送者无法识别一次邀请/一次成员关系。
2. **过期驱动**：runtime 挂一个 1s ticker 调 `Expire()`，事件批量投递；
   `OnOffline/OnReconnect` 由会话断开/重连钩子调用（区分聊天断线与真实离线：
   聊天 socket 断 → `OnChatDisconnect`；Zone 会话消失 → `OnOffline`）。
3. **重连恢复**：重连成功后客户端拉 `Snapshot` → 解析名字 → 重建
   `PartyState`（名册 + 未决邀请 + Revision，旧 Revision 的迟到推送丢弃）。
4. **Go Zone**：后续经验/任务共享读取队伍时，同样经 Facts/快照边界，不在 Tick 内。
5. **Godot**：`PartyState` 已按名册/邀请/状态分好工，接线只差消息源；
   `/invitar` `/salir` `/expulsar` `/lider` → 对应 RPC。
6. 聊天验收恢复后：按任务书完成其余回归与发布，将最新 main 合入本分支复跑，
   再开始 M6-2C.2 实际接入。

## 8. 测试与证据

全部为纯 Go 单测（假时钟、无 sleep、无 PostgreSQL/Nakama/图形客户端），
2026-12-19 在 `nakama-server/` 执行：

```bash
gofmt -l internal/party                      # 输出为空 = 格式干净
go vet ./internal/party                      # 通过
go test -count=1 ./internal/party            # ok ...0.4s，49 个顶层用例全过
go test -count=1 -run '^TestReview' -v ./internal/party   #14 个时序用例全过
go test -count=50 -run '^TestReview' ./internal/party     # 关键时序 ×50 重跑 ok
go test -count=1 ./...                       # api 无测试；主包 ok ~3s；internal/party ok
go test -race -count=1 ./internal/party      # 本机 CGO_ENABLED=0、无 gcc → 用既有
                                             # golang:1.23 镜像的一次性 docker run
                                             # --rm（未启动/重启任何服务）
                                             # → ok ...1.040s，0 DATA RACE
```

**49 = 原35（29 功能 +6 并发）+ M6-2C.1a 新增14（`timing_regression_test.go`）**：

**M6-2C.1a 时序套件（`TestReview*`）**——附录5个反例先在 dac759c 基线上
复现失败（证据 `test-results/m6-2c-night/run01/timing-repro-before.txt`），
修复后转绿并扩展：
1. `AcceptAtDeadline`：60 秒整拒绝建队 + 过期事件随失败结果投递 + 再扫不重复
   （`Expired=1`）；
2. `ReconnectAtDeadline`：300 秒整不复活、按离队处理；
3. `LateDisconnect`：旧代次迟到离线零副作用，重连者不被移除；
4. `OldResponse`：旧 invite_id 的迟到点击拒绝且不碰新邀请，新 ID 正常接受，
   不存在的 ID 也拒绝；
5. `ReusedGenerationAfterRejoin`：旧队伍票据不提前移除新席位（原反例提前
   202 秒）；
6. `InviteDeadlineSweepOrders`：邀请截止 −1ns/到点/+1ns ×（命令先/Expire 先）
   双顺序，终态、计数、事件完全等价且恰好投递一次；
7. `SeatDeadlineSweepOrders`：席位截止同样双顺序矩阵（299.999s 存活、
   恰好300s 移除+解散各一次）；
8. `DedupTTLWithoutSweep`：窗口内重放零事件、恰好 TTL 仍重放、过期未清扫
   也失效（与清扫后等价——都重执行得 `ErrNoInvitation`）；
9. `DueSeatFreesCapacity`：到期席位不占名额——满队里到期者被清、邀请成功、
   事件随邀请返回；
10. `DueCaptainSuccessionOnRosterCommand`：到期队长不阻碍继任——下一条名册
    命令清扫并继任、恰好一次事件；
11. `BoundRosterCommands`：expectParty 绑定——错绑三次零副作用、正绑可用、
    解散重建后旧绑定 `ErrPartyMismatch` 不碰新队；
12. `SessionGenerationRules`：旧代次离线/重连零副作用、同代次重复幂等、
    新代次在 Active 时推进绑定（可观测：旧代次随后即 StaleSession）；
13. `ConcurrentAcceptAtDeadline`：到点双接受50 轮——双双拒绝、过期事件
    恰好1、名额恰好释放1；
14. `ConcurrentReconnectAtDeadline`：重连 vs Expire 到点竞争50 轮——两种
    串行化都恰好1 次移除+1 次解散、绝不复活。

**原35 个用例保持全部断言**（覆盖清单不变）：

- **生命周期与边界**：正常邀请/接受/拒绝、恰好60 秒过期（59.999s 未过期、
  60.000s 过期）、隐藏邀请（到期只通知邀请者）、限速（突发3、第4次拒、
  2 秒后恢复；被拒尝试也耗令牌——与原版一致）、未决上限5（含隐藏槽）、
  统一不可用码（不存在/离线/敌对/自屏蔽同码）、自邀/在你的队/在别的队/
  重复邀请/满队各有专码。
- **接受时复验**：邀请与接受之间发生屏蔽（双向：静默+消费）、已在队
  （公共 API 下由不变量保证不可达——测试直接构造状态钉住该分支与专码）、
  满员（消费）、邀请者角色消失=Stale、邀请者离线=**不消费**（重连后原
  邀请仍可用）、幂等（同 ID 静默重放零事件、新 ID=邀请已消费、同 ID 异
  载荷=Conflict）。
- **队长与解散**：继任顺序（最早加入的剩余成员）、踢人权限链
  （非队长/踢自己/非成员/不在队各有专码）、只剩一人解散并清反向索引、
  转让规则（自转让/非成员/非队长/老队长失效）、解散重建后旧邀请零污染、
  邀请人退队与入队都会撤销其发出的邀请（Reason 对齐 D5）、无关邀请
  不受影响（只清该清的）。
- **会话模型**：切区与仅聊天断线=显式 no-op、断线299 秒重连存活 / 恰好
  300 秒到期、队长离线宽限期内保留队长、宽限到期才继任、迟到回调
  （旧代次 Ticket=StaleTicket、未到期=NotDue、过期后重连=NotInParty）、
  重复 Offline/Reconnect 各有专码。
- **快照与计数**：调用方恶意改写快照后内部状态不变（名册与邀请两视图、
  切片互不别名）、Stats 计数与实时仪表核对。
- **并发（`concurrent_test.go`：每场景50 轮、通道同步启动、逐轮检查
  双方返回值 + 事件 + 全量成员 + 反向索引不变量）**：
  1. 四人队最后一个名额双人抢——恰一人 OK、一人 `ErrPartyFull`、恰一个
     `MemberJoined`、终态5 人；
  2. 两队**同时邀请**同一角色（两份邀请都成立）再**同时接受**——恰一人
     OK、败者 `ErrNoInvitation`（其邀请随胜者入队被清）、胜者队伍3 人、
     败者队伍原样；
  3. 同一邀请重复接受——同 ID=一次真实 + 一次静默重放（零事件）；
     新 ID=一次真实 + 一次 `ErrNoInvitation`；两种到达顺序都覆盖；
  4. 邀请人退出 vs 接受——两种串行化分别断言终态（先接受：入队后
     退出、继任正确；先退出：邀请已撤、`ErrNoInvitation`）；
  5. 解散 vs 接受——先接受则终态 {A,X}，先解散则零残留零邀请；
  6. 转让 vs 退出——两种串行化的 leader（C 或 B）与事件、快照一致，
     终态恒为 {B,C}。

## 9. NPC 贡献度与组队奖励资格（M6-2C.1b，go-zone-server/internal/game/contribution.go）

### 9.1 规则来源与选择

原版**只有文档没有实现**：`NpcContribution` 仅出现在 `docs/npcs.md §4.4`、
`docs/social.md §3.1`（SOC-23）与 `docs/progression.md §6.2`，仓库里搜不到
任何 GDScript 实现与用例。因此按任务书**采用 npcs.md §4.4 公式**，并记录与
progression.md §6.2 旧表述（"900 tick 内 ≥10% 伤害即得全额"）的差异：

- §6.2 是 phase5 的**仅伤害、固定10%** 旧口径；§4.4 是现行文档的
  **伤害+治疗+格挡、按品阶阈值、队伍扩展** 口径。本实现取 §4.4。
- 公式（原样实现）：
  `points(p) = damage(p→NPC) + blocked(p) + Σ healing(p→q)（仅当 q 自身已达阈值）`；
  `direct = { p : points(p) ≥ rank阈值% × max_health }`；
  `credit = direct ∪ (任一直接贡献者的队伍成员，逐人校验)`。

### 9.2 文档含糊处的解释（均写入代码注释与测试）

| 含糊点 | 本实现的选择 |
| --- | --- |
| 直接贡献者是否也要过100m/存活/60s校验 | **统一校验**（social.md §3.1 "who is eligible" 表对所有成员生效，"far or idle gets nothing" 无豁免）——比 §4.4 字面更严，已测 |
| 治疗资格的循环引用（"q 自身的 points"是否含本治疗） | **两阶段**：先算 base(damage+blocked)，治疗只对 base 已达阈值的目标计入——治疗者互刷永远造不出资格 |
| 窗口端点 | 照抄 damage_ledger.gd `_first_valid`：`killTick-e.tick <900` 计入（**恰好900 tick 旧 = 出局，899 = 入选**）；60s 动作窗同约定（恰好3600 = 过期） |
| 等级差经验 | advancement.md §2.3 表（≤-8 灰 ×0、-7..-5 ×0.40、-4..-3 ×0.70、-2..-1 ×0.90、0 ×1、+1..+2 ×1.08、+3..+4 ×1.15、≥+5 ×1.20），乘积 `math.Round` 取整（原版无可抄实现，取整方式为本实现选择） |
| 未知等级 | 任一侧等级未知（0）→ 等级差中性化（×1.00）——切片尚无玩家等级，M6-2C.2 从 Nakama 接真值；不虚构 |
| 金币/掉落 | npcs.md §4.4："每个得 credit 的人拿**全额** XP 和金币、各掷个人掉落"——XP/金币**不除**；个人掉落属物品域，切片无掉落系统，**未实现且不虚构**（现有单人结算路径原样保留，未改 main.go） |
| 灰怪 | 等级差 ≤-8：XP=0、无专精，**仍在 Eligible 里 = 任务击杀进度照给** |
| 回桩/重生 | `beginReturn`（拴绳或脱战回家）→ `Reset()` 清空本生活贡献；重生 → `Generation+1` 新生活、新账本（同一 net_id 不串）；`RemoveEntity` 同步删除 |
| 测试身份 | `ParticipantState.Excluded`（隐形 GM/gm_forced/--fake-players/测试身份，progression.md §6.2）——满贡献也过滤，且其队伍不扩展 |
| 移动/空挥/LastRealInputTick | **不计参战**：动作只来自本 NPC 账本记录（有专门测试钉住） |

### 9.3 数据与接线（本阶段 = 纯计算，未接发奖）

- **账本** `ContributionLedger`：按 `NpcLifeID{Zone, NetID, Generation}`
  一条生活一本；`RecordDamage/RecordHeal/RecordBlock`（治疗/格挡切片尚无机制，
  仅测试**明确标注 SIMULATED** 输入）、`Reset()`（回桩）、900 tick 窗口压缩
  （乱序记录安全，uint64 下溢已防护）；`lastAct` 单独保存每人最近动作
  （支撑60s 检查，不随15s 窗口剪掉）。
- **输入**：`KillFacts`（服务端生成：生活 ID/位置/等级/品阶/最大生命/击杀 tick/
  由调用方查 `reward.ForVictim` 得到的 BaseXP/BaseGold——game 包不 import 奖励表）、
  `[]ParticipantState`（CharRef/实例/存活/在场/位置/等级/排除标记）、
  `[][]string` 只读队伍快照（击杀时刻）。
- **输出** `CreditResult`：冻结值——`Eligible`（排序去重的全额 XP/金币/击杀
  credit 名单，含灰怪）、`Direct`（达阈值子集）、`XP/Gold` 每人全额、
  `Gray` 子集、`ThresholdPercent`。**击杀时算一次**：后续入队/退队/断线/发奖
  重试一律复用，不重算（发奖幂等键按击杀，阶段 C）。
- **World 接线**：`World.InstanceID`（实例身份）、`applyHit` 记伤害、
  `beginReturn` 清空、重生升代、`RemoveEntity` 清理；查询入口
  `World.NPCKillCredit(victim, tick, CreditRequest)` —— 纯读，**不发奖**；
  现有 `onNPCKill` 单人结算路径**未改动**（回放测试断言 sink 恰好1次，无重复发钱）。
- `NpcDefinition` 新增 `Level`（bandit 取 .tres 的 level_min=4，切片无营地缩放）与
  `Rank`（bandit=Normal=10% 阈值；零值 Minion 也是10%，对未设置的定义安全）。

### 9.4 测试（19 个顶层用例，contribution_test.go）

阈值边界（99/100）、窗口端点（900/899 与3600/3599）、99.9/100/100.1m 与垂直
距离、跨实例同坐标、死亡直接贡献者连坐全队、离线占位、排除身份、灰怪保任务
进度、§2.3 全档位等级差、治疗三态（有效/打水漂/互刷归零）、格挡（SIMULATED）、
多路径求和只出现一次、队伍扩展全规则（半径/实例/动作/无直接贡献者的名册不扩展/
去重/排序）、乱序输入同结果、回桩清空、`ForVictim` 兼容（Hollow Guard 40/2，
每人全额不除）、**最小世界真实伤害链回放**（applyHit 打死 bandit → sink 恰
1 次 → 队伍快照扩展出第二人、无快照只结算者、结果值独立）、输入≠参战、
生活周期（回桩清空/重生升代/无 CharRef 不入账）。

命令：`go test -count=1 ./internal/game/ ./internal/reward/`（ok）、
`go vet ./...`、`go build ./...` 均绿；e2e 回归见
`test-results/m6-2c-night/run01/zone-e2e.txt`。

## 10. 击杀奖励意图与主动分享任务（M6-2C.1c）

### 10.1 从冻结名单到奖励意图（go-zone-server/internal/reward/kill_intents.go）

- `World.KillMembers(CreditResult)`：把 §9 的冻结名单映射成
  `reward.KillMember[]`——每个合格 CharRef 必须在**本 Zone 实体**上找到
  且带旧存档键 `(UserID, CharacterID)`（join ticket 写入）；**找不到实体或
  旧键为空 = 显式 error**，绝不静默跳过或错发（未知映射整单中止）。
- `BuildKillIntents(npcLife, npcName, tick, members, key)`：
  - **事件键** `kill:<npc_life>:<tick>`（npc_life=`zone#net#gen`）——重生换
    代次、跨实例、**进程重启（要求 InstanceID 每次启动唯一，M6-2C.2 接线
    负责注入 boot id）** 都不会撞键；
  - **单人发奖键** `<event_id>:<character_id>`——同一击杀的重试必须复用
    同一批键与同一份冻结名单；
  - 每人一份已签名 `Grant`（复用 zone `Sign` ↔ nakama `VerifySettle`，
    既有跨仓金向量已钉住编码）+ 一份签名 `kill_npc` `GameplayEvent`
    （参与者=冻结名单顺序）——**不发明新发奖器、不改现有单人结算**。
- **共享金向量** `testdata/kill_rewards_v1.json`（与 chat_sanitize.json
  同目录模式）：游戏侧 `TestGoldenKillRewardVector` 用真实贡献计算+真实
  身份映射**生成/校验**（`-update-kill-vector` 重建）；nakama 侧
  `kill_vector_test.go` 读同一文件，用**现有** `VerifySettle/
  VerifyGameplay/mutateCharacter/appendSettled/AddXP/AddGold/ApplyEvent`
  与 fakeStore 消费：验签 → 首次发放 → 整单重放（全 duplicate 零写入）→
  乱序发放同终态 →8 并发同键恰1次生效 → **第一步成功第二步失败后整单重
  试收敛**（已发者 duplicate、漏发者补齐、无人双倍）→ 任务事件双方各推进
  一次、重放零推进。
- **幂等窗口（诚实边界）**：`settledCap=128`、`appliedEventsCap=128`——
  超过128条更新的旧键可能被挤出而重新生效；两次发放之间进程崩溃由 zone
  侧重试+同键收敛（测试是其软件级模型，非杀进程实验）；存储级原子性由
  Nakama OCC 单对象变更承担。

### 10.2 主动分享任务（nakama-server/quest_share.go）

对照 social.md §3.3 / quests.md §2.5 的纯规则（无 IO、now 全部入参）：

- `QuestShareBoard.Offer(from, questID, zone, party, now)`：发送者必须
  **在队伍里且持有该任务为 active**（未完成）；`party` 为发起时刻名册、
  `zone` 为发起者实例。返回 offer + **应推送的接收者**：同实例、
  `CanAccept` 通过（未接/未完成/前置齐）——"reaches whoever meets the
  requirements and has not done it"。**每发起人每3秒一次**（恰好3.0s 放行），
  被拒尝试不消耗冷却；新 offer **顶替**同发起人的旧 offer（旧 id 立即死亡，
  名册有界）。`offer_id = share:<from>:<seq>`，有效期60s（原版未规定
  offer 生命周期——本切片取值，同邀请 TTL，已记录为选择）。
- `QuestShareBoard.Respond(offerID, responder, party, now)`：目标**主动
  同意**才开始。响应时**四项复核**：offer 仍有效（过期→懒删除 +
  `ErrShareOfferExpired`，到期判定为严格 `now > ExpiresAt`）、响应者仍在
  传入名册（离队→`ErrShareNotInParty`）、仍在 offer 的实例（切区→
  `ErrShareWrongZone`）、任务对其仍可接（已完成→`ErrQuestCompleted`、
  已接→`ErrQuestActive`、前置不满足→`ErrQuestPrereq`）；重复响应→
  `ErrShareAlreadyResponded`（零副作用）。**接受即在其自己的进度上从
  stage0 开始**（`Accept` 建空 Progress——发送者的计数与奖励永不复制），
  完成与领取走既有 `ApplyEvent/Claim`（本人交任务、拿 def 自己的奖励）。
- 日界：响应前做与 accept RPC 相同的 `resetExpiredDaily`——昨天的 daily
  被清掉后按今天 period 重新接（跨日测试钉住 period 与空进度）。
- 有界无 goroutine：`Expire(now)` 周期清扫 + 响应时懒删（与组队核心同
  一纪律）。

### 10.3 测试

- zone：`kill_intents_test`（键的代次/实例/时间区分、空名单/未知映射/
  重复接收者报错、签名与顺序）、`kill_members_test`（映射成功+灰标、
  实体缺失/旧键缺失显式报错）、`kill_vector_test`（金向量生成与漂移检测）。
- nakama：`kill_vector_test`（验签、发放/重放/乱序/并发/部分失败收敛/
  任务计数——上文10.1）、`quest_share_test`（接收者筛选与3秒冷却边界、
  stage0 不复制、四项复核各零副作用、重复响应、过期双路径与清扫、
  跨日重接）。
- 命令：两模块 `go vet ./...`、`go build ./...`、`go test -count=1 ./...`
  全绿（zone e2e 回归见 `test-results/m6-2c-night/run01/zone-e2e.txt`）。

## 11. 队伍同步协议与2 Hz状态（M6-2C.1d，nakama-server/internal/partywire）

### 11.1 设计选择

- **应用层 JSON**（Nakama realtime 流承载，M6-2C.2 接线）：放弃原版
  net_messages.gd 的二进制 PARTY_ROSTER/PARTY_STATUS。原版按**本区
  net_id** 键控成员——跨区队伍根本无法表达，且"另一区的相同 net_id"
  会误认队员；本协议**全线只用 CharRef/PartyID/InviteID**（金向量断言
  wire 中不存在 net_id 字段），该错误类别被结构性消除。
- **大整数走字符串**：`party_id`/`invite_id`/`revision`/`seq` 均为
  uint64 的 JSON 字符串（`U64/ParseID`），不经 JSON 浮点（>2^53 丢
  精度）；坐标/血量等数值字段无精度要求，保持数值类型。
- **前向兼容**：未知字段被 encoding/json 忽略、未知 `type` 被跳过
  （均有测试）——新服务端加字段不破坏旧接收端。
- **未实现属性显式为未知**：`stamina: null`（服务端尚无权威体力源）
  而非伪造0；`online`（会话态）与 `stale`（数据未刷新：离线/切区中）
  分开，客户端不得把 `stale` 位置当实时显示。
- **隐藏邀请不上线**：核心只对可见邀请发 InviteCreated，wire 层无
  隐藏概念；消息只含接收者可见字段（无账号 ID、无票据、无内部指针）。

### 11.2 消息一览（9 种，`type` 字段区分）

| 消息 | 关键字段 | 语义 |
| --- | --- | --- |
| `party_invitation` | invite_id, from, from_name, ttl_seconds | 一张可见邀请卡；**invite_id 必须原样回传**（M6-2C1A B） |
| `party_invitation_cancelled` | invite_id, reason | 撤销/过期/拒绝……；未知 id=幂等 no-op |
| `party_roster` | party_id, revision, leader, members[] | 变更后的全量名册（成员=ref/name/online）；空列表=已离队 |
| `party_member_joined` | party_id, revision, subject(+name) | 增量通知（名册随后，同 revision） |
| `party_member_left` | party_id, revision, subject, reason | 同上 |
| `party_leader_changed` | party_id, revision, leader | 队长变更 |
| `party_disbanded` | party_id, revision | 解散（接收端转 tombstone） |
| `party_status` | party_id, seq, members[] | 2 Hz 状态帧：health_q0..255、stamina(可null)、status位、x/y/z、zone、online、stale |
| `party_snapshot` | 全量 + invites[] + status_seq/status | 重连恢复的完整快照（权威） |

### 11.3 接收端规则（`partywire.Receiver`，参考实现 = Godot 移植蓝本）

- **名册版本**：首帧任意 revision 打底；此后仅接受 `当前+1`（推进）或
  `==当前`（同变更的幂等回声——顺序为事件先、名册后、同 revision）；
  更旧→丢弃；**跳跃→不应用、置 pendingResync**，由 `party_snapshot`
  恢复并清除（旧快照 rev<当前→丢弃）。
- **事件去重键 = (party, revision, kind, subject, invite, reason)**：
  **同一 revision 可携带多个不同事件**（入队一次产生撤销×n+joined），
  仅靠 revision 去重会吞事件；重复投递同键→丢弃（不双通知）。事件
  可先于名册到达（缺名册→resync）、可与名册同 revision 乱序。
- **状态帧**：按 party 的 seq **最新胜出**（旧帧/重复帧丢弃、跳号接受
  ——状态自含）；**无名册的帧不盲应用→请求快照**（先状态后名册场景）。
- **tombstone**：解散/离队的队伍保留有限墓碑（cap128 最先淘汰）——迟到
  事件按版本丢弃、迟到状态直接丢弃（**绝不产生 resync 死循环**），
  只有快照能复活；接收者同时只有一支活队伍（核心不变量）。
- 事件键集有界（256 FIFO），无 goroutine、无泄漏。

### 11.42 Hz调度与带宽（实测金向量字节）

- `StatusScheduler`（注入时钟、无 ticker）：N 支队伍均分500ms 窗口
  （第 i 支首帧 `start+i*500ms/N`），`Due(now)` 返回到期者（排序确定）；
  迟到调用**不补发突发**（推进到 now 之后，相位保持）；每队每 interval
  恰一次（2s×4断言）、错峰无同刻（断言）。Add/Remove 支持。
- **金向量实测**（compact JSON，`testdata/party_wire_v1.json`）：
  invitation98B、cancelled72B、roster2人179B/5人315B、joined101B、
  left105B、leader80B、disbanded57B、**status2人313B /5人687B**、
  snapshot2人574B；状态帧线性（每成员+114B，断言 size(5)-size(2)=3×步长）。
- **每队每秒**：`status(N)×2Hz` →2人626B/s、5人1374B/s（≈1.34KiB/s）；
  名册/事件按变更摊销（假设1次/10s：≈(179+101)/10≈28B/s）；邀请按需
  98B/张；重连快照一次性574B。**64 队全量状态扇出 ≈86KiB/s**（服务端
  状态出口，不含 AOI 实体流）——公式与常数均有测试钉住。
- 未做（M6-2C.2）：真实 realtime 发送、按接收者扇出、与 Godot
  PartyState/PartyHUD 的对接（客户端仍是二进制协议，移植=按本包改写
  encode/decode + 用 Receiver 规则）。

## 12. 服务端命令适配与离线联调（M6-2C.1e）

### 12.1 partyapp 适配层（nakama-server/internal/partyapp）

未来 Nakama RPC 的直接调用对象（**本阶段未注册进 main.go**，接线属
M6-2C.2；未引用未验收聊天分支的任何代码）。业务路径固定为：

```
会话身份(User, CharRef, Gen) → 所属账号校验(ErrNotOwned)
→ 在场/代次校验(ErrNotInWorld / ErrWrongSession，代次以目录"最后见到的
  代次"为准，迟到的旧代次离线/重连在进核心前即被拒)
→ 临界区外解析 Facts（存在/在场/阵营/双向账号屏蔽）
→ party.Manager 原子命令 → 解锁后按接收者构造 partywire 消息并推送
```

- **依赖最小化**：两个接口——`Directory`（Owned/InWorld/SessionGen/
  Zone/Realm/Blocks/Name，屏蔽为**账号级**，换角色仍生效）与
  `PushSink`（内存接收器，记录 (接收者, 载荷)，不发真网）。
- **失败也投递**：`Result.Events` 无论成败都推送（阶段 A 的惰性清扫
  合同过适配层依然成立，有测试）；纯拒绝零收件人（有测试）。
- **名册跟随变更事件**：member_joined/left、leader_changed、disbanded
  之后按**每个接收者自己的视图**再推一条 `party_roster`（离队/被踢者
  收到空名册——原版"已不在队伍"语义）。
- **队伍聊天契约**：`PartyChat` 只做成员路由（核心快照）+ 双向账号
  屏蔽过滤（**好友与队友是独立关系**：屏蔽压过组队关系），WebSocket
  属 M6-2C.2；非成员 `ErrNotInParty`。
- 测试7项：所有权/在场/旧代次拒收、重复请求只推一次、同名不同
  CharRef、账号屏蔽跨角色与双向、纯拒绝零收件人+过期清理事件双投递、
  聊天路由与屏蔽。

### 12.2 离线端到端模拟（party_offline_e2e_test.go，package main）

**固定时钟、零 socket 的整链模拟**（明确标注离线模拟，非真实联机）：
A 邀请 B → B 接受 → A 邀请 C（C 只持邀请无成员资格，聊天被拒）→
转让队长 → B 切区（成员保留、其状态帧标 stale）→ 状态帧乱序
（seq7 应用/seq5 丢弃，接收端先收名册）→ B 真实离线299 秒重连成功
→ **共同击杀 NPC**（消费共享金向量 `testdata/kill_rewards_v1.json`：
两人各 XP40/Gold2、任务各推进1、重放零推进、奖励重放全 duplicate、
Carol 零奖励）→ A 退队 → 解散（B 收名册+解散、C 收邀请撤销）。
另跑300 秒分支：席位到期清扫恰1 移除+1 解散、双方最终无队。
按时间排列的完整日志（名册/推送/奖励状态）存
`test-results/m6-2c-night/run01/stage-e-offline-journey.txt`。

### 12.3 单节点边界（写给接线阶段）

- 队伍状态只在本进程内存：**进程重启=全部解散**（重连者拉到空快照）；
  多实例部署不支持（同一角色会被两份 Manager 裁决进不同队伍）——
  扩容前必须外置状态（PARTY_MIGRATION §6 不变）。
- 适配层不持久化任何东西；`Expire()` ticker、RPC 注册、realtime 扇出、
  真实 Directory（Nakama presence/storage）全部留待 M6-2C.2。

## 13. 可靠性与性能审计（M6-2C.1f）

### 13.1 随机状态机（internal/party/randomized_test.go）

**20 个固定种子 ×500 步 =10000 次操作**，14 类操作混合：邀请、
响应（含陈旧 invite_id、重复 requestID）、退队/踢人/转让（绑定与
不绑定 expectParty、含错绑）、离线/重连（随机代次，常为旧代次）、
时钟跳变（跨60s/300s 边界）、Expire、迟到票据（40% 故意篡改代次）、
切区/聊天断线 no-op、快照恶意改写后复读（隔离）、Stats、按真实
party_id 绑定的名册命令、到点接受（先推进时钟再接受）。

**每步之后**运行全量 `checkInvariants`（人数界、队长在册、反向索引
双向、同角色至多一队、邀请对唯一、Ctx 匹配、计数器一致）+ 事件接收
范围校验（joined 的接收者==全队员、invited 类只达邀请者/目标、
leader_changed 指向现队长等）。失败输出 **seed + 步骤 + 完整操作前
缀**（PRNG 定种，前缀即复现脚本）。**本阶段20 个种子首跑全绿，无可
转回归的失败**；语义级边界仍由 TestReview* 专项钉住。

### 13.2 Benchmark（-benchtime=200ms，i7-13650HX，证据 stage-f-bench.txt）

| 基准 | 结果 |
| --- | --- |
| `party.Invite`（全新 Manager） | **1373 ns/op** |
| `party.Accept`（邀请+原子入队） | **2363 ns/op** |
| `party.ExpireSweep1k`（1000 份过期邀请一次清扫） | **297933 ns/op**（≈298 ns/份，含事件构造；建批在 StopTimer 外） |
| `party.Snapshot5`（五人名册深拷贝） | **150.9 ns/op** |
| `partywire.StatusEncode2` | **1026 ns/op，400 B，2 allocs** |
| `partywire.StatusEncode5` | **2377 ns/op，784 B，2 allocs**（2Hz 下5人队≈4.8µs/s，可忽略） |

### 13.3 内存/锁/扫描审计

- **有界数据**：去重表（4096/TTL120s，Expire+读时双保险）、限速桶
  （5min TTL）、未决邀请（每邀请人≤5）、接收端墓碑128/事件键256、
  nakama settled/applied各128、贡献账本按生活建档并在重生/移除时删除、
  窗口条目剪到900 tick。**无无界 map 增长路径**。
- **锁内零 IO**：Facts 临界区外解析、推送在解锁后（partyapp 逐条
  测试）、无 sleep/无 goroutine；单互斥区为文档化的单节点取舍。
- **扫描成本**：过期邀请=创建序前缀（单调时钟，O(过期数)）、席位
  清扫=所触队伍 ≤5、`Expire`=全量兜底（周期性、按 ID 升序）、
  `entityByCharRef`=名册线性（非热路径，已注释）——**阶段 A 的时序
  修复没有引入逐命令全表扫描**（sweep1k 基准即证据）。
- **重复事件**：惰性清扫只发生一次（TestReviewAcceptAtDeadline 断言
  Expire 后零事件、Expired==1）+ 随机套件逐步校验事件范围。
- **静态检查**：`gofmt -l`（改动文件）空、两模块 `go vet ./...` 通过。
  **`-race` 本机不可用**（CGO_ENABLED=0、无 gcc），任务边界禁止今晚
  启动 Docker → **标注待跑**（聊天验收恢复后可用既有 golang:1.23
  镜像一次性补跑，同阶段 A 的做法）。

## 14. 源码坐标、整合预检与 M6-2C.2 接入清单（M6-2C.1g）

### 14.1 关键源码坐标

| 主题 | 位置 |
| --- | --- |
| 组队核心（命令/不变量/清扫） | `nakama-server/internal/party/{types,manager,clock}.go` |
| 时序合同（60s/300s/幂等/绑定/代次） | `party/manager.go` 的 sweepInvitesLocked/sweepSeatsLocked、Respond(inviteID)、Leave/Kick/Transfer(expectParty)、ExpireOffline 四元组校验；`timing_regression_test.go` |
| 贡献与资格 | `go-zone-server/internal/game/contribution.go`（窗口/阈值/两阶段治疗/扩展校验/§2.3 等级差） |
| 奖励意图与身份映射 | `go-zone-server/internal/reward/kill_intents.go`、`game/kill_members.go`；共享向量 `testdata/kill_rewards_v1.json` |
| 任务分享 | `nakama-server/quest_share.go`（Offer/Respond/Expire + 四项复核） |
| 同步协议/接收端/2Hz | `nakama-server/internal/partywire/{wire,receiver,scheduler,convert}.go`；金向量 `partywire/testdata/party_wire_v1.json` |
| 命令适配层 | `nakama-server/internal/partyapp/service.go`（Directory/PushSink 两接口） |
| 离线联调 | `nakama-server/party_offline_e2e_test.go`（证据 stage-e-offline-journey.txt） |
| 随机/性能 | `party/randomized_test.go`、`party/benchmark_test.go`、`partywire/benchmark_test.go`（§13） |

### 14.2 整合预检（只读，m6/party-core × fix/chat-delivery-consistency）

- 相对共同祖先：party 侧改动 **35 个文件**、聊天侧 **25 个文件**，
  **文件交集 = 0**（party 动 internal/{party,partyapp,partywire}、
  game/world、game/npc、reward 新文件；聊天动 chat*/session_events/
  social_store/main/zone_rpc/net_messages.gd）→ **合并无文件级冲突**。
- 接口级对接点（非冲突，属接线设计）：
  1. **真实在线目录**：`partyapp.Directory` 需由 Nakama presence
     （聊天分支 `session_events.go`/`chat.go` 的会话生命周期）+ 角色存储
     实现；`SessionGen` 必须与聊天使用**同一可信会话代次源**（两边不得
     各自从客户端数字推导）。
  2. **屏蔽批量读**：`Directory.Blocks` 走聊天已有的账号屏蔽存储
     （`social_store.go` 的读取模式），保持账号级语义。
  3. **CharRef ↔ 旧存档键**：正向（发奖）已由 `game.KillMembers` 经
     zone 实体完成；反向（Nakama 侧按 CharRef 查记录）已有
     `progression_store.ResolveCharRef` —— 接线时两方向都走既有索引，
     未知映射显式报错（与 kill_intents 同一合同）。
  4. **Godot net_id 兼容**：客户端 `net_messages.gd` 的二进制
     PARTY_ROSTER/PARTY_STATUS 按本区 net_id 键控；移植 = 按
     `partywire` 的 JSON 字段重写 encode/decode 并采用 Receiver 的
     版本规则（D 包即蓝本）；旧协议在 M6-2C.2 停发。
  5. **main.go 注册**：partyapp RPC、Expire ticker、realtime 扇出、
     金向量的生产签名（ZONE_TICKET_KEY）——全部只在合并后的分支做，
     本轮未动 main.go（聊天分支改过 main.go，合并时以其为基底）。

### 14.3 M6-2C.2 正式接入顺序（建议）

1. 合并 `fix/chat-delivery-consistency`（发布验收后）与本分支 → 复跑
   两模块全量测试（文件零交集，预期干净）。
2. `Directory` 生产实现（presence + 角色存储 + 屏蔽批量读）+ 会话
   代次单一来源。
3. RPC 注册 `party_invite/respond/leave/kick/leader/offline/reconnect/
   snapshot/chat` + `Expire()` ticker（1s）+ 解锁后 partywire 扇出。
4. Zone 侧：`NPCKillCredit` → `KillMembers` → `BuildKillIntents` 接进
   现有 onNPCKill 旁路（**替换**单人结算为逐人 Grant，事件键不变）；
   贡献记账已挂 applyHit，补治疗/格挡的真实机制来源。
5. Godot：PartyState/HUD 换 partywire JSON + invite_id 回传 +2Hz
   Receiver 规则；`/invitar` 等命令 → RPC。
6. 复跑：两模块全量 + 聊天 E2E（attempt10 恢复后）+ 本分支新增的
   时序/随机/金向量套件。

### 14.4 本轮（A–G）验证范围与未覆盖（诚实清单）

- 已验证：§8/§9.4/§10.3/§11.4/§12/§13 记录的全部命令——纯 Go 单测
  （party49+random20seed、partyapp7、partywire19、quest_share8、
  kill_vector/ints/members6、offline journey2）、两模块 vet/build、
  nakama 全包、zone game/reward+e2e（C 后111.3s）、金向量双端、
  benchmark6 项。
- **未覆盖/待办**：`-race`（本机无 cgo、今晚禁 Docker——恢复后用
  golang:1.23 一次性容器补跑，同阶段 A 做法）；聊天 attempt10 与
  图形回归（按任务书暂停）；真实网络/多进程/持久化（单节点边界 §12.3）；
  治疗与格挡的真实机制来源（现为标注 SIMULATED 的测试输入）；
  个人掉落（物品域未建）。

## 15. 集成分支整合与代次语义盘点（M6-2C-NIGHT-02 I）

- **整合**：`m6/party-integration-night` = m6/party-core(3f646e5) + H 修复
  (f7810db→f544601) + **正常合并** `fix/chat-delivery-consistency`(ae5aab0)
  （merge-base=main ccf08f4，25 文件零冲突，merge c91f99e）。合并后双来源
  ancestor 核验通过；nakama vet+全量 test、zone vet/build/game+reward+
  control 测试全绿（`test-results/m6-2c-night2/run01/i-merge-battery.txt`）。
- **代次语义互不相同，禁止混用**（H1 只认"成员会话代次"）：
  | 语义 | 出处 | 用途 |
  | --- | --- | --- |
  | Zone 进程实例 gen + 名册 seq | `chat.go upsertChatPresence`（聊天在场载荷，实例重启 gen 变大、seq 单调拒旧） | **按 Zone 实例**的在场记录，不是按玩家会话 |
  | 角色接管 | 单设备踢出（聊天分支）+ presence 重绑 | 同一 CharRef 新 WS 顶掉旧连接，无数字代次 |
  | WS 连接 | Nakama session id（字符串） | 连接身份，非单调数字 |
  | **成员会话代次** | `party.Member.sessionGen` / `partyapp.Actor.Gen` | **组队核心唯一权威**：每次新会话绑定该角色时+1，Offline/Reconnect 携带，玩法命令严格相等（J 落地） |
  结论：**Actor.Gen 由 Directory 实现按"CharRef→最新会话"维护**（会话
  绑定/接管时推进），绝不用 Zone gen 或 presence seq 充当。
- **真实入口清单（合并后）**：已注册=聊天 `chat_bind/chat_send`、
  `join_zone/handoff/get_zones`、`settle_combat/progress_event`、社交与
  角色存储 RPC（chat/social/progression/quest/zone_rpc.go，main.go
  InitModule）；**组队入口尚未注册**（K 阶段接入 party_* RPC、Expire
  ticker、partywire 扇出——当前唯一调用方是测试）。调用链（K 后）：
  RPC → partyapp.Service → party.Manager → 解锁后 partywire → 定向推送。
- **单节点约束不变**（§6/§12.3）：队伍状态仅本进程内存、重启全解散、
  多实例不支持；聊天 presence 的 Zone gen 体系独立于队伍状态。


##16. RPC面参考（M6-2C-NIGHT-02 K/O，对照真实代码）

| RPC | 请求(JSON) | 权限 | 成功响应 | 主要失败码 |
| --- | --- | --- | --- | --- |
| `party_invite` | actor_ref, target_ref 或 target_name, request_id | 会话属主+在场+代次相等 | {ok, invite_id} |40非本人/41不在世/42旧会话/43目录失败/51限速/52不可用/57重复/58未决超限 |
| `party_respond` | actor_ref, invite_id(**必填**), accept, request_id | 同上 | {ok, party_id, revision} |59无邀请(含过期/隐藏/ID不符)/60上下文失效/61已在队/62满员/72请求冲突 |
| `party_leave` | actor_ref, party_id(可选绑定), request_id | 同上 | {ok, party_id} |63不在队/74绑定不符 |
| `party_kick` / `party_transfer` | actor_ref, target_ref, party_id, request_id | 同上+队长(核心判) | {ok, revision} |64非队长/65非成员/66踢自己/67已是队长 |
| `party_snapshot` | actor_ref | 同上 | partywire.PartySnapshot（无队=NoPartyID 显式空快照，带未决邀请）|40/41/42/43 |
| `quest_share_offer` | actor_ref, quest_id | 会话属主+在场+**当前代次**+本队成员 | {ok, offer_id} |94不在队/95冷却/**96旧会话**/9任务不可接 |
| `quest_share_respond` | actor_ref, offer_id, accept | 同上+本队成员+在场+**当前代次**（OCC 写闭包内再验） | {ok} |90无此 offer/91过期/92已应答/93异区/**96旧会话**/99前置等 |
| `chat_send`(channel3) | actor_ref, channel=3, text, request_id | 绑定+在场+限速 | {message_id} |8限速/9不在队(原版文案"No estás en un grupo.")/13绑定列表失败 |

- **会话归属与显示名（M6-2C-06）**：重连/接管后只有**当前绑定**
  （会话注册表的当前代次）能改变分享状态，旧连接的命令在入口、慢读取
  之后与 OCC 写闭包内三处校验，被拒为分享码 96 且不改任务进度/待决
  邀请；提示推送的发送者名解析为**显示名**（快照邀请与分享推送皆
  如此，仅解析失败才回退 CharRef），内部仍按 CharRef 区分同名者。
- **降级行为**：`ELDMARK_PARTY_RPC=off` → 组队/分享 RPC 不注册、
  channel3 回答原版"Ese canal aún no está disponible."、心跳响应无
  party_rosters 键（旧形状逐字节不变）；推送失败=计数+日志，状态由
  快照恢复（推送永不回滚已提交命令）；目录查询失败=整命令拒绝
  （ErrDirectory），绝不读成否定事实。

##17. 待引擎/实机验证清单（06 后更新：三项复核清理完成，图形/限速回归可复跑）

**06 轮已实际执行（证据 `test-results/m6-2c-06/20261221-151609/`）**：
- **§1.1 分享旧会话（1046226，先红后绿）**：`quest_share_offer/respond`
  在入口、慢读取之后（offer）与 OCC 写闭包内（accept）校验会话当前
  代次；旧连接拒为分享码 96 且不改任务进度/待决邀请；红 `share-red.log`
  → 绿 `share-green.log`（`TestReview06ShareRebind` + 既有 20 项分享/
  拒绝/重连对照）。
- **§1.2 Linux Race**（golang:1.25-bookworm，go1.25.14）：`-race` 覆盖
  nakama 4 包 + zone control/game/reward/auth；reward
  `TestSubmitGameplayPostsProgressEvent` 修前红（`race-reward-red.log`，
  测试代码竞态）→ 修后 `-race -count=20` 与整包绿
  （`race-reward-green.log`）；全量 `race-linux.log` rc=0。
- **§1.3 弱网名册收敛（823dfb6）**：`TestSnapshotImpairRecovery` 改为
  带 5s 截止的收敛判断（56 唯一玩家 ID + 同一假人；超时打印缺失 ID、
  最新 tick、到达数），确定性小测 ×6（旧帧/永缺一人/错假人/缺假人/
  旧后新/完成收敛）；三轮整包绿（111.9/112.4/111.4s）+ `-v` 收敛日志
  `roster converged: 56 players + dummy 1`；丢包/重复/抖动/分片字节/
  测量窗/恢复断言原样保留。
- **§2 图形报告可靠判错（b200165/3d3376b/90fc298）**：`evaluate_report`
  纯函数（FAIL/BLOCKED/缺必测项/冲突/errors 即非 PASS，合法重复不冲突，
  无报告文件时退出码随判定）、报告带 run_id/build；14/16 拆分、15 协议
  成功+标记窗、18 歧义（WS 7/HTTP 52，文案判别）+双方零弹窗、7/8 采样窗
  与 2 Hz 间隔、10 离线/过时分离、弹窗显示名（`cr_` 不出现）；
  `tests/test_party_live_report.gd` 14 项、`scripts/m6_party_live_summary.py`
  自测 12 项；实机 `scripts/m6_party_live_e2e.sh` **`PARTY_LIVE=PASS`**
  （l5-run3：19/19，7 角色报告有效、无拒收，run_id/build/version 可追溯，
  按次归档 `zone-presence.log` 真实 Zone 在场）。
- Go/工具：nakama vet+test ok；zone vet+build+test（e2e 116.7s）ok；
  Dockerfile（pluginbuilder:3.26.0）插件构建 sha=`a8aed2fb…` 与运行插件
  一致；e2e dry-run、doubles 156/0；隔离真实 WS `PARTY_E2E=PASS`（11 用例）
  + `RATE_BURST=PASS`（e2e-real2：首拒 248ms、恢复 3777ms、6 回显）；
  Godot L1：import rc=0 + 7 过滤器 **92 次执行/91 去重**全 PASS。

**05 轮已实际执行（证据 `test-results/m6-2c-05/20261220-221744/`）**：
- **Terrain3D 已恢复**（审计方自 eldmark-online 拷回，两个 DLL 与
  eldmark-original 同名文件哈希相等）：`scripts/m6_preflight.sh` 改为
  按 `terrain.gdextension` 实际声明的路径核验本机文件（不再拿
  `.godot/imported` 的 terrain 资源充数），缺库时打印经版本核验的
  本地恢复步骤；`bin/` 被忽略、**未提交 DLL**。`terrain3d_headless`
  因此恢复 **7 PASS**。
- **L1 引擎**：`--import` rc=0（v4.7.2.stable）；`party_link` **20**、
  `party_hud` **14**、`social_menu` **14**、`chat_command_parser` **12**、
  `party_probe` **11**、`terrain3d_headless` **7** 全 PASS（`l1-*.log`）。
- **L2 跨语言回环**：测试副本起 `check_endpoint.gd` → 读**本次新生成**
  的 `review_addr.txt` → `REVIEW_ENDPOINT` 传 Go
  `TestReview04GodotLive` → PASS，`pulls=1 rejects=1`，跳过不记作通过
  （`l2-endpoint-*.log`）。
- **L3 隔离栈真实 e2e：`PARTY_E2E=PASS`** —— 独立 Compose 项目
  （动态空闲端口、无 container_name、postgres 仅内网、`service_healthy`
  才 migrate、渲染配置校验）、本分支源码构建插件（sha256+镜像+签名
  正向心跳 `state:draining`，RPC 用 runtime http key `defaulthttpkey`）、
  双 Go Zone、探针11 用例+报告校验全绿（`e2e-real/`）。六项复核发现
  先红后绿（`a1-red/a1-green`、`probe-red/probe-green/probe-s1`）。
- **L6 限速：`RATE_BURST=PASS`**：真实角色、SAY 频道同 talk 桶、探针
  自建带签名 `/chat_peers` 端点；突发8→5放行3拒（首拒242ms）→
  +3.5s 恢复成功（3759ms）→放行各回显恰一次、拒收零投递（均以
  rate.json 为准）；WS 恒 code7 故按服务端文案判拒；服务端规则未放宽
  （§2/验收手册有细节）。
- Go 侧：nakama vet+test4 包 ok；zone game/reward/control ok；
  `internal/e2e` 只留有单项单跑 20.76s 通过（`go-e2e-alone.log`），
  整包在 `./...` 下 `TestSnapshotImpairRecovery` 偶发 roster56/57 未绿
  （`go-final.log`/`go-zone-retry.log` 均红；该包零改动且不 import 所改
  control）——M6-2C-06 已以带截止时间的名册收敛修复并补齐三轮整包
  通过记录；gofmt 触及文件干净（全仓286 个 CRLF 为既有）。

**仍待的项（准确原因）**：
- **六窗口聊天压测**：未运行（资源/时长考量；轻量客户端与独立限速
  探针证据保留，见 05/06 轮）。
- **L4/L5 图形双窗口验收：19/19 PASS**（`l5/summary.json`）：
  `--party-live` 角色探针在真实窗口以真输入事件跑完19 项玩家操作
  （弹窗 Y/N/U/O、聊天框输入、皇冠、离线变灰、焦点恢复、双区真实
  采样 HP/位置、≥3 角色踢人/转让、好友菜单邀请、同名歧义拒绝）；
  过程中实修 d6f56bb（Go Zone SPAWN 漏填 Realm → SocialTarget 恒
  null，红绿测试 `TestSpawnEventCarriesRealm`），17 号复跑转 PASS。
  如实说明：attempt-9 的 inviter/third 因17 号腿（d6f56bb 前）ok=false、
  attempt-11 单补17 号；16 号当时没有独立 PASS finding；归档的
  `l4-presence.log` 是 18 行截断样本，364/18/890 式的聚合不能据它复算；
  headless e2e 的跨区状态样本来自探针端点，真实 Zone 采样只在图形
  试跑（端口 25710/25712）里出现。证据
  `test-results/m6-2c-05/20261220-221744/l5/attempt-1..11/`。
- `-race` 已由 Linux Docker（golang:1.25-bookworm）承担，不再是阻塞项。

**未完成功能**：无。**文案待定**：组队 RPC 英文系统行（§16）仍待
码表；分享错误已全西语。

## 18. 可观测性计数（M6-2C-NIGHT-02 S，故障注入可断言）

全部为**有界固定标签计数**：没有按玩家 ID 的无限标签，不打印消息正文。
测试通过故障注入断言数值（partyapp/metrics_test.go、manager_test、
receiver_test、reward_test）。

| 类别 | 指标 | 位置 | 断言方式（故障注入） |
|---|---|---|---|
| 过期 | `party.Stats.Expired` / `PendingCurrent` | internal/party | 冻结时钟推进 InviteTTL 后 Sweep |
| 拒绝 | `partyapp.Stats{NotOwned,NotInWorld,WrongSession,Directory,NotInParty}` | internal/partyapp | 旧代次/目录注入失败/离线/他人账号/无队伍 |
| 重放 | `party.Stats.Replays`（命中去重表即计，含指纹冲突） | internal/party/manager | 同 request_id 二次调用 |
| 重试 | `Settler.Retries()`（重试梯每次再入） | go-zone-server/internal/reward | 脚本 Nakama 首次答 5xx |
| 名册补拉 | `Receiver.Resyncs()`（Resync 结果计数） | internal/partywire | 版本跳跃名册 |
| 状态合并 | `zoneStatusTable.Stats{Applied,Merged,DroppedOldGen,DroppedReorder,…}` | party_status.go | 旧实例报告/乱序时间戳（已有断言） |
| 推送失败 | `streamPush.FailureCount()` / `StatusStats.PushFailures` / `Settler.Dropped()` | party_rpc.go / party_status.go / reward.go | 坏收件人/关停后计数不变/满队丢弃（已有断言） |

**帮助复现真实问题的组合**：
- 客户端"队伍卡死/不更新" → `Receiver.Resyncs` 持续增长 + `PendingCurrent`
  高 = 名册补拉风暴（快照拉取跟不上或被拒）。
- 旧连接还能操作 → `WrongSession` 增长但 `Kicks/Accepted` 不动 = H1 护栏
  在工作；若 `WrongSession=0` 而陈旧操作生效 = 代次语义回归。
- 推送"有人收到有人没收到" → `PushFailures`/`FailureCount` 与
  `OmittedMembers`（无样本省略）区分传输失败与省略。
- 奖励丢失 → `Settler.Dropped`（满队）与 `Retries`（重试耗尽前的
  压力）+ `SettledGrants`（幂等证据）三者对照。
- 限速误判 → 拒绝计数在 partyapp/chat 各自独立（聊天 code8 不进
  partyapp.Stats），不会混读。

## 19. 逆向核查（M6-2C-NIGHT-02 T）发现与修复

按"玩家点击 → UI → RPC → Manager → 回包 → 接收器"逐环核查，九个
缺陷全部为**写了但从未接线**或**响应形状错配**；修复均通过 Go 测试/
vet/静态 grep 验证（GDScript 侧仅静态检查，待引擎执行）。

| # | 缺陷 | 证据（修复前） | 修复 | 验证 |
|---|---|---|---|---|
| 1 | `SetChatPresenceExpiredHook` 从未在 InitModule 注册 → 掉线永不变灰、席位永不清理 | `grep SetChatPresenceExpiredHook(` main.go 无命中；e2e 旧 grep 只查定义文件 | main.go 注册 + e2e grep 改查 main.go 注册点 | dry-run OK；nakama 全量绿 |
| 2 | `svc.Reconnect` 无任何生产调用方 → 重连后席位永远 Offline 直到5分钟被踢 | `grep "\.Reconnect("` 仅测试 | chat_bind 成功后经 `partyReconnectHook` 驱动（requestID 含代次防重放冲突）| 新测试 `TestChatBindRestoresOfflineSeat`（过期→离线→重绑→恢复+Reconnected=1）|
| 3 | 客户端从不调用 `request_snapshot()` → 重连后名册/未决邀请不恢复 | `grep request_snapshot` 仅定义 | chat_link.bind 成功后拉取 | e2e grep OK（引擎待跑）|
| 4 | `_rpc_async` 把 ApiRpc 对象当 Dictionary → **成功响应永远丢弃**（快照永远不落地）；异常码读不存在的 `code` 字段恒为 -1 | addon `rpc_async` 返回 `ApiRpc{payload: String}`；`NakamaException` 无 `code` | 解析 `res.payload` 字符串、`party_*` 类型走 dispatch、异常读 `status_code` | 静态检查 + e2e grep |
| 5 | `send_chat_line` 死代码且**参数个数/类型双错**（2 参 vs 3 参、Dictionary vs String）→ 整个 party_link.gd 编译失败 | `grep _rpc_async(` 对照签名 | 删除（队伍聊天走 chat_link.send/channel3 既定单路径）| 无残留引用 |
| 6 | Go 模式邀请被 tick 剪枝**下一帧即删**（expire_tick=0 ≤ server_tick）、倒计时恒0、`prune_expired_wall` 写了从没人调 | `grep prune_expired_wall` 仅定义 | tick 剪枝跳过0代次；refresh 同时跑墙钟剪枝；秒数走墙钟分支 | 静态 + `test_party_link.gd` 新用例 |
| 7 | 接受/拒绝后本地邀请卡不退休（服务端对消耗的邀请不发 cancel，拒绝只回显给邀请者） | `respond()` Go 分支只发送不删除 | 发送成功即本地 cancel（与二进制路径同契约）| 静态检查 |
| 8 | 空名册不清 `party_id`（离队者留旧 id、无队快照留哨兵"0" → HUD `/salir` 发必败请求）；`members:null`（Go nil 切片）会让 reducer 迭代 null | `rosterMessage` 部分支 Members=nil → `"members":null` | 服务端显式 `[]`（新 Go 测试钉死）+ 客户端 null 守卫 + 空名册清 id | `TestPartlessRosterEncodesEmptyArray` + 静态用例 |
| 9 | 组队命令失败**静默**（`command_failed` 无任何监听）→ 邀请被拒时玩家看不到任何反馈 | `grep command_failed` 监听者为0 | 转发为聊天系统行（原版即经系统频道应答）；自动快照拉取静默（关功能服务器不刷屏）；分享提议同样显示 | e2e grep OK（引擎待跑）|

复核过、确认**不是**缺陷的项：全部9个 RPC 均已注册（开关下）、
`rpcChatProbe` 为有意登记的集成探针、无硬编码假值（血量/耐力默认值
被 `has_status` 门控）、`MemberReconnected` 不即时推送是**设计**
（经2Hz状态帧 online 旗标，M 套件覆盖）。


## 20. 独立复核修复轮（M6-2C-03）

任务书 `M6-2C-03-INTEGRATION-REVIEW.md`：五组反例
（`nakama-server/night_review_test.go`，原始红证据
`test-results/m6-2c-review-e55cfef/run-1797744175707/`）先原样接入
测试包（提交 34a8ce9，红证据保留），随后逐项修复，断言不删不降：

| 反例 | 根因 | 修复 | 提交 |
|---|---|---|---|
| TestNightReviewPrompt | 客户端 respond 不带 target_ref，Manager 要求邀请人匹配 → 双按钮59 | 明确契约：客户端回传 target_ref（缺省时服务端按有效邀请推导、显式矛盾仍59）；共享 JSON `testdata/party_prompt_contract_v1.json` 同时驱动 Go 真处理器测试与 Godot 序列化/旅程测试；卡片仅在服务端确认后按 id 退休 | 7384e84 |
| TestNightReviewSecondOffline | 每轮固定 requestID + 指纹含代次 → 第二轮被判120s 窗口重放 | 按事件 requestID（代次+时钟瞬间）presence-expiry；到场钩子（首帧入场恢复席位）同规则 | 5cb4854 |
| TestNightReviewFullRosterDeparture | upsert 直接删除全量名册缺席者，TTL 扫描读不到 → 过期钩子永不触发 | 全量移除与超时统一离场通知（锁外 LIFO 双 defer，应用前核对重入场/已切区/回滚）；299/300s 边界、队长继任、换队、同代次重复断网、晚到回调、短暂缺报自愈、仅聊天 WS 断开保留席位 | 5cb4854 |
| TestNightReviewOldZoneAfterSwitch | Apply 只在同区比 ts，跨区直接覆盖 | 已确认归属门（DroppedWrongZone）+ 区实例采样序号 Seq（同秒乱序判定）+ 有界缓存4096 逐出 + 异步逐区拉取（慢区不拖其他队、帧间隔与错峰实测）+ StatusGrid 网格 ticker | 22cf8eb |
| TestNightReviewShareOCC | 可重试 OCC 闭包里做 board.Respond，冲突重放污染已记回答 → 首次与重试都92 | Claim → 纯计算闭包 → 写成功 Confirm / 失败 Release 两阶段（板锁不跨存储 IO）；并发接受/拒绝唯一结果、硬失败后重试、原队解散另组94 | 4f8fdfb |

§3 客户端入口（静态核对项，全部完成）：

- **party_state** JSON 名册/快照接入 Go 参考接收器规则：revision
  迟到/重排丢弃、同 revision 幂等回声、GAP 不猜 → `resync_requested`
  （pending 标志一次突发只拉一次快照）、状态帧必须命名已确认
  party_id、同区名册**不再清空 status seq**、事件复合键去重、邀请 id
  退役集合（取消/快照丢弃后延迟 create 永不复活）、快照权威替换 +
  丢失邀请退役 + **空邀请列表刷新 UI**、空名册/解散墓碑（解散硬死、
  离场软死可重入）、`clear_go_view`/`switch_character_view` 断线与
  换角清理（只清本链接入的 Go 视图，二进制视图不误伤）。
- **激活与隔离**：`PartyLink.active` 改为 getter（socket + 已确认
  角色，chat_bind 成功后才武装）；`_rpc_async` 按角色+代次双隔离；
  party_hud/邀请弹窗按 link 存在路由（未武装干净拒绝，不误落二进制）。
- **party_frames/party_frame**：皇冠与自己按 CharRef（net_id 仅二进制
  路径）、离线变暗+“Desconectado”、未知体力不画条（不伪造0）、
  跨区/离线样本不产生本地距离（跨区不误判 far）；新增
  `NetClient.get_party_char_ref/get_zone_id`、PartyTracker 同规则跳过自己。
- **party_hud 重名**：`_member_refs_by_name` 返回全部匹配，重名
  踢人/转让拒绝并出西语提示（“Varios miembros se llaman…”），唯一名才解析。
- **social_menu**：邀请走 Go 链接（有 link 即路由、无 link 回落
  二进制），`options_for` 增加按名识别 Go 队友（Go 名册无 net_id）。
- **任务分享**：`/compartir`（Kind.SHARE，help 自动入表）→
  `send_share_offer("")` —— 服务端缺省推导最旧活跃任务（与
  target_ref 同款缺省推导契约），无活跃任务西语拒绝（码9）；线格式
  带 `title`；被替换的提议向旧接收者推 `cancelled(superseded)`（原先
  静默删除会让提示挂到本地 TTL）；`QuestSharePrompt` 西语文案
  （“X te ofrece la misión Y”）、独立 U/O 键（与邀请 Y/N 并存不互撞）、
  墙钟倒计时、确认后才退休、取消/过期隐藏、不抓光标不抢焦点（关窗
  必然恢复输入）；`questShareErr` 全西语（码不变）。
  `send_share_offer`/`send_share_response` 均已有真实调用者。

§1 脚本隔离（先于探针）：`scripts/m6_party_e2e.sh` 重写——运行锁
（pid 戳）、端口占用直接 BLOCKED 绝不杀、只回收本运行创建的容器与
自己拉起的 zone 子进程、绝不碰卷/共享库/他进程、finish 单一状态行
（0/1/3）、报告按 run-id 校验结构/用例/接收方（拒过期与零用例）、
限速探针独立判定；`scripts/m6_party_e2e_doubles_test.sh` 用命令替身
覆盖14 条路径（占用/缺依赖/缺探针/门禁失败/不健康/探针rc/超时/
陈旧报告/零用例/失败用例/缺接收方/限速陈旧/快乐路径），**pass=98
fail=0（两次）**；本轮未启动真实验收。

§4.2 `tools/party_probe.gd`（56bb8de）：按脚本契约实现双真实客户端
8 用例（bind、invite+双名册、跨区状态帧、队伍聊天回显、重连快照
恢复、双视图清空、跨区分享零接收者、回同区分享+自身进度），逐用例
记录实际接收方；自签 chat_presence 指向两个进程内 /party_status 假
端点（区侧采样器由 Go 测试覆盖，文件头如实注明）。脚本现传 `--key`。
静态检查通过（括号/缩进/dry-run/替身全绿），引擎运行待验收。

§4.3 验证：nakama `go vet ./...` + `go test ./...`4 包全绿；
zone `go vet` + `go build ./cmd/go-zone` + `go test ./...`5 包全绿
（internal/e2e113s）；gofmt 触及文件干净；preflight exit0/0 MISS；
e2e `--dry-run` 绿；doubles pass=98 fail=0；**race 阻塞**（-race 需
cgo，本机无 gcc，按约束未安装任何软件）。
