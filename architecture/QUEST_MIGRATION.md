# 任务系统 迁移表（M5-4 切片）

日期：2026-12-15　分支：`m5/quests`　TickFire 依赖：**v0.2.0（不改，零任务字段）**
原版依据：`eldmark-original/docs/quests.md`（953 行，状态机/21类目标/前置/
奖励/每日重置/保存 QC1-QC6）、`progression.md`（reason 注册表、turn-in 幂等）、
`platform.md`（保存信封、(lease_id,seq)、Q1-Q6）。

状态：**移植**（规则等价）/ **适配**（载体改变）/ **简化**（切片裁剪，逐项注明）/
**跳过**（本阶段不做）。**本切片不是完整任务系统**——只交付一个小而完整的闭环。

## 0. 阶段前盘点（现状）

| 项 | 现状（本阶段之前） |
|---|---|
| 任务相关 RPC/Storage | **无任何任务设施**（nakama-server 仅有 rewards/join_zone/find_match/settle/get_profile/equip/claim_daily 等） |
| 客户端任务路径 | 无（godot-client 有原版 `quests.md` 文档副本与原版 UI 脚本残留，但 Go 协议路径无任务消息） |
| Zone→Nakama 通道 | 已有 M5-3 的 `internal/reward` Settler（服务账号 JWT + HMAC grant + 重试），可复用为通用 gameplay 事件通道 |
| 进度/存储基座 | M5-3 单对象 Storage + 版本 OCC + 冲突重试 + 幂等键（`progression_store.go` 模式） |

## 1. 原规则 → 切片实现映射

| 原规则 | 位置 | 切片实现 | 状态 |
|---|---|---|---|
| 六态状态机（UNAVAILABLE/AVAILABLE/ACTIVE/READY/COMPLETED/FAILED，stages/revision/repeatable-period） | quests.md §2.2 | 四态等价子集：**AVAILABLE**（纯函数计算、不落库）→ **ACTIVE**（落库含 counters）→ 目标齐=可领取（原 READY 语义并入 ACTIVE 的 claim 判断）→ **COMPLETED**（落库）。无 FAILED（无 time_limit）、无 stage/revision/共享任务 | **简化**（状态语义保留，字段裁剪） |
| 21 类目标（KILL/COLLECT/INTERACT/REACH/WAR_CAPTURE/EVENT/COMMISSION…） | §3.2 | **2 类**：`kill_npc`（target=NpcDefinition 显示名或 `*` 任意）、`fort_capture`（target=堡垒 id）。其余19类未迁 | **简化**（闭环所需最小集） |
| 事件总线 `GameEventBus` → `listen[type][key]` → 目标推进 | §4.2 | Zone 只发**通用权威 gameplay 事件**（`kill_npc`/`fort_capture`，带唯一 event_id 与当事人），Nakama `progress_event` 按任务定义表匹配推进——映射表在 Eldmark（Nakama runtime）侧，**不进 TickFire** | 适配（通道改为 HMAC 服务间 RPC；语义=Zone 权威、服务端推进 ✓） |
| 前置 `QuestRequirements`（min_level/realm_mask/requires_all/excludes/flags…由纯 `can_accept(now,period)` 计算） | §2.3 | **`requires_all`（前置任务 id 列表）** + 隐含"未完成才可接"。min_level/realm_mask/excludes/flags/window 未迁 | **简化** |
| 奖励 = 分数 × r(L)/g_ref(L)（quest_rewards 表），`ProgressService.grant_quest_reward` 单次授予、reason=QUEST(9) | §3.6 | 任务定义内**固定 xp/gold**（capture 任务取原版 phase5 数值300/20），Nakama `claim_quest` 服务端查表授予并重算 level——客户端永不提交奖励内容 | **简化**（比例制→固定值；单次+幂等语义保留） |
| Turn-in 幂等：`reward_op` + 保存 `(lease_id,seq)` 同事务 | §3.6/QC4、platform §7.3 | 单对象 OCC：claim 在同一次读改写里"目标齐→发奖→标记 COMPLETED"，冲突重试；重复 claim → ALREADY_EXISTS(6) | **适配**（lease/seq 信封与 M5-3 一致地替换为版本 OCC） |
| 每日委托：04:00 UTC 重置、`day_index=floor((now−4h)/86400)`、确定性抽签、每日6个上限、周常 | §8.2 | **每日任务1个**（`daily_patrol`）：period key 用**原版同款04:00 UTC day_index 公式**；跨期读取时自动重置未领任务、领取在下一期04:00 后 → 过期。抽签/6上限/周常/多板未迁 | **简化**（重置与过期公式移植，抽签与限额跳过） |
| 保存：`quests` 保存段、四张表、QC1-QC6 校验、与 progress 同事务 | §6 | 并入 `eldmark/progress:<character_id>` 单对象（quests 字段），版本 OCC+冲突重试——**与角色进度同一写入=原版同事务**；AppliedEvents（有界128）= **(user,quest,objective,event) 的等价幂等键**（按角色去重，单事件对每目标至多推进一次） | **适配**（四表+同事务→单对象原子读改写；QC 保留：counter≤count、daily 重置、幂等） |
| Zone 保存段构建/平台校验（Q1-Q6、导出 quest_rules.json） | platform §20 | 无平台事务——Nakama 即存储；定义表为 Nakama 内 Go 常量（"任务编辑器"明确未做） | **简化** |
| 客户端面：`QUEST_REQUEST`(0x5B op1-6)/`QUEST_UPDATE`/`QUEST_AVAILABLE`/对话选项交付 | §5 | **RPC 面**：`get_quests`（读状态+可接列表）、`accept_quest`（意图）、`claim_quest`（意图）。客户端**永不发送**完成数/计数器/状态/奖励（服务端拥有，原 §5 同一红线） | **适配**（ENet 消息→Nakama RPC；红线保留并有测试） |
| GM 命令（quest_give/complete，不计持久奖励） | §5 | 未迁（测试直接构造状态/事件） | 跳过 |

