# 授权交付目标

本机目标 `local` 只追加独立目录。要把名单交给另一个系统，将 `RR_SINKS` 设为部署方的 YAML 配置路径。只登记已由接收方确认的目标、场景、查询类型和交付方式。每个目标固定一个物理范围，禁止把同一库表或接口换名重复登记。域名别名、数据库搜索路径及物理范围重叠需由部署方进一步核对。

```yaml
sinks:
  daily_http:
    driver: http_upload
    connection_ref: reports_api
    path: /recommendations/daily
    modes: [append]
    by: [item]
    scenes: [default]
    max_k: 6
  members_pg:
    driver: postgres
    connection_ref: member_writer
    table_prefix: rr
    modes: [replace_partition, upsert]
    by: [subject]
    scenes: [home]
    max_k: 20
```

把 `RR_SINK_REPORTS_API_FILE` 和 `RR_SINK_MEMBER_WRITER_FILE` 分别设为两份私有 JSON 文件的路径。文件权限建议 0400，连接或令牌不应出现在 YAML、浏览器、日志或仓库内。HTTP 文件字段为 `origin` 和可选的 `bearer`，前者为固定 HTTPS 源地址，不含路径和查询参数。若接收方由私有 CA 签发证书，可以再指定 `ca_file` 为 PEM 信任根文件绝对路径，该目标将只信任指定的根证书。关系库文件只有 `dsn` 字段，按实际驱动使用 PostgreSQL 或 go-sql-driver/mysql 的连接格式。写权限与只读来源分开配置，远端连接应验证 TLS。主体交付还要求开启 `RR_SUBJECT_EXPORT=true` 并具备当前有效的主体授权。

## HTTPS 接收协议

Go 从本机暂存目录只读上传，POST 到登记的固定路径，使用 multipart/form-data。三个文件字段名和文件名均依次为 `manifest.json`、`coverage.csv`、`result.csv`。请求带以下头。

| 请求头 | 值 |
| --- | --- |
| Idempotency-Key | 本次 delivery_id，接收方必须据此去重 |
| X-ReadyRec-Digest | result.csv 的 SHA-256 小写十六进制摘要 |
| X-ReadyRec-Manifest-SHA256 | manifest.json 的 SHA-256 小写十六进制摘要 |
| Authorization | 仅在登记了 bearer 时发送的 Bearer 令牌 |

接收方校验交付号、清单摘要、两份 CSV 的摘要、行数、有效期和可接受代次，确认已对消费者生效后以 200 或 201 返回下列格式。回执号只允许字母、数字、下划线、点号与连字符，首字符为字母或数字，最长 128 字符。以下摘要只用于展示格式。

```json
{
  "delivery_id": "delivery_example",
  "status": "committed",
  "row_count": 48,
  "digest": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "receipt": "ack_17"
}
```

如果接收端先返回 202，适配器最多轮询五次 `GET {登记路径}/{delivery_id}`。查询成功需返回 200 和同一格式的回执。接口不跟随重定向。超时、断连、状态或摘要不符时保持未核实，不能重新发送一份替代批次。启用该目标前，接收方必须支持交付号查询和原子去重。

## PostgreSQL 与 MySQL

由接收方管理员在独立数据库或受控 schema 执行 [接收表 DDL](receiver.sql)。MySQL 使用 `driver: mysql`，采用 InnoDB 及区分大小写的 `utf8mb4_bin` 排序规则。若修改表前缀，须将 DDL 中的 `rr_` 与登记的 `table_prefix` 对齐。交付账号只需要这些表上的受限 DML 权限，不能创建或修改表结构。

| 表 | 作用 |
| --- | --- |
| rr_head | 按业务日期、场景、入口类型锁定当前代次，阻止旧交付覆盖 |
| rr_receipts | 按交付号记录内容摘要、总行数、回执号 |
| rr_coverage | 每批逐键实际条数，含空结果 |
| rr_result | 按交付号分开的长表。CSV 的 rank 存为 item_rank |
| rr_keys | 按日期、场景、入口和查询键指向使用中的交付号 |

