# v1 外部来源与单步训练

文件、整表推送和相邻转移计数都可独立运行。未配置外部来源时，应用不会连接数据库或拉取 HTTP 数据。切换登记或凭据后需重启服务，并重新核对已有版本是否仍获授权。

## 登记只读来源

把 [来源登记示例](reference/examples/api/sources.yaml) 复制到部署方管理的目录，在启动服务的环境中将 `RR_SOURCES` 指向这份 YAML。保留实际启用的关系，逐项确认投影范围。HTTP 请求只能使用 `GET /v1/sources` 返回的 `source_id`、`relation` 和列名。用户不能在请求中传递 SQL、连接地址或凭据。

`connection_ref` 使用英文字母开头的字母、数字和下划线，区分凭据文件时统一转成大写。示例的两份配置分别通过以下环境变量指定文件路径。目标文件只允许当前账号读取，建议以只读卷挂载，权限 0400。请勿把这些文件放入仓库。

| 环境变量 | 文件内容 |
| --- | --- |
| `RR_SOURCE_OPS_READONLY_FILE` | 一个 JSON 对象，唯一字段 `dsn` 为 PostgreSQL 只读 DSN |
| `RR_SOURCE_AUDIO_READONLY_FILE` | 一个 JSON 对象，`origin` 为固定的 HTTPS 源地址，不含路径、查询参数或用户信息。需要认证时另填 `bearer`，只填令牌本身 |

MySQL 使用同样的登记结构，`driver` 设为 `mysql`，`dsn` 使用 go-sql-driver/mysql 格式。数据库账号只授予登记视图的读取权限。远程连接应在 DSN 中启用并验证 TLS。MySQL 底表需支持一致性读。部署方应提供已核实扫描量的视图，文本编号必须由上游原样保留。

每个逻辑 SQL 来源使用一个只读、可重复读事务读取该任务下的所有关系，连接超时 5 秒，单来源读取上限 30 秒，最多读取 10001 行以发现超限。视图反映本次读事务的状态，报告中的采集时点为应用开始读取的时间。仅适用于已确认更新完整的当前表。若存在增量迟到或需按过去时点取数，应由数据域先封存带完整水位的快照。不同来源之间没有全局事务。

## HTTP 快照协议

应用向固定的 `origin` 加登记的 `path` 发起 GET。TLS 证书按系统信任链校验，禁用重定向。上游返回 JSON，每一页均须携带相同的快照号、完整水位、列顺序与总行数。例如首批可以返回以下内容。

```json
{
  "snapshot": "revision-17",
  "observed_at": "2026-12-15T01:00:00Z",
  "total": 2,
  "columns": ["资源号", "名称", "在播"],
  "rows": [["001", "夜雨", "是"]],
  "next_cursor": "offset-1"
}
```

后续请求只携带转义后的 `snapshot` 与 `cursor` 查询参数，尾页必须显式返回 `"next_cursor": null`。单元格只接受字符串或 null。空页、重复游标、列漂移、缺页、总数不符和超限都会使当前任务失败。登记每页行数、页数与解码字节上限时，单表仍不可超过 10000 行、64 列、10 MiB。若上游不支持稳定分页，可改用 [整表推送](reference/examples/api/push.json)。

[混合配方](reference/examples/api/mixed.json) 使用上述两个逻辑关系，另上传 [links.csv](reference/examples/multi_table/links.csv) 和 [people.csv](reference/examples/multi_table/people.csv) 并换入返回的 import_id。物化时把观察时间与有效期调整为真实来源允许的区间。所有来源均完整可用后，才能用该数据集构建 [多场景版本](reference/examples/multi_table/scenes.json)。

`local_feedback` 为本地反馈保留。YAML 中的 feedback 示例不授予读取能力。由 `RR_FEEDBACK_SCENES` 和已配置的写入与查询令牌决定实际可见的关系。应用只读取最近 24 小时内已关联真实展示且含会话的播放。

## 可选 CPU 单步训练

部署方设置 `RR_PYTHON` 为受信 Python 3.12 解释器的绝对路径。验证使用 Python 3.12.7、PyTorch 2.9.0、jsonschema 4.23.0。启动时逐工厂检查微批输出与参数默认值。使用隔离模式启动解释器，依赖需安装在该解释器环境内，不能依靠用户目录或 PYTHONPATH。若自检失败，排查环境或清除该变量后重新启动。未启用时，`next_item_v1` 请求会被拒绝。

