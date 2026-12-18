# ReadyRec

用一张交互画布关联数据表，设置模型节点，查看训练曲线，把审核通过的结果交付为文件或提供给查询接口。

[体验官网](https://zerolovesea.github.io/ReadyRec/) · [接入数据](docs/studio/connections.md) · [模型与训练](docs/studio/contracts/training.md) · [部署与推理](docs/studio/serving.md) · [English](#english)

![在 ReadyRec 画布上将虚构的电影评分关联到观众和影片](website/src/screens/02.png)

## 在本机运行

需要 Git、Go 1.25 或更高版本（工具链见 [go.mod](go.mod)）、Node.js 24 和 npm。首次构建需要联网下载依赖。

```sh
git clone https://github.com/zerolovesea/ReadyRec.git
cd ReadyRec
scripts/start-studio.command
```

启动器会在本机回环地址启动服务并打开浏览器。按 Ctrl+C 停止。修改源码后，用 `RR_REBUILD=1 scripts/start-studio.command` 重新构建。也可以用 `make studio` 构建工作台和备份工具。

## 第一次建模

1. 创建项目。在「数据源」中添加 CSV、Excel、数据库表或云端数据。可单独保存多张表，选择其中几张并指定主表，再配置关联。详情见[数据与关联](docs/studio/data.md)。
2. 打开「特征工程」，指定标签、选择字段和变换，检查训练集、验证集和测试集的划分，保存版本。
3. 进入「模型训练」，点击模型节点设置参数。选择本机 CPU，运行预检后启动训练。训练期间可以在顶栏查看进度。
4. 在「实验对比」比较指标并检查日志。在「模型仓库」检查版本和评估结果，通过审批后进入「部署与推理」。
5. 首次尝试可选离线文件，按页面指引预检、审核、发布、交付并核对回执。本机在线接口查询已封存的预测结果。不同运行环境的能力和限制见[发布与推理](docs/studio/serving.md)。

官网演示使用虚构电影数据。实际训练在本机或自己配置的计算环境执行。公开仓库不含实际工作区、连接凭据、业务数据、私有规则或部署结果。

## 可选资源

- MySQL、PostgreSQL 可以直接连接或使用 SSH 通道。云托管数据库、BigQuery 和对象存储的读取范围见[数据接入说明](docs/studio/connections.md)。
- Hive 是数据源。工作台可经 SSH 提交服务器访问 Spark / YARN 集群。[集群配置](docs/studio/contracts/operations.md) · [Spark 任务](docs/studio/spark-graph.md) · [混合编排](docs/studio/cascade.md) · [PyTorch GPU](docs/studio/pytorch.md)
- 本机工作区默认存放在 `.readyrec-studio/`，个人配置放在 `.rr-private/`。请勿将工作区、连接密钥或运行回执提交到仓库。集群作业会消耗计算资源，写表前请核对目标和授权。

## 开发与验证

| 路径 | 内容 |
| --- | --- |
| [web](web/) | React、TypeScript 工作台及浏览器测试 |
| [cmd](cmd/) 和 [internal](internal/) | Go 服务、SQLite 工作区、数据处理与作业执行 |
| [warehouse](warehouse/) | Spark 作业与执行支持 |
| [website](website/) | 独立静态官网和 GitHub Pages 构建说明 |
| [docs/studio](docs/studio/) | 操作指南、设计说明和接口契约 |

在仓库根目录运行 `make check` 进行构建、前端单测、静态检查和 Go 竞态测试。已安装 Chrome 时，可运行 `cd web && npm run test:studio`，在隔离目录中用合成数据测试从建项目到下载结果的完整流程。官网单独运行 `cd website && npm ci && npm run pages`。

数据源标志仅用于标识相应服务，来源见[图标说明](web/src/studio/marks/README.md)。官网使用的字体和图标许可随 [assets](website/public/assets/) 提供。商标属于各自权利人。

## English

ReadyRec is a local-first visual workbench for recommendation and machine learning. Connect tables, version features, configure model nodes, compare experiments, and review predictions before delivery. Run `scripts/start-studio.command` from the repository root with Go and Node.js installed. Local CPU training needs no cluster. Spark, Hive, cloud sources and PyTorch require separate configuration.

The [website](https://zerolovesea.github.io/ReadyRec/) is a static interactive demo with fictional movie data. It does not host the workbench or receive your datasets.