一次目标事务内按 128 行分批绑定参数，写明细、覆盖清单及回执，并更新控制行。重复的同号同摘要请求只返回原回执。三种模式按以下方式消费。

- `append` 保留独立批次。按指定交付号消费已签收的结果，允许同代次另交新批。
- `replace_partition` 替换指定日期、场景和查询类型的全部指针，不触及其他分区。
- `upsert` 只替换本批覆盖清单中的键指针。空结果也要切换指针，防止继续展示旧推荐。

同一消费范围应使用固定的更新方式。后两种方式要求新的交付代次严格大于上次，消费者通过 `rr_keys` 关联 `rr_coverage` 和 `rr_result`。以下查询中的参数由业务端绑定，按需要选用驱动对应的占位符。

```sql
-- 每个可消费的键输出若干行。item_count 为零时，名次和物品编号为空。
SELECT k.query_key, c.item_count, d.item_rank, d.item_id, d.reason, d.valid_until
FROM rr_keys k
JOIN rr_coverage c ON c.delivery_id = k.delivery_id AND c.query_key = k.query_key
LEFT JOIN rr_result d ON d.delivery_id = k.delivery_id AND d.query_key = k.query_key
WHERE k.business_date = ? AND k.scene = ? AND k.entry_kind = ?
ORDER BY k.query_key, d.item_rank
```

消费前须核对有效期及当前资格，并落实通知作废和旧批回收策略。关系库历史明细仍按交付号保留。受信的接收方按批准期限清理已失效的数据，保留必要的回执证据。停荐发生在外部提交期间或之后时，应阻止旧批继续消费并按回执联系接收方确认作废。本机控制事务无法远程撤回已经发出的文件。

## 验证

`go test ./internal/sink` 通过本地 TLS 服务验证 HTTP 上传与签收。具备 PostgreSQL 或 MySQL 服务端工具时，可运行以下脚本。每次只在临时目录初始化新库，禁用 TCP，仅使用该目录的 Unix socket。脚本同时验证只读来源、重复签收、过时代次拒绝和空键覆盖，退出时停止并清理本次进程和数据。

```sh
bash internal/sink/test_sql.sh postgres
bash internal/sink/test_sql.sh mysql
```

## HDFS 挂载卷

在数据域内将授权的专用 HDFS 目录挂载到提交节点，配置 `RR_SINKS`，并在其 `sinks` 下登记目标。例如使用以下内容。

```yaml
sinks:
  archive:
    driver: hdfs
    connection_ref: archive_writer
    modes: [append]
    by: [subject]
    scenes: [home]
    max_k: 20
```

将 `RR_SINK_ARCHIVE_WRITER_FILE` 设为只允许本账号读取的 JSON 文件，内容形如 `{"mount_path":"/mnt/readyrec/exports"}`。目录须预先存在且仅供这个接收目标使用。挂载点负责身份认证，必须具备同目录原子重命名、排他创建、关闭同步和写后可读能力。启动前和运维切换期间确认挂载健康，卸载后应阻止对底层空目录写入。服务不自动挂载目录，不修改 Hadoop 配置，不提交 Hive SQL。只支持 append，明确按交付号消费版本。

每批写入 `versions/<delivery_id>/`。单个查询键的名次不会跨片。每个数据片最多 4096 行，配对的覆盖片最多 4096 个键。读取约定如下。

| 文件 | 核对和消费方式 |
| --- | --- |
| `_SUCCESS` | 仅在确认提交后出现，内容为 manifest.json 的 SHA-256。缺少此标记不能消费 |
| `manifest.json` | 包含交付范围、配置摘要、截止、行数、空键数、原始数据及覆盖摘要，以及每片的相对路径、行数、长度和摘要 |
| `data/part-*.parquet` | 标准长表。query_key 和 item_id 保持文本，rank 为 32 位整数，generation 为 64 位整数，valid_until 为 UTC 微秒时间戳 |
| `coverage/part-*.parquet` | 每键一行，query_key 为文本，count 为实际条数。零条时不向明细补空物品 |

