package archive

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// Local models, reports and deliveries may contain values from a materialized
// table. Their provenance does not always identify every input. Restrict the
// entire project, including older versions and later switches to local files.
// The project list lives in the global scope, not inside this projection.
const hiveProjects = `
 SELECT project FROM resources
 WHERE (kind IN ('snapshot','update_plan') AND EXISTS (
   SELECT 1 FROM json_each(CAST(resources.body AS TEXT),
      CASE kind WHEN 'snapshot' THEN '$.tables' ELSE '$.snapshot.tables' END) AS t
   WHERE json_extract(t.value,'$.source') = 'hive' OR json_type(t.value,'$.hive') = 'object'))
 OR (kind IN ('feature_version','spark_history') AND json_extract(CAST(body AS TEXT),'$.hive')=1)
`

var errPrivateHive = errors.New("含 Hive 来源的历史副本只允许保留摘要")

// Summaries use concrete scalar types. In particular SQL, logs, model inputs,
// free-form comments, row samples and credentials have no representation.
type hiveSummary struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	Version    string `json:"version_name,omitempty"`
	Feature    string `json:"feature_name,omitempty"`
	Algorithm  string `json:"algorithm,omitempty"`
	State      string `json:"state,omitempty"`
	Rows       int    `json:"rows,omitempty"`
	Subjects   int    `json:"subjects,omitempty"`
	Signature  string `json:"signature,omitempty"`
	SnapshotID string `json:"snapshot_id,omitempty"`
}

func projectHive(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `
 INSERT INTO resources(project,kind,id,body,created_us,updated_us)
 SELECT DISTINCT project,'hive_history','restricted',CAST('true' AS BLOB),0,0 FROM (`+hiveProjects+`);
 DELETE FROM resources WHERE project IN (SELECT project FROM resources WHERE kind='hive_history')
   AND kind NOT IN ('hive_history','spark_history','run','feature_version','release','delivery')`); err != nil {
		return err
	}
	if err = scanHive(ctx, tx, true); err != nil {
		return err
	}
	return tx.Commit()
}

func checkHiveHistory(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM (`+hiveProjects+`) WHERE project NOT IN (SELECT project FROM resources WHERE kind='hive_history')`).Scan(&n); err != nil || n != 0 {
		return errPrivateHive
	}
	return scanHive(ctx, tx, false)
}

func scanHive(ctx context.Context, tx *sql.Tx, projecting bool) error {
	rows, err := tx.QueryContext(ctx, `
 SELECT project,kind,id,body FROM resources
 WHERE project IN (SELECT project FROM resources WHERE kind='hive_history')
 AND kind!='spark_history'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type summary struct {
		project, kind, id string
		body              []byte
	}
	var changes []summary
	for rows.Next() {
		var r summary
		var raw []byte
		if rows.Scan(&r.project, &r.kind, &r.id, &raw) != nil || !component.MatchString(r.project) || !component.MatchString(r.id) {
			return errPrivateHive
		}
		switch r.kind {
		case "hive_history":
			if r.id != "restricted" || string(raw) != "true" {
				return errPrivateHive
			}
			continue
		case "run", "feature_version", "release", "delivery":
		default:
			return errPrivateHive
		}
		var v hiveSummary
		if json.Unmarshal(raw, &v) != nil {
			return errPrivateHive
		}
		v.ID = r.id
		r.body, err = json.Marshal(v)
		if err != nil {
			return err
		}
		if projecting {
			changes = append(changes, r)
		} else if !bytes.Equal(raw, r.body) {
			return errPrivateHive
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, r := range changes {
		if _, err = tx.ExecContext(ctx, "UPDATE resources SET body=? WHERE project=? AND kind=? AND id=?", r.body, r.project, r.kind, r.id); err != nil {
			return err
		}
	}
	return nil
}
