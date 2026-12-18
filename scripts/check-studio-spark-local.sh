#!/usr/bin/env bash
# Local, opt-in MovieLens capacity test. Stdout is a stream of aggregate JSON records.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
export SPARK_LOCAL_IP=127.0.0.1
unset HADOOP_CONF_DIR YARN_CONF_DIR SPARK_SUBMIT_OPTS
cores=${RR_STUDIO_BENCH_CORES:-8}
[[ "$cores" =~ ^[1-8]$ ]] || { echo 'Expected 1–8 local task slots' >&2; exit 2; }
home=${SPARK_HOME:-/usr/local/spark}
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
export SPARK_CONF_DIR="$work/conf"
mkdir "$SPARK_CONF_DIR" "$work/classes" "$work/bench" "$work/local"
test -f .rr-private/ml-100k.zip
INPUT="$work/public-v2"
mkdir -m 700 "$INPUT"
cat > "$work/fixture_test.go" <<'GO'
package data

import (
    "os"
    "path/filepath"
    "testing"
)

func TestRankLocalFixture(t *testing.T) {
    archive := filepath.Join("..", "..", "..", ".rr-private", "ml-100k.zip")
    db, h := testService(t, archive)
    var snap Snapshot
    post(t, h, "connections", map[string]string{"driver": "movielens"}, 201, &snap)
    r := Recipe{Name: "spark-window-v2", SnapshotID: snap.ID,
        User: "user_id", Item: "movie_id", Time: "timestamp", Group: "genre",
        LabelKind: "binary", Label: "rating", Threshold: 4, Nodes: []Node{
            {Name: "actions_7d", Op: "count", Days: 7},
            {Name: "rating_mean_7d", Op: "mean", Column: "rating", Days: 7},
            {Name: "group_hash", Op: "hash", Column: "genre"},
            {Name: "interest_genre", Op: "cross", Column: "interest_a", Other: "genre"},
            {Name: "actions_3d", Op: "count", Days: 3},
        }}
    var saved FeatureVersion
    post(t, h, "feature-versions", r, 201, &saved)
    info, err := ExportSpark(t.Context(), db, "p", saved.ID, archive, os.Getenv("OUTPUT"))
    if err != nil { t.Fatal(err) }
    if err = os.WriteFile(os.Getenv("RECEIPT"), []byte(info.Digest), 0600); err != nil { t.Fatal(err) }
}
GO
printf '{"Replace":{"%s/internal/studio/data/fixture_test.go":"%s/fixture_test.go"}}' "$PWD" "$work" > "$work/overlay.json"
OUTPUT="$INPUT" RECEIPT="$work/digest" go test -count=1 -overlay="$work/overlay.json" \
  -run '^TestRankLocalFixture$' ./internal/studio/data >&2
DIGEST=$(cat "$work/digest")

src=warehouse/spark/src/main/scala/org/readyrec/batch
spec=warehouse/spark/src/test/scala/org/readyrec/batch
nice -n 12 java -XX:ActiveProcessorCount="$cores" -Xmx1g -cp "$home/jars/*" scala.tools.nsc.Main \
  -usejavacp -target:jvm-1.8 -d "$work/classes" "$src"/Studio{Features,Isolation,Models,Network,Rank,RankMath,Selection,Trees}.scala \
  "$spec"/{StudioRankSpec,LocalRankBenchmark}.scala >&2
jar cf "$work/worker.jar" -C "$work/classes" .
cd "$work"
nice -n 12 "$home/bin/spark-submit" --master "local[$cores]" --driver-memory 2g \
  --driver-java-options "-XX:ActiveProcessorCount=$cores -XX:MaxDirectMemorySize=384m" \
  --conf spark.hadoop.fs.defaultFS=file:/// --conf spark.driver.host=127.0.0.1 \
  --conf spark.driver.bindAddress=127.0.0.1 --conf spark.ui.enabled=false \
  --conf spark.sql.shuffle.partitions=12 --conf spark.sql.adaptive.enabled=false \
  --conf spark.local.dir="$work/local" --class org.readyrec.batch.LocalRankBenchmark \
  "$work/worker.jar" "file://$INPUT" "$DIGEST" "$work/bench" |
  awk '/^MEASURE / { sub(/^MEASURE /,""); print; fflush(); measured++ } END {exit measured != 27}'
