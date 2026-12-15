# 角色进度与持久化 迁移表（M5-3）

日期：2026-12-15　分支：`m5/progression-storage`　TickFire 依赖：**v0.2.0（不改）**
原版依据：`eldmark-original/docs/platform.md`、`progression.md`、`advancement.md`、
`items.md`（social.md 仅略读：跨 realm/聊天/队伍/好友——本阶段不迁），
原平台实现 `eldmark-original/platform/internal/{persistence,progress,characters}`。

状态：**移植**（规则等价）/ **适配**（语义保留、载体改变）/ **简化**（切片裁剪）/
**跳过**（本阶段不做）。

## 0. 阶段前盘点（现状基线）

| 项 | 现状（本阶段之前） |
|---|---|
| Nakama Go RPC | `rewards`（模板每日奖励：Nakama **Wallet** +500、OCC 版本写、禁客户端写）、`join_zone`（HMAC 短票据签发）、`find_match`（模板） |
| Nakama Storage | 仅 `reward/daily`（PermissionRead=1、Write=0、version OCC）；docker compose 命名卷 `data` 持久化 PostgreSQL |
| 会话事件 | `session_start/end`（last_online 元数据） |
| 客户端角色数据路径 | 仅 `NakamaFlow.join`：device 登录 → `join_zone`（character_id="char-"+name 即席）→ Go Zone；**无 profile 读取、无背包/装备/进度** |
| 结算通道 | 无（Zone 与 Nakama 之间只有共享 ZONE_TICKET_KEY 的票据签发方向） |

## 1. 原规则 → 实现映射

| 原版 | 位置 | 实现 | 状态 |
|---|---|---|---|
| 角色表 `characters` + `character_progress`（level/xp_total/realm/bag_slots/…+save_version） | platform.md §3、progression.md §2 | Nakama Storage 单对象 `eldmark/progress:<character_id>`（`CharacterState`：name/realm/xp/gold/bag/items/claimed/settled/format/updated_at） | **简化**：原版五表（characters/progress/wallets/items/timers）合一对象；单 OCC 域换掉 `(lease_id,seq)` 信封 |
| 等级=推导不变量 I8（`level == curve.level_for(xp)`），客户端不可提交 | progression.md S6 | `LevelForXP` 每次 load/mutate 重算；payload 里的 level 永不读取 | 移植（60 级曲线 `XPToNext`=advancement.md r(L)·m(L)/60 round10，总 1,327,360——单测逐点锁定800/1820/总量/cap） |
| 经验来源与奖励结算在 Zone（`ProgressService.on_npc_killed`…），客户端只发意图 | progression.md §2682 | Zone `onNPCKill` 钩子 → `internal/reward` 表（phase5 固定值：hollow40/2、realm_guard60/3、ford/realm_captain400/50；M5 bandit 复用 hollow 档——**适配**）→ 后台 Settler | 移植（zone计算）+ **适配**（原版 Zone→平台是同进程信号+HTTP `/internal`；切片走 Nakama `/v2/rpc/settle_combat`） |
| 货币：Gold/Merits/Seals 上限1e9，禁止为负，超额整笔拒绝、收益封顶 | progression.md §5 | `AddGold`：负数整笔拒绝、收益 clamp 到 `GoldCap`；Merits/Seals **跳过**（本阶段只有 Gold） | 简化（无 ledger_entries 链/seq 服务端分配——对象内原子读改写替代） |
| 背包实例 `item_instances`（uid/count/container/slot…） | progression.md §4 | `Item{uid,def_id,count,container,slot,bound}`；容器 0=BAG 1=EQUIPMENT | 移植（子集：无 bank/satchel/quest 容器、无 durability/affix/stack 拆分——`max_stack` 只在定义里） |
| 装备校验顺序 INVALID→STALE→CANNOT_EQUIP（等级/槽位）→… | progression.md §456 | `CharacterState.Equip`：not-found → already → 未知定义/SlotNone → `required_level>level` | 移植（NOT_NOW/LOCKED/RATE/NO_ROOM **跳过**——切片无战斗锁定与速率限制，见 §3） |
| 每日奖励领取（幂等、服务端计算） | advancement.md 日佣0.06·r(L) | `claim_reward(kind=daily)`：key=`daily:<UTC日期>` 记入 `claimed_rewards`，XP=`DailyXP(level)`=0.06·r(L)；重复→ALREADY_EXISTS(6) | 适配（原版日佣在 Zone/平台内部；切片为客户端意图 RPC）。原版的 gold 日佣数额未迁——**只发 XP**，Gold 仅来自击杀 |
| 保存流程：60s checkpoint、critical 即存、`(lease_id,seq)` 幂等、seq_conflict/stale/lease_lost | platform.md §7.2 | 每对象读-改-写 + **版本 OCC +6 次冲突重试**（`ErrVersionConflict`→ABORTED(10)）；grant/claim 幂等键在对象内（`settled_grants`≤128、`claimed_rewards`） | **适配**：无 lease/seq/checkpoint 线程——Nakama 即存储，写即持久；重启安全由 PostgreSQL 卷保证 |
| 数据过期/新版本拒绝 | save_format/lease | `CheckLoaded`：`format > StateFormat` → STALE(9)；`user_id` 不符 → PERMISSION_DENIED(7) | 适配（切片 format=1；无 lease TTL） |
| 越权：S1 拒绝客户端提交 race/appearance/location… | progression.md S1 | 每个 RPC：user id 只取 session；payload 显式 `user_id`≠session → 拒绝(7)；Storage 读写按 owner 过滤（`StorageRead UserID=`），写 `PermissionWrite=0` | 移植（不可提交字段：level/XP/gold/装备结果全部服务端） |
| Zone→平台结算鉴权 | 内网信任 | **服务账号 JWT**（device `zone-settler` 登录）+ **HMAC-SHA256(共享 ZONE_TICKET_KEY)** 签名 grant；Nakama `settle_combat` 验签(16)/校验数额/幂等 | 适配（原版 HTTP internal 路由在同信任网；切片经 Nakama 正规 API，双重信任） |
| id_blocks/ledger seq/GM 角色 | progression.md §5 | **跳过** | 简化 |