行为输入映射与策略见 [单步示例](reference/examples/next_item/build.json)。生产服务按完整会话的首事件时间切分，训练和可用验证对转成冻结词表索引，测试标签只留在 Go 评估器。同一构建中完全一致的训练签名只拟合一次。模型更换示例见 [next_dot](reference/examples/next_item/swap.json)。训练不自动发布。

仅调整融合方式或组限时，可用 `source_build_id` 引用仍有效的当前目录版本或最近成功构建，省略 `training`。行为路只能取已封存且与目标实现兼容的原始候选。省略 `next_model` 时优先继承默认场景的完整实现参数。若没有可唯一确定的匹配版本，系统拒绝重组。重组不会调用训练器，返回的 `training.reused` 为 true，原训练指标仅供追溯。缺少行为封存证明的旧版本仍可查询，若要重新融合需以数据集重新构建或提供新训练输入。

每次尝试新建私有目录，子进程仅继承固定环境，CPU 单线程、随机种子 42、AdamW 学习率 0.01、批量 64、最多 10 轮。进程超时 5 分钟，权重上限 32 MiB。以最低验证损失选轮，同分保留较早轮次，使用受信工厂重载权重后再输出有序候选。Go 验证签名、轮次、损失、权重摘要、种子集合与合法目标。申请取消会结束进程并等待退出。

在仓库根目录执行以下命令即可复验 HTTPS 快照、文件输入、四表关联、转移计数、训练重载和 HTTP 契约。先在受信环境中安装上述 Python 依赖。

```sh
go test ./internal/source ./internal/dataset ./internal/engine ./internal/serving
RR_PYTHON="$(command -v python3.12)" go test -count=1 ./internal/model ./internal/httpapi
```

## 受控数仓小表

以[数仓连接示例](reference/examples/warehouse/connectors.yaml)的 `sources` 和 `batches` 两段为基础。只读登记不要放入 `sinks`。每个批次在 `observed_at` 同级另填 `valid_until`，例如 `"2026-12-23T00:00:00Z"`。时间须按实际授权修改。批次登记代表上游已确认封存，客户端不能自行声明封存或续期。

- HDFS 以只读挂载卷提供 Parquet。给 `RR_SOURCE_LAKE_READER_FILE` 指定私有 JSON 路径。需要绝对根目录、相对文件清单、每个文件的行数和完整字节 SHA-256。示例如下。替换占位摘要后使用。

```json
{
  "roots": {"published_tracks": "/mnt/readonly/tracks"},
  "manifests": {
    "tracks_14_v1": [
      {"path": "day_14/part-0.parquet", "rows": 16, "sha256": "填入64位小写摘要"}
    ]
  }
}
```

- Hive 通过 HiveServer2 驱动访问。Spark SQL 使用固定的 `plays_v1` 模板，对已登记 Hive 关系取列子集，经 Spark Thrift Server 执行。两者均需把 `RR_SOURCE_HS2_READER_FILE` 和 `RR_SOURCE_YARN_GATEWAY_FILE` 中实际使用的变量指向相应私有 JSON。字段为 `java`（Java 可执行文件绝对路径）、`classpath`（由 `make worker` 生成的薄 JAR 和兼容 Spark 的 jars/*）、`url`（jdbc:hive2 连接串）、`user` 和 `password`。参数用输入管道传递。服务不接受用户 SQL。分区只接受已登记的八位日期，读取后核对列名与完整行数。分区须在数据域按修订保持不可变，同一行数下原地改值不能仅靠行数检出。
- 使用[数仓配方](reference/examples/warehouse/dataset.json)和[构建策略](reference/examples/warehouse/build.json)。启动时核对既有物化版本的来源投影、批次许可和授权摘要，沿依赖标记受影响的后代失效。重新登记后需重建，不能用旧批准恢复。连接引用必须稳定对应同一物理数据源。

`bash scripts/check_jdbc.sh` 在隔离的临时 Spark Thrift Server 中执行受控查询。测试使用 16 条合成物品与 640 条事件，逐个种子对照文件输入的前三项及理由。它不会使用现场数据库或生产连接文件。
