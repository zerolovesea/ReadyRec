# 工程架构与接口

## 1　系统边界

沿用旧设计第 5 章的单向依赖和小型部署方式。首轮由一个 Go 服务承载管理 API、内嵌控制台、编译器和调度器，SQLite 持久化控制状态。训练、在线服务和用户代码有各自的资源与故障边界。团队版先支持一台管理节点、多成员和外部执行器。在需要多控制节点并发接管前，先完成具备相同事务语义的服务端数据库适配和故障演练。

| 位置 | 唯一职责 | 边界 |
| --- | --- | --- |
| 官网、React 工作台 | 公开介绍、项目交互、显示授权投影、保存草稿 | 官网与工作台独立构建，只共享视觉与文案规范。前端不计算线上分数、推断授权或持有集群私钥 |
| Go 入口与应用层 | 身份、项目边界、幂等、审批、资源预算、编译与状态转移 | HTTP、计划任务、恢复器调用同一用例。只有应用层能提交正式发布或交付意图 |
| 领域层 | 样本粒度、时点、图类型、分桶、指标、兼容、业务资格 | 只依赖显式类型、时钟输入与业务策略。不得反向引用驱动、HTTP 或 SQL 连接 |
| 目录、连接器和执行适配器 | 把批准的逻辑计划投影到 Go、本机 Python、JVM Spark 或目标驱动 | 禁止执行器绕过发布服务直接改指针。权限与计算位置分别验证 |
| 控制库与工件存储 | 元数据、审计、版本引用、租约、输入输出清单 | 大文件放项目私有目录或 HDFS，授权内只回传必要汇总。密钥、原始样本和模型权重不进控制表 |
| 在线与流式执行单元 | 预热已批准模型、处理请求和事件，产出决策及运行信号 | 线上只读版本，按受控通道报告健康和水位，不持有审批或训练权限 |

### 个人与团队的启动

个人应用由本机启动器以当前系统用户运行，绑定回环地址。首开显示不落库的引导，首次确认连接、上传或载入样例前幂等创建项目以取得 project_id。启动器经系统用户私有通道与本机服务建立一次启动握手，自动打开浏览器。浏览器入口使用一次性随机证明换短会话，证明经 URL 片段传递，页面立即清除片段，禁止写日志或外链，服务核销后不可重用。此入口不加载第三方脚本。已开户的浏览器刷新继续会话，到期可从启动器重开，无需输入令牌。单独访问裸端口且无有效会话时只显示「从本机启动器打开」。远程作业由本机受信连接访问，集群提交端不能仅凭回环地址向其他账号授予管理权。

