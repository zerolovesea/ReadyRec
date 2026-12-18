package source

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
)

func TestPersonalSQLParameters(t *testing.T) {
	c := PersonalSQL{Driver: "mysql", Host: "localhost", Port: 3306, Database: "sample", Username: "demo", Password: "fake", Relation: "scores"}
	if cfg, err := c.validate(); err != nil || cfg != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*PersonalSQL){
		func(v *PersonalSQL) { v.Host = "db.example.org" },
		func(v *PersonalSQL) { v.Host = "/tmp/local.sock"; v.TLS = true },
		func(v *PersonalSQL) { v.Host = "169.254.169.254"; v.TLS = true },
		func(v *PersonalSQL) { v.SSH = "-oForwardAgent=yes" },
		func(v *PersonalSQL) { v.Provider = "google" },
		func(v *PersonalSQL) { v.Driver = "sqlite" },
		func(v *PersonalSQL) { v.CA = "bad cert"; v.TLS = true },
		func(v *PersonalSQL) { v.Username = "" },
		func(v *PersonalSQL) { v.Password = "" },
		func(v *PersonalSQL) { v.Port = 0 },
		func(v *PersonalSQL) { v.Relation = "other.table" },
		func(v *PersonalSQL) { v.Relation = "scores;SELECT 1" },
		func(v *PersonalSQL) { v.Schema = "unexpected" },
	} {
		bad := c
		mutate(&bad)
		if _, err := bad.validate(); err == nil {
			t.Fatal("accepted invalid personal source")
		}
	}
	c.TLS = true
	c.Host = "db.example.org"
	for _, provider := range []string{"google", "tencent", "aliyun"} {
		c.Provider = provider
		cfg, err := c.validate()
		if err != nil || cfg.ServerName != c.Host || cfg.InsecureSkipVerify || cfg.MinVersion == 0 {
			t.Fatal("insecure managed connection")
		}
	}
	if _, err := c.Query(t.Context(), []string{"not;safe"}); err == nil || !strings.Contains(err.Error(), "INVALID_COLUMNS") {
		t.Fatal("invalid selection", err)
	}
}

func TestPersonalSSHPipe(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	// No user configuration, command execution on a remote machine or network.
	script := `#!/bin/sh
case "$*" in
 *"BatchMode=yes"*"StrictHostKeyChecking=yes"*) ;;
 *) exit 23 ;;
esac
case "$*" in
 *"-G studio") echo 'hostname sample.example.test' ;;
 *"-W 127.0.0.1:3306 studio") exec /bin/cat ;;
 *) exit 24 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if checkAlias(ctx, "unmapped") == nil || checkAlias(ctx, "studio") != nil {
		t.Fatal("alias check")
	}
	c, err := sshPipe(ctx, "studio", "127.0.0.1:3306")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("demo")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 4)
	if _, err := io.ReadFull(c, b); err != nil || string(b) != "demo" {
		t.Fatal("missing response", err)
	}
	cancel()
	if _, err := c.Read(b); err == nil {
		t.Fatal("connection survived cancellation")
	}
}

// Exercise the actual pgx wire path against a synthetic loopback server.
// Both calls use only these fixtures, never a machine's database or role.
func TestPersonalPostgres(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	// Reuse httptest's loopback certificate for a real PostgreSQL TLS upgrade.
	cert := httptest.NewTLSServer(nil)
	defer cert.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate().Raw})
	cfg := PersonalSQL{Driver: "postgres", Host: "127.0.0.1", Port: uint16(l.Addr().(*net.TCPAddr).Port), Database: "demo", Schema: "public", Username: "demo_reader", Password: "not-real", Relation: "ratings", Provider: "google", TLS: true, CA: string(ca)}
	for _, cols := range [][]string{nil, {"score"}} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		queries := make(chan []string, 1)
		go func() {
			var statements []string
			defer func() { queries <- statements }()
			conn, e := l.Accept()
			if e != nil {
				return
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(3 * time.Second))
			b := pgproto3.NewBackend(conn, conn)
			msg, e := b.ReceiveStartupMessage()
			if _, ok := msg.(*pgproto3.SSLRequest); e != nil || !ok {
				return
			}
			if _, e := conn.Write([]byte{'S'}); e != nil {
				return
			}
			secure := tls.Server(conn, cert.TLS)
			defer secure.Close()
			b = pgproto3.NewBackend(secure, secure)
			msg, e = b.ReceiveStartupMessage()
			startup, ok := msg.(*pgproto3.StartupMessage)
			if e != nil || !ok || startup.Parameters["user"] != cfg.Username || startup.Parameters["database"] != cfg.Database {
				return
			}
			b.Send(&pgproto3.AuthenticationCleartextPassword{})
			if b.Flush() != nil {
				return
			}
			auth, e := b.Receive()
			pw, ok := auth.(*pgproto3.PasswordMessage)
			if e != nil || !ok || pw.Password != cfg.Password {
				return
			}
			b.Send(&pgproto3.AuthenticationOk{})
			b.Send(&pgproto3.ParameterStatus{Name: "standard_conforming_strings", Value: "on"})
			b.Send(&pgproto3.ParameterStatus{Name: "client_encoding", Value: "UTF8"})
			b.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
			if b.Flush() != nil {
				return
			}
			for {
				msg, e := b.Receive()
				q, ok := msg.(*pgproto3.Query)
				if e != nil || !ok {
					return
				}
				statements = append(statements, q.String)
				status := byte('T')
				tag := "BEGIN"
				if strings.HasPrefix(q.String, "SELECT ") {
					fields := []pgproto3.FieldDescription{{Name: []byte("score"), DataTypeOID: 25}}
					if cols == nil {
						fields = append(fields, pgproto3.FieldDescription{Name: []byte("viewer_id"), DataTypeOID: 25})
					}
					b.Send(&pgproto3.RowDescription{Fields: fields})
					tag = "SELECT 0"
					if cols != nil {
						b.Send(&pgproto3.DataRow{Values: [][]byte{[]byte("5")}})
						tag = "SELECT 1"
					}
				} else if strings.EqualFold(q.String, "commit") {
					status = 'I'
					tag = "COMMIT"
				}
				b.Send(&pgproto3.CommandComplete{CommandTag: []byte(tag)})
				b.Send(&pgproto3.ReadyForQuery{TxStatus: status})
				if b.Flush() != nil || status == 'I' {
					return
				}
			}
		}()
		table, err := cfg.Query(ctx, cols)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		stmts := <-queries
		if len(stmts) != 3 || !strings.Contains(strings.ToLower(stmts[0]), "repeatable read read only") {
			t.Fatal(stmts)
		}
		if cols == nil {
			if stmts[1] != `SELECT * FROM "public"."ratings" LIMIT 0` || len(table.Rows) != 0 || !slices.Equal(table.Columns, []string{"score", "viewer_id"}) {
				t.Fatal(stmts, table)
			}
		} else if stmts[1] != `SELECT "score" FROM "public"."ratings" LIMIT 10001` || len(table.Rows) != 1 || table.Rows[0].Values[0].Value != "5" {
			t.Fatal(stmts, table)
		}
	}
}
