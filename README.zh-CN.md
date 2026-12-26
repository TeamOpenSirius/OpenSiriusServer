# OpenSirius Server

[![CI](https://github.com/TeamOpenSirius/OpenSiriusServer/actions/workflows/ci.yml/badge.svg)](https://github.com/TeamOpenSirius/OpenSiriusServer/actions/workflows/ci.yml)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-blue.svg)](LICENSE)

[English](README.md)

《World Dai Star：梦之星云》（*ワールドダイスター 夢のステラリウム* / Yumeste）的非官方开源 Go 游戏服务端实现，面向协议分析、数据结构研究、后端架构学习与归档兼容性研究。

## 免责声明、版权与使用要求

> [!IMPORTANT]
> **使用或部署本仓库前请务必阅读：**
>
> - **未完成实机客户端测试（稳定性暂不保证）**：当前服务端**暂未在真实游戏客户端上进行联调测试**，稳定性与功能完整性暂不保证，相关问题有待 OpenSirius 团队后续完成实机测试并修复。
> - **非官方项目**：本项目与原游戏开发商、发行商或任何版权方**无任何关联、授权或背书关系**。所有游戏名称、商标、美术、音频、文本及相关知识产权均归原权利人所有。
> - **不包含任何版权资源**：本仓库**仅包含**原创 Go 服务端源码、数据库迁移脚本与技术文档，**不分发**游戏客户端、MasterData 二进制文件（`mastermemory.db`）、剧情资源包、美术/音频素材、私钥或任何受版权保护的商业资源。
> - **合规与使用责任**：在本地研究或归档环境运行本服务端时，相关数据文件需由使用者自行合法获取。使用者需自行确保使用方式符合所在地区的法律法规与相关服务条款。
> - **仅限技术研究用途**：本软件按“现状”提供，仅用于技术研究、协议分析与归档兼容性测试。维护者不对因使用本软件产生的任何账号、数据、法律或服务风险承担责任。

## 特性

- **HTTP API**：Go 1.25+ + [Gin](https://github.com/gin-gonic/gin)，按业务领域拆分为 13 个无环垂直分包，覆盖 397 条路由绑定
- **持久化**：PostgreSQL（[GORM](https://gorm.io) + `pgx/v5`），内嵌 79 个 SQL 迁移脚本（`pkg/db/migrations/`）与可串行化事务重试机制
- **线协议**：`application/vnd.msgpack` 5 段式响应流（`faults` / `payload` / `updates` / `deletes` / `effects`），支持 `Lz4Block` / `Lz4BlockArray` 压缩（`pkg/apiwire`）
- **强类型协议与主数据**：强类型枚举、模型、`[Union]` 多态（`IDataObject`、`INotificationObject`），并基于 [`github.com/TeamOpenSirius/MasterGory`](https://github.com/TeamOpenSirius/MasterGory) 实现无锁原子 `MasterDatabase` 热更新
- **实时服务**：基于 [`github.com/TeamOpenSirius/MagicGonion`](https://github.com/TeamOpenSirius/MagicGonion) 的 gRPC + MessagePack StreamingHub（`ICommonHub`、`ICircleHub`、`IMultiLiveHub`）
- **日志与游戏时钟**：[Zap](https://github.com/uber-go/zap) 结构化日志与 JST 游戏日时钟工具（`pkg/core`）
- **可组合扩展**：导出 `pkg/server.App`，支持按需挂载自定义中间件、路由、Hub Filter 与后台任务

## 功能实现状态

图例：
- `✅` 已实现完整持久化业务逻辑
- `🟡` 已实现基础逻辑，边界细节持续完善中

| 功能模块 | 主要接口 / Hub | 状态 | 说明 |
| --- | --- | --- | --- |
| 环境与维护 | `/api/Environment*`, `/api/Maintenance`, `/api/payments/*` | `✅` | 客户端版本、资源/主数据/实时地址、连通性检测、维护与支付接口 |
| 账号与认证 | `/api/Account/*`, `/api/Login` | `✅` | 注册、令牌认证、单活会话轮换、引继、验证码与注销 |
| 用户数据与主页 | `/api/data/master`, `/api/data/user`, `/api/Home/*` | `✅` | MasterData 清单、30 种 Union 全量用户数据快照、新用户初始化、登录奖励与公告 |
| 玩家与资料 | `/api/Player/*`, `/api/Profiles/Edit` | `✅` | 教程状态机、体力恢复、主页 BGM/展示偏好、提示已读与资料编辑 |
| 角色与角色任务 | `/api/Characters/*`, `/api/CharacterBases/*`, `/api/CharacterMissions/*` | `✅` | 经验升级、批量升级、觉醒、才能开花、Sense 强化、服装、星章与角色任务 |
| 海报与饰品 | `/api/Posters/*`, `/api/Accessories/*` | `✅` | 海报升级、突破、技能/剧情解锁、饰品制作、升级、锁定与出售 |
| 编队、课程与持有物 | `/api/Parties/*`, `/api/Lessons/*`, `/api/Items/*`, `/api/Possessions/*`, `/api/Inboxes/*` | `✅` | 编队编辑/复制/TripleCast 编队、课程结算、增益道具、收藏贴纸与礼物箱领取 |
| Live 演出 | `/api/Lives/*` | `✅` | 单人/奖励/演唱会/幽灵/组曲开演、`FinishAndValidate` 结算打分、时序事件、奖励与排行 |
| 竞技玩法模式 | `/api/Auditions/*`, `/api/Leagues/*`, `/api/TripleCast/*`, `/api/MultiRooms/*` | `✅` | 试镜、联赛赛季与排行、TripleCast 赛程/演出、定时多人房间 |
| 抽卡与转盘 | `/api/Gachas/*`, `/api/Roulettes/*` | `✅` | 加权抽卡、保底/天井、重抽卡池、自选 UP、卡池阵容、历史记录与转盘 |
| 商店与限时特卖 | `/api/Shops/*`, `/api/FlashSale/*` | `✅` | 商店刷新/兑换、星石商店购买、乐谱兑换、常驻兑换与限时特卖 |
| 活动与任务 | `/api/Events/*`, `/api/NoneStoryEvents/*`, `/api/Missions/*` | `✅` | 剧情/非剧情活动、排行、Dugong Run、每日/每周/新手/聚合任务引擎 |
| 剧情与漫画 | `/api/Episodes/*`, `/api/Comics/*` | `✅` | 剧情详情（支持可选剧情资源索引）、阅读/全部阅读奖励与四格漫画 |
| 剧团与好友 | `/api/Circles/*`, `/api/Friends/*`, `/api/FriendInvitation/*`, `/api/ReceivedRequest/*`, `/api/SendingRequest/*` | `✅` | 剧团创建/检索/成员/应援/剧场、好友申请、拉黑、收藏与好友邀请任务 |
| 摄影与相册 | `/api/Photo/*`, `/api/Photos/*`, `/photo/*` | `✅` | 摄影生成、相册预设、相框/槽位、收藏与静态图片资源分发 |
| 实时 Hub | `ICommonHub` (2), `ICircleHub` (7), `IMultiLiveHub` (22) | `✅` | 鉴权 StreamingHub：在线状态、持久化剧团聊天/动态日志、多人演出房间与同步 |

## 目录结构

```text
.
├── cmd/server/           # 独立服务端入口
├── docs/                 # 技术文档
├── pkg/                  # 导出的可复用核心包
│   ├── apiwire/          # 5 段式 MessagePack 编码、请求解析、LZ4
│   ├── auth/             # 会话鉴权中间件与 Principal 辅助
│   ├── config/           # 核心 YAML 配置（服务、数据库、MasterData、剧情索引）
│   ├── core/             # Zap 日志、JST 游戏时钟与线协议时间工具
│   ├── db/               # PostgreSQL GORM 连接、事务/ID 分配器与 79 个内嵌 SQL 迁移
│   ├── masterdata/       # 基于 MasterGory 的无锁 MasterDatabase 存储
│   ├── model/            # 共享 GORM 持久化模型
│   ├── protocol/         # 协议 MessagePack 模型、枚举、Union、MasterDatabase、Hub 常量
│   └── server/           # 可组合 App 运行时（HTTP + MagicGonion + 垂直领域路由装配）
└── internal/             # 按领域垂直分包的业务实现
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

## 环境要求

- **Go 1.25+**
- **PostgreSQL 14+**（启动时可配合内置 SQL 迁移脚本初始化表结构）
- 需自行准备 `mastermemory.db`（以及可选的剧情场景资源索引 JSON）

## 快速开始

```bash
git clone https://github.com/TeamOpenSirius/OpenSiriusServer.git
cd OpenSiriusServer
go mod download
go build -o opensirius-server ./cmd/server
./opensirius-server -config config.yaml
```

`config.yaml` 示例：

```yaml
server:
  http_addr: ":8080"
  grpc_addr: ":5000"
  mode: "release"

database:
  dsn: "postgres://user:password@127.0.0.1:5432/sirius?sslmode=disable"

masterdata:
  file_path: "data/mastermemory.db"
  version: "1.0.0"
  uri: "mastermemory.db"

episodes:
  index_path: ""

log:
  level: "info"
  format: "console"
```

编译检查：

```bash
go vet ./...
go build ./...
```

## 技术文档

详见 [`docs/README.md`](docs/README.md)：

- [系统架构概览](docs/architecture.md)
- [配置与部署指南](docs/configuration-and-deployment.md)
- [线协议与客户端状态同步](docs/wire-protocol-and-sync.md)
- [数据库设计与迁移说明](docs/database-schema.md)
- [Live 演出与竞技玩法系统](docs/gameplay-lives.md)
- [养成、经济、活动与社交系统](docs/progression-and-economy.md)
- [实时 StreamingHub 协议与房间机制](docs/realtime-hubs.md)

## 参与贡献

欢迎提交 Issue、协议修正、兼容性修复、文档完善与代码重构。在提交任何 PR、Issue 或协议样本前，请务必：

- 删除所有账号凭据、Session Token、JWT、Cookie 等鉴权信息；
- 清除任何可识别真实用户身份的信息；
- 切勿提交私钥、证书、密钥或任何专有/受版权保护的资源文件；
- 切勿提交游戏客户端、`mastermemory.db`、美术/音频素材等受版权保护的内容。

## 开源协议

本项目基于 **GNU General Public License v3.0 (GPLv3)** 协议开源。完整条款见 [LICENSE](LICENSE)。
