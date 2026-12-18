package data

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestSparkRejectsNonPublicBeforeReading(t *testing.T) {
	db, _ := testService(t, "")
	for _, source := range []string{"file", "projection"} {
		snap := Snapshot{ID: "s_" + source, Tables: []Table{{Name: "ratings", Source: "movielens"}, {Name: "users", Source: source}, {Name: "movies", Source: "movielens"}}}
		v := FeatureVersion{ID: "v_" + source, SnapshotID: snap.ID, Recipe: Recipe{SnapshotID: snap.ID}}
		if err := db.Create(t.Context(), "p", "snapshot", snap.ID, snap); err != nil {
			t.Fatal(err)
		}
		if err := db.Create(t.Context(), "p", "feature_version", v.ID, v); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(t.TempDir(), "input")
		_, err := ExportSpark(t.Context(), db, "p", v.ID, "missing", dir)
		if err == nil || err.Error() != "该版本包含普通文件或数据库投影，不允许导出至集群" {
			t.Fatal(err)
		}
		if _, err = os.Stat(dir); !os.IsNotExist(err) {
			t.Fatal("read or created output before provenance verification")
		}
	}
}

func TestSparkPrivateFilesNeverOverwrite(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	previous := filepath.Join(dir, "feature.json")
	if err := os.WriteFile(previous, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeSparkInput(t.Context(), dir, map[string][]byte{}); err == nil {
		t.Fatal("replaced previous inputs")
	}
	b, err := os.ReadFile(previous)
	if err != nil || string(b) != "original" {
		t.Fatal(err)
	}
	if names, err := os.ReadDir(dir); err != nil || len(names) != 1 {
		t.Fatal(err, names)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := writeSparkInput(t.Context(), dir, nil); err == nil {
		t.Fatal("public directory accepted")
	}
}

func TestSparkPublicFeatureBinding(t *testing.T) {
	archive := filepath.Join("..", "..", "..", ".rr-private", "ml-100k.zip")
	if _, err := os.Stat(archive); os.IsNotExist(err) {
		t.Skip("supply the approved MovieLens 100K archive")
	}
	db, h := testService(t, archive)
	var snap Snapshot
	post(t, h, "connections", map[string]string{"driver": "movielens"}, 201, &snap)
	r := Recipe{Name: "private-version-name", SnapshotID: snap.ID, User: "user_id", Item: "movie_id", Time: "timestamp", LabelKind: "binary", Label: "rating", Threshold: 4, Group: "genre",
		Nodes: []Node{
			{Name: "actions_7d", Op: "count", Days: 7},
			{Name: "rating_mean_7d", Op: "mean", Column: "rating", Days: 7},
			{Name: "group_hash", Op: "hash", Column: "genre"},
			{Name: "interest_genre", Op: "cross", Column: "interest_a", Other: "genre"},
			{Name: "private-feature-name", Op: "sql", FromFeature: true, Column: "rating_mean_7d", OtherFeature: true, Other: "actions_7d", Expression: "COALESCE(x / NULLIF(y, 0), :secretScale)", Parameters: map[string]*float64{"secretScale": param(0)}},
			{Name: "buckets", Op: "bucket", FromFeature: true, Column: "actions_7d", Width: 5},
			{Name: "logged", Op: "log", FromFeature: true, Column: "actions_7d"},
			{Name: "missing", Op: "missing", Column: "interest_b"},
			{Name: "time_num", Op: "number", Column: "timestamp"},
			{Name: "sum", Op: "sum", Column: "actions_7d", FromFeature: true, Days: 2},
		}}
	var v FeatureVersion
	post(t, h, "feature-versions", r, 201, &v)
	dir := filepath.Join(t.TempDir(), "input")
	info, err := ExportSpark(t.Context(), db, "p", v.ID, archive, dir)
	if err != nil {
		t.Fatal(err)
	}
	inspect, err := InspectSpark(t.Context(), db, "p", v.ID, archive)
	if err != nil || !reflect.DeepEqual(info, inspect) || info.Rows != 100000 || len(info.Files) != 4 || info.Files["feature.json"] != info.Digest {
		t.Fatal(err, info.Counts)
	}
	for file, sha := range info.Files {
		name := filepath.Join(dir, file)
		fi, e := os.Stat(name)
		if e != nil || fi.Mode().Perm() != 0600 {
			t.Fatal(e, name)
		}
		b, e := os.ReadFile(name)
		if e != nil || digest(b) != sha {
			t.Fatal(e, name)
		}
		for _, forbidden := range []string{v.ID, snap.ID, r.Name, "private-feature-name", "secretScale", "COALESCE(x", "gender", "zip_code", "occupation"} {
			if bytes.Contains(b, []byte(forbidden)) {
				t.Fatal("unexpected private metadata", file, forbidden)
			}
		}
	}
	if os.Getenv("RR_STUDIO_SPARK_LOCAL") == "1" {
		want, err := Load(t.Context(), db, "p", v.ID)
		if err != nil {
			t.Fatal(err)
		}
		exerciseLocalSpark(t, dir, info, want)
	}
	snap.Tables[0].Digest = snap.Tables[1].Digest
	if err = db.Put(t.Context(), "p", "snapshot", snap.ID, snap); err != nil {
		t.Fatal(err)
	}
	if _, err = InspectSpark(t.Context(), db, "p", v.ID, archive); err == nil {
		t.Fatal("forged table provenance accepted")
	}
}

// The optional integration probe compiles only StudioFeatures and runs in
// local mode with a file-only filesystem and its own empty Spark configuration.
func exerciseLocalSpark(t *testing.T, dir string, binding SparkInput, want *Dataset) {
	t.Helper()
	work := t.TempDir()
	worker, err := filepath.Abs("../../../warehouse/spark/src/main/scala/org/readyrec/batch/StudioFeatures.scala")
	if err != nil {
		t.Fatal(err)
	}
	probe := `package org.readyrec.batch
import org.apache.spark.sql.SparkSession
object StudioFeatureProbe {
  def main(args:Array[String]):Unit = {
    val spark=SparkSession.builder.master("local[2]").getOrCreate()
    try {
      spark.conf.set("spark.readyrec.studio.featureDigest",args(1))
      val df=StudioFeatures.run(spark,args(0),1)
      df.write.json(args(2))
      df.unpersist(true)
      args.drop(3).map(_.toInt).foreach { copies =>
        val large=StudioFeatures.run(spark,args(0),copies)
        require(large.count()==copies*100000L && large.select("user").distinct.count()==copies*943L)
        large.unpersist(true)
      }
    } finally spark.stop()
  }
}`
	probePath := filepath.Join(work, "StudioFeatureProbe.scala")
	if err := os.WriteFile(probePath, []byte(probe), 0600); err != nil {
		t.Fatal(err)
	}
	asURL := func(p string) string { u := url.URL{Scheme: "file", Path: p}; return u.String() }
	args := []string{asURL(dir), binding.Digest, asURL(filepath.Join(work, "out"))}
	if os.Getenv("RR_STUDIO_SPARK_COPIES") == "1" {
		args = append(args, "10", "18")
	}
	runFeatureProbe(t, "StudioFeatureProbe", []string{worker, probePath}, args...)
	byID := map[string]Sample{}
	for _, row := range want.Rows {
		byID[row.ID] = row
	}
	files, e := filepath.Glob(filepath.Join(work, "out", "part-*.json"))
	if e != nil {
		t.Fatal(e)
	}
	checked := 0
	for _, name := range files {
		f, e := os.Open(name)
		if e != nil {
			t.Fatal(e)
		}
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			var v sparkReference
			if e := json.Unmarshal(scanner.Bytes(), &v); e != nil {
				t.Fatal(e)
			}
			row, ok := byID[v.ID]
			if !ok || row.User != v.User || row.Item != v.Item || row.Split != v.Split || row.Group != v.Group || row.Time != v.Time || row.Known != v.Known || row.Y != v.Label || row.Weight != v.Weight || !slices.EqualFunc(row.X, v.X, func(x, y float64) bool { return math.Abs(x-y) <= 1e-10*math.Max(1, math.Abs(x)) }) {
				t.Fatal("Spark feature mismatch at sample " + v.ID)
			}
			delete(byID, v.ID)
			checked++
		}
		f.Close()
		if err := scanner.Err(); err != nil {
			t.Fatal(err)
		}
	}
	if len(byID) != 0 {
		t.Fatalf("missing %d rows", len(byID))
	}
	t.Log("each Go/Spark value verified for " + strconv.Itoa(checked) + " samples")
}

func TestSparkProgramBindings(t *testing.T) {
	users := Join{"ratings", "users", "user_id", "user_id", "inner"}
	movies := Join{"ratings", "movies", "movie_id", "movie_id", "left"}
	snap := Snapshot{Base: "ratings", Joins: []Join{movies, users}}
	recipe := Recipe{User: "user_id", Item: "movie_id", Time: "timestamp", Available: "timestamp", LabelReady: "timestamp", LabelWindowHours: 6, AsOf: "1998-04-23T00:00:00Z", LabelKind: "binary", Label: "rating", Threshold: 4, Group: "genre", TrainPercent: 65, ValidPercent: 20}
	compile := func(s Snapshot, r Recipe, nodes ...Node) (sparkManifest, error) {
		r.Nodes = nodes
		return sparkProgram(FeatureVersion{Recipe: r}, s)
	}
	mean := Node{Name: "historical", Op: "mean", Days: 7, Column: "rating"}
	m, err := compile(snap, recipe, mean, Node{Op: "sql", FromFeature: true, Column: mean.Name, Expression: "X+1"}, Node{Op: "cross", Column: "interest_a", Other: "genre"})
	if err != nil || m.Nodes[1].Left != "@0" || m.Window != 6 || m.Train != 65 || m.Valid != 20 || m.Nodes[2].Right != "genre" {
		t.Fatal(err, m)
	}
	unjoined := Snapshot{Base: "ratings"}
	noGroup := recipe
	noGroup.Group = ""
	if _, err := compile(unjoined, noGroup, mean); err != nil {
		t.Fatal(err)
	}
	for _, s := range []Snapshot{unjoined, {Base: "users"}, {Base: "ratings", Joins: []Join{movies, movies}}, {Base: "ratings", Joins: []Join{{"ratings", "movies", "user_id", "user_id", "left"}}}} {
		if _, err := compile(s, recipe, mean); err == nil {
			t.Fatal("accepted invalid joins", s)
		}
	}
	if _, err := compile(unjoined, noGroup, Node{Op: "hash", Column: "interest_a"}); err == nil {
		t.Fatal("unbound user column")
	}
	for _, n := range []Node{
		{Op: "hash", Column: "rating"}, {Op: "cross", Column: "genre", Other: "rating"}, {Op: "missing", Column: "timestamp"},
		{Op: "sql", Column: "rating", Expression: "x+1"}, {Op: "sql", Column: "genre", Expression: "x from users"},
		{Op: "number", Column: "future", FromFeature: true}, {Op: "hash", Column: "private"}, {Op: "custom", Column: "genre"},
	} {
		if _, err := compile(snap, recipe, n); err == nil {
			t.Fatal("invalid feature port accepted", n)
		}
	}
	for _, mutate := range []func(*Recipe){
		func(r *Recipe) { r.User = "movie_id" }, func(r *Recipe) { r.Time = "rating" }, func(r *Recipe) { r.Item = "genre" },
		func(r *Recipe) { r.Available = "other" }, func(r *Recipe) { r.LabelReady = "other" }, func(r *Recipe) { r.Group = "interest_b" },
		func(r *Recipe) { r.Label = "timestamp" }, func(r *Recipe) { r.Weight = "rating" }, func(r *Recipe) { r.AsOf = "" }, func(r *Recipe) { r.LabelKind = "none" },
	} {
		r := recipe
		mutate(&r)
		if _, err := compile(snap, r, mean); err == nil {
			t.Fatal("invalid target accepted", r)
		}
	}
}

func TestSparkSealedVersionIdentity(t *testing.T) {
	store, mux := testService(t, "")
	ctx := t.Context()
	tab, err := seal(ctx, store, "p", "events", "file", matrix{[]string{"x"}, [][]string{{"1"}, {"2"}, {"3"}}})
	if err != nil {
		t.Fatal(err)
	}
	snap := Snapshot{ID: "snap_a", Base: "events", Tables: []Table{tab}}
	if err := store.Create(ctx, "p", "snapshot", snap.ID, snap); err != nil {
		t.Fatal(err)
	}
	r := Recipe{Name: "first", SnapshotID: snap.ID, LabelKind: "none", Nodes: []Node{{Name: "x", Op: "number", Column: "x"}}}
	var v FeatureVersion
	post(t, mux, "feature-versions", r, 201, &v)
	if _, err := Load(ctx, store, "other", v.ID); err == nil {
		t.Fatal("cross-project version accepted")
	}
	if _, err := Load(ctx, store, "p", v.ID); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*FeatureVersion){
		func(x *FeatureVersion) { x.ID = "other" }, func(x *FeatureVersion) { x.SnapshotID = "other" },
		func(x *FeatureVersion) { x.Recipe.SnapshotID = "other" }, func(x *FeatureVersion) { x.Name = "renamed" },
		func(x *FeatureVersion) { x.Columns = []string{"y"} }, func(x *FeatureVersion) { x.LabelKind = "binary" },
		func(x *FeatureVersion) { x.Recommendation = true }, func(x *FeatureVersion) { x.Rows++ }, func(x *FeatureVersion) { x.Signature = "" },
	} {
		x := v
		mutate(&x)
		if _, err := loadVersion(ctx, store, "p", v.ID, x, snap); err == nil {
			t.Fatal("accepted changed version metadata", x)
		}
	}
	// A replacement under the same key must never change the already
	// authorized source of comparison rows or pass a later normal Load.
	other := snap
	other.ID = "snap_b"
	if err := store.Put(ctx, "p", "snapshot", snap.ID, other); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(ctx, store, "p", v.ID); err == nil {
		t.Fatal("accepted changed snapshot ID")
	}
	if frozen, err := loadVersion(ctx, store, "p", v.ID, v, snap); err != nil || frozen.SnapshotID != snap.ID {
		t.Fatal("did not evaluate the verified snapshot", err)
	}
}

