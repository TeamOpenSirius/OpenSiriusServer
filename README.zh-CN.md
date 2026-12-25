# OpenSirius Server

[![CI](https://github.com/TeamOpenSirius/OpenSiriusServer/actions/workflows/ci.yml/badge.svg)](https://github.com/TeamOpenSirius/OpenSiriusServer/actions/workflows/ci.yml)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-blue.svg)](LICENSE)

[English](README.md)

《World Dai Star：梦之星云》（*ワールドダイスター 夢のステラリウム* / Yumeste）的非官方开源 Go 核心服务端实现。

OpenSirius Server 是一个面向协议分析、数据结构研究、后端实现与归档兼容性研究的游戏服务端项目。既可以独立运行（`cmd/server`），也可以作为 Go 库（`pkg/...`）被下游部署仓库引入，按需挂载专有管理接口、迁移门控或平台集成。

> [!IMPORTANT]
> 本项目不是官方服务器，也不保证完整复刻官方在线服务。当前 v2 分支处于从旧版 C# 研究服向 Go 全量迁移的阶段，已完成路由 1:1 覆盖、协议对齐与全仓编译校验；后续还需要与旧版 C# 服务端进行对拍测试，并逐步补齐各业务模块的细节与边界逻辑。

## 特性

- **HTTP API**：Go 1.25+ + [Gin](https://github.com/gin-gonic/gin)（覆盖 41 个游戏 Controller、397 条路由绑定）
- **持久化**：PostgreSQL（[GORM](https://gorm.io) + `pgx/v5`），内嵌复用 78 个 SQL 迁移脚本（`pkg/db/migrations/`）
- **日志**：[Zap](https://github.com/uber-go/zap) 结构化日志
- **线协议**：`application/vnd.msgpack` 5 段式响应流（`faults` / `payload` / `updates` / `deletes` / `effects`）与 MessagePack-CSharp 3.x `Lz4Block` / `Lz4BlockArray` 编解码（`pkg/apiwire`）
- **协议与主数据模型**：自动生成的强类型枚举、模型、`[Union]` 多态与 `MasterDatabase`（`pkg/protocol`）
- **MasterData**：基于 [`github.com/TeamOpenSirius/MasterGory`](https://github.com/TeamOpenSirius/MasterGory)，支持无锁原子热更新（`pkg/masterdata`）
- **实时服务**：基于 [`github.com/TeamOpenSirius/MagicGonion`](https://github.com/TeamOpenSirius/MagicGonion)（gRPC + MessagePack StreamingHub：`ICommonHub`、`ICircleHub`、`IMultiLiveHub`）
- **可组合扩展**：`pkg/server.App` 提供 `UseHTTPMiddleware`、`MountHTTPRoutes`、`UseHubFilters`、`RegisterHub`、`RegisterWorker` 扩展点，专有逻辑与开源核心完全解耦

## 目录结构

```text
.
├── cmd/server/           # 独立开源服务端入口
├── pkg/                  # 导出的可复用核心包
│   ├── apiwire/          # 5 段式 MessagePack 编码、请求解析、LZ4
│   ├── auth/             # 会话鉴权中间件与 Principal 辅助
│   ├── config/           # 核心 YAML 配置
│   ├── core/             # Zap 日志与 JST 游戏时钟
│   ├── db/               # PostgreSQL GORM 连接与 78 个内嵌 SQL 迁移
│   ├── masterdata/       # 基于 MasterGory 的无锁 MasterDatabase 存储
│   ├── model/            # 共享 GORM 持久化模型
│   ├── protocol/         # 生成的 MessagePack 模型、枚举、Union、MasterDatabase、Hub 常量
│   └── server/           # 可组合 App 运行时（HTTP + MagicGonion + 扩展钩子）
└── internal/             # 核心游戏业务实现
    ├── handler/          # Gin HTTP 路由处理器
    ├── service/          # 领域服务层
    ├── realtime/         # MagicGonion StreamingHub 实现
    ├── model/            # 预留内部模型
    └── worker/           # 预留后台维护任务
```

## 快速开始

```bash
git clone https://github.com/TeamOpenSirius/OpenSiriusServer.git
cd OpenSiriusServer
go mod download
go build -o opensirius-server ./cmd/server
./opensirius-server -config config.yaml
```

编译检查：

```bash
go vet ./...
go build ./...
```

## 开源协议

本项目基于 **GNU General Public License v3.0 (GPLv3)** 协议开源。完整条款见 [LICENSE](LICENSE)。