控制端回读 Parquet，重建两份规范 CSV 的摘要后才生成完成标记。原交付号查询会再次核对全部文件，签收号为 `hdfs-` 加清单摘要。遇到未知提交时检查同一交付号，不得新建替代批次。按业务日、场景和入口隔离的 `fences` 目录拒绝旧代次提交。若进程中断留下 `.commit`，先停写，核对远端完成标记与账本、确认无在途写入，再由管理员清理对应锁。新批不自动使旧文件从远端消失。接收端必须按最新通知核对可消费的交付号和资格，单独处理撤回。

`go test ./internal/sink -run TestHDFS` 在私有临时文件系统验证多片读回、空键、首零、回执重放、旧代次、篡改、目录重定向和错误预设。此测试不能替代现场 HDFS 挂载语义和权限验证。

## Hive 分区交付

部署方按 [queries.sql](reference/examples/warehouse/queries.sql) 预建独立外部 Parquet 表。挂载目录要求与 HDFS 目标一致，服务独占写入该挂载和表，Hive 读取身份须有权访问服务创建的目录和文件。只允许追加不可变三元组，按回执选择可消费的批次。此适配器不执行 `replace_partition` 或 `upsert`。一个物理表只允许一种入口类型，避免 `seed_id` 中的不同编号空间混用。

```yaml
sinks:
  detail_hive:
    driver: hive
    connection_ref: hive_writer
    modes: [append]
    by: [item]
    scenes: [default]
    max_k: 20
```

将 `RR_SINK_HIVE_WRITER_FILE` 指向权限为 0400 的私有 JSON 文件。以下地址均为占位值。生产部署使用受信的 Java、Hive JDBC 驱动和通过 `bash scripts/build_spark.sh /opt/readyrec/worker.jar` 构建并核验的 JAR。登录信息从匿名管道传给 JVM，避免出现在命令行。为 JDBC 连接启用服务端身份校验，账号仅可查看目标表、读取指定分区和登记新分区。

```json
{
  "mount_path": "/mnt/hdfs/demo/readyrec",
  "hive": {
    "url": "jdbc:hive2://warehouse.example.invalid:10000/default;ssl=true",
    "user": "delivery",
    "password": "<由部署方注入>",
    "table": "demo.rec_detail",
    "location": "hdfs://warehouse/demo/readyrec",
    "java": "/opt/jdk/bin/java",
    "classpath": "/opt/readyrec/worker.jar:/opt/spark/jars/*"
  }
}
```

`mount_path` 必须映射到同一数据域中的 `location`，元数据 `LOCATION` 最终指向 `location/versions/<delivery_id>/data`。两者映射关系需由部署方在启用前确认。单机测试使用与本机挂载真实路径完全一致的 `file:/...` 地址。禁止跨账号共享表、通过不同挂载点或连接别名登记同一写入范围。

交付先在同卷私有临时目录生成七列明细和独立的覆盖表，回读 Parquet 并重建规范 CSV 摘要。预检确认表结构、外部表类型、存储格式和交付号不存在后，才原子重命名目录。业务日期去掉连字符作为 `dt`，与 `scene`、`delivery_id` 组成唯一分区。仅执行新增分区，随后从 JDBC 查询实际分区、位置、行数、代次、构建号和有效期。成功回执为 `hive-` 加清单摘要。目录内的 `_READY` 表明文件已封存，消费者必须等控制端确认交付。

提交状态未知时，使用原交付号和配置摘要重新核对文件与元数据，禁止再次执行登记。已登记同号的重放只查询回执。保留的 `.commit` 锁防止旧提交在下一代次后才生效，须停写并确认无在途操作，核对分区和本地账本后由管理员清理。若挂载和 JDBC 数据不一致，先阻止消费再核对权限、路径和摘要。

运行 `bash scripts/check_hive.sh` 在本地临时 Spark Thrift Server 和 Derby 中验证新增分区、独立查询、同号重放、错分区、旧代次和多余文件拒绝。脚本不读取现场连接配置。

