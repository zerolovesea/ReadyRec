package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"readyrec/internal/studio/core"
)

// hiveCheck records the trusted service's read-back evidence, never sampled records.
// It has no authority to grant a new preview or change a delivery state.
type hiveCheck struct {
	Delivery string    `json:"delivery_id"`
	Rows     int64     `json:"row_count"`
	SQL      string    `json:"sql"`
	Verified time.Time `json:"verified_at"`
}

func (s *Server) recordCheck(ctx context.Context, p, target string, in io.Reader) ([]byte, error) {
	const limit = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(in, limit+1))
	var result struct {
		Delivery string     `json:"delivery_id"`
		Rows     int64      `json:"row_count"`
		SQL      string     `json:"sql"`
		Preview  [][]string `json:"rows"`
	}
	invalid := errors.New("invalid read-back evidence")
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err != nil || len(raw) > limit || dec.Decode(&result) != nil || dec.Decode(new(any)) != io.EOF ||
		!idKey.MatchString(result.Delivery) || target != "deliveries/"+result.Delivery+"/preview" ||
		result.Rows < 1 || int64(len(result.Preview)) != min(10, result.Rows) || len(result.SQL) > 4096 ||
		!strings.HasPrefix(result.SQL, "SELECT ") || !strings.HasSuffix(result.SQL, " LIMIT 10") ||
		!strings.Contains(result.SQL, "='"+result.Delivery+"'") || strings.ContainsAny(result.SQL, ";\r\n") {
		return nil, invalid
	}
	for _, row := range result.Preview {
		if len(row) != 7 {
			return nil, invalid
		}
		for _, value := range row {
			if len(value) > 1024 {
				return nil, invalid
			}
		}
	}
	v := hiveCheck{Delivery: result.Delivery, Rows: result.Rows, SQL: result.SQL, Verified: time.Now().UTC()}
	if err := s.Put(ctx, p, "hive_check", v.Delivery, v); err != nil {
		return nil, err
	}
	return raw, nil
}

func (s *Server) checks(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.QueryContext(r.Context(), "SELECT body FROM resources WHERE project=? AND kind='hive_check' ORDER BY updated_us DESC LIMIT 50", r.PathValue("project_id"))
	if err != nil {
		core.Error(w, 503, "CHECKS", "历史核验记录暂不可用。")
		return
	}
	defer rows.Close()
	items := make([]hiveCheck, 0)
	for rows.Next() {
		var b []byte
		var v hiveCheck
		if rows.Scan(&b) != nil || json.Unmarshal(b, &v) != nil {
			core.Error(w, 503, "CHECKS", "核验记录读取失败。")
			return
		}
		items = append(items, v)
	}
	if rows.Err() != nil {
		core.Error(w, 503, "CHECKS", "核验记录读取失败。")
		return
	}
	core.JSON(w, 200, map[string]any{"items": items})
}
