# Eldmark Online

这是求职项目二，用真实 Godot Eldmark 客户端和内容验证 TickFire。

## 目标运行架构

- Godot 通过 Nakama SDK 做登录/匹配/角色数据，并取得短期进区 ticket。
- Godot 通过 UDP realtime 协议连接本项目的 Go Dedicated Zone。
- Go Zone 负责 Tick、玩家输入、移动、战斗和 Zone 实体的权威结果。
- 项目一的 tickfire 提供可复用的网络/Zone 运行基础。
- nakama-server/ 是 Nakama Go runtime 代码目录，提供账号/匹配/Zone allocation控制逻辑。

## 当前状态

- `godot-client/`：Godot 4.7.2 客户端工作副本，来自 eldmark-original 提交 c622418（未改动）。
- `go-zone-server/`：已实现并通过测试的 Go Dedicated Zone —— 固定 60Hz Tick、UDP 协议、
  移动、近战三段连段、命中伤害、死亡/重生、HMAC 票据验签/防重放；含双客户端真实 UDP
  端到端测试。运行方式见 go-zone-server/README.md。
- `nakama-server/`：Nakama Go 模板 + `join_zone` RPC（登录后返回 Go Zone endpoint 与
  30 秒 HMAC 票据）。已通过真实链路冒烟：device 登录 → RPC 签票 → Go Zone 验票 → WELCOME。
  端口按工作区约定：HTTP 8450 / realtime 8449 / console 8451。
- Godot 客户端的 GoZoneTransport 接入尚未实现。
- 上游基线完整保留于根目录 eldmark-original/（只读）。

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



