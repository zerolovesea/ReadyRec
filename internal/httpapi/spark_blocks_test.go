package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"readyrec/internal/app"
	"readyrec/internal/store"
	"readyrec/internal/warehouse"
)

// 在真实 HTTP 已签收的名单上撤回一位用户，另一个预测任务仍在远端执行。
func sparkWithdraw(t *testing.T, api *sparkEndpoint, root string, prepare, predict, spec, receipt object) {
	t.Helper()
	request := api.request
	ds, model := predict["dataset_id"].(string), predict["model_id"].(string)
	build, delivery := spec["build_id"].(string), receipt["delivery_id"].(string)
	inflight := request("POST", "/v2/predictions", "admin", "inflight", predict, 202)["build_id"].(string)
	sparkOutput(t, api.db, root, inflight)
	q := object{"scope": "subject", "subject_id": "u1", "blocked": true, "expected_generation": 1}
	request("PUT", "/v2/blocks", "admin", "", q, 409)
	q["expected_generation"] = 2
	request("PUT", "/v2/blocks", "service", "", q, 403)
	q["subject_id"] = "u10"
	request("PUT", "/v2/blocks", "admin", "", q, 403)
	q["blocked"] = false
	request("PUT", "/v2/blocks", "admin", "", q, 403)
	if old := child(request("GET", "/v2/workspace", "admin", "", nil, 200), "live"); old["active_id"] != build || old["enabled"] != true || old["generation"] != float64(2) {
		t.Fatal("误输主体导致停用", old)
	}
	q["subject_id"], q["blocked"] = "u1", true
	live := request("PUT", "/v2/blocks", "admin", "", q, 200)
	check := func(v object, generation int) {
		t.Helper()
		body, _ := json.Marshal(v)
		if v["projection_invalidated"] != true || v["generation"] != float64(generation) ||
			v["enabled"] != false || v["active_id"] != nil || v["previous_id"] != nil ||
			v["catalog_id"] != nil || strings.Contains(string(body), "u1") {
			t.Fatal("撤回后仍能消费历史投影或泄露主体", v)
		}
	}
	check(live, 3)
	request("PUT", "/v2/blocks", "admin", "", q, 409)
	q["expected_generation"] = 3
	check(request("PUT", "/v2/blocks", "admin", "", q, 200), 3)
	verify := func() {
		t.Helper()
		for _, path := range []string{"datasets/" + ds, "models/" + model, "builds/" + build, "builds/" + inflight, "deliveries/" + delivery} {
			j := request("GET", "/v2/"+path, "admin", "", nil, 200)
			if j["status"] != "invalidated" || strings.HasPrefix(path, "deliveries/") && (j["receipt"] != receipt["receipt"] || j["digest"] != receipt["digest"]) {
				t.Fatal("历史资源未失效或丢失签收证据", j)
			}
		}
		workspace := request("GET", "/v2/workspace", "admin", "", nil, 200)
		check(child(workspace, "live"), 3)
		if workspace["publishable_id"] != nil {
			t.Fatal("撤回产生候选")
		}
		request("POST", "/v2/previews", "admin", "", object{"build_id": build, "scene": "home", "top_k": 3, "subject_id": "u1"}, 409)
		request("POST", "/v2/datasets", "admin", "new-data", prepare, 403)
		request("POST", "/v2/predictions", "admin", "new-prediction", predict, 403)
		request("POST", "/v2/deliveries", "admin", "new-delivery", spec, 403)
		request("PUT", "/v2/live", "admin", "", object{"action": "resume", "expected_generation": 3}, 409)
		if got := request("POST", "/v2/deliveries", "admin", "send", spec, 202); got["status"] != "invalidated" || got["receipt"] != receipt["receipt"] {
			t.Fatal("旧幂等键触发重发", got)
		}
	}
	verify()
	key, err := os.ReadFile(filepath.Join(api.ledger, "domain.key"))
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("subject\x00u1"))
	var pseudo string
	var n int
	if err = api.db.Read.QueryRowContext(t.Context(), `SELECT entity_id,(SELECT count(*) FROM invalidations WHERE reason='SUBJECT_REVOKED' AND cleanup='pending')
 FROM blocks WHERE scope='subject' AND blocked_us IS NOT NULL`).Scan(&pseudo, &n); err != nil || pseudo != hex.EncodeToString(mac.Sum(nil)) || n != 5 {
		t.Fatal("假名键或失效清单不正确", n, err)
	}
	var attempt string
	if err = api.db.Read.QueryRowContext(t.Context(), "SELECT attempt_id FROM attempts WHERE resource='model/'||?", model).Scan(&attempt); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(api.ledger, "spark-revoked", attempt+".json")); err != nil {
		t.Fatal("未撤销历史审批", err)
	}
	// 模拟接收方已签收而本地最终写入丢失。恢复时只能查原号，不能重交。
	if err = api.db.Write(t.Context(), func(tx *sql.Conn) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE spark_api_jobs SET status='unknown',doc=json_set(doc,'$.Status','unknown','$.Receipt','') WHERE id=?`, delivery)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	api.stop()
	api.start()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(30 * time.Millisecond) {
		err = api.db.Read.QueryRowContext(t.Context(), `SELECT count(*) FROM spark_api_jobs WHERE status='invalidated'`).Scan(&n)
		if err == nil && n == 5 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("撤回期间的在途任务或回执未对账", n, err)
		}
	}
	verify()
	q["expected_generation"], q["blocked"] = 3, false
	check(request("PUT", "/v2/blocks", "admin", "", q, 200), 4)
	q["expected_generation"] = 4
	check(request("PUT", "/v2/blocks", "admin", "", q, 200), 4)
	request("POST", "/v2/datasets", "admin", "reauthorized-old", prepare, 403)
	if err = api.db.Read.QueryRowContext(t.Context(), `SELECT count(*) FROM live_log WHERE (generation=3 AND action='block') OR (generation=4 AND action='unblock')`).Scan(&n); err != nil || n != 2 {
		t.Fatal("撤回或重新授权未记账", n, err)
	}
	api.stop()
	api.start()
	check(child(request("GET", "/v2/workspace", "admin", "", nil, 200), "live"), 4)
}

func sparkDeniedStart(t *testing.T, ctx context.Context, dir string, cfg app.Config) {
	t.Helper()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if s, err := app.New(ctx, db, cfg); err == nil {
		s.Close()
		t.Fatal("包含未授权数据的投影获准启动")
	}
}

func TestSparkWithdrawalSurvivesNewBatch(t *testing.T) {
	cfg, root, profile := sparkSite(t)
	api := sparkEndpoint{t: t, cfg: cfg, ledger: t.TempDir()}
	defer api.stop()
	api.start()
	request := api.request
	q := object{"scope": "subject", "subject_id": "u2", "blocked": true, "expected_generation": 0}
	request("PUT", "/v2/blocks", "admin", "", q, 200)
	api.stop()
	keyPath := filepath.Join(api.ledger, "domain.key")
	key, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(keyPath, make([]byte, 32), 0600); err != nil {
		t.Fatal(err)
	}
	sparkDeniedStart(t, t.Context(), api.ledger, cfg)
	if err = os.WriteFile(keyPath, key, 0600); err != nil {
		t.Fatal(err)
	}
	const next = "2026-12-03T00:00:00+08:00"
	child(profile, "prepare", "source")["as_of"] = next
	child(profile, "plan", "split")["complete_through"] = next
	sparkWrite(t, filepath.Dir(cfg.SparkProfile), "profile.json", profile)
	read := func(name string) object {
		doc, err := warehouse.ReadObject(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return doc
	}
	plan := read("plan.json")
	plan["as_of"], plan["training_cutoff"] = next, next
	sparkWrite(t, root, "plan.json", plan)
	input := read("input.json")
	for _, v := range input {
		f := v.(object)
		f["complete_through"], f["received_at"] = next, next
	}
	sparkWrite(t, root, "input.json", input)
	// 依次剔除目标、历史和行为，任一角色残留该主体都须拒绝。
	for _, src := range []struct{ role, data string }{
		{"subjects", "user_id,interest_tags\nu1,x\n"},
		{"subject_history", "user_id,effective,until,published,revision,interest_tags\nu1,2025-01-01T00:00:00Z,,2025-01-01T00:00:00Z,1,x\n"},
		{"interactions", "event_id,user_id,course_id,behavior,event_time,session_id,scene,arrived_at\ne1,u1,c1,study,2026-11-01T00:00:00Z,s1,home,2026-11-01T00:00:00Z\n"},
	} {
		sparkDeniedStart(t, t.Context(), api.ledger, cfg)
		f := child(input, src.role)
		f["sha256"], f["rows"] = sparkWrite(t, root, src.role+".csv", []byte(src.data)), 1
		if src.role == "subjects" {
			sparkWrite(t, root, "scope.json", object{"subjects_digest": f["sha256"], "rows": 1})
		}
		sparkWrite(t, root, "input.json", input)
	}
	api.start()
	live := child(request("GET", "/v2/workspace", "admin", "", nil, 200), "live")
	if live["generation"] != float64(2) || live["projection_invalidated"] != false || live["enabled"] != false {
		t.Fatal(live)
	}
	request("POST", "/v2/datasets", "admin", "clean", child(profile, "prepare"), 202)
}

// 模拟冻结已提交、签名与控制库对账结束前服务退出。不允许回滚已经生效的撤回。
func TestSparkWithdrawalInterrupted(t *testing.T) {
	cfg, _, profile := sparkSite(t)
	api := sparkEndpoint{t: t, cfg: cfg, ledger: t.TempDir()}
	defer api.stop()
	api.start()
	exec := func(stmt string) {
		t.Helper()
		if err := api.db.Write(t.Context(), func(tx *sql.Conn) error {
			_, err := tx.ExecContext(t.Context(), stmt)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER test_stop_after_freeze BEFORE UPDATE ON spark_api_control
 WHEN json_extract(OLD.doc,'$.Pending.Action')='block' AND json_extract(NEW.doc,'$.Pending') IS NULL
 BEGIN SELECT RAISE(ABORT,'STOP_AFTER_FREEZE'); END`)
	q := object{"scope": "subject", "subject_id": "u1", "blocked": true, "expected_generation": 0}
	api.request("PUT", "/v2/blocks", "admin", "", q, 500)
	verify := func() {
		t.Helper()
		live := child(api.request("GET", "/v2/workspace", "admin", "", nil, 200), "live")
		if live["generation"] != float64(1) || live["enabled"] != false || live["projection_invalidated"] != true {
			t.Fatal("冻结后错误开放投影", live)
		}
		api.request("POST", "/v2/datasets", "admin", "frozen", child(profile, "prepare"), 403)
	}
	verify()
	exec("DROP TRIGGER test_stop_after_freeze")
	api.stop()
	api.start()
	verify()
	var blocks, logs int
	var cleared bool
	if err := api.db.Read.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM blocks WHERE blocked_us IS NOT NULL),
 (SELECT count(*) FROM live_log WHERE action='block'),json_extract(doc,'$.Pending') IS NULL FROM spark_api_control`).Scan(&blocks, &logs, &cleared); err != nil || blocks != 1 || logs != 1 || !cleared {
		t.Fatal("重启未按原意图完成冻结", blocks, logs, cleared, err)
	}
}
