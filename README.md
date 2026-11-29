# MTGNissa

## 项目介绍

MTGNissa 是一个面向个人部署的万智牌管理 Web 服务。

服务采用 Go HTTP 服务和双 MySQL 数据源，支持个人数据库自动迁移，以及从固定目录全量加载卡牌数据。Card DB 在日常业务中只读，显式启用的数据加载功能可以全量替换其固定白名单表；App DB 保存收藏、愿望单、卡组和操作日志。

## 构建

在仓库根目录执行：

```powershell
cd web
corepack pnpm install --frozen-lockfile
cd ..
node scripts/build.mjs
```

构建产物输出到 `bin/`。

如需打包 Docker 镜像并导出离线包，在仓库根目录执行，将 `<version>` 替换为实际版本号：

```powershell
docker build --platform linux/amd64 -t mtgnissa:<version> .
docker save -o mtgnissa-<version>-linux-amd64.tar mtgnissa:<version>
```

镜像构建会自动完成前后端打包，无需先构建可执行文件。将离线包上传到服务器后，执行 `docker load -i mtgnissa-<version>-linux-amd64.tar` 导入。

## 部署

将 [`config.example.yaml`](config.example.yaml) 保存为宿主机挂载目录下的 `conf/mtgnissa.yaml`，容器默认读取 `/data/conf/mtgnissa.yaml`。

启动容器时，将一个宿主机目录整体挂载到 `/data`。配置目录和文件需提前准备并允许容器读取；其他目录由容器创建。挂载目录结构如下：

```text
data/
├── conf/
│   └── mtgnissa.yaml    # 配置文件
├── card-data/           # 卡牌导入文件
├── exports/             # 预留导出目录
└── logs/                # 初始化失败等文件日志
```

宿主机目录位置和映射端口在启动容器时指定，容器默认监听 `8080`。普通运行日志通过容器日志查看。

配置中的特有参数：

| 参数 | 作用 |
| --- | --- |
| `app.display_name` | 页面显示的卡牌库名称 |
| `app.timezone` | 页面时间和操作日志日期统计使用的时区 |
| `http.cursor_page_size` | 游标列表的每页数量 |
| `log.dir` | 初始化等文件日志目录 |
| `card_images.mtgch_enabled` | 启用 MTGCH 卡图来源，默认关闭 |
| `card_data.dir` | 卡牌导入文件所在目录 |
| `card_data.load_enabled` | 允许执行卡牌数据加载，默认关闭 |
| `databases.card` | 卡牌数据库连接配置 |
| `databases.app` | 个人数据库连接配置 |

## 接口说明

本节说明健康检查与卡牌数据加载入口。具体业务接口统一见 [API 契约](docs/api-contract.md)。

### 健康检查

```text
GET /health/live
GET /health/ready
```

### 卡牌数据加载

启动全量加载任务：

```http
POST /api/v1/card_data/load
Content-Type: application/json

{"confirmation":"LOAD_CARD_DATA"}
```

成功返回 `202` 和任务 ID；同一时间已有任务时返回 `409`。任务状态可通过以下接口查询：

```http
GET /api/v1/card_data/load/{task_id}
```

卡牌加载是维护接口，只操作 Card DB，不写入个人数据库，也不计入用户操作日志。粗检边界、原子换表和安全限制见功能需求文档。

## 本地调试

配置好数据库连接后，在仓库根目录启动后端（`config.yaml` 替换为实际配置文件路径）：

```powershell
go run ./cmd/server -config config.yaml
```

另开终端启动前端：

```powershell
cd web
corepack pnpm dev
```

访问 `http://127.0.0.1:5173`，默认代理到后端 `http://127.0.0.1:8080`。

整包调试时，运行 `.\bin\mtgnissa.exe -config config.yaml`，按实际监听地址访问。

## 文档索引

- [功能需求](docs/requirements.md)：页面行为、查询规则、卡组规则、日志规则和卡牌数据加载要求。
- [API 契约](docs/api-contract.md)：接口路径、请求参数、响应 DTO、错误码、分页与服务端排序约定。
- [OpenAPI 3.1](docs/openapi.json)：机器可读的业务接口契约及前端类型生成输入。
- [前端开发](web/README.md)：本地启动、接口代理、类型生成、页面路由、测试和构建命令。
- [搜索语法支持矩阵](docs/search-syntax-support.md)：首版必须实现的查询关键字、别名、比较符和值域。
- [技术架构设计](docs/architecture.md)：系统边界、技术选型、生命周期、配置与部署约束。
- [卡牌数据字典](docs/card-data-dictionary.md)：原始卡牌文件、字段含义、关联关系和 Card DB 物理模型。
- [个人数据库设计](docs/app-data-schema.md)：App DB 表结构、索引、一致性规则和迁移落地方式。
- [原型与页面说明](design/README.md)：原型文件入口、页面说明索引及统一交互约定。

## 数据来源

- `AllPrintings.json`：[MTGJSON](https://mtgjson.com/)
- `oracle-tags.jsonl`：[Scryfall Bulk Data API](https://scryfall.com/docs/api/bulk-data)
- `scryfall_card.json` 及其他 `zhs_*` 数据：[HeliumOctahelide/magic-cards-zhs](https://github.com/HeliumOctahelide/magic-cards-zhs)