## 提交节点直连 HDFS

没有挂载卷时，`hdfs` 的独立连接文件可改用 hdfs_uri 与 gateway。hdfs_uri 为已授权账号 HDFS 主目录下的 `readyrec-<独立编号>/deliveries`，gateway 为部署节点 `scripts/yarn/deliver.sh` 的绝对路径。使用 `bash scripts/yarn/build.sh` 编译 JVM 接收程序。父目录由部署方预先建立并隔离权限。进程环境 RR_HDFS_TARGET 须与 hdfs_uri 完全相同，提交、计算和交付的权限应分别核定。只支持 append。

[交付命令](warehouse.md)按发布代次和名单指纹确定交付号。提交前写入独占的交付意图。接收端复算每个角色的文件摘要和行数，使用带代次检查的同卷原子改名，把候选目录追加到 `versions/<delivery_id>`，最后独立回读。回执以 `hdfs-` 加清单摘要表示。重试仅按原号读取，校对长表、空键和覆盖摘要。遇到未决提交或残留的 .commit 锁，请先在数据域内核对版本与清单，禁止删除后盲目重发。

<a id="spark-hive"></a>
## Dashboard 通过 Spark SQL 写 Hive

### 操作

在课程工作区完成审批、推理和发布，从「推理」页或「运维 → 交付与回执」打开「Hive 落表」。选择获准的数据库、目标表和字段映射方案。选表会更新列映射和分区键，切换方案也会选中对应表。页面只发送逻辑目标号，库表名、字段及分区名由提交节点确定。

选业务日期的格式和每人交付上限，核对覆盖人数、空结果、有效期、目标列及分区。业务日取已发布的历史快照，场景固定为 home，交付号由服务生成。只支持追加独立分区。点击「提交落表」，复查确认框后「确认写入」。无需先手动交付 HDFS。若使用较小的上限，以截断后回执的实际明细行数为准。

「接收方已确认」且签收号以 `hive-` 开头才表示已经完成写后验证。展开回执并点「查询预览」，服务会在同一 Hive catalog 重新核对本次签收分区，按人员和名次排序，显示实际执行的 SQL 及最多十行。查询限管理端，不接收自定义 SQL。停用、过期、撤回、切换代次后旧回执只用于对账。接收方须另行停用已交付的副本。

### 部署

此路径使用 Spark 自带的 Hive catalog 和已配置的远端 Metastore。独立的 HiveServer2 JDBC 适配器见上文。提交账号需具备本目标表元数据读取、新增分区、分区查询和专用 HDFS 根的读写权限。请先加载站点 Spark、Java、YARN、Hadoop 和 Hive 配置，确保 YARN 容器能回连提交端。设置 `RR_DRIVER_HOST` 为提交端可达地址。启用 `RR_SUBJECT_EXPORT=true`。使用新构建的 worker.jar。可选的 `RR_HIVE_LOG_DIR` 必须是受限的私有绝对目录，诊断日志可能含站点信息。

在 `RR_SINKS` 的 sinks 下登记默认直连 HDFS 目标及其 Hive 子目标，示例如下。Spark 任务的 sink_id 仍为 archive。每张物理表只登记一个方案，新增映射请另登记独立表和目标号。队列、入口、场景、单人条数必须在父目标和工作区的授权范围内。

```yaml
sinks:
  archive:
    driver: hdfs
    connection_ref: archive
    modes: [append]
    by: [subject]
    scenes: [home]
    max_k: 20
  rec_user:
    driver: hive
    connection_ref: rec_user
    modes: [append]
    by: [subject]
    scenes: [home]
    max_k: 20
```

`RR_SINK_ARCHIVE_FILE` 使用上文直连 HDFS 配置。将 `RR_HDFS_TARGET` 设为同一个专用根。将 `RR_SINK_REC_USER_FILE` 指向权限为 0400 的文件，以下库名、根目录、程序路径和队列为示例。两份连接配置使用完全相同的 hdfs_uri 和 gateway。列名、表名及库名只接受以小写字母起始的小写字母、数字和下划线，限 64 字符。

