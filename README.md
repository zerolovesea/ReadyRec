<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="web/public/ReadyRec-dark.svg">
    <img src="web/public/ReadyRec.svg" width="308" alt="ReadyRec">
  </picture>
</h1>

<p align="center"><strong>让任何团队都能快速搭建自己的推荐系统</strong></p>

<p align="center">
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.25%2B-007D9C?style=flat-square&logo=go&logoColor=white" alt="Go 1.25+"></a>
  <a href="web/package.json"><img src="https://img.shields.io/badge/Node.js-24-417E38?style=flat-square&logo=nodedotjs&logoColor=white" alt="Node.js 24"></a>
  <a href="docs/studio/pytorch.md"><img src="https://img.shields.io/badge/Models_%26_selectors-44-FAC908?style=flat-square" alt="44 models and selectors"></a>
</p>

<p align="center">
  <a href="https://readyrec.work/">官网</a> · <a href="https://readyrec.work/#case">在线体验</a> · <a href="docs/examples/README.md">电影推荐示例</a> · <a href="docs/studio/README.md">文档</a> · <a href="README.en.md">English</a>
</p>

ReadyRec 是一款可视化的推荐系统开发工具。导入一张用户行为表，就可以用自己的数据训练推荐模型，生成每位用户的推荐列表。数据处理、模型训练和发布都可以在浏览器中完成，无需编写代码。

[![ReadyRec 电影推荐示例](docs/examples/demo.png)](docs/examples/README.md)

## 快速开始

