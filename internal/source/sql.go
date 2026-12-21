package source

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"readyrec/internal/dataset"
)

func readFailure() error {
	return dataset.Problem("SOURCE_UNAVAILABLE", "请检查来源连接、只读权限、超时与快照完整性")
}

func connect(d *definition) (*sql.DB, error) {
	var db *sql.DB
	if d.Driver == "postgres" {
		c, err := pgx.ParseConfig(d.credentials.DSN)
		if err != nil {
			return nil, readFailure()
		}
		c.ConnectTimeout = 5 * time.Second
		db = stdlib.OpenDB(*c)
	} else {
		c, err := mysql.ParseDSN(d.credentials.DSN)
		if err != nil {
			return nil, readFailure()
		}
		c.Timeout = 5 * time.Second
		c.MultiStatements = false
		c.AllowAllFiles = false
		c.ParseTime = false
		connector, err := mysql.NewConnector(c)
		if err != nil {
			return nil, readFailure()
		}
		db = sql.OpenDB(connector)
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func (r *Registry) readSQL(ctx context.Context, src *definition, specs []Input, out map[string]*dataset.Table) error {
	db, err := connect(src)
	if err != nil {
		return err
	}
	defer db.Close()
	observed := r.now().UTC().Truncate(time.Microsecond)
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return readFailure()
	}
	defer tx.Rollback()
	for _, in := range specs {
		t, err := scan(ctx, tx, src, in)
		if err != nil {
			return err
		}
		t.ObservedAt = observed
		out[in.Name] = t
	}
	if err := tx.Commit(); err != nil {
		return readFailure()
	}
	return nil
}

// 只有登记并再次核准的标识符进入 SQL，固定上限多读一行用于拒绝截断。
func quoteSQL(driver, id string) string {
	delim := `"`
	if driver == "mysql" || driver == "flink" {
		delim = "\x60"
	}
	return delim + id + delim
}

func quotedView(src *definition, in Input) string {
	view := strings.Split(src.Relations[in.Relation].View, ".")
	for i, part := range view {
		view[i] = quoteSQL(src.Driver, part)
	}
	return strings.Join(view, ".")
}

func projection(src *definition, in Input) string {
	return selectColumns(src.Driver, quotedView(src, in), in.Columns)
}

func selectColumns(driver, quotedName string, columns []string) string {
	cols := make([]string, len(columns))
	for i, c := range columns {
		cols[i] = quoteSQL(driver, c)
	}
	return "SELECT " + strings.Join(cols, ", ") + " FROM " + quotedName + " LIMIT 10001"
}

func scan(ctx context.Context, tx *sql.Tx, src *definition, in Input) (*dataset.Table, error) {
	rows, err := tx.QueryContext(ctx, projection(src, in))
	if err != nil {
		return nil, readFailure()
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil || !slices.Equal(names, in.Columns) {
		return nil, dataset.Problem("SCHEMA_CHANGED", "请重新确认来源列定义")
	}
	t := &dataset.Table{Columns: names}
	dest := make([]any, len(names))
	values := make([]sql.NullString, len(names))
	for i := range dest {
		dest[i] = &values[i]
	}
	for rows.Next() {
		if len(t.Rows) >= 10000 {
			return nil, dataset.Problem("BUDGET_EXCEEDED", "源端视图超过 10000 行，请按用途裁剪")
		}
		if rows.Scan(dest...) != nil {
			return nil, readFailure()
		}
		row := dataset.Row{Number: len(t.Rows) + 2, Values: make([]dataset.Cell, len(values))}
		for i, v := range values {
			if !utf8.ValidString(v.String) {
				return nil, readFailure()
			}
			t.Bytes += int64(len(v.String))
			if t.Bytes > dataset.MaxBytes {
				return nil, dataset.Problem("BUDGET_EXCEEDED", "源端投影超过 10 MiB")
			}
			row.Values[i] = dataset.Cell{Null: !v.Valid, Value: v.String}
		}
		t.Rows = append(t.Rows, row)
	}
	if rows.Err() != nil {
		return nil, readFailure()
	}
	return t, t.Check()
}