// Both feature integration tests use a fresh, local-only Spark configuration.
func runFeatureProbe(t *testing.T, entry string, sources []string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	work := t.TempDir()
	home := os.Getenv("SPARK_HOME")
	if home == "" {
		home = "/usr/local/spark"
	}
	classes := filepath.Join(work, "classes")
	conf := filepath.Join(work, "conf")
	for _, d := range []string{classes, conf} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	run := func(program string, args ...string) {
		cmd := exec.CommandContext(ctx, program, args...)
		cmd.Dir = work
		cmd.Env = []string{"HOME=" + work, "PATH=" + os.Getenv("PATH"), "SPARK_LOCAL_IP=127.0.0.1", "SPARK_HOME=" + home, "SPARK_CONF_DIR=" + conf, "LANG=en_US.UTF-8"}
		if j := os.Getenv("JAVA_HOME"); j != "" {
			cmd.Env = append(cmd.Env, "JAVA_HOME="+j)
		}
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %s\n%s", program, err, output[max(0, len(output)-3500):])
		}
	}
	run("java", append([]string{"-Xmx1g", "-cp", filepath.Join(home, "jars", "*"), "scala.tools.nsc.Main", "-usejavacp", "-target:jvm-1.8", "-d", classes}, sources...)...)
	jar := filepath.Join(work, "feature.jar")
	run("jar", "cf", jar, "-C", classes, ".")
	opts := []string{"--master", "local[2]", "--class", "org.readyrec.batch." + entry, "--conf", "spark.ui.enabled=false", "--conf", "spark.hadoop.fs.defaultFS=file:///", "--conf", "spark.sql.shuffle.partitions=4", jar}
	run(filepath.Join(home, "bin", "spark-submit"), append(opts, args...)...)
}