[在线体验](https://readyrec.work/#case)使用模拟的独立站商品数据。要用自己的数据，请在本机安装工作台。

### 从 PyPI 安装

使用 Python 3.10+。在 macOS 12+ 或 Linux（glibc 2.17+）的 ARM64 和 x86-64 设备上，可直接安装 [readyrec](https://pypi.org/project/readyrec/)，无需下载源码、安装 Go 或 Node.js。

**使用 pip**，在虚拟环境中安装并启动。

```sh
python3 -m venv .venv
source .venv/bin/activate
pip install readyrec
readyrec
```

**使用 uv**，由 uv 管理独立环境。

```sh
uv tool install readyrec
readyrec
```

`readyrec` 会同时启动工作台和 v3 后端，并自动打开浏览器。第一次使用可导入下方的电影评分样例。本机训练使用 CPU，无需 GPU。项目默认保存在启动目录的 `.readyrec-studio/`。

临时体验可直接运行 `uvx readyrec`。用 `readyrec --help` 查看命令，`readyrec version` 查看版本。旧版 v1/v2 服务改用 `readyrec serve`，备份、刷新和 Spark 作业见[子命令说明](docs/studio/install.md#命令一览)。

### 使用 Docker 或从源码运行

先获取源码并进入仓库根目录。

```sh
git clone https://github.com/zerolovesea/ReadyRec.git
cd ReadyRec
```

**Docker Compose** 无需在宿主机安装 Go 或 Node.js。

```sh
docker compose up --build -d --wait
docker compose exec -T studio readyrec -url
```

打开第二条命令输出的链接。链接仅能使用一次，5 分钟内有效，过期后重新执行第二条命令。运行 `docker compose down` 停止服务，工作区保留在命名卷中。

**从源码运行**需要 [Go 1.25+](go.mod)、Node.js 24 和 npm。运行 `scripts/start-studio.command`，macOS 也可双击启动。要从源码安装命令，可在虚拟环境中执行 `python -m pip install .` 或使用 `uv tool install .`。

[安装与部署指南](docs/studio/install.md)包含离线 wheel、uvx、端口调整、DuckDB 挂载、升级与备份。

## 电影推荐

我们提供了一份[电影评分样例](docs/examples/README.md)，包含 120 位观众对 60 部电影的 2,400 条评分。

在「数据源」中导入 [ratings.csv](docs/examples/ratings.csv)，将 4 星及以上的评分设为喜欢。选择「内容召回」，把每人的推荐数量设为 3。ReadyRec 会根据观众以往喜欢的电影类型和影片热度，为每位观众挑选 3 部尚未评分的电影。

![在模型库中选择内容召回，设置每位观众的推荐数量](docs/examples/model.png)

观众 `U101` 评过的 5 部剧情片，最低也给了 4 星。这次推荐给他的 3 部电影也都是剧情片。本次[导出结果](docs/examples/README.md#导出推荐结果)共 360 条，每位观众 3 条。

## 数据接入与特征工程

支持导入 CSV 和 Excel，读取 MySQL、PostgreSQL、ClickHouse、DuckDB、Flink SQL Gateway 有界表及已授权的 Hive 表。[查看支持的数据源](docs/studio/connections.md)

以电商推荐为例，用户的浏览记录在数据库里，商品分类在 Excel 里。在画布上添加两张表，按商品编号关联，就可以在下方预览每次浏览对应的商品和分类。

![在画布上关联多张表，预览关联后的数据](website/src/screens/02.png)

在「特征工程」中可以按用户统计最近 7 天的浏览次数、平均评分等。保存为特征版本后，不同模型可以复用同一份数据。

## 模型训练与实验对比

ReadyRec 内置热门推荐、内容推荐和物品协同过滤（ItemCF）等算法。可以单独训练一个模型，也可以把几种方法选出的商品合并，重新排序。

也可以从工作台按目标开始。二分类预测正类概率，回归预测数值，聚类和异常检测帮助分析样本。推荐建模可选择 WuKong、STEM、HiNet、HSTU、LLM4Rec 和生成式召回。新模型使用 [GPU 工作器](docs/studio/pytorch.md)，LLM4Rec 还需预置本地权重。

在「实验对比」中勾选多次训练记录，就能在同一张图上查看各个版本的训练曲线。每次实验的参数、评估报告和预测样本都可以回到对应版本查看。

![在实验对比中查看多个模型的训练曲线](website/src/screens/01.png)

[完整模型列表](docs/studio/pytorch.md) · [多模型编排](docs/studio/cascade.md) · [Spark 训练](docs/studio/spark-graph.md) · [PyTorch GPU 训练](docs/studio/contracts/torch-models.md)

## 发布与使用

在模型仓库中批准模型版本后，可以将推荐结果导出为 CSV，供运营团队按用户查看。也可以通过查询接口，按用户编号读取已生成的推荐列表。

本机支持[定时训练](docs/studio/contracts/operations.md)。使用 Spark 批量生成的推荐结果可以写入 Hive，供其他业务系统读取。

[部署与推理](docs/studio/serving.md) · [工作台与旧版运维指南](README.local.md)

<details>
<summary><strong>开发、验证与运维</strong></summary>

[React 工作台](web/) · [Go 服务](cmd/) · [核心实现](internal/) · [Spark 作业](warehouse/) · [官网源码](website/) · [系统架构](docs/studio/architecture.md)

本机工作区默认保存在 `.readyrec-studio/`，个人配置放在 `.rr-private/`。请勿提交工作区、凭据或运行回执。修改源码后，先停止服务，再运行 `RR_REBUILD=1 scripts/start-studio.command`。

| 在仓库根目录运行 | 用途 |
| --- | --- |
| `make studio` | 构建工作台和备份工具 |
| `make check` | 构建、前端单测、静态检查和 Go 竞态测试 |
| `(cd web && npm run test:studio)` | 用 Chrome 和合成数据在隔离工作区验证从创建项目到下载结果的流程 |
| `(cd website && npm ci && npm run pages)` | 构建和检查独立官网 |

数据源标志仅用于标识相应服务，商标归各自权利人所有。参见[图标来源](web/src/studio/marks/README.md)及[官网字体与图标许可](website/public/assets/)。

更多启动选项、集群配置和历史版本操作见[工作台与 v1 / v2 运维指南](README.local.md)。

</details>
