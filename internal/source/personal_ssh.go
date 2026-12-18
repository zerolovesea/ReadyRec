package source

import (
	"context"
	"io"
	"net"
	"os/exec"
	"strings"
	"time"

	"readyrec/internal/dataset"
)

func sshOptions() []string {
	return []string{"-T", "-S", "none", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "UpdateHostKeys=no", "-o", "PermitLocalCommand=no", "-o", "ForwardAgent=no", "-o", "ConnectTimeout=6"}
}

func checkAlias(ctx context.Context, alias string) error {
	// ssh -G performs local configuration expansion, including Include files.
	// An unknown bare host is not an explicitly mapped SSH alias.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if dbAlias.MatchString(alias) {
		out, err := exec.CommandContext(ctx, "ssh", append(sshOptions(), "-G", alias)...).Output()
		if err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				if host, ok := strings.CutPrefix(line, "hostname "); ok && host != "" && !strings.EqualFold(host, alias) {
					return nil
				}
			}
		}
	}
	return dataset.Problem("SSH_ALIAS", "请使用已配置 HostName 的 OpenSSH 别名，并在本机预先核验主机密钥。")
}

// Forward one DB socket via stdin/stdout. No listener, shell, remote command,
// password argument or private key is supplied by the web client.
func sshPipe(ctx context.Context, alias, address string) (net.Conn, error) {
	cmd := exec.CommandContext(ctx, "ssh", append(sshOptions(), "-W", address, alias)...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, readFailure()
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, readFailure()
	}
	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		return nil, readFailure()
	}
	local, remote := net.Pipe()
	stop := context.AfterFunc(ctx, func() { remote.Close() })
	go func() {
		defer stdin.Close()
		_, _ = io.Copy(stdin, remote)
	}()
	go func() {
		defer stop()
		_, _ = io.Copy(remote, stdout)
		remote.Close()
		_ = cmd.Wait()
	}()
	return local, nil
}