团队部署关闭个人引导接口。使用组织登录或团队账号，企业登录采用 OIDC 授权码与 PKCE，绑定 issuer、audience、redirect、state、nonce 和组织成员。账号禁用和角色收回应撤销对应会话并让运行在下一授权检查点停止外发。浏览器使用限定来源的 HttpOnly、SameSite 会话 cookie，团队部署强制 HTTPS 和 Secure。个人回环模式使用独立会话名、主机与端口检查，不在同主机上混用不同用户的管理服务。所有变更验证来源、会话和 CSRF 证明。服务间认证、外发鉴权码与页面会话分开轮换。参照 [OWASP 会话管理](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)、[跨站请求保护](https://cheatsheetseries.owasp.org/cheatsheets/Cross-Site_Request_Forgery_Prevention_Cheat_Sheet.html)和 [OAuth 安全实践](https://datatracker.ietf.org/doc/html/rfc9700)。

| 权限角色 | 默认可做 | 另行授权 |
| --- | --- | --- |
| 查看者 | 查看项目、流程定义、获准指标和报表 | 原始数据、敏感字段、下载、日志明细 |
| 开发者 | 编辑个人草稿、试跑、生成版本、训练、发起审核 | 自定义代码执行、跨域数据、生产交付 |
| 审核者 | 查看脱敏证据，批准或驳回特定版本与场景 | 团队模式默认不审批本人提交。个人模式明确记录本人确认 |
| 运维者 | 登记连接与资源、启停、回退、按批准范围执行交付、核销清理 | 不因拥有机器管理权获得全部明细或模型审批权 |
| 项目所有者 | 维护成员、工作区限额、授权范围与保留规则 | 数据拥有方的授权和接收方认证独立生效 |

每项操作同时检查成员、项目角色、资源授权、用途、有效期与当前撤回状态。个人用户可以兼任全部项目角色。外部源端权限仍由站点决定。新建目标允许录入表名、分区名、文件名、地址和凭据，服务端限制已授权命名空间、路径和允许的协议及端点。连接测试和实际执行都要校验解析结果与重定向。受管的内网连接按部署清单显式批准，限制出站网络。密钥字段只写，回显引用和轮换日期。参照 [OWASP 服务端请求校验](https://cheatsheetseries.owasp.org/cheatsheets/Server_Side_Request_Forgery_Prevention_Cheat_Sheet.html)。

## 2　草稿、图编译和运行位置

画布分为数据与特征、模型开发、发布与推理三种工作图。共享同一个版本包结构和端口检查器。画布坐标、颜色、缩放、注释、折叠、面板宽度与业务定义分开保存。一个节点只持有逻辑引用，不能传递数据库密码、任意宿主路径或 shell 命令。

**算子目录**　每项登记 kind、语义版本、参数模式、端口、粒度、可用引擎、是否需要拟合、是否支持增量或实时、资源估算函数、缺失策略、确定性、代码摘要和输入输出契约。注册冲突阻止启动该扩展。参数面板读取条件化配置，服务端对提交版本再校验。下例是节点片段，参考 [数据章](data.md) 的业务配置。

```json
{
  "id": "recent",
  "kind": "window.count",
  "operator_version": "1",
  "inputs": {
    "targets": "population.rows",
    "events": "ratings.rows"
  },
  "params": {
    "key": ["user_id"],
    "time": "event_time",
    "known_at": "arrived_at",
    "window": "7d",
    "as_of": "targets.decision_at"
  },
  "outputs": {
    "rows": {"grain": ["sample_id"], "fields": {"actions_7d": "int64"}}
  }
}
```

**编译顺序**

1. 读取指定草稿修订或封存图，解析节点、端口和版本引用，检查节点数、边数、环和不可达输出。单节点试跑裁剪至请求的依赖闭包。
2. 自上游推导列类型、实体域、行粒度、时区、唯一性和可知时间。标签路径不能反流到特征，训练专属节点不得出现在实时图。拟合算子拆为训练折 fit 和各折 apply。
3. 校验项目授权、敏感等级、允许迁移的列与目标。按资源支持能力下推筛选、投影和聚合。跨引擎边界明确物化清单、统计信息和交接成本。缺少许可、相应驱动或算子时返回精确节点及建议，禁止静默改算法或复制全表。
4. 确定引擎、分区、数据水位、预算和可复用分片。给出计划差异及风险。默认仅估算，采样和全量运行分别确认。审批相关动作绑定本次确认的摘要。
5. 编译结果锁定输入清单、参数、节点语义、代码、环境、种子、资格、场景和时点。图签名使用规范化 UTF-8 JSON、按键排序、数值规范化与 SHA-256。集合型输入先按稳定键排序，有序端口保持原顺序。配方语义与本次输入/资源共同生成运行摘要。布局修改不影响结果缓存。

### SQL 和 Python 的边界

SQL 节点从输入端口读取逻辑关系，支持可解析的只读 SELECT、CTE、聚合与窗口。按方言解析语法树，验证列、函数、子查询和参数类型，使用有权限约束的只读连接。禁止跨未连入关系、任意文件访问、多个语句和 DDL/DML。预览和整批分别限制扫描、执行时间、并发和结果量。写表通过交付适配器单独完成。

Python 节点声明入口、输入输出模式、依赖锁、随机种子、内存与时限，输出为有上限的列批或私有分片与清单。环境由受信构建过程离线准备并封存摘要。自定义代码运行在独立受限执行环境，非特权、只读输入、单独临时卷、默认断网、无站点密钥，限制 CPU、内存、磁盘、进程树、输出大小和日志。不能直接加载未验证的可执行模型对象。无权限隔离时允许编辑和检查，执行入口给出缺失项。内置训练器与用户自定义代码分别授权。生产版本同时审核代码和依赖摘要。

## 3　控制库与持久化

每个业务对象在项目内有稳定 ID。下表为逻辑最小约束，所有跨表引用须包括项目作用域。用户可见名称无需承担主键用途。

| 数据表组 | 主键与关键列 | 必需约束或索引 |
| --- | --- | --- |
| projects、memberships、grants | project_id、principal_id、role、scope、revision、expires_us | 成员与项目唯一，查询授权按项目、资源、用途与期限 |
| connections、connection_versions、resources | connection_id、revision、driver、namespace、secret_ref、capabilities、checked_us | 别名在项目内唯一，密钥单独存放，探测结果与运行环境版本绑定 |
| snapshots、relations、parts | snapshot_id、parent_id、schema_digest、manifest_ref、watermark_us、cursor | 父子快照不可跨项目。关系与分片号唯一，覆盖与行数核对后推进指针 |
| flows、drafts、flow_versions、view_states | flow_id、revision、semantic_digest、graph_ref、layout_ref | 草稿条件更新。封存后内容不可变。布局按用户保存 |
| label_specs、feature_versions、transform_bundles | id、source_version、signature、fit_snapshot、fold、artifact_ref | 拟合绑定输入和折，列顺序、单位、词表及缺失语义入签名 |
| runs、attempts、run_events、metrics | run_id、attempt_no、engine、remote_id、lease_epoch、seq、state、observed_us | 尝试序号和事件序号各自唯一，远端 ID 在同一执行域唯一，按状态和租约期限取任务 |
| experiments、model_versions、approvals | model_id、version_name、run_id、digest、input_signature、decision、reviewer | 项目内模型和版本名联合唯一。审批记录不可覆写，重审追加决策 |
| releases、routes、deliveries、receipts | release_id、scene、endpoint_id、generation、target_version、delivery_id、digest | 以路由和代次做条件更新，交付意图唯一，回执按交付号和摘要匹配 |
| sink_versions、blocks、invalidations | sink_id、mapping_version、subject_ref、effective_us、receipt_id、status | 目标修订不可变。按主体和有效期检查撤回，外部作废按回执去重并追踪 |
| feedback_events、stream_offsets、checkpoints | source_id、event_id、topic、partition、offset、release_id、state_digest | 按来源与事件号去重。每个消费组和分区有唯一进度，检查点引用固定发布与状态清单 |
| reports、report_versions、subscriptions、alerts | report_id、revision、metric_spec、layout、owner、last_success_us | 按数据源时点、指标定义与报表版本追溯。访问时重新检查授权 |
| schedules、outbox、idempotency、audit、lineage | trigger_id、due_us、request_hash、entity_id、action、parent、child、column | 计划触发键唯一。事件与审计随状态同事务落库，血缘正反向索引 |

数据库保存小型结构和引用。文件先在同域临时位置封存，检查每片角色、字节、行数、键和摘要，全部完成才公布清单。提交和读回均按清单且核对真实位置。孤儿文件经过引用扫描、宽限期和所有权检查后回收。终端用户删除一个被线上引用的对象时，先列影响面并阻止物理删除。合规撤回优先于可复现性，允许保留受限摘要和去标识化处置证据。

## 4　作业、并发和恢复

- 本机默认一个重计算槽，允许按预算增加并发。集群由队列分配，按项目和资源池独立限额。无依赖分支并行属于目标能力。个人版的[推荐模型混合编排](cascade.md)共用一个集群任务槽，按环节依次执行。每个节点的训练和推理分别持久化尝试号、状态与产物摘要，重启后从原尝试核实。在线请求预留独立容量，避免训练阻塞推理和撤回。待执行队列按优先级、等待时间和项目轮转。超预算显示排队、缩小范围、修改配置三种选择。
- 应用层在短事务内登记 run、尝试号和发送意图。调度器有期限地认领并递增租约代次。网关以不可变尝试号登记，发起外部动作前持久化意图。响应丢失进入 unknown，先按原号查询。旧租约写回被拒绝。未证明原提交终止时不创建第二个外部应用。模型训练和推理的完整状态见[实验章](experiments.md)。
- 失败先定位到节点和尝试。允许重用仍有权读取且摘要未变的父节点结果。取消发出后先显示“正在取消”，收齐执行器终态才能释放预算。无法确认时继续查证。调用方关闭浏览器只停止订阅。任务在服务端继续。
- 调度计划登记时区、业务日表达式、最早开始时间、就绪水位、依赖、最大延迟、最大并发、补跑区间和重试预算。按计划修订、逻辑时间与分区生成唯一触发键。夏令时重叠按约定只触发一次，缺失时点顺延并记录。断档列出待补日期，默认先预览。上游缺数保持等待或明确失败，禁止悄悄沿用昨日分区。
- 数据每日更新、模型每周训练、报表每小时刷新可独立设置。自动训练产物先待审。自动批推只用锁定的获批版本。自动交付还需单独授权目标范围和计划有效期。暂停与回退立即阻止旧计划继续外发。
- 个人版现有 GPU 路径使用受信 SSH 和单卡 PyTorch 工作器。设备池排队、多机多卡调度仍属后续设计。静态模拟接口与实际训练授权隔离。

### 个人版 Spark 与 GPU 的执行边界

普通模型计划由 [Go 控制服务](../../internal/studio/graph/service.go)封存，绑定项目内特征签名、来源、工作器代码、资源、GPU 环境和可选的次目标摘要。Hive 各表同时核对来源登记和 GPU 允许列表。Spark 在 YARN 重建特征并保留替代键与原始键的映射。工作台经两条 SSH 连接[中转压缩投影和预测结果](../../internal/studio/graph/hybrid.go)，每份至多 64 MiB，并核验 SHA-256。GPU 工作器只处理该次授权投影，无需 Hive 连接。工作台显示设备和运行摘要，SSH 配置留在本地。

每次尝试按任务号及尝试号隔离。在 GPU 训练阶段，控制服务校验设备与框架版本、进度序列、有限指标及峰值显存。已经显示的轮次不可回退或改写。通过最佳权重重载验证后才封存模型。批量推理需要原训练目录和审批状态。Spark 核对覆盖、还原交付键并生成待发布结果。普通任务与[单时点快照训练](pytorch.md#训练专用快照)共用活动槽，后者复用已登记的投影和原应用号，只允许训练、取消及重试。部署限制和授权字段见[GPU 手册](pytorch.md)。

## 5　接口契约草案

新接口与旧 /v1、/v2 分开维护。首个开发变更应先登记 OpenAPI、图与清单的 JSON Schema、正反示例及兼容策略，再生成类型。以下为产品级接口约定，尚未在运行中的 Dashboard 提供。

**公共约束**　项目入口为 `/v3/projects`，支持列出和创建。身份与能力分别由 `GET /v3/session`、`GET /v3/capabilities` 提供。未明确完整路径时，下表均以 `/v3/projects/{project_id}` 为前缀。ID 仅为引用，访问时重验项目成员。列表返回 items、next_cursor、as_of，排序按业务字段加稳定 ID。游标固定筛选、权限修订和快照。默认 50 条，最多 200 条。样例值和交付查询遵循各自更小上限。

| 资源和动作 | 请求核心字段 | 返回或条件 |
| --- | --- | --- |
| POST /connections、POST /connections/{id}/test | driver、显示名、范围、密钥引用、资源域 | 连接修订和分项连通性。输入密钥通过专门写入接口转换为引用 |
| GET /connections/{id}/catalog、GET /relations/{id} | parent、搜索、cursor、revision | 授权可见的库表、字段、分区与能力 |
| POST /previews、GET /previews/{id} | 关系修订或草稿节点、投影、分区、抽样预算 | 行、列统计、采样声明、时限，过期需重查 |
| POST /uploads、PUT /uploads/{id}/parts/{n}、POST /uploads/{id}/complete | 声明长度、每片及整包摘要、解析选项 | 断点和隔离文件号。完成上传只生成候选内容 |
| POST /snapshots/plan、POST /snapshots | 登记来源、授权列、表名、parent_id、independent，确认时提交 plan_id 和 digest | 先给更新差异与影响，确认后返回快照 |
| POST /snapshots/compose | parent_id、按序排列的 snapshot_id 和 name 引用 | 复核项目归属、授权与预算，按选表顺序生成无关联快照 |
| POST /flows、GET 或 PATCH /flows/{id}/draft | kind、base_revision、节点和边变更 | 新草稿修订与校验问题。单独 PUT /flows/{id}/layout 只改布局 |
| POST /flows/{id}/validate、POST /flows/{id}/versions | draft_revision、输出、版本名、说明 | 推导端口、依赖图、摘要与封存号。不能封存缺失依赖 |
| POST /label-specs、POST /feature-versions | 规则、图版本、选择列、时点与签名 | 不可变样本定义或特征定义 |
| GET /operators、GET /resources、POST /plans | 阶段、引擎、图版本、目标节点、快照、参数与资源 | 能力及不可用原因、plan_id、digest、有效期、复用和预算 |
| POST /runs、GET /runs/{id}、POST /runs/{id}/cancel | plan_id、摘要、模式、模型版本名或目标输出 | 运行、尝试、远端应用、实际用量、日志和产物引用 |
| GET /runs/{id}/events、GET /runs/{id}/metrics、GET /runs/{id}/logs | after_seq、指标、步范围、日志级别 | SSE 增量和游标分页，断线按序号续读，事件迟到按尝试和序号去重 |
| POST /searches、POST /comparisons | 参数空间与预算、运行列表、基准、对比口径 | 搜索父运行或可比性分组、指标与配置差异 |
| GET /model-versions/{id}、POST /model-versions/{id}/compatibility、PUT /model-versions/{id}/approval | 快照、特征签名、版本摘要、意见和预期代次 | 输入差异、能否直接复用、审批凭证 |
| POST /sinks、POST /sinks/{id}/versions、POST /sinks/{id}/validate | 驱动、连接引用、授权范围、字段与分区映射 | 只读预检、脱敏目标、修订和确认摘要 |
| POST /schedules、PATCH /schedules/{id}、GET /lineage、GET /audit | 时区与水位、依赖、对象、方向、时间 | 计划修订、上下游关系、受控审计投影 |

发布、交付、HTTP、事件推理、订阅、报告、撤回和反馈接口见[发布章](serving.md)。统一的结果预览为 `GET /deliveries/{id}/preview`，只对仍有效的签收结果可用。停止任务、停止等待、暂停服务、撤回主体与清除测试资源分别使用不同用例。

### 一次提交与一次错误

训练计划先把模型节点、快照、标签、特征、环境、资源与预算冻结。用户修改任一语义参数后须重新预检。以下仅展示提交阶段，示例缩写的摘要在实际请求中为完整值。

```http
POST /v3/projects/p_movies/runs
Idempotency-Key: train_movies_20261217_001
Content-Type: application/json

{"plan_id":"plan_rank_3","plan_digest":"sha256:…","mode":"train","version_name":"rank-v3"}
```

```json
{"run_id":"run_rank_3","state":"queued","revision":1,"events":"/v3/projects/p_movies/runs/run_rank_3/events"}
```

写操作的唯一键由项目、身份、方法、规范化路径和 Idempotency-Key 组成。另存请求摘要作为比对值。项目前的创建请求以所属个人空间或组织域代替项目。授权检查先于命中查询。相同键与请求返回原资源，不同内容报 409。幂等记录与意图同事务提交。物理交付另有长期唯一约束。编辑带 If-Match 或 base_revision，审批和切换带预期代次。冲突显示可比较的有效修订，不能静默覆盖。

成功创建用 201，异步受理用 202。错误统一包含 code、message、trace_id、issues 和 retryable。401 重新建立身份，403 禁止越权，404 隐藏跨项目存在性，409 解决冲突，413 缩小输入，422 修复节点，429 等待预算，503 对账或检查执行器。连接中断时先按原幂等键恢复结果。

```json
{
  "code": "FEATURE_SIGNATURE_MISMATCH",
  "message": "模型使用元，选定特征使用分。请转换单位后重试。",
  "trace_id": "trace_demo_3",
  "issues": [{"node_id":"rank","port":"features","column":"amount_30d","expected":"CNY","actual":"fen"}],
  "retryable": false
}
```

## 6　运维、迁移与代码评审

**可观测性。** 每次调用关联 trace_id、project_id、run_id、attempt_id、node_id，按需附加发布代次、目标号和远端应用号。日志按结构化级别、阶段和时间过滤，调试明细受限。指标标签只用有限类别，禁止输出原始用户标识、样本、URL 密钥或完整请求。监测排队、租约、失联、预算、分片重试、数据延迟、拒绝率与交付未决时长。首次配置要求选择日志、快照、工件与反馈各自的留存策略。

**迁移和回退。** v3 使用独立私有目录与版本化数据库。旧账本先停止写入并用[原备份规范](../backup.md)生成一致副本。只读扫描报告协议、活跃任务、未决外发、依赖、缺失字段和影响。运行中或结果未知的作业留在原工作区对账。导入器在副本上建立旧 ID 到新 ID 的映射，复制可核实的定义与证据。测试身份、过期授权、密钥、审批权、生产指针及定时器不得自动继承。无法验证的工件只能作为历史记录。对照摘要、数量、类别、名次和空键后允许只读并行对照。明确切换时只允许一个写入方。回退先暂停新调度和路由，核销已发生的外部动作，再恢复旧服务。禁止靠恢复数据库重复外发。

**备份恢复。** 控制库一致快照、关联工件清单、引擎包版本与密钥引用分别备份。校验解包路径、版本和摘要，在新目录恢复。服务先以只读模式检查租约、模型重载和远端回执。恢复演练至少记录可恢复时间点、缺失工件、实际恢复耗时和对账结果。外部授权重新验证后才能开放写入。

**编码规范。** 沿用 [工程规范](../reference/implementation.md) 及仓库 .editorconfig。入口只负责装配。接口由使用方声明，业务规则在领域层维护唯一实现。Go 阻塞操作首参传 context，传播取消和截止时间。React 严格类型、状态联合与生成 DTO，运行时校验外部值。Python 锁定环境，分离输入、拟合、预测与校验。Spark 优先内置表达式，不向 Driver 收集无界明细。SQL 绑定值并校验标识符。跨语言固定样本、时区、散列、排序、并列次键、种子、空值语义和浮点容差。业务编号为文本，时间为带时区输入、UTC 存储，数据库整数微秒用 _us。JSON 用 snake_case，错误用 UPPER_SNAKE_CASE。

公共函数说明约束、失败及副作用。注释解释为何有时点、授权、重试与兼容限制。配置与契约变更同步更新示例、迁移、生成类型、正反用例和本章。交付前运行 Go 格式化、静态检查与竞态测试，前端类型、格式、单测和真实浏览器，Python 格式与重载，JVM 分片与对照，迁移与故障恢复。只有被实际执行的测试可以登记为通过。