## 2. 数据与通道（切片）

```
对象：并入既有 eldmark/progress:<character_id>（M5-3 单对象，owner=用户，
PermissionWrite=0）——任务与角色进度同一 OCC 域，**turn-in 的"发奖+标记完成"
一次写入原子完成**（原版同事务语义，QC4 等价）：
{ ...角色字段...,
  quests: { active:   [{quest_id, progress:{objective_id:n},
 accepted_at, expires_at, period}],
            completed:[quest_id...],
            applied_events:[event_id...] }   // 有界128，幂等 }

Zone（通用 gameplay 事件，Eldmark 侧才映射成目标）：
  kill:      onNPCKill      → event{kill:<zone>:<tick>:<victim>, "kill_npc", victim名, [killer]}
  capture:   fort onCaptured → event{capture:<zone>:<tick>:<fort>, "fort_capture", fort id, [圈内攻方...]}
  进入区域 AREA_ENTERED：未迁（原21类之5，示例性列出）
  → reward.Settler.SubmitGameplay（同一服务账号+HMAC+重试通道）

Nakama RPC：
  get_quests      (client) 读+每日重置判定
  accept_quest    (client 意图) 前置/重复/过期校验
  claim_quest     (client 意图) 目标齐→服务端发奖→COMPLETED（幂等，单对象原子）
  progress_event  (server-to-server, HMAC) 逐当事人幂等推进
```

## 3. 任务定义表（Nakama 侧常量；切片3个）

| id | 类型/目标 | 前置 | 奖励 | 说明 |
|---|---|---|---|---|
| `ford_captain_felled` | kill_npc ×1 "Ford Captain" | 无 | 100 XP /20 gold | 主线闭环（击杀数=原版 NPC 档位的切片化） |
| `fort_conquer` | fort_capture ×1 "vado_gris_fort" | `ford_captain_felled` | 300 XP /20 gold | 前置校验载体（300/20=原版 phase5 占领奖励）；闭环外，完成路径由单测覆盖 |
| `daily_patrol` | kill_npc ×2 `*` | 无 | 60 XP /10 gold | 每日04:00 UTC 重置+过期（day_index 公式同原版） |

## 4. 测试计划（需求5/6/7/9）

- **Nakama 单测**：状态迁移（accept→progress→claim）、前置未完成拒绝、重复
  claim(6)、过期(9)、越权角色(7/NOT_FOUND)、**重复事件只推进一次**、并发
  冲突重试、每日 period 边界（纯函数）、counter 上限、奖励只来自服务端表。
- **Zone 单测**：gameplay 事件签名/黄金向量（跨仓）、Settler 提交
  progress_event、fort onCaptured 钩子带当事人。
- **live（重启持久化）**：`m5_progression_e2e.sh` 扩展——accept → 进区杀队长
  （服务端事件）→ 进度→claim→Storage→**重启**→读回 claimed/progress。
- **双客户端图形 E2E**：driver 任务阶段——读任务、接任务（含前置拒绝探针）、
  堡垒阶段击杀后进度变化、完成提示（WAR/状态）、claim 后奖励读取
  （数值=服务端响应）；m3 门禁加 `quest_claimed` grep。
- **Godot 全套回归**：4 分片3,479 基线。

## 5. 明确不做（防过度宣称）

聊天/队伍/好友、多 Zone、任务编辑器（定义=代码常量）、完整装备系统、
崩溃恢复 UI、FortressPersistence、21类目标的其余19类、stage/revision/
共享任务/放弃任务、奖励比例制、任务抽签与每日6上限、周常、GM 命令、
drop/pity RNG、lore/flags 表、平台四表与 (lease_id,seq) 信封。
