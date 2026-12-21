# v2 课程定时刷新

[readyrec refresh](../internal/cli/refresh) 是一次性命令，供已有的定时器按阶段调用。它复用同机 ReadyRec 的 v2 HTTP 接口，默认只做数据准备。程序不安装定时计划，不审批模型，不发布、回退或恢复名单。

## 接入前提

1. 按[本机批次登记](batch.md)配置独立的 v2 工作区。上游完成每日封存后，由部署方登记批次、授权、时间水位和文件摘要，生成该业务日的只读任务模板。模板使用[课程任务](reference/api/course-task.schema.json)和[模型计划](reference/api/model-plan.schema.json)两份公开 Schema。模板指向的源和预算由服务端复核。
2. [安装 ReadyRec](studio/install.md) 并按[启动指南](../README.local.md#启动旧版工作台)运行 `readyrec serve -protocol 2`。由受信的凭据管理器向该进程注入 `RR_ADMIN_TOKEN`，禁止将令牌放入参数、模板或日志。默认连接 `127.0.0.1:8080`，可用 `-addr` 改为其他回环 IP 和端口。客户端禁用代理和重定向，接口路径固定。
3. 定时器在上海时间 02:00 检查当天水位。未齐时保留原版，在外部调度系统等待并告警，齐备后再调用。漏跑只提交当前完整业务日。训练频率由调用方按模板的 `schedule.fit` 决定，每周训练可安排在周一。命令本身不等待日历时间。

`-task` 指向固定的普通 JSON 文件，最大 2 MiB，文件本身不能是软链接。使用规范路径，避免冗余的 `./` 和中间的 `..`。默认业务日为上海当天，补跑用 `-day YYYY-MM-DD`。命令检查 `schedule.zone`、`source.as_of` 对应的上海日期、`output.business_date`、模型时间切分和场景，不改写水位或有效期。

## 按阶段调用

以下命令分别在相应的调度或人工确认节点执行。先将 `TASK` 指向该日模板。命令成功时输出一行 JSON，含业务日、阶段、资源号及状态。编号从上一步的 JSON 或管理工作区获得。

```sh
readyrec refresh -task "$TASK" -stage prepare
readyrec refresh -task "$TASK" -stage experiment
```

实验使用训练窗终点，以模板的 `top_k` 评估。准备、实验可用于本机演示，复制 [task.json](reference/examples/course_home/task.json) 后按[演示说明](batch.md)调整源驱动和特征执行器，指定 `-day 2026-12-01`。其余阶段只接受已登记的历史批次。

**生产拟合须显式触发**。审核实验结果后，按当天 `as_of` 拟合，`-baseline-id` 可绑定兼容的实验。首次成功后模型处于待审状态。

```sh
readyrec refresh -task "$TASK" -stage production -baseline-id "$EXPERIMENT_ID"
```

**批推需要已批准的生产模型**。由管理员核对模型摘要并批准后，显式传入模型编号。周内可复用仍有效且兼容的已审批模型。实验、生产拟合和批推均先按同一幂等键准备当天数据，待数据就绪后再提交。批推按模型计划的完整场景集合执行。

```sh
readyrec refresh -task "$TASK" -stage predict -model-id "$MODEL_ID"
```

**交付需要已发布的名单**。管理员检查覆盖、有效期和目录摘要并手动发布后，传入已确认的名单编号和在线代次。命令检查线上启用状态、代次与输入批次，使用模板指定的目标、场景、业务日和写入模式。授权、时效、目标登记和交付范围由服务端再次核验。

```sh
readyrec refresh -task "$TASK" -stage delivery -build-id "$BUILD_ID" -generation "$GENERATION"
```

## 恢复与验证

- 幂等键取规范化任务 JSON 的 SHA-256 版本摘要、阶段及实际请求体的联合摘要。版本包含任务名、域、业务日和输入窗口。重复触发复用原作业号。任务执行中保持模板和参数不变，避免同一业务日产生新版本。
- 每 2 秒轮询一次，遇 `BUSY` 指数退避至最多 30 秒。单次请求超时 30 秒，等待总时限默认 1 小时，可用 `-timeout 2h` 调整。中断只停止本地等待，使用相同参数恢复。服务端作业失败时返回非零退出码，交付 `unknown` 必须核查目标回执，禁止换键重发。
- `go test -race -count=1 ./internal/cli/refresh` 使用临时 SQLite、真实 v2 HTTP 处理器与隔离的合成历史批次，验证五阶段重复提交、审批发布边界、28 行本机交付、业务日校验及未决交付处理。测试管理员仅在临时实例内审批和发布。