```json
{
  "hdfs_uri": "readyrec-demo/deliveries",
  "gateway": "/opt/readyrec/scripts/yarn/deliver.sh",
  "spark_hive": {
    "parent": "archive",
    "table": "demo.rec_user",
    "columns": ["user_id", "course_id", "ranking", "reason", "build_id", "generation", "valid_until"],
    "partitions": ["biz_date", "scene", "delivery_id"],
    "date_formats": ["yyyyMMdd", "yyyy-MM-dd"],
    "queue": "default",
    "submit": "/opt/spark/bin/spark-submit",
    "jar": "/opt/readyrec/worker.jar"
  }
}
```

由部署方在已授权的库预建 Hive 外部表。替换下列位置，使其精确对应提交账号的 HDFS 主目录下 `<hdfs_uri>/hive/<库>/<表>`，并预先建好该专用目录。列顺序固定映射 query_key、item_id、rank、reason、build_id、generation、valid_until，保留字符串编号的前导零。分区列依次映射业务日、场景和交付号，全部为 STRING。

```sql
CREATE EXTERNAL TABLE demo.rec_user (
  user_id STRING, course_id STRING, ranking INT, reason STRING,
  build_id STRING, generation BIGINT, valid_until STRING
)
PARTITIONED BY (biz_date STRING, scene STRING, delivery_id STRING)
STORED AS PARQUET
LOCATION 'hdfs://warehouse/user/example/readyrec-demo/deliveries/hive/demo/rec_user';
```

### 校验与恢复

- Go 将配置摘要、日期格式、交付范围、内容与覆盖摘要封存。配置摘要绑定 spark-submit、worker.jar 和交付网关的文件内容，未完成对账前应保留原文件。直连网关生成 `versions/<交付号>`，其中含明细及空键覆盖。Hive 尚未登记时禁止凭这个中间文件消费。
- Spark 以 YARN client 模式校验外部表类型、列序、分区、SerDe 和位置，复核封存文件、键集合、每人名次连续性、条数、物品唯一性及有效期。映射后写入独立暂存目录，逐片检查 Parquet 列和物理类型。源明细按人员与名次唯一，因此可用总行数相等、源明细与目标的集合差为空来核对全量内容。通过后原子改名到 `<表目录>/<交付号>/data` 并执行一次 ADD PARTITION。查表核实分区位置、总行数和全量内容后才签收。
- Spark 3.3.0 的向量化读取器无法读取部分封存分片使用的 `DELTA_LENGTH_BYTE_ARRAY` 编码。Hive 写入和回查会话单独关闭 `spark.sql.parquet.enableVectorizedReader`，保留原分片字节和摘要，不调整集群默认配置。
- 未决状态按原号只读核实，禁止猜测成功、换号补写或手工删锁。未能证明已登记时保留账本和远端现场，核实原任务终态、分区位置及摘要后处理。目录和映射发生变化时先恢复原登记。
- 本机可运行 `bash scripts/check_spark_hive.sh`。具备授权的站点可加载已有连接环境后运行 `RR_SPARK_HIVE=1 bash scripts/check_spark_cluster.sh /path/to/ml-100k.zip --dashboard`，交互体验改用 `--interactive`。测试使用 default 队列。若站点已提供授权测试库，启动前同时导出 `RR_HIVE_DATABASE` 和 `RR_HIVE_PREFIX`。前缀以小写字母开头，限 26 位字母、数字或下划线。只创建并清理 `<前缀>_detail_<运行号>`、`<前缀>_user_<运行号>` 两张临时外部表，不做库级变更。两项均未配置时使用独立随机库，需要建库和删库权限。启动器读取未入库的 `.rr-private/cluster.env` 和 `.rr-private/hive.env`，样本位置为 `.rr-private/ml-100k.zip`。交互模式请在任务结束并确认回执后按 q 回车，确认清理成功。所用外部表及文件只用于本次公开回放。
