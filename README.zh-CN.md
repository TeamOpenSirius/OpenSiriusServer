# OpenSiriusServer

[English](README.md) | 简体中文

面向 *World Dai Star: Yume no Stellarium* 协议兼容性与归档研究的开源 Go 核心服务端。

本项目既支持作为独立服务运行（`cmd/server`），也支持作为 Go 库（`pkg/...`）被下游部署项目导入，以便扩展自定义后台管理、账号迁移校验或平台集成逻辑。

## 免责声明与使用限制

> **重要提示 — 使用本仓库前请务必阅读**
>
> 本项目**仅限用于学习、归档研究与技术交流用途**。

访问、下载、编译或使用本代码库的任何部分，即表示您同意遵守以下限制：

1. **禁止商业行为**：严禁将本项目（全部或部分）用于任何商业用途、变现、收费服务或任何以营利为目的的活动。
2. **禁止公开架设服务**：严禁使用本项目公开架设服务器、运营非官方在线服务，或向第三方玩家提供公开访问与联机服务。
3. **禁止侵害原游戏厂商利益**：严禁任何损害或侵犯原游戏发行商、开发商及版权方合法权益、知识产权或商业利益的行为。
4. **非官方项目 / 不含版权资产**：本项目为独立、非官方的技术研究项目，与原游戏官方及版权方无任何关联。本仓库不提供、不分发任何受版权保护的游戏客户端、美术、音频或官方专有数据资产。
5. **责任自负**：使用者须自行确保其使用行为符合所在地法律法规。因违反上述条款而产生的任何滥用行为及法律后果，均由使用者自行承担，项目作者与贡献者不承担任何责任。

## 技术栈

- **HTTP API**：`gin`
- **数据库**：`gorm` + `pgx/v5`（PostgreSQL）
- **日志**：`zap`
- **主数据（MasterData）**：[`github.com/TeamOpenSirius/MasterGory`](https://github.com/TeamOpenSirius/MasterGory)
- **实时通信（Realtime Hubs）**：[`github.com/TeamOpenSirius/MagicGonion`](https://github.com/TeamOpenSirius/MagicGonion)

## 目录结构

- `cmd/server/` — 独立运行的开源服务端入口
- `pkg/protocol/` — 生成的游戏协议类型、联合类型（unions）、MasterMemory 数据库结构与 StreamingHub 常量（不包含专有内部 API）
- `pkg/apiwire/` — 5 段式 MessagePack 响应流编码器（`faults`、`payload`、`updates`、`deletes`、`effects`）
- `pkg/config/` — 核心服务端 YAML / 环境变量配置
- `pkg/core/` — 共享基础设施（Zap 日志、时钟）
- `pkg/db/` — PostgreSQL / GORM 连接配置
- `pkg/masterdata/` — 基于 `MasterGory` 的无锁 `MasterDatabase` 存储
- `pkg/server/` — 可组合的 `App` 运行时，提供 HTTP 中间件、路由挂载及 MagicGonion Hub 过滤器扩展钩子
- `internal/` — 内部核心游戏领域处理器（handlers）、服务（services）、实时 Hub、数据模型（models）及后台任务（background workers）