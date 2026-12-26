# OpenSirius Server

[![CI](https://github.com/TeamOpenSirius/OpenSiriusServer/actions/workflows/ci.yml/badge.svg)](https://github.com/TeamOpenSirius/OpenSiriusServer/actions/workflows/ci.yml)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-blue.svg)](LICENSE)

[English](README.md)

《World Dai Star：梦之星云》（*ワールドダイスター 夢のステラリウム* / Yumeste）的非官方开源 Go 核心服务端实现。

OpenSirius Server 是一个面向协议分析、数据结构研究、后端实现与归档兼容性研究的游戏服务端项目。既可以独立运行（`cmd/server`），也可以作为 Go 库（`pkg/...`）被下游部署仓库引入，按需挂载专有管理接口、迁移门控或平台集成。

> [!IMPORTANT]
> 本项目不是官方服务器，也不保证完整复刻官方在线服务。当前 Go 版本正在与旧版 C# 参考服务端进行实时 HTTP + Realtime 双端对拍测试：目前已通过 **450 / 454（99.1%）** 条自动化 HTTP 对拍用例（其中 Batch 1 [5/5]、Batch 3 [24/24]、Batch 4 [93/93]、Batch 5 [77/77]、Batch 7 [118/118] 全部达成 **100%** 通过，`/api/data/user` 全部 **30 / 30** 种 Union 类型及 641 个初始对象完全一致、`mastermemory.db` 全部 **229 / 229** 张表无损解码），并且 3 个实时 Hub（`ICommonHub` / `ICircleHub` / `IMultiLiveHub`）已通过 **13 / 13** 个真实 StreamingHub 方法 LIVE 对拍验证。

## 特性

- **HTTP API**：Go 1.25+ + [Gin](https://github.com/gin-gonic/gin)（覆盖 41 个游戏 Controller、397 条路由绑定）
- **持久化**：PostgreSQL（[GORM](https://gorm.io) + `pgx/v5`），内嵌复用 79 个 SQL 迁移脚本（`pkg/db/migrations/`）
- **日志**：[Zap](https://github.com/uber-go/zap) 结构化日志
- **线协议**：`application/vnd.msgpack` 5 段式响应流（`faults` / `payload` / `updates` / `deletes` / `effects`）与 MessagePack-CSharp 3.x `Lz4Block` / `Lz4BlockArray` 编解码（`pkg/apiwire`）
- **协议与主数据模型**：自动生成的强类型枚举、模型、`[Union]` 多态与 `MasterDatabase`（`pkg/protocol`）
- **MasterData**：基于 [`github.com/TeamOpenSirius/MasterGory`](https://github.com/TeamOpenSirius/MasterGory)，支持无锁原子热更新（`pkg/masterdata`）
- **实时服务**：基于 [`github.com/TeamOpenSirius/MagicGonion`](https://github.com/TeamOpenSirius/MagicGonion)（gRPC + MessagePack StreamingHub：`ICommonHub`、`ICircleHub`、`IMultiLiveHub`）
- **可组合扩展**：`pkg/server.App` 提供 `UseHTTPMiddleware`、`MountHTTPRoutes`、`UseHubFilters`、`RegisterHub`、`RegisterWorker` 扩展点，专有逻辑与开源核心完全解耦

## 实现状态

图例：
- `✅` 核心业务逻辑已移植并通过 C# vs Go 实时对拍验证
- `🟡` 核心业务逻辑已移植并可编译；边界校验与深度等价对齐持续推进中

| 模块 | 主要接口 / Hub | 状态 | 说明 |
| --- | --- | --- | --- |
| 环境与维护 | `/api/Environment*`, `/api/Maintenance`, `/api/payments/*` | `✅` | 8 条路由；5/5 免鉴权对拍通过 |
| 账号与登录 | `/api/Account/*`, `/api/Login` | `✅` | 15 条路由；注册、认证、单活会话吊销、引继、验证码 |
| 用户数据与主页 | `/api/data/master`, `/api/data/user`, `/api/Home/*` | `✅` | 43 条路由；`/api/data/user` 30/30 Union 标签（641/641 对象）完全对齐 |
| 玩家与资料 | `/api/Player/*`, `/api/Profiles/Edit` | `✅` | 10 条路由；教程状态机、主页偏好、资料编辑校验 |
| 角色与角色任务 | `/api/Characters/*`, `/api/CharacterBases/*`, `/api/CharacterMissions/*` | `✅` | 19 条路由；强化、开花、面板、星章与任务逻辑 |
| 海报与饰品 | `/api/Posters/*`, `/api/Accessories/*` | `✅` | 11 条路由；海报突破、技能解锁、饰品制作与出售 |
| 编队与课程 | `/api/Parties/*`, `/api/Lessons/*` | `✅` | 16 条路由；编队复制/自动编成、课程结算与队长设置 |
| 道具、持有物与礼物箱 | `/api/Items/*`, `/api/Possessions/*`, `/api/Inboxes/*` | `✅` | 10 条路由；道具消耗、礼物箱领取与过期处理 |
| Live 演出 | `/api/Lives/*` | `✅` | 26 条路由；开演校验、结算打分、体力、奖励、回放与组曲排行 |
| 试镜与联赛 | `/api/Auditions/*`, `/api/Leagues/*` | `✅` | 9 条路由；试镜关卡、联赛赛季与排行 |
| TripleCast 与多人房间 | `/api/TripleCast/*`, `/api/MultiRooms/*` | `✅` | 23 条路由；TripleCast 赛程与 MultiRoom 生命周期 |
| 抽卡、商店、限时特卖与转盘 | `/api/Gachas/*`, `/api/Shops/*`, `/api/FlashSale/*`, `/api/Roulettes/*` | `✅` | 28 条路由；加权抽卡/保底/重抽、商店可串行化刷新、已读状态 |
| 活动与任务 | `/api/Events/*`, `/api/NoneStoryEvents/*`, `/api/Missions/*` | `✅` | 81 条路由；剧情/非剧情活动、排行、任务对账与领奖 |
| 剧情与漫画 | `/api/Episodes/*`, `/api/Comics/*` | `✅` | 5 条路由；剧情详情/阅读/全部阅读与漫画阅读 |
| 剧团与好友 | `/api/Circles/*`, `/api/Friends/*`, `/api/FriendInvitation/*`, `/api/ReceivedRequest/*`, `/api/SendingRequest/*` | `✅` | 65 条路由；剧团管理/聊天/邀请、好友申请与收藏 |
| 摄影与相册 | `/api/Photo/*`, `/api/Photos/*`, `/photo/*` | `✅` | 28 条路由；摄影生成、相册管理、收藏与资源分发 |
| 实时 Hub（MagicGonion） | `ICommonHub` (2), `ICircleHub` (7), `IMultiLiveHub` (22) | `✅` | 31 个 Hub 方法，基于 `MagicGonion`（已完成 1:1 C# 等价核对并通过 `MagicOnion.Client 7.0.6` 互通验证） |

## 目录结构

```text
.
├── cmd/server/           # 独立开源服务端入口
├── pkg/                  # 导出的可复用核心包
│   ├── apiwire/          # 5 段式 MessagePack 编码、请求解析、LZ4
│   ├── auth/             # 会话鉴权中间件与 Principal 辅助
│   ├── config/           # 核心 YAML 配置（服务、数据库、MasterData、剧情索引）
│   ├── core/             # Zap 日志、JST 游戏时钟与线协议时间工具
│   ├── db/               # PostgreSQL GORM 连接、事务/ID 分配器与 79 个内嵌 SQL 迁移
│   ├── masterdata/       # 基于 MasterGory 的无锁 MasterDatabase 存储
│   ├── model/            # 共享 GORM 持久化模型
│   ├── protocol/         # 生成的 MessagePack 模型、枚举、Union、MasterDatabase、Hub 常量
│   └── server/           # 可组合 App 运行时（HTTP + MagicGonion + 垂直领域路由装配）
└── internal/             # 按领域垂直分包的业务实现（全部非生成文件 <= 650 行）
    ├── deps/             # 共享运行时依赖
    ├── xerr/             # 统一领域 Result[T] 与 StatusError
    ├── httpwire/         # 统一 Gin 线协议与参数解析工具
    ├── account/          # 账号、登录、玩家、资料、环境与维护
    ├── userdata/         # /api/data/master、/api/data/user、主页与新用户初始化
    ├── character/        # 角色、角色基础与角色任务
    ├── poster/           # 海报与饰品
    ├── party/            # 编队、课程、道具、持有物与礼物箱
    ├── live/             # Live 演出、打分、奖励、时序与组曲排行
    ├── gameplay/         # 试镜、联赛、TripleCast 与多人房间
    ├── gacha/            # 抽卡与转盘
    ├── shop/             # 商店与限时特卖
    ├── event/            # 剧情/非剧情活动、任务引擎、剧情与漫画
    ├── circle/           # 剧团管理、成员、应援与剧场
    ├── friend/           # 好友、申请、拉黑与好友邀请
    ├── photo/            # 摄影生成、相册与静态资源
    └── realtime/         # MagicGonion StreamingHub 实现（Common / Circle / MultiLive）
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
