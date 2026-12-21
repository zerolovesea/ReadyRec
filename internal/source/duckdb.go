package source

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"readyrec/internal/dataset"
)

// CLI 由运行工作台的用户安装。浏览器只传库名，不能指定可执行文件、任意路径或 SQL。
// 目录由运维者管理，只应包含受信任的只读 DuckDB 文件。
func (c PersonalSQL) duckDB(ctx context.Context, columns []string) (*dataset.Table, error) {
	dir := os.Getenv("RR_STUDIO_DUCKDB_DIR")
	file := c.Database + ".duckdb"
	if !filepath.IsAbs(dir) || !filepath.IsLocal(file) {
		return nil, dataset.Problem("DUCKDB_DIRECTORY", "请先将 RR_STUDIO_DUCKDB_DIR 设为受信任的 DuckDB 目录绝对路径，再启动工作台。")
	}
	path := filepath.Join(dir, file)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, dataset.Problem("DUCKDB_FILE", "请检查已配置目录中是否有同名 .duckdb 普通文件，不能使用符号链接。")
	}
	bin, err := exec.LookPath("duckdb")
	if err != nil || !filepath.IsAbs(bin) {
		return nil, dataset.Problem("DUCKDB_CLI", "请安装 DuckDB CLI 并将 duckdb 加入工作台服务的 PATH。")
	}
	cmd := exec.CommandContext(ctx, bin, path, "-init", os.DevNull, "-safe", "-readonly", "-batch", "-json", "-c", c.analyticsQuery(columns))
	cmd.Env = []string{}
	// 安装器可能在 CLI 外再启动一层进程。取消和超限时连同持有输出管道的子进程一起停止。
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	pipe, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil, readFailure()
	}
	remaining := int64(dataset.MaxBytes)
	var rows []map[string]any
	err = readJSON(pipe, &remaining, &rows)
	if err != nil {
		_ = cmd.Cancel()
	}
	if wait := cmd.Wait(); wait != nil && remaining >= 0 {
		return nil, dataset.Problem("DUCKDB_READ", "无法只读打开 DuckDB。请核对 CLI 版本、库文件、模式和表名，并关闭写入进程。")
	}
	if err != nil {
		return nil, err
	}
	t := &dataset.Table{Columns: columns}
	if columns == nil {
		for _, desc := range rows {
			name, ok := desc["column_name"].(string)
			if !ok {
				return nil, readFailure()
			}
			t.Columns = append(t.Columns, name)
		}
		return t, checkHeader(t.Columns)
	}
	for _, row := range rows {
		if len(row) != len(columns) {
			return nil, readFailure()
		}
		values := make([]any, len(columns))
		for i, name := range columns {
			v, ok := row[name]
			if !ok {
				return nil, dataset.Problem("SCHEMA_CHANGED", "字段名已变化，请重新测试连接。")
			}
			values[i] = v
		}
		if err := appendSQLRow(t, values); err != nil {
			return nil, err
		}
	}
	return t, t.Check()
}
