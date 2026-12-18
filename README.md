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
  <a href="https://readyrec.work/#case">在线体验</a> · <a href="#用一张表生成推荐名单">动手练习</a> · <a href="#换成自己的业务数据">接入业务数据</a> · <a href="#怎样判断推荐有没有用">检查效果</a> · <a href="README.en.md">English</a>
</p>

[![电影推荐演示，20 位观众各有 3 部推荐，点击体验](docs/examples/demo.png)](https://readyrec.work/#case)

## 先给一位观众挑三部电影

小禾喜欢科幻片。今天打开首页，她会看到哪三部没看过的电影？

[打开电影推荐演示](https://readyrec.work/#case)，不用安装软件，也不用准备数据。第一次按默认选项往下走就好。

1. **告诉系统谁喜欢什么。** 点击「关联三张表」，把观众、电影和评分对上号。保留「4 星及以上」，表示打了 4 星或 5 星就算喜欢。
2. **让系统试着选片。** 依次点击「编排流程」「配置资源」「开始训练」。系统会从过去的评分里找规律，再用留出的评分检查推荐效果。
3. **看看每个人的片单。** 点击「批准此版本」，选「离线文件」，再点「发布并生成片单」。切换观众，看看推荐有什么不同。点击「导出 CSV」就能用表格软件查看全部 **20 人、60 条推荐**。

想看你的选择会怎样改变片单？点「调整方案」，把喜欢的标准改成「仅 5 星」，再看看小禾的第一部电影有没有变化。

## 用一张表生成推荐名单

官网用的是演示数据。接下来在自己的电脑上试一次完整流程。仓库里准备了[一张虚构评分表](docs/examples/ratings.csv)，包含 120 位观众对 60 部电影的 2,400 条评分。每行记录一次评分。

| 观众编号 | 电影编号 | 类型 | 评分 | 评分时间（UTC） |
| --- | --- | --- | ---: | --- |
| U101 | M105 | Drama | 5 | 2025-01-01 00:00 |
| U102 | M135 | Action | 3 | 2025-01-01 01:00 |

### 1. 打开工作台

已安装 ReadyRec 的团队可以直接打开工作台。首次从源码运行需要准备一次开发环境，之后的建模操作都在浏览器里完成。

<details>
<summary><strong>首次安装与启动（可交给技术同事）</strong></summary>

准备 Git、[Go 1.25+](go.mod)、Node.js 24 和 npm。首次构建需要联网，本机 CPU 就够用。

```sh
git clone https://github.com/zerolovesea/ReadyRec.git
cd ReadyRec
scripts/start-studio.command
```

浏览器会自动打开。保持终端运行，结束时按 `Ctrl+C`。下次在项目目录运行 `scripts/start-studio.command`，或在 macOS 双击该脚本，即可回到原工作区。

</details>

### 2. 导入评分表

新建项目「电影推荐」，点击「仅创建项目」。进入「数据源」，选择「本地文件」，打开项目里的 `docs/examples/ratings.csv`。

依次点「核对文件」「确认导入」。预览中应看到 5 列。这张表已经包含电影类型，直接点「确认关联」即可。

### 3. 告诉系统怎样算喜欢

「特征工程」这一步是给表格里的列分配用途。打开「标签与样本」，核对自动识别的设置。

| 页面上的名称 | 本次怎么填 | 它回答的问题 |
| --- | --- | --- |
| 主体编号 | `user_id` | 推荐给谁？ |
| 物品编号 | `movie_id` | 推荐什么？ |
| 物品分组 | `genre` | 哪些电影属于同一类型？ |
| 事件时间 | `timestamp` | 这次评分发生在什么时候？ |
| 标签字段、正例阈值（含） | 二元标签，选 `rating`，填 `4` | 打几星算喜欢？ |

点击「切分」，看看哪些记录用于学习，哪些留给系统自测。保留默认比例，点击「保存版本」，命名为 `movies`，再点「保存并配置模型」。

### 4. 选一种推荐方式

这次想让喜欢科幻片的人多看到科幻片，所以选 **「内容召回」**。这里的「召回」就是从片库里挑出候选电影。系统会参考每个人喜欢的类型和电影的受欢迎程度。

在「模型开发」中选择「本机 CPU」，将「返回数量 Top K」填为 **3**，表示每人最多推荐 3 部。其余设置保持默认，点「训练预检」，通过后点「开始训练」。

![左侧选择内容召回，右下角将返回数量设为 3，右上角点击训练预检](docs/examples/model.png)

### 5. 下载名单，核对第一位观众

1. 回到「工作台」，点「查看并审批」。检查预测样本后点「批准模型」，填写审核意见并确认。
2. 回到「工作台」，点「编排部署方案」，选择「离线文件」。点「发布预检」和「核对与发布」，依次提交审核、批准发布、确认发布。
3. 点「交付文件」，确认交付后下载 `predictions.csv`。用表格软件筛选 `query_key` 为 `U101` 的行，按 `rank` 从小到大排列。

用上面的样例和设置实测，文件共 **360 条推荐**。下面是第一位观众的结果，只列出最常用的三列。

| 推荐给谁 `query_key` | 推荐哪部电影 `item_id` | 展示顺序 `rank` |
| --- | --- | ---: |
| U101 | M113 | 1 |
| U101 | M153 | 2 |
| U101 | M129 | 3 |

把电影编号和片库里的片名、封面对应起来，就有了首页「猜你喜欢」的展示顺序。要在产品里自动展示，还需要让应用读取这份文件，或[接入本机查询接口](docs/studio/serving.md)读取已生成的结果。

## 换成自己的业务数据

先选一个推荐位置和一个你希望用户做出的动作。沿用上面的流程，把电影评分换成自己的记录。

| 推荐位置 | 推荐给谁 | 推荐什么 | 如何定义喜欢 |
| --- | --- | --- | --- |
| 商城首页 | 会员 | 同类商品 | 浏览后收藏记 1，未收藏记 0 |
| 学习中心 | 学员 | 下一门课 | 试听后报名记 1，未报名记 0 |
| 文章末尾 | 读者 | 相关阅读 | 阅读进度达到 80% 记 1，否则记 0 |

用 CSV 或 Excel 准备一行一次行为的记录，保留用户编号、内容编号、类别、时间和结果。**用 0 和 1 表示结果时，正例阈值改为 1。** 给用户留出足够的操作时间，再判断是否收藏或报名。只有成交记录时，先补充实际浏览过但未成交的记录，别把没见过的商品都算成不喜欢。

如果类别在另一张商品表里，把浏览记录设为主表，用商品编号关联商品表。检查未匹配的编号和行数变化，避免一条浏览记录被重复计算。[查看文件、数据库和云端接入方法](docs/studio/connections.md)

## 怎样判断推荐有没有用

- **先看名单。** 抽查几位兴趣不同的用户。有没有重复、已看过或已下架的内容？有人拿不到推荐时，检查可选内容是否足够、编号是否匹配。
- **再和热门榜比。** 用同一份数据和相同的推荐数量再跑一次「热门召回」。在「实验对比」里看命中率（HR），比较哪种方法让更多人至少命中一部后来给了高分的电影。
- **最后看业务结果。** 先让一小部分用户试用，和原有方案对照，观察收藏率、报名率或读完率。片单覆盖了所有人，只说明人人拿到了推荐。

<details>
<summary><strong>需要更多模型、定时运行或集群处理？</strong></summary>

- [模型库](docs/studio/pytorch.md)列出 38 项模型与特征筛选器。[本机训练指南](docs/studio/contracts/training.md)介绍 MovieLens、不同算法和评估指标。
- [运行与备份](docs/studio/contracts/operations.md)介绍本机 CPU 定时训练和历史副本。
- [混合编排](docs/studio/cascade.md) · [Spark 与 Hive 交付](docs/studio/spark-graph.md) · [PyTorch GPU](docs/studio/contracts/torch-models.md) · [技术文档](docs/studio/README.md)

</details>

<details>
<summary><strong>开发、验证与运维</strong></summary>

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

</details>
