// 本地 Hive 验收复用实际 Go 封存器，覆盖空键、前导零、微秒时间戳和 Parquet 物理类型。
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"readyrec/internal/sink"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func main() {
	ctx := context.Background()
	work, err := filepath.EvalSymlinks(os.Args[1])
	check(err)
	mount := filepath.Join(work, "deliveries")
	check(os.Mkdir(mount, 0700))
	file := filepath.Join(work, "mount.json")
	data, err := json.Marshal(map[string]string{"mount_path": mount})
	check(err)
	check(os.WriteFile(file, data, 0600))
	check(os.Setenv("RR_SINK_FIXTURE_FILE", file))
	config := filepath.Join(work, "sinks.yaml")
	check(os.WriteFile(config, []byte(`sinks:
  fixture:
    driver: hdfs
    connection_ref: fixture
    modes: [append]
    by: [subject]
    scenes: [home]
    max_k: 20
`), 0600))
	reg, err := sink.OpenRegistry(ctx, config)
	check(err)
	source := filepath.Join(work, "staging")
	b := sink.Batch{ID: "delivery_" + strings.Repeat("3", 64), ConfigHash: reg.ConfigHash("fixture"),
		Spec:  sink.Spec{Sink: "fixture", Mode: "append", By: "subject", Scene: "home", Date: "1998-04-23", K: 20, Build: "build_test", Generation: 1},
		Until: time.Now().UTC().Add(time.Hour)}
	check((sink.Local{Root: source}).Stage(ctx, &b, func(emit sink.Emit) error {
		if err := emit("empty", nil, nil); err != nil {
			return err
		}
		for i := 1; i <= 6; i++ {
			if err := emit(fmt.Sprintf("%03d", i), []string{"01", "1"}, []string{"POPULAR", "ITEM_CF"}); err != nil {
				return err
			}
		}
		return nil
	}))
	receipt, err := reg.Commit(ctx, source, b)
	check(err)
	request := map[string]any{
		"action": "commit", "table": "demo.rec_detail", "hdfs_uri": mount, "batch": b, "marker": strings.TrimPrefix(receipt, "hdfs-"),
		"columns":    []string{"member_id", "film_id", "pos", "why", "build_id", "generation", "valid_until"},
		"partitions": []string{"day_id", "scene", "delivery_id"}, "date_format": "yyyyMMdd",
	}
	check(json.NewEncoder(os.Stdout).Encode(request))
}
