# v1/v2 服务备份与恢复

本页适用于 `readyrec serve` 启动的服务。要备份个人工作台，请参阅 [`readyrec backup` 和 `readyrec restore` 的操作说明](studio/contracts/operations.md#离线备份及只读恢复)。

工具面向结构版本 3 或 4 的本机 Go 工作区。先停服务，完成作业与未决交付对账。准备三个独立的私有存储位置，分别保管快照、最新拒绝记录和工作区的 `domain.key`。备份含原始业务数据，签名仅用于防止误用密钥或未发现的文件改动，存储介质仍需加密和访问控制。

先[安装 ReadyRec](studio/install.md)，或从仓库根目录运行 `make build` 并将下文的 `readyrec` 替换为 `./dist/readyrec`。以下路径以环境变量指定，命令不接收密钥正文。

```sh
readyrec server-backup save -data "$WORKSPACE" -backup "$SNAPSHOT" -ledger "$REFUSALS"
```

快照目录和拒绝记录文件必须是新路径，父目录需要存在。工具获取与服务相同的排他锁，检查 SQLite 完整性和外键，再使用 SQLite 备份接口复制数据库。仅复制控制库中登记并封存的本地分片及其子清单，按文件校验长度和 SHA-256。签名清单记录协议代次及文件摘要。快照不包含域密钥、令牌、连接配置或目标目录。独立保管密钥，丢失后不能恢复原有撤回映射。

每次撤回、解除、停荐、退役或模型撤销后，停写并单独更新拒绝记录，使用**新文件名**。在外部备份台账记录每次成功的代次和文件位置。旧快照恢复前应再次导出最新记录。

```sh
readyrec server-backup ledger -data "$WORKSPACE" -ledger "$LATEST_REFUSALS"
```

恢复前核实签名记录为最新版本。工具能拒绝低于快照代次的文件，**无法知道离线保管处是否还有更新的记录**。不能确认时请保持服务停止。检查交付目标端已有回执，防止旧控制库漏记后重复发送。

```sh
readyrec server-backup restore -backup "$SNAPSHOT" -data "$NEW_WORKSPACE" \
  -key "$PRIVATE_KEY_FILE" -ledger "$LATEST_REFUSALS"
```

恢复只写新目录，校验文件、签名、数据库与协议，重放拒绝记录、模型撤销和退役信息。代次升到最新记录的下一代，既有下载及交付记录标记失效，保留回执，工作区保持停用。若快照之后已切换现役版本或目录，须重新构建。启动后核对授权、有效期、数据水位、正例和停荐反例，再人工启用。目标端已交付文件的撤回、密钥管理和远端数仓灾备需由部署方独立执行。

可运行 `go test ./internal/store -run TestBackupRestore` 验证锁、错误密钥、拒绝重放、篡改分片、缺空桶和恢复默认停用。


## Spark 工作区

`readyrec server-backup` 会拒绝 Spark 目录。单独复制 SQLite 会丢失签名指针、输入快照和交付证据。部署方应在同一数据域停止写入，先完成 YARN 和接收端对账。冻结控制目录、版本化投影及产物、原始站点和任务配置、实际 worker.jar、HDFS 版本及收据。单独加密保管 `spark-control.key`，不得随控制库或发布包分发。

恢复必须在受管环境保持原路径和字节摘要，在重新开放前核查最新审批、撤销、交付目标和有效期。过期、缺少最新撤销记录、未确认交付或失去原密钥时，保持停用并由运维核实。跨业务日需要新的输入与授权，不能把旧名单当成当天结果。
