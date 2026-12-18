# Spark 作业、接管与证据核验

## 可直接复核的范围

[Scala 执行包](../warehouse/spark/src/main/scala/org/readyrec/batch/Main.scala) 实现 `course_home_v1` 的 prepare、fit、predict。目标为 `next_unseen_study`，人群为 `full`。实验沿用静态小样。生产读取五份冻结投影，核对当日历史及审批证据。Dashboard 通过 v2 API 使用提交节点上的同一份 Spark 作业、审批与交付账本。Go 本地执行器使用独立目录。

使用 [MovieLens 100K](https://grouplens.org/datasets/movielens/100k/) 官方归档可运行生产协议的隔离回放。只使用公开样本，模拟历史、兴趣、到达时间以及审批人。实际部署必须登记自己的授权和有效历史。现场脚本仅将经脱敏和转换的五份投影送到提交节点，在该节点编译薄 JAR，逐阶段提交，最后只输出汇总。结果与回执详见实测记录。

```sh
# 本机真实 Spark 与模拟的远端状态接口
python3 scripts/check_spark_local.py "$MOVIELENS_ZIP"
# 现场，先从私有环境提供 RR_SSH、RR_ENV、RR_JAVA_HOME、RR_QUEUE
bash scripts/check_spark_cluster.sh "$MOVIELENS_ZIP"
```

第二个命令在 Linux x86_64 提交节点上使用 Spark 3.3.0、JDK 8、Hadoop 客户端、Python 3 和现有 YARN/HDFS 权限。提交三次顺序任务，另用独立尝试演练远端取消。每次限制一个 Executor、1 核、1 GiB 堆，关闭动态资源分配。成功后先验证本次所有权标记，再删除 HDFS 和提交节点临时目录。如遇在途故障会保留现场，请先按原尝试号对账。禁止重复提交未知终态的尝试。

在具备 Go、匹配的 JDK 和 Spark、Python 与 PyArrow 的环境从仓库根目录运行以下命令。

```sh
go test -count=1 ./internal/warehouse ./cmd/readyrec-spark
go run ./cmd/readyrec-spark verify -job docs/reference/examples/warehouse/predict-job.json
python3 scripts/check_worker.py
```

第一条用模拟网关和真实 SQLite、Parquet 覆盖指纹、丢响应接管、重复提交、授权、错桶、篡改、取消、跨尝试补桶与本地清单封存。第二条只验证 [封套](reference/api/spark-job.schema.json) 及指纹，模拟封套的摘要没有绑定真实文件，不能用于提交。预期指纹为 `6c5fe010cacb8274d9a114beb46b322e7550a08fa22b949bfe241027206abd45`。第三条在临时目录编译并运行本地 JVM 三阶段，用 Go 校验每份 [返回清单](reference/api/spark-result.schema.json)，用 Python 检查 7 人 28 行的课程、名次与理由。该流程不需要 SSH 或业务表。

## Dashboard 操作

### 部署一个 Spark 工作区

1. 在获准的提交节点解包 `make package-yarn` 的发行包，校验摘要，按下文编译网关和薄 JAR。使用专用私有目录，按下文登记 `site.json`、授权、五份输入投影、资源预算、全量范围和 `plan.json`。在 [交付配置](sinks.md) 中登记允许 home、subject、追加且 K 上限满足所需交付范围的目标。公开回放仅接受该次 HDFS 根下的独立版本，可登记[同一回放的 Hive 临时表](sinks.md#spark-hive)。
2. 在私有目录复制 [课程任务](reference/examples/course_home/warehouse-task.json)，保留特征、召回、排序和历史窗口。将 source 的 `as_of` 与计划截止一致，`batch_id` 使用本批编号，`grant_ref`、`watermark_ref` 分别对应授权和五表输入清单。有效期取授权与站点中较早者。将 execution 的桶数和 `budget_ref` 对齐预算。更新 model_plan.split 的四个时点，`complete_through` 取同一截止，模板的数据版本号在训练时替换为已封存版本。output 使用 `by=subject`、`mode=append`、预先登记的 sink_id 和 as_of 对应业务日。
3. 由运维配置好下列路径、审核身份和部署密钥。任务生成器只生成配置，服务启动和每次提交都会进一步校验。工作区不允许同时指定 `-batch-config`。服务只绑定回环地址，使用受管隧道或经授权的同源代理。

```sh
umask 077
python3 scripts/yarn/make_profile.py --task "$TASK" --plan-ref plan.json --reviewer "$REVIEWER" --out "$PROFILE"
# RR_ADMIN_TOKEN、RR_SINKS、目标连接文件由部署环境提供，授权主体交付时开启 RR_SUBJECT_EXPORT=true
./readyrec -protocol 2 -addr 127.0.0.1:8080 -data "$LEDGER_DIR" -spark-config "$CONFIG" -spark-profile "$PROFILE"
```

### 从页面完成一次交付

| 页面 | 操作和证据 |
| --- | --- |
| 总览 → Spark 任务 | 确认用途、队列和业务日。核对逻辑表、去重键与 90 天窗口后提交数据准备 |
| 训练 | 核对主体、行为和排除记录，选择算法，调整 Top K 和每类上限，确认后提交。刷新后可用最近任务恢复 |
| 审核 | 核对产物行数和清单摘要。此处显示生产训练统计。独立留出集效果见验收报告。批准模型后才能提交预测 |
| 推理 | 确认批次和模型，生成全量名单，核对空名单、短名单、冷启动和明细行数。使用获准假名查看名次与理由 |
| 发布 | 确认完整目录摘要，核对代次，切换当前版本。停用、恢复、撤销和回退均需重新核对状态 |
| 交付 | 在已发布版本打开交付，复核目标、日期和每人交付上限后发送。只有接收端核对成功才展示已签收。未决交付按原号对账，不得另起交付号重发 |
| Hive 落表 | 选择授权数据库、目标表及对应列映射，核对日期格式、业务日、场景和每人上限。点击提交并确认写入，签收后用「查询预览」核对实际 SQL 与前十行。无需先发起一次 HDFS 交付 |

控制库 [004 迁移](reference/db/004_spark.sql)保存操作、幂等键和审批意图，尝试号连接 YARN 的登记与对账证据。断线或刷新不取消远端作业。进度百分比表示执行阶段。运行期间避免切换站点配置，重启须保留原配置、域内文件和工作目录。管理令牌仅对应单一管理员角色，部署提供的审核名用于签名审计。需要分权审批的站点仍须接入各自身份管理。调度字段不会自动启动任务。需要周期刷新时，使用[外部定时器入口](spark-refresh.md)。

每次审批、撤销、发布、暂停、恢复和回退在同一事务登记一条 `live_log`。撤下的版本另记 `retired`。审批、计算和交付在 `lineage` 中可沿数据集、模型、名单和回执追溯。首次发布会启用名单，暂停期间发布将继续暂停。回退保留最新目录并停止使用历史主体名单，需重新预测、发布和恢复后才可交付。新业务日须先处理完在途任务，再使用同用途的新登记重启。站点不会将旧批次的输出用作新日期的名单。

<a id="strategy"></a>

### 自定义任务

先在「Spark 任务」核对已登记的业务批次。提交准备后，数据投影和特征快照保持不变。训练页可用同一数据集生成多份模型。修改参数后要重新训练和审批。恢复进行中的任务时请从「最近任务」选择相应模型，核对该模型已经冻结的参数。

| 选择 | 排序与补位 | 可调范围 |
| --- | --- | --- |
| 混合推荐 | 先将 ItemCF 和内容候选按倒数排名融合，热门补位 | 协同 1–100，内容 1–50 |
| 协同过滤 | 按主体共现计算物品余弦相似度，近期学习权重更高 | 协同 1–100，最近 1–5 个会话，每会话 1–20 项 |
| 内容相似 | 用兴趣与内容标签集合的交并比召回，不训练共现边 | 内容 1–50 |
| 热门推荐 | 按去重学习人数排序，人数相同按物品键顺序裁决 | 热门 1–30 |

在训练页展开「任务模板」，填写由英文字母、数字、点、短横线或下划线组成的任务名，最多 128 个字符。导出生成 `task-任务名.json`。任务名用于识别配置和定时配方，已登记的工作区名称保留。重新导入时先预览算法、参数、业务日和目标，点「应用模板」后才改变草稿。导入不提交训练。模板包含本业务日的逻辑登记信息，不含令牌、主体明细或集群连接。妥善保管，跨批次先重新核对水位与授权。外部定时器可通过[刷新命令](spark-refresh.md)的 `-task` 使用同一配置。

所有算法排除已学、已完成、下架和重复项。Top K 为 1–20，每类最多 1–20 项，热门路最多 30 项。主候选池大小从 K 到 100。混合推荐也可调整会话和历史长度。资格过滤、组限或候选不足时保留短名单，空名单附空因。预测使用模型的 K，预览和交付可缩小范围。交付还受目标的 max_k 限制。小范围交付按每个主体的名次截断，使用独立交付号，原批次回执保持不变。

模型请求使用 `plan.history`、`plan.scenes.home` 及 `evaluation_k`。服务端先对照已登记的模板校验其余所有字段。自定义模型写入 `plan_<sha256>.json`，增加 `strategy` 对象，包含 algorithm、top_k、max_sessions、max_items、max_per_group、pool_size、cf_limit、content_limit、fallback_limit。禁用路上限必须为零。旧计划省略该对象时使用默认值。预测再次检查审批签名、参数与权重来源，服务端在发布前按分桶重算候选名次、组限和推荐理由。

<a id="consent"></a>

### 逐主体撤回

在「运维」的人员授权区域输入本数据域的主体键，选择撤回并阅读影响范围。服务端按当前代次检查资格，未知键和过时代次不会推进状态。撤回会在控制事务里封锁当前投影和相关派生物，停用旧名单、作废受影响的交付，取消在途计算。当前模板使用整批训练，无法证明历史模型已消除该主体的影响，所以不能继续服务同批次其余主体。只有该主体的授权状态改变。

旧回执保留用于对账。已发送给接收方的文件需按[交付约定](sinks.md)另行通知接收方作废，失效登记保留待清理状态。响应不明的交付只允许按原号查回执。重新授权仅允许自授权时点起采集。须由数据域更新目标、主体历史和行为投影，按新业务日重新准备、训练、审批、预测、发布并显式恢复。不得更换域密钥以复用旧数据。

### 公开样本临时环境

自定义策略和分级负载见容量复现。回放只在独立目录登记公开样本。

在开发机准备上述 SSH 环境变量、Go 及 Node.js，运行 `cd web && npm ci` 后返回仓库根。两种模式都在提交节点临时启动独占控制台，SSH 只转发两端回环端口。每次使用新随机目录、临时令牌和测试假名。目录保留策略同前，避免中断后再次提交。请在一小时内结束会话。

```sh
bash scripts/check_spark_cluster.sh "$MOVIELENS_ZIP" --interactive
# 或在装有 Chrome 的开发机进行自动化页面验收
RR_SPARK_SHOTS="$PWD/web/output/playwright/spark" bash scripts/check_spark_cluster.sh "$MOVIELENS_ZIP" --dashboard
node web/review.mjs --spark
```

交互模式会打印工作台地址及两个仅当前用户可读的临时文件路径。macOS 上在终端输入 `c` 回车复制本次管理令牌，输入 `p` 复制用于预览的公开样本假名，输入 `q` 停止并清理。请在退出前完成对账。自动验收从登录、准备到签收均操作页面，随后停止服务，用独立 Go 重算和 HDFS 只读回查复核结果。`DASHBOARD_CONFIRMED` 表示页面与独立回读的回执完全相同且本次工作区已经清理。

## 受信提交节点

`readyrec-spark` 是独立的管理命令。Dashboard 直接复用其应用能力，无需在各阶段执行下列命令。已绑定 Dashboard 的工作区仅开放离线 poll、result 和交付回执查证，其他状态变更及预览统一走 Dashboard。请在数据域内使用独立尝试账本，工作区和凭据仅允许部署账号访问。控制端从受管数据域内的目录读取封套、投影及证据。可选择已授权共享卷，也可使用仓库提供的 [YARN 网关](../warehouse/yarn/Gateway.java) 同步到 HDFS。Driver 通过 `spark.readyrec.root` 读取相同内容。队列、目录和凭据均由部署方登记。使用同一私有目录执行 submit、poll、cancel、result 和 seal，不能复制账本给另一写实例。

本机配置示例如下。将路径替换为受信部署值，授权到期后重新核查并登记。

```json
{
  "root": "/mnt/readyrec/experiment",
  "worker_root": "hdfs:///readyrec/experiment",
  "jar": "/srv/readyrec/worker.jar",
  "spark_submit": "/srv/spark/bin/spark-submit",
  "gateway": "/srv/readyrec/application-control",
  "queue": "trial",
  "grant_ref": "grant.json",
  "feature_ref": "feature.json",
  "full_scope_ref": "scope.json",
  "valid_until": "2027-01-01T00:00:00+08:00"
}
```

- 受信计划、输入、资源预算和模型文件直接位于 `root/<ref>`。按原始字节计算 SHA-256。计划的 `grant_ref`、`feature_ref`、`scope_ref` 必须与部署配置一致。参考 [三阶段核验脚本](../scripts/check_worker.py) 构造对应清单。预算含 `max_rows`、`max_buckets` 以及课程任务需要的 `max_popular_pairs`。
- 提交前校验封套、所有逻辑引用、预算、授权时限和 JAR 摘要。命令生成 `root/<attempt_id>` 和独立账本内的摘要文件，先登记 attempts，再使用固定参数数组执行 spark-submit，绑定 YARN 标签、队列、部署根、封套号及摘要。配置不能包含任务提供的 shell 片段。操作命令继承提交节点预先加载的运行环境。
- 部署的 `gateway lookup <attempt_id> <application_id>` 按唯一标签查询。尚未记录应用号时第二个参数为空字符串。成功仅输出一个 JSON 对象，例如 `{"attempt_id":"attempt_17","remote_id":"<YARN application ID>","state":"running"}`。允许的状态为 submitted、running、succeeded、failed、cancelled。未查到、多条匹配或标签冲突时应非零退出。网关须再次独立鉴权，禁止凭用户输入直接停止任意应用。
- `gateway kill <attempt_id> <application_id>` 只向匹配的在途应用发停止信号。必须等下一次 poll 查证终态。网关故障、提交应答丢失、结果未到达时保持待核实。切勿通过更换尝试号绕过未决状态。

```sh
go build -o /tmp/readyrec-spark ./cmd/readyrec-spark
/tmp/readyrec-spark submit -data "$LEDGER_DIR" -config "$CONFIG" -job "$JOB"
/tmp/readyrec-spark poll -data "$LEDGER_DIR" -config "$CONFIG" -attempt "$ATTEMPT"
/tmp/readyrec-spark result -data "$LEDGER_DIR" -config "$CONFIG" -attempt "$ATTEMPT"
```

需要停止在途作业时用 `cancel` 替换 `poll`，随后再次执行 `poll`。同号只能重放完全相同的封套。成功仅代表本次尝试的全部证据核对通过，没有发布、交付或接收端回执的含义。补跑固定桶可使用新的尝试及输出引用，fit 必须全量重算。未取得全量桶的批次不得当作完整名单。

## 域内输出校验

`output_ref` 是唯一新目录，最后写入 `result.json`。控制器按已冻结的角色和本次桶号集合逐条匹配，不接受重复路径、路径穿越、软链接或缺桶。默认 prepare 包含 targets、facts、features.user、features.item、exclusions，fit 包含 transformer、neighbors、popular、content、metrics，predict 包含 candidates、results、coverage。每个角色每桶恰有一个 JSON 数组子清单，空桶为 `[]`。每个文件项含相对名称 name、rows、bytes、sha256。逐项核对大小、原始字节摘要、Parquet 行数及累计值。结果的 `metrics_ref` 指向同一输出内的统计 JSON。成功后执行 result 仍会复查，控制端只输出尝试标识与汇总，不返回个人明细。

## 补桶与本地封存

`poll` 首次确认成功前，会把本次封套、远端应用号、输出引用、结果与统计文件的摘要保存在本机账本的 `spark-proofs/`。即使域内有人重写了结果文件并重新计算全部子清单摘要，后续 `result` 和 `seal` 也会拒绝接受。缺少原始对账证据的旧记录不能直接封存。

假设已登记 256 个桶，第一次尝试成功覆盖 0–253 号桶。补算时只更换尝试号、输出引用和执行桶为 `[254,255]`，保持全部语义摘要、输入引用与所有者一致。确认两次尝试均经 `poll` 进入 `succeeded` 后，执行以下命令。

```sh
/tmp/readyrec-spark seal -data "$LEDGER_DIR" -config "$CONFIG" -attempts "$FIRST,$RETRY"
```

- 单次全量使用 `-attempts "$ATTEMPT"`。最多合并三次成功尝试。只接受明确列出的、相互独立且桶不重叠的成功结果。失败或状态不明的尝试，即使输出目录中有部分文件，也不能直接纳入。fit 只接受单次 `buckets="all"`。
- 每次封存都重新验证授权、JAR、输入、封套、远端号及全部结果文件。所有角色必须逐桶完整且唯一，空桶也必须存在。汇总只按角色累加分片行数，保留各次统计文件的引用和摘要，避免重复累加全局指标。
- 通过后，命令输出本机相对引用 `manifest_ref`、SHA-256 摘要 `manifest_digest`、任务指纹、阶段、尝试数、桶数和各角色总行数。清单位于 `$LEDGER_DIR/spark-manifests/<owner>-<owner_id>.jsonl`，权限为 0600。首行列出任务与按尝试号排序的来源，后续每行按桶号、角色名排序，含来源尝试号和相对于其 `output_ref` 的子清单信息。摘要覆盖文件完整字节，含行尾换行。
- 本机账本须支持硬链接和目录同步。目标文件原子创建，同资源再次封存只接受完全相同的内容。倒序列出尝试不会改变摘要。清单仅记录证据，不复制推荐明细，不批准模型、不切换工作区，也不触发交付。域内源文件和本机账本须一并保留。

## 生产计划和历史快照

执行模板固定 `course_home_v1`、域 `course`、场景 `home`。默认策略为混合推荐和 Top 20，允许的变化见[自定义任务](#strategy)。按稳定主体统计最近 90 天的行为，排除已学习或已完成的课程。用最近五个会话、每会话至多二十个物品形成种子。模型使用每个主体最近五十个不同物品的共现，按余弦相似度各留一百个邻居。预测时按名次融合协同与兴趣匹配，再用热门补位，每个分组最多五项。空键保留在 coverage 中。每一步都会重验用途和上游封存证明。

提交节点先准备以下材料，保存在仅部署账号可写的私有目录。控制库与 HDFS 版本均应按授权期保留及回收。

- `plan.json` 含 template、domain、as_of、training_cutoff、grant_ref、feature_ref、scope_ref。prepare 和 fit 使用相同的业务时点，训练截止等于该时点。predict 使用当天数据时点和已批准模型的训练截止。所有时间使用带时区的 ISO 8601 字符串，精度最多六位小数。
- `feature.json` 是[课程模板](reference/examples/course_home/warehouse-task.json)的 features 数组，包含两组标签、7 天学习次数、30 天学习人数、会话序列与 Jaccard 匹配。改动算子须同步更新两侧实现及测试。
- `grant.json` 含 domain、purpose 和 valid_until。业务授权使用 `recommendation`，隔离测试使用 `public_replay`，后者的交付仅限本次独立回放根下的 HDFS 子目录。控制配置和授权有效期取较早者。部署账号负责鉴权，审核人字段用于审计，不能代替账号认证。
- `scope.json` 含 subjects_digest 和 rows，绑定整份获准主体投影的字节摘要和行数。主体文件排序或兴趣内容变化也会使摘要变化。本版本跨日复用模型要求该投影、域、授权、特征、执行包、桶数不变。目录及行为可更新。
- `budget.json` 登记 max_rows、max_buckets 和 max_popular_pairs，分别限制单表行数、桶数和热门路展开量。单桶发布核验至多处理 25 万主体。分桶应同时考虑长尾和数据倾斜。
- `input.json` 的五个键为 subjects、catalog、interactions、subject_history、catalog_history。每项登记 ref、sha256、rows、from、complete_through、received_at。对应 CSV 表头与课程模板 source.relations 的列名一致，输入使用 UTF-8，字段长度上限 4096。起点至少覆盖 90 天，完整水位与接收时点均等于 as_of。水位证据由受信上游提供。需要排除 90 天之前已学项时请另行评估完整历史来源。
- 行为按 event_id 去重，冲突拒绝，计算只纳入事件发生在观察窗且 arrived_at 不晚于切点的记录。历史按 effective、published 和 revision 恢复可见版本，until 为开区间上界。当前投影须由已知历史证明。投影须由获准上游冻结，本模板没有直接读取现场业务表的权限。

### 提交、审批与回退

同一业务批次可以复用一份计划和预算。每次尝试使用独立的 attempt_id 与 output_ref。以下是三份独立配方，分别保存为 `prepare.json`、`fit.json`、`predict.json`。

```json
{"phase":"prepare","owner_id":"dataset_01","attempt_id":"attempt_data_01","output_ref":"out_data_01","plan_ref":"plan.json","budget_ref":"budget.json","bucket_count":4,"input_ref":"input.json"}
```

```json
{"phase":"fit","owner_id":"model_01","attempt_id":"attempt_model_01","output_ref":"out_model_01","plan_ref":"plan.json","budget_ref":"budget.json","bucket_count":4,"dataset_attempt":"attempt_data_01"}
```

```json
{"phase":"predict","owner_id":"build_01","attempt_id":"attempt_build_01","output_ref":"out_build_01","plan_ref":"plan.json","budget_ref":"budget.json","bucket_count":4,"dataset_attempt":"attempt_data_01","model_attempt":"attempt_model_01"}
```

依次对每阶段执行以下命令，把 PHASE、ATTEMPT 换成本阶段值。poll 需间隔查询至 succeeded，才可 result 和 seal。plan 根据原始字节、封存记录和当前审批生成引用，不登记尝试。不要编辑生成的封套。

```bash
export RR_SPARK_CONFIG="$CONFIG"
common=(-data "$LEDGER_DIR" -config "$RR_SPARK_CONFIG")
readyrec-spark plan "${common[@]}" -recipe "$PHASE.json" > "$PHASE.job"
readyrec-spark submit "${common[@]}" -job "$PHASE.job"
readyrec-spark poll "${common[@]}" -attempt "$ATTEMPT"
readyrec-spark result "${common[@]}" -attempt "$ATTEMPT"
readyrec-spark seal "${common[@]}" -attempts "$ATTEMPT"
```

1. prepare 封存后才能编译 fit。模型和发布的上游引用须为一次全量成功尝试。跨尝试补桶可核验和封存，尚不能直接提升为生产模型或发布版本。
2. fit 封存后由授权人检查训练范围、模型验证结果和预算，再运行 `readyrec-spark approve "${common[@]}" -attempt attempt_model_01 -reviewer "$REVIEWER"`。没有本地签名审批记录的模型不能编译生产预测。手工把 model.json 中的状态写为 approved 也无法提交。
3. predict 封存后，由审核人员在数据域内通过标准输入提供一行获准主体键，运行 `readyrec-spark preview "${common[@]}" -attempt attempt_build_01 -top-k 3 < "$SUBJECT_INPUT_FILE"` 预览前三名。命令只输出构建号、该主体的候选与原因，不能把主体键放在命令行参数中。完成审核后再运行 `readyrec-spark publish "${common[@]}" -attempt attempt_build_01 -reviewer "$PUBLISHER"`。检查返回的 generation 和 manifest_digest。命令核验授权主体集合、覆盖、名次及模型来源，原子更新该账本的发布指针。同版重复发布保持代次。
4. `readyrec-spark rollback "${common[@]}" -attempt "$PREVIOUS_ATTEMPT" -reviewer "$PUBLISHER"` 只能切回指针保存的前一版，并重新核验全部资格。回退会消费上一版指针，保持最新目录并暂停交付。旧名单不可预览、恢复或重发，需要重新预测、发布并显式恢复。独立命令用 `disable`、`resume` 搭配当前 `-attempt` 和 `-reviewer` 切换开关。撤销模型使用 `readyrec-spark revoke "${common[@]}" -attempt attempt_model_01 -reviewer "$REVIEWER"`。已撤销的同一模型不能重新审批。
5. 受信交付进程按明确的构建尝试号和发布代次，调用登记的接收端。要求设置 RR_SUBJECT_EXPORT=true 和[交付登记](sinks.md)。模式默认 append。可选 `-top-k N` 缩小交付范围，省略时使用发布值，查回执时不能传该参数。日期必须与封存的 as_of 所在业务日相同。收到不确定响应时，用完全相同的参数重跑，只查询原交付号。接收端明确拒绝的任务允许使用相同配置和交付号重试。审批已撤回、过期或版本已切换时，使用 `readyrec-handoff "${common[@]}" -lookup "$DELIVERY_ID"` 只读核对原接收记录，输出 reconciliation_only，不会发送名单。已交付文件的作废由接收端执行，撤销审批无法追回副本。

```bash
readyrec-handoff "${common[@]}" -attempt attempt_build_01 -generation 1 \
  -sink "$SINK" -date "$BUSINESS_DATE"
```

### 无挂载卷的 YARN 适配器

从仓库根目录运行 `make package-yarn`。把生成的 Linux amd64 部署包传入获准的提交节点，检查外层摘要、解包并核对 SHA256SUMS。包中没有站点配置、实际数据和自动审核脚本。

在受管节点加载 Java、Spark、Hadoop 和 YARN 客户端配置后，执行 `bash scripts/yarn/build.sh` 和 `bash scripts/build_spark.sh "$PWD/worker.jar"`。前者使用匹配的客户端编译网关和交付程序。后者使用集群 Scala 编译器生成薄 JAR。提交参数用绝对路径绑定 `scripts/yarn/submit.sh` 和 `scripts/yarn/gateway.sh`。worker_root 可以是已创建的 HDFS 私有相对目录，root 使用同域提交节点的私有目录。两侧必须看到同一 HDFS 主目录。Go 控制器按 `-config` 覆盖子进程的 RR_SPARK_CONFIG，同时提供配置与封套的 SHA-256。提交前把尝试对应的配置摘要固定在本机控制库。网关读取引用之前独立核对。提交、查询或取消同一次尝试时必须保留原配置文件的完整字节。旧版尚未终结且缺少配置摘要的尝试须在升级前先由运维对账。

网关按引用上传输入并复核字节，仅查询匹配本账号和尝试标签的 YARN 应用，再核对应用号、名称、类型和队列。远端成功后先取回清单及分片至提交节点的隔离目录，由 Go 校验。默认每阶段最多回收 1 GiB，可由受信部署方用 RR_FETCH_BYTES 收紧或调整，超出限制保持待核实。该适配器适合有界任务。超出网关回收时限或容量的站点请使用域内共享挂载，另做容量验收。程序不会把名单传回开发机。受信提交节点仍可访问主体投影和分片，因此必须具备数据域授权。
