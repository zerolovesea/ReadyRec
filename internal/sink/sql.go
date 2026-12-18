package sink

import (
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// 同一目标的表前缀是部署契约的一部分，登记只接受小写字母、数字和下划线。
func sqlScope(t *target) (string, error) {
	switch t.Driver {
	case "postgres":
		c, err := pgx.ParseConfig(t.credentials.DSN)
		if err != nil || c.Database == "" {
			return "", badConfig
		}
		return fmt.Sprintf("postgres/%s:%d/%s/%s", strings.ToLower(c.Host), c.Port, c.Database, t.Prefix), nil
	case "mysql":
		c, err := mysql.ParseDSN(t.credentials.DSN)
		if err != nil || c.DBName == "" {
			return "", badConfig
		}
		return "mysql/" + strings.ToLower(c.Addr) + "/" + c.DBName + "/" + t.Prefix, nil
	default:
		return "", badConfig
	}
}

func (t *target) database() (*sql.DB, error) {
	var db *sql.DB
	if t.Driver == "postgres" {
		c, err := pgx.ParseConfig(t.credentials.DSN)
		if err != nil {
			return nil, ErrRejected
		}
		c.ConnectTimeout = 5 * time.Second
		db = stdlib.OpenDB(*c)
	} else {
		c, err := mysql.ParseDSN(t.credentials.DSN)
		if err != nil {
			return nil, ErrRejected
		}
		c.Timeout = 5 * time.Second
		c.AllowAllFiles = false
		c.MultiStatements = false
		driver, err := mysql.NewConnector(c)
		if err != nil {
			return nil, ErrRejected
		}
		db = sql.OpenDB(driver)
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// bind 只处理下方固定 SQL 的占位符，所有动态值都由数据库驱动绑定。
func (t *target) bind(query string) string {
	if t.Driver != "postgres" {
		return query
	}
	var sb strings.Builder
	var i int
	for _, r := range query {
		if r == '?' {
			i++
			sb.WriteByte('$')
			sb.WriteString(strconv.Itoa(i))
		} else {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

type receiptReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (t *target) readReceipt(ctx context.Context, db receiptReader, b Batch) (string, error) {
	var digest, receipt string
	var rows int
	query := "SELECT digest,row_count,receipt FROM " + t.Prefix + "_receipts WHERE delivery_id=?"
	err := db.QueryRowContext(ctx, t.bind(query), b.ID).Scan(&digest, &rows, &receipt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", sql.ErrNoRows
	}
	if err != nil || digest != b.Digest || rows != b.Rows || !safeReceipt.MatchString(receipt) {
		return "", errUnknown
	}
	return receipt, nil
}

func lookupSQL(ctx context.Context, t *target, b Batch) (string, error) {
	db, err := t.database()
	if err != nil {
		return "", errUnknown
	}
	defer db.Close()
	receipt, err := t.readReceipt(ctx, db, b)
	if err != nil {
		return "", errUnknown
	}
	return receipt, nil
}

// 行锁按业务日期、场景和查询类型隔离。旧批次可以查原回执，不能覆盖后续发布。
func commitSQL(ctx context.Context, t *target, dir string, b Batch) (string, error) {
	db, err := t.database()
	if err != nil {
		return "", ErrRejected
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return "", ErrRejected
	}
	defer tx.Rollback()
	scope := []any{b.Spec.Date, b.Spec.Scene, b.Spec.By}
	insert := "INSERT INTO " + t.Prefix + "_head(business_date,scene,entry_kind,generation,delivery_id) VALUES(?,?,?,-1,'')"
	if t.Driver == "postgres" {
		insert += " ON CONFLICT (business_date,scene,entry_kind) DO NOTHING"
	} else {
		insert += " ON DUPLICATE KEY UPDATE generation=generation"
	}
	if _, err = tx.ExecContext(ctx, t.bind(insert), scope...); err != nil {
		return "", ErrRejected
	}
	const where = " WHERE business_date=? AND scene=? AND entry_kind=?"
	var current int64
	if err = tx.QueryRowContext(ctx, t.bind("SELECT generation FROM "+t.Prefix+"_head"+where+" FOR UPDATE"), scope...).Scan(&current); err != nil {
		return "", ErrRejected
	}
	receipt, err := t.readReceipt(ctx, tx, b)
	if err == nil {
		return receipt, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", errUnknown
	}
	if current > b.Spec.Generation || current == b.Spec.Generation && b.Spec.Mode != "append" {
		return "", ErrRejected
	}
	if err = t.load(ctx, tx, dir, b); err != nil {
		return "", ErrRejected
	}
	if b.Spec.Mode != "append" {
		// upsert 只切换明确列出的键。覆盖文件含空键，零行的主体也会移除旧尾部。
		change := "DELETE FROM " + t.Prefix + "_keys" + where
		args := slices.Clone(scope)
		if b.Spec.Mode == "upsert" {
			change += " AND query_key IN (SELECT query_key FROM " + t.Prefix + "_coverage WHERE delivery_id=?)"
			args = append(args, b.ID)
		}
		if _, err = tx.ExecContext(ctx, t.bind(change), args...); err != nil {
			return "", ErrRejected
		}
		change = "INSERT INTO " + t.Prefix + "_keys(business_date,scene,entry_kind,query_key,delivery_id) SELECT ?,?,?,query_key,delivery_id FROM " + t.Prefix + "_coverage WHERE delivery_id=?"
		res, err := tx.ExecContext(ctx, t.bind(change), append(slices.Clone(scope), b.ID)...)
		if err != nil || !affected(res, b.Keys) {
			return "", ErrRejected
		}
	}
	receipt = "ack-" + b.ID
	query := "INSERT INTO " + t.Prefix + "_receipts(delivery_id,digest,row_count,receipt) VALUES(?,?,?,?)"
	if _, err = tx.ExecContext(ctx, t.bind(query), b.ID, b.Digest, b.Rows, receipt); err != nil {
		return "", ErrRejected
	}
	query = "UPDATE " + t.Prefix + "_head SET generation=?,delivery_id=?" + where
	res, err := tx.ExecContext(ctx, t.bind(query), append([]any{b.Spec.Generation, b.ID}, scope...)...)
	if err != nil || !affected(res, 1) || !b.Until.After(time.Now()) {
		return "", ErrRejected
	}
	if err = tx.Commit(); err != nil {
		return "", errUnknown
	}
	return receipt, nil
}

func affected(res sql.Result, n int) bool {
	rows, err := res.RowsAffected()
	return err == nil && rows == int64(n)
}

func (t *target) load(ctx context.Context, tx *sql.Tx, dir string, b Batch) error {
	for _, coverage := range []bool{true, false} {
		if err := t.loadPart(ctx, tx, dir, b, coverage); err != nil {
			return err
		}
	}
	return nil
}

// 暂存文件按固定表头和行数核验，分批绑定写入。每批至多 128 条，最后一批必须完整写入。
func (t *target) loadPart(ctx context.Context, tx *sql.Tx, dir string, b Batch, coverage bool) error {
	filename := "result.csv"
	header := []string{"business_date", "scene", "delivery_id", "query_key", "item_id", "rank", "reason", "build_id", "generation", "valid_until"}
	table := t.Prefix + "_result"
	fields := strings.Replace(strings.Join(header, ","), ",rank,", ",item_rank,", 1)
	expected, width := b.Rows, 10
	if coverage {
		filename = "coverage.csv"
		header = []string{"query_key", "count"}
		table = t.Prefix + "_coverage"
		fields = "delivery_id,query_key,item_count"
		expected, width = b.Keys, 3
	}
	f, err := os.Open(filepath.Join(dir, filename))
	if err != nil {
		return err
	}
	defer f.Close()
	reader := csv.NewReader(f)
	first, err := reader.Read()
	if err != nil || !slices.Equal(first, header) {
		return ErrRejected
	}
	count := 0
	tuple := "(" + strings.Repeat("?,", width-1) + "?)"
	insert := "INSERT INTO " + table + "(" + fields + ") VALUES "
	args := make([]any, 0, 128*width)
	for {
		row, err := reader.Read()
		if err != nil && err != io.EOF {
			return err
		}
		if err == nil {
			count++
			if coverage {
				n, err := strconv.Atoi(row[1])
				if err != nil || n < 0 || n > b.Spec.K {
					return ErrRejected
				}
				args = append(args, b.ID, row[0], n)
			} else {
				rank, err := strconv.Atoi(row[5])
				if err != nil || rank < 1 || rank > b.Spec.K || row[2] != b.ID || row[7] != b.Spec.Build || row[0] != b.Spec.Date || row[1] != b.Spec.Scene || row[8] != strconv.FormatInt(b.Spec.Generation, 10) || row[9] != b.Until.UTC().Format(time.RFC3339Nano) {
					return ErrRejected
				}
				args = append(args, row[0], row[1], row[2], row[3], row[4], rank, row[6], row[7], b.Spec.Generation, row[9])
			}
		}
		if len(args) > 0 && (len(args) == cap(args) || err == io.EOF) {
			rows := len(args) / width
			stmt := insert + strings.Repeat(tuple+",", rows-1) + tuple
			result, writeErr := tx.ExecContext(ctx, t.bind(stmt), args...)
			if writeErr != nil || !affected(result, rows) {
				return ErrRejected
			}
			args = args[:0]
		}
		if err == io.EOF {
			break
		}
	}
	if count != expected {
		return ErrRejected
	}
	return nil
}