## 2. 结算通道（本阶段新基础设施）

```
Go Zone（击杀权威）                          Nakama（服务端结算）
 applyHit 死亡 → onNPCKill(击杀者/死者/名)
   → reward.ForVictim 表(xp,gold)
   → Settler.Submit(grant{kill:<zone>:<tick>:<netid>})   [有界队列，非 tick]
        worker: device 登录拿 JWT → POST /v2/rpc/settle_combat
                （体为 JSON 字符串；Sig=HMAC(共享 key)）
                                    settle_combat: 验签→appendSettled 幂等
                                      → AddXP(重算 level)/AddGold(封顶)
                                      → 单对象 OCC 写（冲突重试）
客户端（只发意图）: get_profile / equip_item / claim_reward
                                    → 全部服务端校验，返回派生结果
```

- 跨仓契约：grant 规范串 `grant|char|user|xp|gold` 的 HMAC 由
  **两侧同值黄金向量**锁定（nakama `TestGoldenSettleSignature` ↔
  go-zone `reward.TestGoldenSettleSignature`），与票据黄金向量同一模式。
- Zone 侧 flags：`-nakama-addr`（空=关闭）、`-nakama-server-key`
  （env `NAKAMA_SERVER_KEY`，默认 defaultkey）；地址仅来自运维配置。

## 3. 未迁 / 简化清单（诚实记录）

- **跳过**：Merits/Seals 货币、ledger_entries 账本链、economy_ops/op_participants、
  item durability/affix/gem/upgrade、bank/satchel/quest 容器、equip 的
  NOT_NOW(战斗中)/LOCKED/RATE 限制、属性点/重专精、respec、背包扩容购买、
  id_blocks、GM ops、zone lease/save 信封、角色创建校验（name-check/改名/删除/恢复）、
  PvP 统计表、playtime/location 存档。
- **简化**：五表合一单对象；每日奖励只发 XP；bandit 复用 hollow 档奖励；
  冲突重试代替 seq 信封；format 字段代替 lease 过期。
- **未做（矩阵未迁移项）**：任务、社交、多 Zone、崩溃恢复 UI——见根 MIGRATION_MATRIX。

## 4. 验收路径

- Go 单测（nakama-server `progression_test.go`，13 项）：曲线、货币守卫、
  装备校验（非法物品/等级）、幂等/并发/冲突重试（fake 存储注入冲突）、
  签名篡改、越权 user、过期 format、claim 幂等、payload 形状。
- Nakama 集成 + 重启持久化（`scripts/m5_progression_e2e.sh`）：
  登录→读档→进 Zone→击杀→结算→Storage→**重启 Nakama/PostgreSQL**→再登录一致；
  现场重复结算/dual settle/坏签名/越权/非法装备/重复领取各有断言。
- 真实 Godot 客户端流程：e2e 驱动 attacker 阶段 `get_profile→equip→再读`
  （见 e2e_driver `_run_progression_phase`，m3_e2e 报告 `progression_*` 键）。
