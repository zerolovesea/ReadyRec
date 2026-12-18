# 本机课程批处理

v2 使用独立工作区。Go 执行器接收受信本机 CSV 批次，在私有卷生成分桶 Parquet 和清单。主体列必须是获准在该工作区处理的稳定假名键。禁止把原始号码写入本机映射表。客户端只引用登记批次，不能提交文件位置、SQL 或凭据。

## 演示

把 [task.json](reference/examples/course_home/task.json) 的本机路径设为批次配置。原文件保持不变，服务端只为此类 fixture 绑定同目录的三张课程 CSV。请求中将 `source.driver` 设为 `local`、`execution.features` 设为 `go`，保留 `fit` 与 `score` 为 `go`。按 [批处理契约](reference/api/batch.openapi.yaml) 拆分请求，所有创建请求带唯一的 `Idempotency-Key`。每次使用返回的资源号轮询，得到 `ready` 后再继续。

1. `POST /v2/datasets` 发送 `source`、`features`、`samples`、`execution`，使用 `GET /v2/datasets/{id}` 核对目标、事件、冷用户和问题计数。
2. `POST /v2/models` 发送 `kind=experiment`、绑定真实数据编号的 `plan`、`training_cutoff=plan.split.train_end`、`evaluation_k=20`。在模型报告中检查 `home` 的 `eligible=1`、`mrr_at_20=0.5`、`ndcg_at_20≈0.631`。带 `valid_` 前缀的指标属于验证窗。
3. 静态和合成批次仅用于试算。演示数据即使拟合了生产参数也不能批准或创建正式名单。运行 `go test -v ./internal/app/batch` 可验证固定训练权重、更新历史后 7 人 28 行逐项结果与 [expected.csv](reference/examples/course_home/expected.csv) 相同。独立测试还会构造带历史、水位和授权的隔离合成批次，核对审批、独立预测、预览、导出与撤销。

## 登记本机历史批次

部署方只读配置为 JSON 对象，顶层 `batches` 是批次数组。每个条目必须包含下列字段。

| 字段 | 约定 |
|---|---|
| `source` | 参照 [warehouse-task.json](reference/examples/course_home/warehouse-task.json) 的完整 source，driver 改为 local。填写实际批次、时间、授权、映射和水位编号。每个 batch_id 唯一 |
| `scenes` | 允许的场景数组，例如 `["home"]` |
| `budget_ref` | 与 execution.budget_ref 一致的本地预算编号。features、fit、score 均用 go，分 1 到 256 桶 |
| `files` | 按 source.relations 的角色登记文件，包括 subjects、catalog、interactions、subject_history、catalog_history。配置了 bindings 或 signals 时同样必需 |

下面是 `files.interactions` 单个条目的格式示例。替换为获准批次的实际证据，SHA-256 使用文件完整字节。配置相对路径仅能指向配置目录内的文件。

```json
{
  "path": "events.csv",
  "sha256": "0000000000000000000000000000000000000000000000000000000000000000",
  "from": "2026-08-01T00:00:00+08:00",
  "complete_through": "2026-12-01T00:00:00+08:00",
  "received_at": "2026-12-01T00:00:00+08:00"
}
```

本机执行器采用保守的即时完整水位。所有文件的 `complete_through` 与 `received_at` 都须为该源 `as_of`，`from` 至少覆盖整个观察窗，实验行为源还需覆盖训练截止前的完整观察窗。部署方须确认每个历史切点的水位有效，无法确认的源只能登记为演示或快照。使用带时区的 ISO 8601 时间，支持微秒，业务日按登记时区对应的偏移量提供。版本记录的开始、已知时间与整数修订必填，空结束表示没有结束。当天维表必须与对应历史版本一致。不得仅以当前快照伪造历史。单个 CSV 最多 1 GiB，UTF-8，首行列名唯一，不接受跨行字段。事件最多 200 万行，每个主体最多 10 万条，每桶最多 25 万条。其他单表最多 50 万行。根据可用内存和倾斜选择足够的桶，以上预算不代表通过容量验收。

生产拟合时创建新的 `kind=production` 模型，截止设为当天 `as_of`。可用 `baseline_id` 引用同定义实验。模型由管理员用最新代次与摘要审批，授权仍然有效时才可绑定当天数据创建 `POST /v2/predictions`。必须传完整场景集合。名单按主体分桶，空主体同样保留。预览只读取指定主体所在的结果桶。模型撤销或资格变化后不得外发旧片。模型审批与名单发布是独立步骤。

本机实现聚焦 ItemCF、兴趣 Jaccard 和热门补位。分组计数和带缺失标记的观测值按批次时点封存为诊断特征，不参与 ItemCF 打分。动态号码按事件发生时的有效区间和每个决策时点已知的修订分别取归属。相邻相同归属合并，缺口不延续，重叠拒绝。采用旧版归属定义物化的号码批次需重新准备和训练。审批和封存时复查历史批次有效期，名单截止不晚于当天批次和模型训练来源中较早的许可结束时间。任意监督模型、跨源自动裁决及 Spark 远端执行不由此本机执行器承担。
