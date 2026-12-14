# Eldmark Online

这是求职项目二，用真实 Godot Eldmark 客户端和内容验证 TickFire。

## 目标运行架构

- Godot 通过 Nakama SDK 做登录/匹配/角色数据，并取得短期进区 ticket。
- Godot 通过 UDP realtime 协议连接本项目的 Go Dedicated Zone。
- Go Zone 负责 Tick、玩家输入、移动、战斗和 Zone 实体的权威结果。
- 项目一的 tickfire 提供可复用的网络/Zone 运行基础。
- nakama-server/ 是 Nakama Go runtime 代码目录，提供账号/匹配/Zone allocation控制逻辑。

## 当前状态（只列已由测试验证的能力）

**Godot 图形客户端 E2E 已验证**（`bash scripts/m3_e2e.sh`，两份报告 `"ok": true`）。
脚本运行后会在本地忽略目录 `test-results/m3/` 生成截图和报告，这些证据不随公开 Git clone 下载：

- 两个真实 Godot 图形客户端经 Nakama device 登录 → `join_zone` RPC 取 zone
  endpoint + 30 秒 HMAC 票据 → `GoZoneTransport` UDP 接入 Go Zone。
- AUTH/WELCOME/READY/spawn、输入与快照（本地预测 + 服务器 input ack 确认序号 +
  远端插值）、近战命中（HIT 90，伤害飘字与假人血条截图）、LEAVE 与对端 despawn 同步。
- 网络扰动（Go bot 测试）：100ms RTT + 10% 丢包 + 5% 重复下单次伤害正确结算；
  重复登录顶号踢出 + 离开重连；过期/重放/错区票据拒绝。

**代码与单测**：

- `go-zone-server/`：固定 60Hz Tick、UDP 协议、移动、近战三段连段、命中伤害、
  死亡/重生、HMAC 票据验签/防重放、`-impair-rtt/loss/dup` 扰动注入；
  `go test ./...` 全绿（含双 bot 端到端、扰动、重连）。见 go-zone-server/README.md。
- `nakama-server/`：`join_zone` 签票 RPC（黄金向量与 Go Zone 验签端互锁）。
  端口：HTTP 8450 / realtime 8449 / console 8451。
- `godot-client/`：上游 c622418 副本 + Nakama SDK（addons/com.heroiclabs.nakama）、
  GoZoneTransport、NakamaFlow、E2E 驱动；上游测试套件回归见根目录 TEST_RESULTS.md。

**未验证/未完成（不作为已交付宣传）**：客户端崩溃后的自动重连 UI、100ms RTT 下的
图形客户端运行、GDScript↔Go 轨迹一致性、负载报告、NPC/堡垒/任务/社交迁移、
断线重连仅覆盖“顶号踢出 + 离开后重进”。上游基线在根目录 eldmark-original/（只读）。

## 启动（控制面 + Zone）

```bash
# 1. Nakama（需要 Docker；ZONE_TICKET_KEY 必填，须与 Go Zone 一致）
cd nakama-server
ZONE_TICKET_KEY='dev-zone-ticket-key' docker compose up -d --build

# 2. Go Zone
cd ../go-zone-server
ZONE_TICKET_KEY='dev-zone-ticket-key' go run ./cmd/go-zone

# 3. 取票并验证（Nakama server key 默认 defaultkey）
# curl -s -X POST 'http://127.0.0.1:8450/v2/account/authenticate/device?create=true' \
#   -H 'Authorization: Basic ZGVmYXVsdGtleTo=' -H 'Content-Type: application/json' \
#   -d '{"id":"dev-device"}'   # 取 token
# curl -s -X POST 'http://127.0.0.1:8450/v2/rpc/join_zone' \
#   -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
#   -d '"{\"character_id\":\"char-1\",\"character_name\":\"Ana\"}"'   # 取 ticket
go run ./cmd/ticket-verify -key "$ZONE_TICKET_KEY" -connect 127.0.0.1:24700 "$TICKET"
```



