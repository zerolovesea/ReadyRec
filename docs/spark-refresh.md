# Spark 课程按日刷新

[readyrec-spark-refresh](../cmd/readyrec-spark-refresh/main.go) 供外部定时器调用。一次只处理一个上海业务日的课程首页全量批次，最远生成待审核的预测名单。审批、发布、恢复和交付都由管理员另行操作。使用本机 Go 课程执行器时见[本机刷新](refresh.md)。

## 部署和调用

按 [Spark 部署说明](warehouse.md) 在提交节点启动已登记的 v2 服务。命令与服务使用同一份 `-spark-config` 和 `-spark-profile`。定时器读取受信配置、计划、授权、输入清单、特征、预算及主体范围摘要，并检查五路投影文件均为非空普通文件。原始表内容、控制库和结果分片由服务负责核验。由凭据管理器为进程注入 `RR_ADMIN_TOKEN`，避免令牌进入参数、任务和日志。该令牌拥有管理权限，请限制调度账号和脚本修改权限。

```sh
go build -o readyrec-spark-refresh ./cmd/readyrec-spark-refresh
./readyrec-spark-refresh -addr 127.0.0.1:8080 \
  -spark-config "$SPARK_CONFIG" -spark-profile "$SPARK_PROFILE" \
  -day "$BUSINESS_DAY" -timeout 1h
```

`BUSINESS_DAY` 采用 `YYYY-MM-DD`。省略 `-day` 时取启动时的上海日期，跨午夜续跑应显式传入原日期。命令只连接同机回环 IP，禁用代理和重定向。默认使用已登记的计划和 K=20。

### 使用工作台导出的配方

在上述命令后追加 `-task "$TASK"`，其中 `TASK` 指向当天的[课程任务 JSON](reference/api/course-task.schema.json)。保存后避免在审批或续跑期间改动文件。

- `name` 使用 1 至 128 个英文字母、数字、点、下划线或连字符。场景固定为 `home`，`top_k` 为 1 至 20 的整数。
- 来源、特征、样本、执行器、时间切分与工作区一致。模型计划可调整历史长度、召回路及预算。程序将 `model_plan.dataset_id` 占位符替换为本批数据集编号。
- 调度时区使用 `Asia/Shanghai`，保留人工发布。输出须与登记的目标和业务日一致，使用 `by=subject`、`mode=append`。[数仓任务样例](reference/examples/course_home/warehouse-task.json) 展示通用结构，用于本命令前需替换当天逻辑引用、时间及输出配置。

## 外部定时器的处理顺序

1. 上海时间 02:00 检查当天批次。生产窗口截止于当天零点，公开回放以登记的历史时点为准。主体、目录、行为、主体历史和目录历史五路均需有独立引用、正行数、SHA-256、覆盖 90 天的起点，完成水位和接收时点均等于登记的 `as_of`。主体数及摘要须与授权范围相符。缺片、水位或预算未就绪时命令以 3 退出。定时器应记录告警，在约定截止前等待并重试同一天，避免替换为稍晚的快照。上游准备好后还须让服务加载同一份冻结证据。
2. 默认依次提交数据准备、生产拟合、预测。可用 `-until prepare` 只准备数据，或 `-until fit` 最远执行到拟合。命令不会安装日历任务，`schedule.fit` 由外部调度器解释。当前 Spark 工作区要求同一授权批次的模型与数据。周训或手动训练的非训练日可只准备数据，不能套用旧批次模型批推。
3. 模型尚未审批时，命令输出一行 JSON，含 `status=awaiting_approval`、`dataset_id`、`model_id`。管理员在工作台审查并批准该模型后，以同一业务日、相同配置与配方重新执行默认命令。程序只接受原拟合返回的已批准模型，批推前后复核编号及摘要。
4. 成功预测后返回 `stage=predict`、`status=ready`、`build_id` 和覆盖汇总。核对完整目录、覆盖量和样例后人工决定是否发布和交付。命令不会切换现役指针、改变启用状态或延长时效。

退出码 0 包含阶段成功和待审批两种情况，定时器应读取 `status`。参数错误可返回 2，输入未就绪返回 3，其他失败返回 1。命令以业务域、任务版本、业务日、阶段、请求、输入清单和上游封存摘要形成稳定幂等键。同一阶段正在运行时返回原号并每 2 秒轮询，遇到 `BUSY` 或未收到受理回应时用原键退避重试。超时或退出不会取消远端任务。失败、取消、撤权、失效或证据漂移时停止并由值班人员核对。漏跑时只触发一次当前已齐备的窗口。

## 本机复核

```sh
go test -race -count=1 ./internal/sparkrefresh ./cmd/readyrec-spark-refresh
python3 scripts/check_spark_refresh.py /path/to/ml-100k.zip
python3 scripts/check_spark_refresh.py --task /path/to/ml-100k.zip
```

[隔离回归脚本](../scripts/check_spark_refresh.py) 使用已获准使用的 MovieLens 100K、Go、JDK 和本机 Spark。真实 JVM 在本机运行，YARN 提交及查号接口由本机脚本模拟。测试在一次性控制库中模拟一次人工审批。首次调用和待审重跑只有数据及模型两个作业。审批后重启服务并重复调用，两次独立测试各产生三个作业，均覆盖 943 位主体。默认混合召回 K=20 生成 18,828 条推荐，`--task` 的 ItemCF 配方 K=3 生成 2,829 条。两轮均未发布或交付。
