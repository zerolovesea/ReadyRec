#!/usr/bin/env bash
# 薄 JAR 与网关依赖现场的 Spark/Scala/Hadoop 组合，目标节点解包后本机编译。
set -euo pipefail
cd "$(dirname "$0")/.."
umask 077
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
name=readyrec-yarn-linux-amd64
target="$work/$name"
mkdir -p dist "$target"
for tool in readyrec readyrec-spark readyrec-handoff readyrec-spark-refresh; do
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$target/$tool" "./cmd/$tool"
done
for file in scripts/build_spark.sh scripts/yarn/{build,deliver,gateway,submit}.sh scripts/yarn/make_profile.py \
    warehouse/yarn/{Gateway,Delivery}.java warehouse/spark/src/main/scala/org/readyrec/batch/*.scala \
    docs/sinks.md docs/reference/examples/warehouse/queries.sql docs/reference/api/{course-task,model-plan}.schema.json docs/reference/examples/course_home/{warehouse-task.json,recall.sql,batch.sql}; do
    mkdir -p "$target/$(dirname "$file")"
    cp "$file" "$target/$file"
done
cat > "$target/README.md" <<'DOC'
# ReadyRec 受信提交节点

仅部署到已授权的 Linux x86_64 数据域。先核对外部提供的发行摘要。在部署账号的私有目录解包，加载现场规定的 Java、Hadoop、YARN 和 Spark 配置。构建命令如下。

```sh
sha256sum -c SHA256SUMS
bash scripts/yarn/build.sh
bash scripts/build_spark.sh "$PWD/worker.jar"
```

## Dashboard

从已核验的课程任务生成登记文件。将模板中的业务时点、水位、授权、预算、分桶、训练窗口与实际受信登记对齐。output 使用已授权的主体追加目标和同一业务日。由部署方设置 RR_ADMIN_TOKEN、RR_SINKS、目标连接引用与 RR_SUBJECT_EXPORT=true。

```sh
python3 scripts/yarn/make_profile.py --task "$TASK" --plan-ref plan.json --reviewer "$REVIEWER" --out "$PROFILE"
./readyrec -protocol 2 -addr 127.0.0.1:8080 -data "$LEDGER_DIR" -spark-config "$CONFIG" -spark-profile "$PROFILE"
```

使用受管隧道访问 /?protocol=v2，在 Spark 任务页核对配置后提交数据准备。在训练页选择混合推荐、协同过滤、内容相似或热门推荐，配置每人上限 1–20。按顺序进行审批、预测、名单发布与交付。交付范围不能超过模型上限及目标限额。运维页支持按主体撤回或重新授权，旧批次会停用，已签收副本需通知接收方作废。重新授权后须用新数据重建。

## Hive 落表

见包内 docs/sinks.md 的 Spark SQL 落表说明。受信的 HDFS 登记下可挂接多张授权 Hive 外部表。明确配置可回连的 RR_DRIVER_HOST 以及站点 Hive catalog 后，发布名单并打开「Hive 落表」。选表、确认映射和业务分区，签收后点「查询预览」。控制端不接受自由 SQL。

## 外部定时刷新

模板中的调度字段不启动定时任务。每日 02:00（上海时间），外部定时器可调用下方命令。使用服务所在节点的回环地址、同一组受信配置和凭据管理器注入的 RR_ADMIN_TOKEN。模板由训练页导出，限同一业务日和登记范围。省略 -task 使用已登记的默认策略。

```sh
./readyrec-spark-refresh -addr 127.0.0.1:8080 -spark-config "$CONFIG" -spark-profile "$PROFILE" -day "$BUSINESS_DAY" -task "$TASK"
```

遇到水位未齐或缺片（退出码 3）等待再试。响应 awaiting_approval 时请在 Dashboard 逐项核对、人工审批。审批后按原参数重复执行继续预测。同批次不要编辑配方、授权或输入。命令不发布、不交付。禁止在 Dashboard 账本外另行变更签名审批或发布状态。

部署配置由运维单独提供。离线管理命令为 ./readyrec-spark 和 ./readyrec-handoff。使用原仓库 docs/warehouse.md 和 docs/sinks.md 的部署流程，保留本次 worker.jar，重新打包会改变其字节摘要。发布前要分别审批模型和名单。包内没有站点连接信息、授权、业务数据或自动批准程序。
DOC
(
    cd "$target"
    LC_ALL=C find . -type f -print | LC_ALL=C sort | while read -r path; do
        shasum -a 256 "$path"
    done > "$work/SHA256SUMS"
    mv "$work/SHA256SUMS" .
    shasum -a 256 -c SHA256SUMS >/dev/null
)
COPYFILE_DISABLE=1 tar --format=ustar -C "$work" -czf "$work/$name.tar.gz" "$name"
mv "$work/$name.tar.gz" dist/
cd dist
shasum -a 256 "$name.tar.gz" > "$name.tar.gz.sha256"
shasum -a 256 -c "$name.tar.gz.sha256"
