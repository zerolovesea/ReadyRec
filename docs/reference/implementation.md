# ReadyRec 开发实施手册

依据产品与技术设计 v0.18，适配 [v1 小表](api/readyrec.openapi.yaml) 和 [v2 批处理](api/batch.openapi.yaml) 的 HTTP 0.16.0、SQLite 结构 4、Spark 作业格式 1。本文把业务动作拆成开发任务与测试，可独立于现场资料使用。除标有可运行命令的参考算例外，下文描述待建应用。技术选择和容量数字分别是实施决策与验收目标。

**建议第一版只交付一条能长期用的路径。** 运营上传完整目录，确认上架条件，查一个编号，看到推荐理由，发布后能导出或接入业务查询，出了问题立即停荐。多表沿用同一页面。已有数仓且首要目标是每日名单的团队可在共用底座完成后并行做分片和 ItemCF，不必等齐所有连接器或训练框架。

[选型与边界](#architecture) · [任务页和接口](#console) · [接入与特征](#data) · [推荐与验证](#ranking) · [发布与恢复](#control) · [集群实现](#cluster) · [交付和反馈](#delivery) · [迭代与验收](#plan)

<a id="architecture"></a>
## 1　先决定一次交付需要什么

| 业务要求 | 选择与产物 | 暂缺条件时怎样处理 |
|---|---|---|
| 只有物品表，详情页需要“看了这个还可以看什么” | v1。物品键 → 相关物品池。按标题、栏目或标签给理由 | 没有匹配列只保存。只有业务分不能产生相关性 |
| 有用户兴趣，按人出名单 | v1。归集兴趣 → 和目录标签匹配 → 获准导出。临时兴趣可以只查询 | 无目录先整理兴趣。主体无法稳定识别时只开放内容入口 |
| 有匿名正反馈，预测下一条 | v1。先上转移计数和内容补位。数据能切分再比较单步模型 | 无会话或顺序不可靠，保留内容版 |
| 有获准主体、课程和行为历史，每天交付名单 | v2。按时点加工 → 实验 → 生产拟合与批准 → 当日批推 → 人审 → 目标回执 | 当前表只能演示。生产要有历史版本、到达证据、授权和各源水位 |
| 有成熟曝光，想改善排序 | 在隔离实验中以相同召回集比较规则和 LR。收益可靠后再扩发布协议 | 没有曝光就看下一项命中、覆盖和空结果。不展示模拟点击率 |

一个工作区只用一种发布协议，同一业务域可有多个场景。v2 当前只生产 `next_unseen_study` 名单。大目录相似推荐、实时用户画像、任意主体评分没有现成 v2 生产入口。v1 超限先按业务范围裁剪，不能直接改接口前缀。切代时停用旧实例，备份并保留撤回记录，在新目录按新协议重建，核对后手工启用。

### 1.1　具体依赖和切换成本

| 决定 | 选用与落点 | 原因、代价和升级信号 |
|---|---|---|
| 应用 | Go 语言级别至少 1.22，构建时锁定实际工具链。标准库 ServeMux、context、slog、embed。一个进程，一个重作业槽 | 一个二进制可离线交付，发布、查询共用规则。占槽时返回 BUSY，控制命令仍可执行。窗口长期不够先找慢阶段 |
| 管理端 | React + TypeScript strict、Vite、openapi-typescript、原生 fetch、useReducer。测试用 Vitest、Testing Library、Playwright | 页面围绕一个任务，表单数组直接表达步骤。静态资源嵌入同源应用。大表只展示统计和分页，浏览器不排全量名单 |
| 控制库 | database/sql + modernc.org/sqlite，WAL，本地卷，一写至多四读。发行时检查运行库达到项目基线 3.51.3 | 指针、拒绝记录、决策可以原子提交。单实例故障靠恢复，集群仅扩数据计算。若实测写排队影响查询且压缩事务无效，再评估独立事务库 |
| 数据 | CSV/TXT 用 encoding/csv，XLSX 用 Excelize 流式接口，标题用 x/text 规范化。v2 本机分片优先 parquet-go/parquet-go，JVM 用 Spark SQL Parquet | CSV 便于排查，Excel 编号显式文本，批数据按列裁剪。先做 Go/JVM 往返测试，空值、微秒和嵌套列不一致时停用混合执行 |
| 规则和学习 | Lite 纯 Go 倒排、有界堆、转移计数、ItemCF。按需安装独立的 LightGBM CLI 或 Python 3.12 + PyTorch 子进程 | 简单方案可复算。训练依赖与应用分开升级，代价是文件协议和重载校验。先证明基线不足再选模型 |
| 集群和定时 | 复用已有 Spark SQL、Scala 作业包、YARN 与上游调度器。按环境锁 Spark、Scala 二进制版本、JDK、Hadoop 和 JDBC | 训练与预测按阶段提交。保留一份审批和交付记录。没有集群的团队无需安装 JVM，按日全量足够时不做流式增量 |
| 查询 | v1 读本地预计算池，内存只建有界只读索引。v2 消费版本化名单 | 热路径没有训练 RPC。实测索引不够快再比较缓存或近似检索。缓存键须含版本，返回前仍复核资格 |

技术依赖跟随第一个真实使用方引入。Lite 不要求 Redis、Kafka、向量数据库、在线特征库、Python 或 Kubernetes。若业务要求秒级库存或即时授权，接入方在展示前查权威状态，无法核实就隐藏该位置。

### 1.2　调用方向与所有权

```mermaid
flowchart LR
  UI[任务页] --> HTTP[httpapi]
  B[业务后端] --> HTTP
  HTTP --> APP[app 用例]
  T[已有定时器] --> HTTP
  APP --> CTRL[store 控制事务]
  APP --> JOB[jobs 单槽]
  JOB --> LOC[source → dataset → engine]
  JOB --> REM[warehouse → Spark]
  LOC --> VERIFY[app 校验与封存]
  REM --> VERIFY
  VERIFY --> CTRL
  APP --> READ[serving 最终筛选]
  CTRL --> VIEW[只读快照]
  VIEW --> READ
  READ --> OUT[查询或导出]
  APP --> SINK[sink 暂存与对账]
  VIEW --> SINK
  APP --> FB[feedback 归因]
  FB --> CTRL
```

图中箭头表示运行时数据或调用。Go 编译依赖由 `cmd/readyrec` 装配。app 持有事务范围和作业函数，jobs 只负责运行、限额和收尾。以下为拟建文件，路径省略 `internal/`。以普通函数起步，跨驱动才引入接口。

| 入口文件与用例 | 输入 → 输出 | 谁负责最后一步 |
|---|---|---|
| `httpapi/routes.go`、`app/prepare.go` | 受权 Actor、已校验 DTO → 受理号或同步错误 | httpapi 映射错误，app 登记幂等和依赖，禁止从请求体取 actor |
| `source/reader.go`、`dataset/compile.go` | Describe 的列定义、角色与算子 → 强类型投影、依赖、预算和检查项 | 编译器拒绝循环、越权和粒度错。reader 只读，app 负责关闭 |
| `dataset/materialize.go`、`store/datasets.go` | 有界行批 → 规范行或分片、质量数字、摘要 | store 写临时结果，app 核齐后 seal。profile、preview 永不供构建读取 |
| `engine/samples.go`、`engine/fit.go`、`model/registry.go` | 截止时点、特征签名、实现描述 → 样本、冻结转换器、模型包和报告 | 评估器独享答案。app 决定能否进入审批 |
| `engine/recall.go`、`engine/merge.go`、`app/score/score.go` | 模型或规则、当日快照、场景 → 每键候选及覆盖 | 每路保证自身全序。app 校验所有场景再切 ready |
| `serving/resolve.go`、`app/live.go` | 策略池、目录、拒绝集、显式时钟 → 合法结果、管理解释 | serving 无 I/O。app 取视图、复核代次和权限。只有 live 用例切指针 |
| `app/deliver.go`、`sink/`、`feedback/` | 已审核版本 → 长表与回执，或已记录决策 → 展示归因 | 适配器只提交指定交付。app 核回执。feedback 与决策共用控制库 |
| `jobs/slot.go`、`warehouse/attempt.go` | 作业回调、限额、执行位置 → 终态或待核实尝试 | jobs 限制本地资源，warehouse 管远端句柄，app 选择恢复动作 |

禁止在领域包引用 SQL、HTTP 或全局时钟。跨层传 `DatasetID / ModelID / BuildID / DeliveryID` 等具名类型。跨语言只传冻结清单与受控文件。可变工作区、不可变数据快照、可复用权重、可替换名单、外部签收各自有主键。

<a id="console"></a>
## 2　从业务动作到 HTTP

### 2.1　一个页面，两条操作路径

首页同时呈现“正在使用”和“待审核”，显示有效期和目标回执。停荐、暂停始终独立于后台进度。空工作区先问“你要给谁推荐什么”。只显示可用目标，禁用项旁给出缺少的列或权限。训练参数、执行器与调度预设放进高级区。

| 页面状态 | 取值与可操作条件 | 下一步或修复 |
|---|---|---|
| 选表 | 显式上传 `kind=table`，默认 kind 实为 catalog。显示 Import.columns 的缺失、重复与建议，table 不返回内容样例 | 用户确认文本 ID、状态值、采集时点与截止。未知状态给出行列，保留其他映射 |
| 选依据 | 有标题先相关标题、再同栏目。兴趣模板要选两侧标签。行为模板先用计数。没有额外条件时隐藏训练 | 预演显示“抽样”或“完整核对”。物化成功才允许新建构建 |
| 看样例 | 先显示样例编号与少给条数。v1 使用 `reason_codes` 定位问题，`details` 只读。v2 使用 List.items 和 reasons | 例“001 只找到两条，002 标题相近，003 同栏目”。区分空兴趣、无命中、已过滤。公开端不暴露主体存在性 |
| 审核 | 仅对 workspace.publishable_id 显示发布动作，核对各场景、全量目录、最新代次和摘要。比较前后均按同一查询键 | 409 后重新加载差异并取消勾选。发布成功但 enabled=false 显示“版本已切换，仍暂停” |
| 交付 | 只选有权的目标、日期、场景、K 和模式。区分“已发布”“发送中”“待核实”“接收方已确认” | unknown 提供刷新和回执号，禁用重复提交。已下载文件按登记范围通知作废 |

v2 将选表展开成“创建、数据、特征、样本、模型、评估、推荐、交付”。用户优先确认“学习过怎么算”“多久内不再推”“每类最多几门”“交给哪个系统”。模板默认正向为 study 或 complete，近 90 天已学排除，每类至多 5 条，最多 20 条。改动后用下表精确清除页面引用，后台历史保留供审计。

| 修改 | 丢弃当前草稿关联 | 可以继续复用 |
|---|---|---|
| 换输入批次 | 数据与所有后续预览 | 已批准模型须由后端重验签名和授权，跨日重算历史 |
| 改粒度、字段含义、窗口、正向定义 | 数据、样本、模型、名单及审核确认 | 仍有效且允许重新读取的原始来源 |
| 改 v2 召回配置、权重或组限 | 计划、审批、名单和确认 | 数据。仅策略变化可引用已验证的原权重，新策略包单独审批 |
| 只改 K | v2 预测与发布确认。若只是交付更小 K 则只重建交付请求 | 已批模型。交付不超过已构建 K 和目标上限 |
| 切换查看场景、输入另一个预览键 | 清空旧预览，终止旧 fetch | 已封存的数据、模型、名单 |
| 改目标或业务日期 | 原交付确认 | 满足该日约束的已发布版本。不能拿旧批次冒充新日期 |

### 2.2　接口分派表

以下按两份 OpenAPI 的 operationId 分派。前端分别生成 `web/src/api/v1.ts` 与 `v2.ts`，按版本导入，避免同名 createBuild 等相互覆盖。v1 的 recommend 用 ServiceToken，pushTable、ingestFeedback 用限定范围的 IngestToken，其余及 v2 用 AdminToken。授权检查早于幂等读取。

| 协议与操作 | 调用、持久化和关键检查 |
|---|---|
| v1 `getWorkspace` `listSources` `listModels` `listSinks` | 首页及发现。仅列已授权逻辑资源，按游标取源。v2 只复用后三个发现操作。模型区分已登记、自检通过、当前数据可用 |
| v1 `importCatalog` `pushTable` | 文件或整表 → uploads，201。表推送必须带幂等键。上传超时先从 pending_tables 核对，无法确定由用户选择，禁止据文件名自动复用 |
| v1 `prepareDataset` `getDataset` `cancelDataset` | POST datasets → 202，GET Dataset.spec/report。取消受理 202 后继续查终态 |
| v1 `createBuild` `getBuild` `cancelBuild` | POST builds → 202。新界面只发 dataset_id、strategy、可选 scenes。兼容 import_id 和 source_build_id 在 app 转为同一准备流。取消响应 200，按 status 判断 |
| v1 `previewBuild` `recommend` `exportLive` | 预览分标签试算和版本预览。正式查询与导出共用 Resolve。只有正式请求可记 decisions，下载另写 downloads |
| v1 `changeLive` `setBlocked` | PUT live 或 blocks，要求 expected_generation。发布额外要求 confirmed_catalog_digest |
| v1 `createDelivery` `getDelivery` `ingestFeedback` | 交付异步入账。展示事件同步整批去重，返回 accepted、duplicates |
| v2 `workspace` `createDataset` `readDataset` `cancelDataset` | 从最近任务恢复。Prepare → dataset_id。GET 查看 source、counts 和 feature_digest |
| v2 `createModel` `readModel` `cancelModel` `reviewModel` | Fit → model_id。review 传模型摘要、动作和代次，返回 Model，随后重新 GET workspace 取代次 |
| v2 `createBuild` `readBuild` `cancelBuild` `preview` | 创建走 POST predictions，查询和取消走 builds。整包 ready 后才能 POST previews |
| v2 `changeLive` `changeBlocks` `createDelivery` `readDelivery` `previewHive` | 控制操作返回 Live。交付单独跟踪到回执。Spark 以当前生效代次的 Hive 签收号复核分区，最多展示十行。v2 没有在线推荐、反馈写入和手工下载路由 |

**边界实现。** 用 `http.MaxBytesReader` 限制请求，JSON 拒绝未知字段、重复键、尾随值和非法联合分支。所有布尔、可空值和零值按 Schema 区分。v1 的 Dataset、Build 必须返回 error，成功为 null。v2 成功省略 error。Go 为两个版本各写 DTO 映射和按示例生成的请求/响应测试，避免直接序列化数据库行。错误按 Error.issues 最多定位 20 项。401 清除会话重新认证，403 隐藏受限内容，413 提示裁列，422 定位步骤，503 业务端隐藏推荐位。

### 2.3　状态恢复与接口缺口

`web/src/task/reducer.ts` 保存 kind、revision、draft、各阶段 resourceId 和当前请求序号。每次修改增加 revision。请求返回同时比对协议、资源号、提交时 revision 和请求序号，旧响应只结束自身加载态。每 2 秒查 running，离页停止，BUSY 退避。取消调用 cancel，直到服务端确认才显示“已取消”。未提交的草稿离开前提醒。

- **创建丢响应。** 浏览器内存保留冻结请求体及随机 Idempotency-Key。v1 数据和构建虽可省键，界面统一发送。v2 四个创建和 v1 交付必传键。仅同一意图同一请求重放。成功后地址只放非个人资源号。刷新重新鉴权，读 workspace，再按已知号查。丢失请求正文且无法确认编号时显示授权范围内的候选任务，人工核对，不能自动认领最新一条。
- **配置恢复。** v1 用 Build.dataset_id → Dataset.spec。v2 GET 不回传完整 features、samples、plan 或 Predict。刷新只恢复进度、报告和已知资源，继续编辑依赖用户保存的脱敏任务模板。模板由部署方给定批次、预算与授权引用，不能从 listSources 推测。只在需要跨设备编辑时另设计版本化草稿操作。
- **报告缺口。** v2 没有单独的样本预演、预算试算、逐特征预览和全量差异接口。页面先展示模板定义、后端已有的 counts、report、coverage 与单键比较，未知显示“未提供”。资源实耗、分段指标、完整差异留在受控验收报告。若要在页面提供，先改生成器、响应和测试，再开按钮。业务不能据缺失数字批准未经核对的批次。
- **运行方式。** 构建时写入不含凭据的页面启动配置，只含协议和可用模板别名。服务端仍按部署协议装配路由。凭据只留内存，个人查询不进 URL、本地存储或日志。外部定时器使用同一 API 与受控配置，schedule 只用于生成执行日程。

<a id="data"></a>
## 3　数据与特征如何落地

### 3.1　读同一种行批

`Source.Describe(ctx, relation)` 取结构，`Open(ctx, projection, limits)` 返回 Reader。每次 Next 读最多 512 行且限制解码字节。批带列类型、空位图、来源别名、行偏移。仅 EOF 后允许 Snapshot 返回完整水位、修订、行数和内容摘要。遇到取消、截断、超限、结构变化，丢弃本次未封存结果。所有驱动在失败、取消、正常结束时均 Close。

| 驱动与测试入口 | 实现要点 | 失败用例 |
|---|---|---|
| [文件](examples/related/items.csv) | UTF-8 去文件头 BOM，保留物理行号，按列名映射。Excel 单表先检压缩包再限流展开至 64 MiB，只收文本编号 | 重名列、宽度错、公式、宏、外链、数值化 ID。每源 10 MiB、1 万行、64 列，最多 8 源、16 步，合计 40 MiB。中间结果同限 |
| [推送](examples/api/push.json) | 完整快照，单元为文本或 null，摘要含列顺序、行顺序和水位。保留空串与 null 区别 | 行宽不齐、同键异体、缺行冒充下架。导入不触发发布 |
| [SQL 与 HTTP](examples/api/sources.yaml) | PostgreSQL 用 pgx/stdlib，MySQL 用 go-sql-driver/mysql。同源只读可重复读事务，投影白名单列，读第 10001 行探超限。HTTP 固定目标、禁重定向、按同一快照翻页 | 连接 5 秒、读 30 秒起测。断页、游标循环、快照或表头变动、页尾总数不等均拒绝 |
| [数仓](examples/warehouse/connectors.yaml) | HDFS 按批准清单读 Parquet，WebHDFS 仅允许登记的数据节点。HiveServer2 用固定 JVM JDBC 桥和只读视图，按批返回。Spark 走第 6 节 | 未登记批次、分区不完整、权限不等价、摘要漂移、读取超预算。元数据可见不代表可读底表 |
| 本地播放 | 截止时刻固定，按场景和授权窗口读取已关联真实展示、带会话的 play，投影 event_id/session_id/item_id/event_time | 无会话只做汇总。漏记或未关联项不能训练，严禁截断取前一万条 |

v1 通用路径按 `profile → preview → materialize` 逐步加深，允许已确认配方直接物化。profile 每表最多 1000 行或 5 秒，给建议和证据。preview 检查映射与关联，按 exact 标数据范围。materialize 必须全量复验。v2 local 读取部署方登记的批次清单，沿用分桶机制，不能用循环小文件上传绕过 v1 上限。

### 3.2　编译器要输出什么

1. **绑定。** 建立别名到列的符号表。只引用之前声明的输入，拒绝覆盖和未授权列。从 outputs、特征、资格、样本、解释反推必读列。记录粒度、单位、时区、空值策略、来源修订。表名和状态的比较常量不进入列集合。服务端再与真实授权列相交。
2. **关联。** append 先按名、类型、单位和粒度对齐。lookup 右键必须唯一非空。collect_set 按右键聚合、去重、按 UTF-8 字节序排序。多列键用有边界的元组，空值永不匹配。按左键频次 L、右键频次 R 算直接展开行数 `空左键行数 + Σ L(k)×max(1,R(k))`。两种连接都保持左行数，missing=fail 阻断未命中。禁止直接多对多展开。
3. **规范化。** ID 为文本，保留首零与大小写，首尾空格和控制字符拒绝。状态精确匹配两个映射值，或业务明确 all_public。标签按字面分隔符或 JSON 数组拆词、去空白、可选取末级、单次字典替换、去重排序，未知值按 keep 或 review 处理。每特征每键最多 64 词。数字必须有限，时间带时区，向量等维非零且编码器匹配。
4. **封存。** 只物化 catalog、subjects、events 等声明的角色。目录保留下架行。兴趣明细按主体取并集，主表一键一行。主体用域内稳定假名键，原始映射仅在批准的交付环节读取。每角色存父版本、结构摘要、行摘要、许可、完整性及有效期。多源截止取各自可证明的共同下界，最早许可到期即失效，复用父投影不能续期。
5. **复算。** 变更原列名先要求重绑。纯列重排按已确认的投影顺序重建。对 [四表配方](examples/multi_table/dataset.json) 验算，6 条资源主题查字典后聚回 4 条内容，6 行兴趣归为 4 人。主体 001 得 A、B、C，1 得 B、A，003 无命中，004 无兴趣。覆盖为 2/4，非空兴趣覆盖为 2/3。用 [混合来源](examples/api/mixed.json) 替换后应得到相同排名。

### 3.3　v2 历史、时点和样本

按 [课程任务 Schema](api/course-task.schema.json) 先验形状，再按 [跨字段校验](models/course.py) 编译。样本主键由域、场景、实体类型与假名键、决策时刻 t、目标定义版本构成。拆分三个不同问题。

| 问题 | 按何种顺序计算 | 反例 |
|---|---|---|
| 这条历史属于谁 | 先限定 available_at ≤ t，对同逻辑起点取最高修订，再检查有效区间包含行为发生时刻。当前目标另按 t 求归属 | [号码换人](examples/advanced/identity.sql) 后按 instance_key 区分。缩短有效期的修订不能复活旧版。歧义隔离，目标身份有歧义阻断交付 |
| 在 t 已知什么 | 事件按域、逻辑来源和 event_id 全局去重，同号异体报错。只计 `t-window ≤ event_time < t` 且 `available_at ≤ t`。属性按 state、latest 或 exact 及 TTL 取值 | 00:00 截止，02:00 才到的数据次日处理。完整分区无事件才为 0。显式删除、未授权、过期、缺片不能补零 |
| 谁能形成训练或评估样本 | 先按授权和 scene 过滤，正动作在主体、场景、会话、课程内取首次可知事件。显式会话优先，有稳定主体而缺会话按 gap_minutes 派生，默认间隔 ≥30 分钟切开 | 匿名人群不猜会话。同刻无可靠顺序不互作历史。跨分片先合并历史再切，不能把断点两侧接成一对 |

课程模板中的 split_set 各自产生主体、物品词集，跨两侧的 jaccard 才供兴趣召回。count 统计近 7 日原始 study 次数，count_distinct 按课对近 30 日学习主体精确去重。sequence 留会话边界。近 90 日完整已学集合独立于模型截断。计数先用于诊断，加入打分要有新策略及评估。对每个特征组按 sample_id 聚合后再左联 targets，双向差集为空且主键唯一才算通过。

**摘要分工。** 为避免无谓重训，将实例值与定义分开。每类摘要加入格式版本。对象键按字节序，字符串 UTF-8，时刻规范到 UTC 微秒，集合排序，含优先级的数组保序。浮点特征以约定精度写二进制并固定端序，禁止非有限值。清单同时记录字节摘要和规范内容摘要，物理压缩变化不能冒充口径变化。

| 名称 | 参与计算的内容 | 使用者 |
|---|---|---|
| input_digest / grant_digest | 批次、修订、各源水位和分片内容 / 权限范围、用途与版本 | 决定是否能复用某次读取，授权变化另触发失效 |
| feature_digest | 实体粒度、字段投影及列序、类型、单位、算子版本、窗口、场景、缺失规则 | 训练和预测比较。相同列名但单位从秒改分钟必须拒绝 |
| training_digest / 模型包 digest | 样本和切分、训练截止、词表、变换、完整参数、种子、实现和运行环境 / 实际产物及清单 | 相同训练签名只拟合一次。审批绑定实际包摘要 |
| catalog_digest / builds.sha256 | 完整目录、关联来源、状态映射及身份 / 全场景池、策略、模型、数据和资格证据 | 人工确认目录与整包校验各用一个值，不互换 |
| 请求摘要 / attempt 指纹 | 补齐默认值的操作参数和配置修订 / 冻结计算的语义字段 | 分别解决 HTTP 重放与分桶复算。作业指纹按第 6 节，不能套用任意 JSON 序列化 |

<a id="ranking"></a>
## 4　推荐、训练和评估的实现顺序

### 4.1　v1 从候选到最终展示

| 阶段 | 实现算法 | 为什么在这里做 |
|---|---|---|
| 建索引 | 标题副本做 NFKC、大小写折叠，按标点和空白分段，连续汉字取相邻双字，其余字母数字按词。活跃物品建词项倒排、类别分组、按需归一化向量 | 原文本保留展示。分开存每物品的完整词集供重算 |
| 召回 | 标题、标签、主体兴趣用 Jaccard，同类别为 1，向量用单位向量点积。相似度≤0、自身和下架项不入池。只对已触及的候选算完整相似度 | 业务分不能把无关项抬进召回。兴趣为空不补虚构兴趣 |
| 成本限制 | 倒排按文档频次升序、词字节序查，每种子每路最多访问 20000 条，重复访问也计数，报告 limited_count。向量精确计算 `N(N−1)D/2`，默认上限两千万次分量乘积 | 高频词和大向量可预估。超额先拒绝向量方案。截断倒排抽样对照无限额结果 |
| 分支内粗排 | 对每个正相关候选算 `(s+Σw·v)/(1+Σw)`。higher 用确认区间线性裁剪到 [0,1]，lower 取补值，closer 用距离/span，newer 用年龄/指定天数，后二者取 1 减比例并下限为零。缺失贡献零，保留分母 | 在分支截断之前应用最多三项业务分。按总分降序、s 降序、ID 字节序升序保留前 50。行为和主体兴趣不套种子业务分 |
| 融合 | priority 耗尽前路再补，round_robin 每轮每路取一条，遇重复继续扫描该路。首个贡献路保留理由。合并最多 50 | 规则版精排沿用融合顺序。计数或单步行为预设先取行为，再轮流取内容，冷物品仍有机会 |
| 最终重排 | 由 Resolve 在读取快照执行硬过滤、去重、组限、截 K。缺组按物品独立分组。不同池复用同一已选集 | 停荐不必等待次日构建。少给和空结果均为合法结果 |

[单表](examples/related/items.csv) 中 001 与 002 共享“山林、林徒、徒步”，并集 5 词，标题相似度为 0.6。003 由栏目路补入。004 下架，005 无关。请求 3 条时给 2 条并标 POOL_EXHAUSTED。[质量排序](examples/related/with_features.json) 查 A01，按加权分依次为 A03、A04、A02、A07。同作者限一条，输出 A03、A02、A07。

```text
Resolve(view, scene, query, now):
  先校验工作区开关、时效、授权、场景和入口
  单种子 / 近期种子 → 按新到旧取有效池，所有请求种子均加入排除集
  主体 → 核调用范围、撤回和重新授权时间，再按假名键读池
  临时兴趣 → 复用 MatchTerms，丢弃原输入
  一次批量查涉及的策略版物品、当前目录与停荐集
  每轮每池扫描至可加入一项或耗尽
    跳过已见、重复、任一目录不可用、停荐、超过策略版组限的项
    分配连续名次，保留首路理由
  达 K 或所有池耗尽后返回公开结果和独立的管理解释
```

四种 query 互斥。默认 K=6，最多 20。近期编号最多 5 个，最多检查 250 项。无有效种子用 SEED_UNAVAILABLE，主体或兴趣无匹配用 NO_MATCH，已有有效池但不足用 POOL_EXHAUSTED，足量为 null。正式请求不返回特征、个体过滤原因或调试分数。

### 4.2　行为学习按证据逐步开放

- **匿名计数。** 按会话时间升序合并连续相同项，未知项断开。按会话首时刻排序，以第 floor(0.70m)、floor(0.85m) 个时间为切点（从 0 计），相等归后段，跨界会话剔除。只在训练段累加有向相邻对，按次数降序、目标 ID 升序。测试保留冷对，未命中计零。切点重合、任一段没有可用样本或训练目标不足两种时提示补数据。
- **单步 AI 可选。** 训练段两列并集按字节序建从 0 起的词表。Go 传训练、验证整数对及签名，测试留在评估器。按 [实现目录](models/registry.py) 以固定入口运行，默认 32 维嵌入、64 维 ReLU、全词表交叉熵，CPU 单线程，AdamW、学习率 0.01、batch 64、10 轮、seed 42。最低验证损失取早轮。重载后屏蔽自身及未见目标，逐行校验越界、重复、NaN 和缺种子，再同计数比较 HR@5、MRR@5。失败保留旧版。
- **真实曝光排序实验。** 对每条真实展示按动作独立确定窗口 `[shown_at,shown_at+window)`。标签成熟时间取窗口结束、展示可知时间和各依赖源首次覆盖该窗口的水位收到时间的最大值。超出分段截止或缺证据时 mask=0，正例也等成熟。先用 [Go LR](examples/custom_go/ranker.go) 学习同批候选，按时间回放比较 logloss、校准、NDCG，单类 AUC 留空。历史展示位置只用来诊断。见 [标签 SQL](examples/advanced/samples.sql)。
- **继续升级的条件。** 召回缺失多时先比较 ItemCF、双塔或序列模型。双塔批内对照屏蔽重复目标、已知正项和不合格项。序列按前缀预测下一项。召回已好但次序差才比较原生树模型或多任务排序。任务损失按有效 mask 归一后加权，没成熟样本的头跳过。语义编码、受限重排和生成检索分别离线验合法 ID、成本与收益。所有扩展按 slot/name/version/phase/engine 注册，跑微批、重载和错误形状测试。通过 [离线计划](api/model-plan.schema.json) 不授予生产能力。

### 4.3　v2 课程基线的可执行规格

1. **拟合。** 授权共现单位默认为会话，课程样例显式选主体。按最近时间取每单位至多 50 门不同课，累计每课单位数和无向对数。余弦相似度 `n(i,j)/sqrt(n(i)n(j))`，双向展开，每课前 100 邻居。热榜按完整训练段每课不同主体数，零人数不补。内容索引从当期合法目录生成。
2. **召回与粗排。** 历史先取最近 5 个会话、各自最近 20 项，再按最近顺序对种子去重。每个候选按种子名次 r 升序累加 `sim/r`。兴趣路对有交集的候选求 Jaccard。先排除完整已学、停荐和当时不可见项，按各路得分降序、ID 升序取 100 和 50。独立保留至多 30 个合格热榜项。
3. **融合和重排。** 各路名次从 1 起，按配置顺序累加 `1/(60+rank)`。总分降序、最佳单路名次升序、ID 字节序升序取主池 100。理由选贡献最大一路，同贡献选先配置的一路。ranker=none 直接沿用该顺序。主池后接热门，逐项重验资格、去重、每类最多 5 门、最终最多 20 门。热门不参与主池加分。无合格项保留空键及原因。
4. **对照。** 固定 [三表模板](examples/course_home/task.json) 的训练切点。U001 在测试起点两路依次为 C003、C005、C004、C006 和 C003、C004、C006，合并得到 C003、C004、C006、C005。答案 C004 位于第二，RR=0.5，NDCG≈0.631。更新历史到 12 月 1 日，同一权重只给 C003、C006、C005。U004 走兴趣，U007 只靠热门。完整 [28 条期望](examples/course_home/expected.csv) 同时约束 [Go](examples/course_home/course_test.go) 和 [Spark 召回](examples/course_home/recall.sql) 接 [融合过滤](examples/course_home/batch.sql)。

**如何判断值得上线。** 固定 A < B < C ≤ W。实验只拟合 A 前已知事实，验证 [A,B)，测试 [B,C)，答案分别在 B、W 前可知且源完整。每窗起点对每个场景和授权主体建一个键。查窗内首次新增学习，不能跳过没召回的首个目标。重复已学、无后继、未成熟、身份不明、不可达、未知课程分别统计。可达与否由当时合法全目录决定。严格回放 90 天需读到最早决策日再往前 90 天。

| 指标 | 分母与使用方式 |
|---|---|
| Recall@K、MRR@K、NDCG@K | 分母为有可达新目标的查询数。单目标命中贡献分别为 1、1/r、1/log₂(r+1)，其余为 0。all_hit_at_K 另将不可达及未知目标纳入分母按未命中计 |
| nonempty / processed、short、cold、rows | 按场景全体获准键。processed=empty+nonempty。short 满足 0<n<K，cold 独立可重叠。rows 为实发总数。分母为零不报比率 |
| 比较与否决 | 同键、同 K、同目录、同资格比较单路、融合、补位、最终结果。验证选参，测试一次。按主体或会话配对重采样 1000 次，95% 差值区间跨零保留简单版。任何越权、泄漏、缺片、已学误推均阻断 |
| 不具备实验条件 | 抽查最多 20 个种子的前三名，分别看新物品、无兴趣和无历史用户。仅报覆盖与人工判断。生产重训记录训练统计及来源实验，不能移植旧分数 |

<a id="control"></a>
## 5　发布、停荐和故障恢复

### 5.1　数据库和运行槽

迁移按 [001](db/001_initial.sql) → [002](db/002_delivery.sql) → [003](db/003_batch.sql) → [004](db/004_spark.sql) 执行，各文件自带事务。占用独立本地目录锁，用同一写连接按 user_version 逐版核对，未来版拒绝打开。逐连接开启外键、busy_timeout 和 synchronous=FULL。显式 BEGIN IMMEDIATE 在固定 sql.Conn 上执行，所有语句与提交或回滚走同连接。迁移后检查 foreign_key_check。003 升级已有工作区会停用，历史包默认缺目录完整性证据，不能直接恢复。004 新增 Spark 的任务、幂等键及控制记录，升级不改变本机工作区代次。迁移前的升级副本由部署方保管，旧二进制不能直接打开新版库。

**Spark 管理页面。** [部署与操作](../warehouse.md)使用同一 v2 路由。仅受管 Spark 工作区提供 `workspace.spark`，摘要由服务端登记，审批、预测、预览、发布、交付分别复核不可变证据。训练统计来自 `artifact_counts`，生产拟合无独立效果评估。详情见页面实测。

| 写入路径 | 键与值 | 检查位置 |
|---|---|---|
| uploads → datasets → dataset_rows | 原件最长 24 小时。v1 行按 (dataset_id,role,row_key) 寻址，catalog 为文本 ID，subjects 为域内 HMAC，events 为事件键 | datasets.parents 保存各角色来源与完整性。v2 数据用 protocol=2，明细改走 manifests |
| builds → items、subject_results | v1 每键存按场景分组的有序数组，元素为 item_id、reason、branch（0 起）。行为原池另存，空池也占一行 | 每场景独立检查，顶层报告只镜像 default。新旧版本绝不原地混写 |
| datasets → models → builds | models 固定训练输入和审批。v2 builds.dataset_id 指当日快照，model_id 指独立批准包。两条边都写 lineage | 训练截止不能晚于预测，feature_digest、场景集、授权、模型有效期同时匹配 |
| workspace、blocks、retired、live_log | 一个 workspace，停荐跨版本。每次成功控制写入递增 generation，并在同一事务记一条日志 | 影响行数不等于 1 或日志写失败即回滚。审批和撤销也要推进代次 |
| deliveries、downloads、invalidations | 每个目标一次交付独立入账。下载与交付都记录依赖。失效记录优先于留存和复用 | 下载不是回执。远端结果不明保留清单、证据和目标锁 |

```text
Accept(actor, operation, key, request):
  校验授权、形状、跨字段和配置版本，规范化后计算 request_hash
  查询已有键 → 同摘要返回原资源与当前状态，异摘要 409
  尝试占用单槽，失败再查一次键，仍未登记返回 BUSY
  短写事务内重查键、依赖和授权，登记 running 或交付 pending，写 lineage
  提交成功后移交应用级 context，返回 202。未移交的路径均释放槽

Run(resource):
  事务外分批计算，每 256 行或 1 MiB 先到即提交，批间检查取消与预算
  写当前尝试的临时结果，校验键、摘要、全场景、时效、资格与授权
  短写事务 UPDATE ... WHERE status='running' 且本次仍有资格
  若取消先赢则不得 ready。终止并等待子进程、关闭 reader 后释放槽
```

普通重试使用原键。v1 数据集与构建按 actor、操作和键保留 24 小时，在同事务清除到期键。推送键至少覆盖原件存续。v2 四种创建和交付在记录存续期间不复用。v1 兼容快捷入口隐式创建的数据集不占用调用者的数据集幂等键。工单受理后浏览器断连不应取消后台作业。

**取消和重启。** 用同一资源的互斥区串行化最终提交与取消意图。v1 数据准备可投影 cancelling，其他 DTO 不自行增加枚举。纯本机作业停止并确认回收后写 cancelled。若封存已成功则返回已完成状态或冲突。重启先接管远端尝试与未决交付，确认无远端副作用的本地残留 running 才改 failed，并为 datasets/builds 写 error、models 写 error_code。未封存文件按尝试号隔离，不能靠目录是否存在认定成功。

### 5.2　切换与读取的精确顺序

**发布前先算候选编号。** 按 (created_us, build_id) 倒序取当前协议首个合法 ready 构建。排除已发布、已退役、已失效、早于最近发布的构建及证据不全的包。候选须整包可用，v2 模型已批准，目录水位不能倒退。同水位要求目录摘要、状态映射与有效边界都相同。计算结果暴露为 publishable_id。新构建完成后旧确认可能失效。

| 动作 | 事务外 | 同一短写事务内 |
|---|---|---|
| publish | 验清单、预热以 build_id 寻址的只读索引，保留旧索引到最后读者退出 | 重查代次、授权、时效、无并发构建、最新可发号及确认摘要，再跑 [publish.sql](db/publish.sql)。首发启用，其余保留 enabled，写 live_log |
| rollback | 检查上一策略和最新目录可用，确认是否仍有非主体入口 | 用 [rollback.sql](db/rollback.sql) 比对 active、previous、catalog、generation。上一策略转 active，清 previous，保留最新 catalog。写 retired 和日志。禁用历史主体池，纯主体工作区保持停用 |
| disable / resume | 保留紧急入口，暂停空工作区无效 | 只改开关和代次。恢复先重验最新有效边界、失效记录和授权，不能复活旧主体名单 |
| 物品停荐 / 解除 | 解析域内物品，记录影响交付 | upsert 或删除物品 block，推进代次。v1 立刻动态过滤，v2 标记资格已变，拒发旧片。解除不能覆盖下架状态 |
| 主体撤回 / 重新授权 | 用相同域、实体粒度和密钥版本求假名键 | 写 blocked_us 或 allow_from_us，切断旧投影与所有派生用途。新数据须能证明重新授权后采集 |
| 模型批准 / 撤销 | 核对模型摘要、实验依据、实耗与当前授权 | 生产 ready 且 pending 才可批。pending 或 approved 可撤销。条件更新 approval、审核人和时刻，推进代次。撤销不可逆，受影响现役包同时停用 |

SQL 只负责最后一道条件更新。app 仍须检查全部前置条件和失效祖先。对大规模撤回，先用可持久识别的域冻结记录和停用事务阻断新写及消费，再按 lineage(parent,child) 递归分批写 invalidations。不能定位到行时整批作废。若需消除模型影响，重训再审。冻结状态在重启后继续，清完前禁止恢复。解除不删除原失效证据。

**读取时序。** 短读事务固定 active、catalog、generation、enabled 和两版最早截止，按键批量取池和拒绝记录，结束后计算。候选预览使用拟发布目录和最新停荐。正式响应发出前开新事务核代次、权限和时效。变化时重算一次，再变返回 503。记录反馈时最终复核与插入 decisions 在同一写事务。该次确认之后已发送的响应无法追回。

**可复验的故障剧本。** 首发 b1 后代次 1，停荐 002 后代次 2。b2 下架 003，同时让 005 与新增 006、007 保持可推荐，正常发布到代次 3。回退到代次 4 时 active=b1、catalog=b2，查 001 得空。再次回退、尝试重新发布 b2 均失败。[事务算例](tests/test_live.py) 单独覆盖同代次双连接竞争、写日志失败原子回滚、过期和退役限制。上述两版物品的 HTTP 测试待 Go 服务实现。

<a id="cluster"></a>
## 6　同一份计划在单机和集群怎么跑

### 6.1　把模板分成真实操作

以 [生产流程的合成模板](examples/course_home/warehouse-task.json) 为例。模板中的引用由部署者登记，不能凭 evidence 字符串获得生产资格。按业务日解析批次并冻结到本次执行。用业务域、计划版本、业务日、阶段与实际输入摘要生成调度幂等键。以下 generation 假定空工作区且无其他控制写入，实际始终从服务端读取。

```mermaid
sequenceDiagram
  participant U as 运营或外部定时器
  participant G as Go 控制端
  participant W as Go 或 Spark 作业
  participant S as 接收系统
  U->>G: POST datasets 绑定今日数据
  G->>W: prepare
  W-->>G: 目标、事实、特征与清单
  opt 训练日
    U->>G: POST models 单独提交实验或生产拟合
    G->>W: fit
    W-->>G: 模型包与报告
    U->>G: 人工批准生产包
  end
  U->>G: POST predictions 已批准模型和今日数据
  G->>W: predict
  W-->>G: 候选、结果、覆盖和清单
  U->>G: 按编号预览后人工 PUT live
  U->>G: POST deliveries 绑定新代次
  G->>S: 暂存、校验、提交
  S-->>G: 回执或待核实状态
```

| 顺序 | HTTP 载荷的构造和依赖 | 等待与检查 |
|---|---|---|
| 1 | POST /v2/datasets 只取 source、features、samples、execution | 轮询 /v2/datasets/{id} 到 ready。核 targets、events、unmatched、ambiguous、duplicates、cold、missing_parts。记 D |
| 2 | POST /v2/models 将 model_plan 复制成 plan，替换 plan.dataset_id=D，evaluation_k=top_k。experiment 用 split.train_end，production 用 source.as_of 填 training_cutoff | 不同 kind 不同键和 model_id。生产可传同口径实验 baseline_id。实验只看报告，缺历史证据不能批准 |
| 3 | PUT /v2/models/{id}/approval，传 action=approve、digest 和 expected_generation=0 | GET workspace 读代次 1。非训练日跳过 2、3，取已批准且兼容的 M |
| 4 | POST /v2/predictions，传 model_id=M、dataset_id=D、as_of、scenes=全部场景名、top_k | GET /v2/builds/{id} 到 ready。校验每个场景的覆盖守恒、catalog_complete 与 catalog_digest，记 B |
| 5 | POST /v2/previews，传 build_id=B、scene、受权 subject_id、top_k。至少抽查老用户、无行为用户、无兴趣用户 | 结果与预期不同先核数据截止、已学集合、下架、组限与保底来源。不得抽查 running 的分片 |
| 6 | PUT /v2/live，传 action=publish、build_id=B、expected_generation=1、confirmed_catalog_digest=已审核摘要 | 确认 Live.active_id=B、enabled、generation=2。暂停状态不自动恢复 |
| 7 | POST /v2/deliveries，取 output 加 scene、top_k、build_id=B、expected_generation=2 | 轮询 /v2/deliveries/{id}。每个目标分别签收。第二天用新 D 生成新 B，不覆盖昨天的分区 |

每天 02:00 是样例检查时间，as_of 为业务日零点，二者分开。先检查水位，缺片则等待至预算截止，失败告警，旧包按原时间过期。相同窗口不重入，漏跑先合并，产物签收与水位同事务推进。全量为默认。只有主键、变更水位、删除、迟到范围均齐全才加增量。事件从甲改属乙需重算两人的窗口，定期与全量做逐键对账，失配退回全量。

### 6.2　选择阶段执行器

| features / fit / score | 数据放在哪里 | 启用前必须测什么 |
|---|---|---|
| go / go / go | 获准本地快照和分桶 Parquet。本机归并去重，逐主体读历史。用有界哈希表统计物品对，超预算按物品对分区溢写并归并 | 单机读、内存峰值、临时盘、构建时查询延迟。目录与邻接表无法装入时先分块 |
| spark / go / go | Spark 裁列、分桶，只把获准且预算内投影送 Go。导出许可和计算出域许可独立 | 同数据与全 Go 逐键对照，拦截错误列序、精度、授权及超大单键 |
| spark / spark / spark | 在数据域完成关联、拟合、打分和交付文件。Go 只收有界清单与汇总，预览只取授权键和 K 条 | cluster 模式下 Driver 可读引用、任务标签可找回、JAR 与实际集群兼容、接收方能按版本消费 |

禁止在 OOM 或提交失败后自动改执行器。授权禁止出域时关闭混合路径。v1 的小表取数仍受 v1 行数限制。分布式计算扩大的是离线吞吐，Go 控制端仍是单写，故障时按恢复手册重启。

### 6.3　Spark 物理执行与文件契约

`warehouse/spark` 拟采用 Scala + sbt，Spark 依赖由目标集群提供。入口 `org.readyrec.batch.Main` 只解析 [作业封套](api/spark-job.schema.json) 引用和内容摘要。后台提交固定参数数组，按 attempt_id 绑定 YARN 标签。部署时按队列和作业包锁定资源，浏览器不能提交 SQL、脚本或路径。

| phase 与实现文件 | 输入与物理操作 | 封存角色及逻辑键 |
|---|---|---|
| prepare / Prepare.scala | 分区裁剪 → 按逻辑事件源全局去重 → 按号码做时点归属 → 按最终实体 repartition、sortWithinPartitions，流式维护各窗口 | targets 每场景每主体，facts 每事件，features.user / features.item 每实体每时点，exclusions 每主体和已学项 |
| fit / ItemCF.scala | 按单位截 50 后生成无向对，分区内计数再汇总，关联两端频次，双向取 Top100。热榜独立精确去重，评估与权重分权读取 | transformer、neighbors 每种子和邻居、popular 每课程、content 每词项和物品、metrics 每场景。全局训练只接 all |
| predict / Predict.scala | 小邻接表广播，大表按种子 join。兴趣路按词 join。按 (查询,候选) 收齐贡献，再做局部 TopK 和全局归并。统一资格、分组和补位 | candidates 每场景每键每路每候选，results 每场景每键每名次，coverage 每场景每键含空因。缺键阻断 |

**建议首版落盘类型。** 每个逻辑角色独立 Schema 和版本。业务键用 UTF-8 字符串，无时区歧义的时间用 UTC int64 微秒。facts 额外含 event_key、action、session_key、event_us、available_us。neighbors 用 seed_id、item_id、similarity:double、rank:int。results 用 scene、entity_key、rank:int、item_id、reason。coverage 用 scene、entity_key、n:int、cold:boolean、empty_reason 可空。物理分区列不重复写进文件。主体原始 ID 在获准的目标映射阶段才还原。

**避免不同分区得到不同结果。** SHA-256 输入依次为域、实体类型、稳定假名键，各用 4 字节大端长度加 UTF-8 值。取摘要前 8 字节按无符号大端整数 mod B。逻辑桶数 B 与 Shuffle 分区、文件数相互独立。每个角色每桶一个子清单，列格式、文件列表、首尾键、行数、字节、摘要。空桶也写清单。单件候选的贡献按种子名次排序后双精度累加。不能先在各路种子上取第一。例如种子一给 a=0.8、c=0.7，种子二给 b=0.95、c=0.9。加权后 c=1.15 为第一，两边先截都会丢失它。

**尝试、重试与签收。**

1. 短事务登记 attempts(resource,phase,bucket)，整批 bucket=-1。唯一索引只排斥相同三元组，app 还须阻止同资源同阶段的整批与补桶重叠。提交前保存封套和指纹。重启时 registered 没有 remote_id 也要先按标签查找。
2. 按 [预测示例](examples/warehouse/predict-job.json) 取 format、owner、owner_id、phase、goal、mode、scope、bucket_count、as_of_us 和全部以 _digest 结尾的字段，键按字节序紧凑 UTF-8 JSON 做 SHA-256。仅换尝试号、输出位置或本次目标桶不改变指纹。输入、授权、模型、代码、预算变化不得复用旧桶。
3. 收到远端编号后保存并轮询。提交超时转 reconciling，找到唯一在运行作业即接管，多匹配或状态不明保持隔离并告警。取消必须确认远端终态。确认失败后才用新 attempt 及独立目标重试。执行器不得直接写业务正式分区。
4. 按 [结果 Schema](api/spark-result.schema.json) 核对 phase、attempt_id、fingerprint。检查预期角色 × 本次桶恰好各一次、路径唯一且位于本次目录。域内复核文件长度、行数和摘要。未封存头先插入获胜 parts，再按桶序计算根摘要、写 sealed_us。所有角色完整且键集合相等才标 ready。失败 2/256 桶仅在输入完全相同且其余桶独立时补 2 桶，全局训练失败重跑全部。
5. 已封存清单受冻结触发器保护。回收先查活跃引用、授权与审计要求，受控销毁过期文件并保留失效证据。不要依赖级联删除来清掉冻结 parts。需要删除清单元数据时另加受审迁移和回收测试。

### 6.4　如何估算规模

课程试点 5 万人、3000 门课、180 万行为。主体共现上界 `50000×50×49/2=6125 万` 次无向对更新，若改按会话须重算单位数。5×20 个种子各有 100 邻居，展开可达 5 亿次贡献，远大于 650 万个主池和保底位置以及 100 万条最终行。先估算每路展开、热键和单键峰值，再决定执行地点。不能只按最终文件大小选机。

- 本机按 512 人和解码字节双限开始，模型副本、窗口、堆、临时文件、旧版、半成品和 WAL 同时计入。预计占可用资源 80% 以上先缩小试算，超限给出具体阶段。单人超限按时间顺序溢写归并，不能静默丢历史。
- 数仓起测每片约 128 MiB，广播展开后不超过 32 MiB 且低于单执行器可用内存 10%。推理每批最多 2048 行或 16 MiB 解码输入，按先到者。预算须另计排队、Shuffle、磁盘、重试和核验。热点计数可加盐再合并，时序按连续时间块传递状态。
- 每个并发分区独立 Open 模型，核签名和列序。PredictBatch 按键还原，拒绝缺键、重复、额外键、非有限数和错误形状。正常、异常、取消都 Close。压测需记录物理机器、版本、输入摘要和资源峰值。当前只验证合成小样。

<a id="delivery"></a>
## 7　交付、真实反馈和下一轮更新

### 7.1　同一份名单如何安全送到不同目标

`Sink.Stage(ctx, delivery, rows) → manifest`、`Commit(ctx, delivery, manifest) → receipt`、`Lookup(ctx, deliveryID) → receipt/state`、`Abort(ctx, delivery)`。写目标和读源独立授权。启动时按连接身份、库表或根目录、分区范围检查预设重叠。避免两个 sink_id 绕过同一物理范围的互斥。

| 本地状态 | 要做的事 | 超时或重启 |
|---|---|---|
| pending → staging | 同键查重后登记，绑定 build、generation、目标配置摘要和 expected 范围。独立暂存目录 | 复核授权和版本再领。staging 先确认上次已停止，清本次未提交暂存后重建 |
| staging → committing | 按键、名次排序核明细与覆盖。短写事务复核代次、有效期、授权和当前版本，存行数及摘要 | 变更即 invalidated，未提交可清暂存。远端 I/O 不持 SQLite 锁 |
| committing → committed | 目标核代次、提交并给回执，本地核 delivery_id、摘要与行数，再核资格 | 回执丢失或进程崩溃转 unknown。HTTP 202 继续查询 |
| unknown → 已确认状态 | 先 Lookup，已写且一致按当前资格记 committed 或 invalidated。摘要不符停止并人工核查 | 只有确认未写且旧请求不可能再生效才可沿用原编号。未知只锁该目标，释放计算槽 |
| failed / invalidated | 确认从未提交的不可恢复错误为 failed。提交后发生撤回则记录作废，保留既有签收证据 | 停止消费、联系接收方核实、重算再审。不能把超时直接标失败后发新交付 |

**标准长表。** business_date、scene、delivery_id、query_key、item_id、rank、reason、build_id、generation、valid_until。混排默认不附分值。每个查询键的物品和名次分别唯一，名次从 1 连续到实发数，最多 K。核对键全集、有结果键数+空键数、总行数、停荐、重复及有效期。空键单列覆盖清单。禁止非预期全空覆盖。

- **下载。** v1 GET export 默认 XLSX，每键最多 6 条，ID 写文本。CSV 用 record_type 区分 result 与 empty。可能被解释为公式或丢编号时改用文本单元格。一次一个导出，分页和发送前复核代次，变更丢弃私有临时文件。downloads 记录 started、sent、interrupted 或 invalidated。
- **文件。** 本地或 HDFS 按交付号隔离，先写数据及清单，关闭后回读核验，再写带摘要的提交标记。接收方仅消费指定完成版本。
- **Hive。** 按 [课程输出 SQL](examples/course_home/output.sql) 映射 query_key→user_id、item_id→course_id、rank→rank_no，登记 dt、scene、delivery_id 新分区。接收方事务库按日期与场景锁当前行，在同一事务登记唯一回执与切换指针。旧代次拒绝，同代次同编号同摘要幂等，异批次冲突。只有分区没有指针时先对账。
- **关系库。** 暂存带 delivery_id。以日期、场景、查询类型为物理范围，在目标事务中替换范围并写回执。append 按批次和行键去重。upsert 需完整覆盖键清单，先删各键原名次再插入，空键也清除旧尾部。指定子集覆盖不在当前 v2 正式范围。
- **HTTP。** 固定 HTTPS 目标，发送 file、manifest、delivery_id 和幂等键。核对最终回执。没有自动查证能力的目标必须给人工核对路径。跨系统没有共同事务，不能承诺已发文件即时撤销。

### 7.2　怎样从反馈得到可信数据

1. 反馈默认关闭。开启后 v1 业务查询在最终代次复核时写 decisions，存场景、版本、有序返回项和到期时间。落库成功才发 request_id。写失败但资格仍可确认时可给不带编号的结果，漏记单计。预览、下载、未展示的返回项均不作曝光。
2. 每批 1–100 条，同一请求。核有效期、授权、物品属于返回集、实际展示位置合法、非空会话一致，以及决策时间 ≤ 事件时间 ≤ 接收时间。event_id 同摘要算重复，异摘要或重复占位整批 409。非空会话以假名持久化。
3. 按 request_id、item_id、实际 position 关联展示。点击可先到达，发生时间早于展示则不归因。同一次展示每种后续动作只计一次。看板按构建、场景和最近 24 小时决策统计，点击率为 clicked_impressions / impressions，完播率同理。零分母显示“暂无数据”，显示留存不足和未归因数。
4. 联调用 [请求](examples/api/query.json)、[返回](examples/api/result.json)、[事件](examples/api/feedback.json)。返回 B 和 C，实际只展示 B。首批接受 3 条，重放重复 3 条。展示、点击、播放各 1 次，C 无标签。play 经归因且带会话后才进入下一次取数，单独一次无相邻训练对。
5. v2 批量交付的消费日志由接收方保留场景、交付号、构建、实际展示位置和动作，下一批从获准历史视图取数。原始曝光和水位进入独立评估流程。没有线上分流就只报告观察值。如需验证增量，先在业务网关稳定分桶并补曝光归因协议。

<a id="plan"></a>
## 8　工程拆分与验收

### 8.1　第一条纵向测试

从仓库根新建 Go 模块，按项目实际模块名初始化。第一项合并以 `internal/httpapi/related_flow_test.go` 驱动实现，使用 httptest、真实临时 SQLite 和固定时钟 `2026-12-15T02:00:00Z`。每次运行从空目录开始，服务和 UI 共用下列检查。请求中的资源号均从响应提取。

| 操作 | 输入 | 成功断言 | 首个失败断言 |
|---|---|---|---|
| GET /v1/workspace | 管理令牌 | enabled=false、generation=0 | 缺令牌 401，业务令牌 403 |
| POST /v1/imports | multipart 传 kind=table 和 [items.csv](examples/related/items.csv) | 201，5 行，列样例为空 | 重名列 422，超限 413 |
| POST /v1/datasets | 替换 [单表配方](examples/related/dataset.json) 的 import_id，带键 k-d | 202，同键同体得到同号，轮询 ready，exact=true、progress=100 | 同键改有效期 409。另传重复 ID，不得封存 |
| POST /v1/builds | 替换 [策略](examples/related/build.json) 的 dataset_id，带键 k-b | 202，轮询 ready，active_count=4，report 有目录摘要 | profile 或无目录快照拒绝。训练能力未安装不悄悄改路 |
| POST /v1/previews | `{"build_id":"b1","query":{"seed_item_id":"001","top_k":3}}`，替换 b1 | candidate，002、003，理由 TITLE_SIMILAR、SAME_CATEGORY，重启后相同 | 004 永不返回，001 不能与 1 合并，预览不生成决策 |
| PUT /v1/live | action=publish、构建号、代次 0、已审核摘要 | 200，启用并到代次 1，公开查询与预览一致 | 错摘要或旧代次 409，指针与日志均不变 |
| PUT /v1/blocks | item_id=002，blocked=true，代次 1 | 到代次 2，查询、预览和新下载均只得 003 | 导出途中停荐，旧暂存丢弃。重启后停荐仍在 |

前五行是预览合并门槛。正式试用须再完成后两行、两版回退及备份恢复。禁用功能在服务端明确拒绝，不能只隐藏按钮。

### 8.2　建议按以下顺序拆开发单

每张开发单包含代码、异常处理、自动测试和用户可见的修复提示。多人同时开发时用同一份合成输入和契约联调。标号对应主设计的里程碑，不绑定人天。

| 开发单和前置 | 建议新增文件与工作内容 | 自动验收与业务验收 |
|---|---|---|
| A0 底座 | cmd/readyrec/main.go、store/open.go、httpapi/auth.go、web/src/api。启动锁、迁移、静态资源、请求校验、能力发现 | 空库和 2→4、3→4 升级、无权、未来版本、重启。两个协议类型独立生成 |
| A1 单表 · A0 | source/csv.go、dataset/compile.go、app/prepare.go、jobs/slot.go。上传、采样、映射、物化、取消 | 1 万行边界、坏状态、同键重放、互斥、关页恢复。用户看到具体问题列 |
| A2 预览 · A1 | engine/content.go、engine/merge.go、serving/resolve.go、web/src/task。倒排、组限、报告、解释 | 通过 8.1 前五行。旧异步结果不能覆盖新草稿 |
| B 多表 · A2 | dataset/join.go、dataset/tags.go、engine/match.go。父版本、标签、向量、业务分、场景 | 四表逐键、脏标签、超预算、场景独立报告。换表能保留有效映射 |
| C 正式试用 · B | app/live.go、store/live.go、serving/export.go。查询、停荐、撤回、回退、备份、TXT/XLSX | 完成 8.1，演练 5.2。主体撤回后旧文件和依赖可定位 |
| D 反馈 · C，E 外部源 · B | feedback/attribute.go、source/plays.go，按需加 push、SQL、HTTP 驱动 | B 展示归因、C 无标签。混合来源与文件相同。断页和权限漂移失败 |
| B2 分片 · B 的实体与目录子集 | store/manifests.go、dataset/history.go、dataset/features.go。先本机实现多时点和分桶 | 跨日会话、同号换人、迟到修订、缺桶、空用户、两侧键集合一致 |
| G 模型 · B2 | engine/itemcf.go、engine/evaluate.go、app/models.go。实验与生产分开，审批与撤销 | 测试答案不可见、U001 名次 2、fixture 不可批、跨日签名兼容 |
| G2 名单 · G + C | app/score、app/predict.go、web/src/task/batch。独立预测、场景覆盖和人工审核 | 同模型换历史，7 人 28 行逐键逐理由。旧资格和未批模型禁止外发 |
| I 集群 · B2，J 交付 · C | warehouse/attempt.go、warehouse/spark、sink/local.go，按实际目标选一个外部适配器 | 丢提交响应、补桶、远端取消、拒收旧代次。目标已提交但应答丢失只补回执 |
| F、H、K 可选 | F 依赖 D 做单步模型。H、K 依赖 G 的回放能力，做语义或新增训练适配器 | 重载一致、错签名和超时拒绝，固定测试集有可靠收益才讨论扩展生产接口 |

**交付组合。** 文件试用 A0→A1→A2→B→C。课程最短路径从 B 的实体和目录映射开始，B2→G 与 C 并行，汇合到 G2，交付前通过 J 的一个真实目标。已有数仓在 B2 时同步接 I 的一种读法。反馈、树模型和神经网络不阻塞首个名单交付。

**目录与构建。** 当前 `docs/reference` 是参考资产唯一来源。创建应用时将契约和迁移按一次受审变更迁到生产包或在构建临时目录生成嵌入资源，逐字节核对，禁止长期手工维护两套 SQL。前端以锁文件安装、生成类型、类型检查、测试、构建静态资源。Go 只嵌入前端 dist 和必要迁移，运行 vet、单测、竞态与 HTTP 测试后构建 Lite。发行包按白名单复制，排除内部文档、原始数据和连接配置。可选模型与集群包单独锁版本、验摘要和微批。

### 8.3　部署和运行判据

- 初次启动绑定回环地址，私有本机卷保存控制库和产物，挂载只读凭据。局域网走现有 HTTPS 代理，限流、同源、禁共享缓存。日志仅含追踪号、阶段、版本、代次、耗时、计数和受控错误码。指标标签只允许阶段、引擎、场景和结果分类等有限枚举。
- **办公规模**用 2 核 4 GiB、本地 SSD，从 1000、5000 到 1 万物品，分别测 1 和 4 场景。单场景初始目标 120 秒内、峰值小于 2 GiB。查询 10 QPS 持续 10 分钟，叠加构建与停荐，记录 P50/P95/P99，目标 P95 小于 100 ms。
- **课程规模**用 8 核 16 GiB、无 GPU，10 万→100 万→180 万事件。最后一档要覆盖 5 万用户、3000 门课、90 天、K=20。逐键核对结果或空因，零重复、零下架、零越权。实测刷新加一次可接受的恢复时间须小于业务约定窗口。
- **告警动作**按严重度处理。误推或撤回未生效立即停用、阻断旧片并定位接收方。水位缺失、剩余有效期短于下一次刷新、unknown 超过目标约定时限，通知值班者并保留证据。空结果率、受限率、冷启动比例异常先按版本与场景切片，不自动发布或延长有效期。
- **备份恢复**先停写，通过 SQLite 备份接口和引用清单保存一致副本，密钥与最新撤回记录独立保管。新目录以停用状态恢复，跑 integrity_check、foreign_key_check，核文件摘要、许可和时效，重放最新拒绝记录，运行已知正反例后人工启用。撤回记录不全时保持停用。
- **试点验收**建议 5 位非算法使用者中至少 4 人能在 15 分钟内从示例查出结果、解释少给原因。再完成一次换表、停荐和撤回。业务方确认展示定义、允许用途、有效动作、刷新期限、留存和接收方作废方式后才启用对应能力。

### 8.4　现在能验证什么

从仓库根目录执行。第一组读取本机完整设计检查链接和操作清单。第二组包含 PyTorch 实验。第三组只在临时目录内运行本机 Spark，使用合成输入。

```sh
cd docs/reference
bash tests/check_standards.sh
python3.12 -B -m unittest discover -s tests -p 'test_*.py' -v
bash tests/check_spark.sh
```

[统一检查](tests/check_standards.sh) 覆盖 Go 算例、OpenAPI 与 Schema、生成器一致性和 SQLite 事务。[Spark 检查](tests/check_spark.sh) 同时保留固定名次的边界反例，并从三张 CSV 重新计算每个用户的结果，双向 EXCEPT ALL 比较编号、名次与主理由。课程小样假定身份稳定、事件即时可见、维表静态。上述通过只证明这些算例。生产应用、浏览器流程、真实数仓读写、远端接管、容量和业务收益均需另验。
