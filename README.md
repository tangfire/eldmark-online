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
- `nakama-server/`：Nakama Go 模板已克隆；登录/Zone 分配/票据签发 RPC 尚未实现（下一阶段）。
- Godot 客户端的 GoZoneTransport 接入尚未实现。
- 上游基线完整保留于根目录 eldmark-original/（只读）。



