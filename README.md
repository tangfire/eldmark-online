# Eldmark Online

这是求职项目二，用真实 Godot Eldmark 客户端和内容验证 TickForge。

## 目标运行架构

- Godot 通过 Nakama SDK 做登录/匹配/角色数据，并取得短期进区 ticket。
- Godot 通过 UDP realtime 协议连接本项目的 Go Dedicated Zone。
- Go Zone 负责 Tick、玩家输入、移动、战斗和 Zone 实体的权威结果。
- 项目一的 tickforge 提供可复用的网络/Zone 运行基础。
- nakama-server/ 是 Nakama Go runtime 代码目录，提供账号/匹配/Zone allocation控制逻辑。

## 当前状态

Nakama Go 模板已克隆至 nakama-server/。Godot 客户端副本和 Go Zone 服务端尚未实现。上游基线完整保留于根目录 eldmark-original/。


