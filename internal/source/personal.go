package source

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"errors"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	"readyrec/internal/dataset"
)

// PersonalSQL is a single user's explicit read. It never resolves connection_ref,
// an arbitrary DSN, a file path, or the operator's projection registry.
type PersonalSQL struct {
	Driver   string `json:"driver"`
	Provider string `json:"provider"`
	Host     string `json:"host"`
	Port     uint16 `json:"port"`
	Database string `json:"database"`
	Schema   string `json:"schema"`
	Relation string `json:"relation"`
	Username string `json:"username"`
	Password string `json:"password"`
	SSH      string `json:"ssh"`
	TLS      bool   `json:"tls"`
	CA       string `json:"ca"`
}

var (
	dbAlias = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$`)
	dbLabel = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
)

func dbHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Zone() == "" && (ip.IsLoopback() || ip.IsGlobalUnicast())
	}
	if len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if !dbLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func (c PersonalSQL) validate() (*tls.Config, error) {
	invalid := func(hint string) (*tls.Config, error) { return nil, dataset.Problem("INVALID_CONNECTION", hint) }
	if !sqlIdentifier.MatchString(c.Relation) {
		return invalid("表名只支持字母、汉字、数字和下划线。")
	}
	if c.Driver == "duckdb" {
		if !sqlIdentifier.MatchString(c.Database) || !sqlIdentifier.MatchString(c.Schema) ||
			c.Host != "" || c.Port != 0 || c.Username != "" || c.Password != "" ||
			c.Provider != "" || c.SSH != "" || c.TLS || c.CA != "" {
			return invalid("DuckDB 仅接受已配置目录内的数据库名、模式和表名。")
		}
		return nil, nil
	}
	httpSQL := c.Driver == "clickhouse" || c.Driver == "flink"
	if httpSQL && (c.Provider != "" || c.SSH != "" || !sqlIdentifier.MatchString(c.Database) || strings.Contains(c.Username, ":")) {
		return invalid("请使用直接连接，数据库名只支持字母、汉字、数字和下划线。")
	}
	if (!httpSQL && c.Driver != "mysql" && c.Driver != "postgres") || !dbHost(c.Host) || c.Port == 0 || (c.SSH != "" && !dbAlias.MatchString(c.SSH)) {
		return invalid("请检查数据库引擎、主机、端口及 SSH 别名。主机只填域名或 IP。")
	}
	switch c.Provider {
	case "", "google", "tencent", "aliyun":
	default:
		return invalid("请选择支持的云服务商。")
	}
	schemaRequired := c.Driver == "postgres" || c.Driver == "flink"
	if !dataset.ValidID(c.Database) || (schemaRequired && !sqlIdentifier.MatchString(c.Schema)) || (!schemaRequired && c.Schema != "") {
		return invalid("请分开填写数据库、模式和表名，表和模式只支持字母、汉字、数字和下划线。")
	}
	anonymous := c.Driver == "flink" && c.Username == "" && c.Password == ""
	emptyLocal := c.Driver == "clickhouse" && !c.TLS && c.Username == "default"
	if !anonymous && (!dataset.ValidID(c.Username) || (c.Password == "" && !emptyLocal) || len(c.Password) > 4096 || strings.ContainsRune(c.Password, 0)) {
		return invalid("请填写自己的数据库账号和密码。")
	}
	if !c.TLS {
		if c.Provider != "" || c.CA != "" || (c.Host != "127.0.0.1" && c.Host != "::1" && c.Host != "localhost") {
			return invalid("云托管与非本机地址必须验证 TLS 证书。")
		}
		return nil, nil
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: c.Host}
	if c.CA != "" {
		cfg.RootCAs = x509.NewCertPool()
		if len(c.CA) > 65536 || strings.Contains(c.CA, "PRIVATE KEY") || !cfg.RootCAs.AppendCertsFromPEM([]byte(c.CA)) {
			return invalid("请提供 PEM 格式的公开 CA 证书，不能上传私钥。")
		}
	}
	return cfg, nil
}

func (c PersonalSQL) open(ctx context.Context, security *tls.Config) (*sql.DB, error) {
	host := c.Host
	if host == "localhost" {
		host = "127.0.0.1"
	}
	address := net.JoinHostPort(host, strconv.Itoa(int(c.Port)))
	dial := (&net.Dialer{Timeout: 6 * time.Second}).DialContext
	if c.SSH != "" {
		if err := checkAlias(ctx, c.SSH); err != nil {
			return nil, err
		}
		// The dial context can end before the transaction. The outer read
		// context owns the OpenSSH process and both pipes until the DB closes.
		dial = func(context.Context, string, string) (net.Conn, error) { return sshPipe(ctx, c.SSH, address) }
	}
	if c.Driver == "mysql" {
		cfg := mysql.NewConfig()
		cfg.User, cfg.Passwd, cfg.DBName = c.Username, c.Password, c.Database
		cfg.Net, cfg.Addr, cfg.DialFunc = "tcp", address, dial
		cfg.TLS, cfg.Logger = security, &mysql.NopLogger{}
		cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = 6*time.Second, 12*time.Second, 12*time.Second
		connector, err := mysql.NewConnector(cfg)
		if err != nil {
			return nil, readFailure()
		}
		return sql.OpenDB(connector), nil
	}
	// Parse a fixed, non-secret baseline. Suppress pgpass, service files and
	// client certificate discovery. Supply credentials via typed fields only.
	cfg, err := pgx.ParseConfig("host=127.0.0.1 port=5432 sslmode=disable sslrootcert='' sslkey='' sslcert='' passfile='' servicefile='' target_session_attrs=any connect_timeout=6")
	if err != nil {
		return nil, readFailure()
	}
	cfg.Host, cfg.Port, cfg.Database, cfg.User, cfg.Password = host, c.Port, c.Database, c.Username, c.Password
	cfg.RuntimeParams = map[string]string{"client_encoding": "UTF8"}
	cfg.Fallbacks, cfg.TLSConfig, cfg.DialFunc = nil, security, dial
	cfg.SSLNegotiation = "postgres"
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	if c.SSH != "" {
		// Resolve private hostnames at the gateway, never in local DNS.
		cfg.LookupFunc = func(_ context.Context, name string) ([]string, error) { return []string{name}, nil }
	}
	return stdlib.OpenDB(*cfg), nil
}

// Driver messages can contain identity, host or database names. Return only
// an actionable hint, even on failures originating at the remote server.
func (c PersonalSQL) connectionError(err error) error {
	var cert *tls.CertificateVerificationError
	var pg *pgconn.PgError
	var my *mysql.MySQLError
	switch {
	case errors.As(err, &cert):
		return dataset.Problem("INVALID_CERTIFICATE", "证书校验失败，请检查主机名、证书有效期和 CA 证书。")
	case errors.As(err, &pg) && (strings.HasPrefix(pg.Code, "28") || pg.Code == "3D000"),
		errors.As(err, &my) && (my.Number == 1044 || my.Number == 1045 || my.Number == 1049):
		return dataset.Problem("DATABASE_ACCESS", "无法访问数据库，请检查数据库名、账号、密码和只读授权。")
	case c.SSH != "":
		return dataset.Problem("SSH_CONNECTION", "请核对跳板机密钥和免交互登录权限，确认跳板机可转发到指定的数据库地址和端口。")
	default:
		return dataset.Problem("SOURCE_UNAVAILABLE", "无法建立只读连接，请检查数据库引擎、地址、端口、网络访问权限和 TLS 设置。")
	}
}

// Query returns only column names when columns is nil. The caller must bind
// the second request to this exact connection and the tested set of columns.
func (c PersonalSQL) Query(ctx context.Context, columns []string) (*dataset.Table, error) {
	sec, err := c.validate()
	if err != nil {
		return nil, err
	}
	view := c.Relation
	if c.Schema != "" {
		view = c.Schema + "." + view
	}
	rel := relation{View: view, Columns: columns}
	if columns != nil && !validRelation(c.Driver, rel) {
		return nil, dataset.Problem("INVALID_COLUMNS", "请从已测试的表中选择 1 至 64 个字段。")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch c.Driver {
	case "duckdb":
		return c.duckDB(ctx, columns)
	case "clickhouse", "flink":
		return c.httpSQL(ctx, sec, columns)
	}
	db, err := c.open(ctx, sec)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, c.connectionError(err)
	}
	defer tx.Rollback()
	src := &definition{Driver: c.Driver, Relations: map[string]relation{"selected": rel}}
	input := Input{Relation: "selected", Columns: columns}
	var result *dataset.Table
	if columns == nil {
		rows, e := tx.QueryContext(ctx, "SELECT * FROM "+quotedView(src, input)+" LIMIT 0")
		if e != nil {
			return nil, dataset.Problem("TABLE_UNAVAILABLE", "已连接，请检查表名及账号对该表的读取权限。")
		}
		names, e := rows.Columns()
		if closeErr := rows.Close(); e != nil || closeErr != nil || rows.Err() != nil {
			return nil, readFailure()
		}
		if err := checkHeader(names); err != nil {
			return nil, err
		}
		result = &dataset.Table{Columns: names}
	} else {
		result, err = scan(ctx, tx, src, input)
		if err != nil {
			return nil, err
		}
	}
	if tx.Commit() != nil {
		return nil, readFailure()
	}
	return result, nil
}

func checkHeader(names []string) error {
	if len(names) == 0 || len(names) > 512 {
		return dataset.Problem("INVALID_HEADER", "请通过视图将表调整为 1 至 512 列。")
	}
	for i, name := range names {
		if !sqlIdentifier.MatchString(name) || slices.Contains(names[:i], name) {
			return dataset.Problem("INVALID_HEADER", "请用视图为字段设置互不重复且由文字、数字或下划线组成的名称。")
		}
	}
	return nil
}
