# ReadyRec 工作台与运维指南

## ReadyRec 个人工作台 · v3

[返回项目首页](README.md) · [官网演示](https://readyrec.work/) · [产品与技术设计](docs/studio/README.md) · [运行与备份](docs/studio/contracts/operations.md)

### 启动

在 Python 3.10+ 虚拟环境中执行 `pip install readyrec`，或用 `uv tool install readyrec` 安装。执行 `readyrec` 即可启动工作台及后端。Docker、离线包和子命令见[安装与部署指南](docs/studio/install.md)。

在 macOS 上双击 [start-studio.command](scripts/start-studio.command)，也可在仓库根目录运行以下命令。首次构建需要 [Go](go.mod)、Node.js 和 npm，推荐使用 Node.js 24。

```sh
scripts/start-studio.command
```

启动器在本机回环地址启动服务并打开浏览器，无需令牌。会话过期时重新运行即可。按 Ctrl+C 停止服务。修改源码后需先停服，再运行 `RR_REBUILD=1 scripts/start-studio.command`。

工作区默认保存在 `.readyrec-studio`，请与旧版数据目录分开。运行 `make studio` 构建的 `dist/readyrec` 包含 `backup` 和 `restore` 子命令，详见[计划任务和历史副本](docs/studio/contracts/operations.md)。

### 从数据到发布

新建项目时选择「本地文件」「连接数据库」或「云端与数仓」。体验公开样例时，启动前将 [MovieLens 100K](https://grouplens.org/datasets/movielens/100k/) 原始压缩包放到 `.rr-private/ml-100k.zip`。选择样例并创建项目后，点击「载入 MovieLens」。

在「工作台」查看当前步骤和下一步操作。按 ⌘ K 或 Ctrl+K 可搜索数据源或功能。

1. **数据接入**　在「项目数据源」[添加独立来源](docs/studio/connections.md)。勾选已导入的表，指定主表并配置关联。接着编辑当前画布时，点击「添加表」补入新表。核对主表和字段后点击「确认关联」。
2. **特征工程**　配置标签和处理算子，预览样本切分，保存特征版本。
3. **模型训练**　在「模型开发」选择模型和计算资源，点击模型结构中的节点调整参数。预检通过后提交训练。
4. **实验对比**　比较训练结果，进入「模型仓库」核对评估报告和预测样本，审批本机模型。
5. **部署与推理**　选择已批准的版本，配置离线文件交付或在线查询。完成发布预检、审核和发布后，可在「监控报表」查看运行情况。

点击顶栏「后台任务」或任务数切换关注指标，点击任务名查看详情。用图钉固定运行中的任务，切换页面后仍可跟踪进度。收起详情不会停止任务。

### 计算资源与集群任务

「计算与设置」显示 CPU、Spark / YARN 和 GPU 状态及项目操作记录。定时训练仅支持本机 CPU。数据库 SSH 通道和 Spark 提交端需分别配置。

- **模型训练 → 模型开发** 支持[混合编排](docs/studio/cascade.md)。在画布上连接各阶段，按节点配置 Spark 或 [PyTorch GPU](docs/studio/pytorch.md) 模型。
- **模型训练 → 集群训练与交付** 从授权 Hive 目录或 MovieLens 准备数据，在[集群任务](docs/studio/spark-graph.md)中训练、审批、推理、发布和写表回查。[训练专用快照](docs/studio/pytorch.md#训练专用快照)仅用于训练与评估。
- **旧版模板回放** 从「集群训练与交付 → 模板回放」进入。启动[集群连接器](scripts/connect-studio-spark.command)会提交 YARN 作业并新建两张外部表，仅在获准新建时使用。已有交付请查看原项目核验记录。授权期内可[恢复原连接](scripts/reopen-studio-spark.command)。

`make check` 运行应用构建、前端测试、静态检查和 Go 竞态测试。在 `web` 目录执行 `npm run test:studio` 可用隔离工作区和合成数据验证完整建模流程及明暗主题的按钮悬停对比度，需要本机有 Chrome。官网单独在 `website` 目录执行 `npm run pages`。官网交互演示使用示例数据。

## 旧版 v1 与 v2

ReadyRec 是面向小型数据团队的推荐工作台。一个 Go 进程提供同源 React 控制台、API 和单槽作业执行器。SQLite 保存控制状态，课程批次使用本地 Parquet 分片。无需常驻 Python、Spark 或外部数据库即可运行两条本机流程。

[官网演示](https://readyrec.work/) · [官网开发说明](website/README.md)

官网使用演示数据。实际工作台由 `web/` 构建，沿用官网的标志、字体和明暗主题。推荐总览按当前工作区展示实际反馈、最近构建或名单覆盖，未接入的指标留空。

| 工作区 | 适用任务 | 试用材料 |
| --- | --- | --- |
| v1 小表推荐 | 从物品、兴趣或最近浏览记录查推荐。最多 1 万行/表、4 个场景 | [物品表](docs/reference/examples/related/items.csv) · [四表配方](docs/reference/examples/multi_table/dataset.json) · [API](docs/reference/api/readyrec.openapi.yaml) |
| v2 课程批处理 | 按时间回放 ItemCF、内容和热门基线，独立审批模型和名单，按主体交付 | [三表样例](docs/reference/examples/course_home/) · [登记历史批次](docs/batch.md) · [API](docs/reference/api/batch.openapi.yaml) |
| v2 Spark 批处理 | 受信提交节点提供页面和 API。准备数据、训练、审批、预测、发布、交付逐步确认 | [部署与操作](docs/warehouse.md) · [按日刷新](docs/spark-refresh.md) |

### 启动旧版工作台

安装好命令后，使用 `readyrec serve` 启动 v1/v2 服务。下面演示在仓库根目录从源码构建并运行，需要 Go 工具链、Node.js 24 和 npm。Go 版本由 [go.mod](go.mod) 指定。用 npm 锁文件安装、从两套 OpenAPI 生成前端类型及运行时校验器，再把前端资源嵌入程序。初次构建需要访问依赖源。

```sh
make build
export RR_ADMIN_TOKEN="$(openssl rand -hex 32)"
export RR_SERVICE_TOKEN="$(openssl rand -hex 32)"
printf '%s' "$RR_ADMIN_TOKEN" | pbcopy
./dist/readyrec serve -data .readyrec
```

macOS 的 `pbcopy` 会将本次管理令牌放入剪贴板。也可由部署方从密钥管理器注入令牌，在页面手动输入。勿将令牌放入 URL、共享终端记录或仓库。

打开 [本机工作台](http://127.0.0.1:8080/)，选择“小表推荐 · v1”，粘贴管理令牌登录。上传 [items.csv](docs/reference/examples/related/items.csv)，核对映射后保存数据，点击“生成推荐”。查询 `001` 应得到 `002` 和 `003`。确认完整目录并发布后，停荐 `002`，再次查询应只剩 `003`。关闭服务用 Ctrl+C，重启时指向同一数据目录。

课程演示使用独立目录。使用同一终端的令牌启动，或在另一终端单独设置管理令牌。

```sh
./dist/readyrec serve -protocol 2 -addr 127.0.0.1:8081 -data .readyrec-course \
  -batch-config docs/reference/examples/course_home/task.json
```

打开 [课程工作台](http://127.0.0.1:8081/?protocol=v2)，使用内置模板准备数据并训练实验模型。演示数据不能批准生产或正式交付。正式流程需要登记具备授权、水位和历史证据的批次。不同协议不能共享数据目录。

### 从 Dashboard 写入 Hive

完成 Spark 发布后点击 **Hive 落表**，或从 **运维 → 交付与回执** 进入。选择授权库表和字段映射方案，选分区日期格式、核对场景与条数后确认写入。签收后点击 **查询预览**，复核真实分区及其前 10 行。需要预建外部表并登记目标，见 [Spark SQL 与 Hive 落表](docs/sinks.md#spark-hive)。

在配有站点连接、已获授权的测试库和 MovieLens 100K 的开发机，可使用 [Hive 回放启动器](scripts/start-hive-dashboard.command) 打开一次独立的交互会话。与普通 HDFS 回放分开运行。结束前核对写入回执，按 q 回车清理本次临时表和独立目录。

### 在页面使用 Spark

[按部署说明](docs/warehouse.md)在提交节点准备好受信配置和签收目标，启动内嵌 Dashboard 的程序。通过受管隧道打开 `/?protocol=v2`，使用管理令牌登录。进入 **Spark 任务**，核对数据源和特征后提交数据准备。在训练页选择混合推荐、协同过滤、内容相似或热门推荐，设置 Top K、每类上限和召回参数。逐次提交模型训练、审批和批量推理，核对名单覆盖、预览与完整目录后发布。在交付区确认目标、业务日和交付上限，等待接收回执。展开「任务模板」可命名、导出和重新导入本批配方，外部定时器可用[按日刷新命令](docs/spark-refresh.md)。单人撤回与重新授权从运维页进入，详见[授权与旧批次处理](docs/warehouse.md#consent)。

在已获准的环境中，可使用 [MovieLens 100K](https://grouplens.org/datasets/movielens/100k/) 官方归档及已登记的 SSH 别名、网关环境、JDK、队列启动临时工作区。使用相同的 v2 协议。输入 `q` 结束会话并删除本次临时数据。请先确认作业已结束且交付已对账。

```sh
# 在本机终端设置 RR_SSH、RR_ENV、RR_JAVA_HOME、RR_QUEUE 与 MOVIELENS_ZIP
bash scripts/check_spark_cluster.sh "$MOVIELENS_ZIP" --interactive
```

## 旧版服务配置与运维

| 配置 | 用途 |
| --- | --- |
| `RR_ADMIN_TOKEN` | 必填，管理控制台及管理 API。角色令牌必须互不相同 |
| `RR_SERVICE_TOKEN` | 仅 v1 业务查询。未配置时禁用 |
| `RR_INGEST_TOKEN` | 仅 v1 整表推送、反馈写入。未配置时禁用 |
| `RR_FEEDBACK_SCENES` | 逗号分隔，最多四个场景。须同时配置查询与写入令牌。默认不记录决策 |
| `RR_SUBJECT_EXPORT=true` | 显式允许主体交付。v1 须在物化前开启以保留加密编号映射 |
| `RR_SOURCES`、`RR_PYTHON` | [来源登记、受控数仓投影与可选 CPU 单步训练](docs/sources.md) |
| `RR_SINKS` | [本机、HTTPS、关系库、HDFS 与 Hive 交付](docs/sinks.md) |

数据目录放在专用私有本机卷，含原始数据、控制库、域密钥、分片和交付暂存。目录只允许一个写实例。对外服务应使用同源 HTTPS 代理，限制请求大小、速率和访问范围，禁用共享缓存。凭据与登记文件在仓库外单独挂载。来源重新定义需换连接引用并重启。请定期做[离线备份及拒绝记录恢复演练](docs/backup.md)。

## 开发与验证

```sh
make package      # 统一命令和 SHA-256 校验文件
make package-yarn # Linux amd64 提交端工具、JVM 源码、构建脚本和校验文件
make check        # 类型、ESLint、Vitest、gofmt、依赖校验、go vet、竞态测试
make browser      # 真实 Go 服务、临时 SQLite 和 Chrome，运行两种工作区
make tools worker # 构建统一命令与 JVM 薄 JAR，后者依赖本机 Spark
```

- 在仓库根目录运行 `make graph-check`，检查集群任务记录和 Hive 回查逻辑。
- [外部定时器入口](docs/refresh.md)按业务日分阶段提交 v2 请求，使用固定幂等键。生产模型和名单均须人工审核。
- [Spark 生产与实验](docs/warehouse.md)由受信提交节点执行。提供计划编译、YARN 提交与对账、补桶封存、模型审批、名单发布与回退、HDFS 版本交付和 Spark SQL 的 Hive 分区交付。浏览器不接收集群凭据或提交命令。
- [开发实施手册](docs/reference/implementation.md)和[契约源](docs/reference/)定义接口、迁移和算例。

## 实现边界

Go 小表及本机课程流程可独立运行。Spark 生产模板支持稳定假名、历史维表与到达水位，固定 home 场景，Top K 可选 1–20。Spark 工作区和本机 Go 工作区使用不同的数据目录。一个 Spark 工作区按一个已登记的任务和批次运行，浏览器不能选择任意 SQL、路径或队列。HDFS 支持提交节点直连和挂载卷，Hive JDBC 支持登记投影和追加独立分区，现役分区原子替换尚未接入。语义检索、树模型、FAISS、RecBole 等扩展保留设计与参考算例，未接入在线运行时。未安装的引擎或未经授权的操作会被拒绝。实际生产仍需验证站点权限、目标端撤回、容量和刷新时限。
