<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="web/public/ReadyRec-dark.svg">
    <img src="web/public/ReadyRec.svg" width="308" alt="ReadyRec">
  </picture>
</h1>

<p align="center">
  <strong>让任何团队都能快速搭建自己的推荐系统</strong><br>
  无需写代码。导入业务数据，选好模型，就能为每位用户生成个性化推荐。
</p>

<p align="center">
  <a href="https://readyrec.work/#case">在线演示</a> · <a href="#快速开始">快速开始</a> · <a href="#电影推荐实验">电影推荐实验</a> · <a href="#模型与计算资源">模型与计算资源</a> · <a href="docs/studio/README.md">技术文档</a> · <a href="README.en.md">English</a>
</p>

![在模型画布上展开双塔召回模型，查看用户塔、物品塔和训练参数](website/src/screens/03.png)

## 快速开始

想先看看工作台怎么用？[打开交互演示](https://readyrec.work/#case)，用虚构的电影数据浏览建模流程。要训练自己的模型，请在本机启动 ReadyRec。**本机 CPU 就能跑通第一个推荐实验**，无需配置 Spark、GPU 或外部数据库。

准备 Git、[Go 1.25+](go.mod)、Node.js 24 和 npm。首次构建需要联网下载依赖。

```sh
git clone https://github.com/zerolovesea/ReadyRec.git
cd ReadyRec
scripts/start-studio.command
```

启动后浏览器会自动打开本机工作台。按 `Ctrl+C` 停止服务。再次运行启动脚本即可继续使用原工作区。

## 电影推荐实验

**给每位观众推荐 10 部没看过的电影，按全站热度选，还是参考他们喜欢的电影？** 用同一份评分记录分别训练热门召回和 ItemCF，就能比较两种方法。

### 1. 关联评分、观众与电影

按 [MovieLens 100K 使用条款](https://grouplens.org/datasets/movielens/100k/) 下载原始压缩包。先停止服务，再从仓库根目录运行以下命令，将路径换成你的文件位置。

```sh
scripts/start-studio.command -movies "$HOME/Downloads/ml-100k.zip"
```

新建项目，选择「公开样例」并点击「载入 MovieLens」。以评分表为主表，核对用户和电影的关联键。确认关联前，先看匹配率和行数变化，检查是否有评分丢失或重复。

![官网示例数据中的评分表分别通过观众编号和电影编号关联两张表，右侧显示匹配率和行数变化](website/src/screens/02.png)

### 2. 固定特征版本，训练两个模型

在「特征工程」中将 `user_id` 设为主体、`movie_id` 设为物品、`timestamp` 设为事件时间。将 `rating` **大于等于 4 星**的评分标为正例，检查数据切分并保存版本。

进入「模型开发」，选择本机 CPU，设定 Top K 为 10。先选「热门召回」，点击「训练预检」和「开始训练」。再用同一个特征版本和相同的 Top K 训练「ItemCF 协同」。[查看训练步骤与指标定义](docs/studio/contracts/training.md)

### 3. 比较效果，检查推荐名单

在「实验对比」中选中两次运行。先看 **Recall**，比较两份名单各自找回了多少测试集里的目标电影。再看 **NDCG**，判断命中的电影是否排在前面。最后看 **Coverage**，检查所有人的名单合起来覆盖了多少电影。

![实验对比界面示例，叠加展示 MLP、FM 和逻辑回归的损失、AUC 等训练曲线](website/src/screens/01.png)

在「模型仓库」核对评估报告和预测样本，批准选定版本。进入「部署与推理」，选择离线文件，完成预检、审核和发布后下载名单，核对交付回执。也可以通过本机接口查询已保存的预测结果。[查看发布与推理说明](docs/studio/serving.md)

## 模型与计算资源

[模型库](docs/studio/pytorch.md)收录 **38 项模型与特征筛选器**。点击画布节点即可更换算法，工作台会根据特征、设备和权限检查能否运行。

| 运行环境 | 数量 | 代表算法与用途 |
| --- | ---: | --- |
| [本机 CPU](docs/studio/contracts/training.md) 或 [Spark CPU](docs/studio/contracts/spark-models.md) | 15 | 热门、内容、ItemCF、多路融合、LR / FM 精排、随机森林、K-Means、孤立森林、特征筛选 |
| [仅 Spark CPU](docs/studio/spark-graph.md) | 2 | MLP、多路召回 + DNN 精排 |
| [Spark + PyTorch 单卡 GPU](docs/studio/contracts/torch-models.md) | 21 | 双塔、SASRec、DeepFM、DIN、MMoE、PLE 等召回、排序和多目标模型 |

- **接入自己的数据**　导入 CSV、Excel，直连 MySQL、PostgreSQL，或通过 SSH 通道访问数据库。[云端数据与连接配置](docs/studio/connections.md)
- **组合推荐模型**　在同一张画布上连接多路召回、融合、粗排、精排和重排。各节点依次训练，整图审批后按连线传递候选。[混合编排](docs/studio/cascade.md)
- **交付集群结果**　配置 Spark / YARN 后提交批量推理，写入授权的 Hive 表并用 SQL 回查。集群任务会消耗计算资源，提交前请核对队列与写入目标。[集群操作](docs/studio/spark-graph.md)

## 开发与验证

<p align="center">
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.25%2B-007D9C?style=flat-square&logo=go&logoColor=white" alt="Go 1.25+"></a>
  <a href="web/package.json"><img src="https://img.shields.io/badge/Node.js-24-417E38?style=flat-square&logo=nodedotjs&logoColor=white" alt="Node.js 24"></a>
  <a href="docs/studio/pytorch.md"><img src="https://img.shields.io/badge/Models_%26_selectors-38-FAC908?style=flat-square" alt="38 models and selectors"></a>
</p>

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
