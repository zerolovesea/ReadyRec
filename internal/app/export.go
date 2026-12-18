package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"
	"readyrec/internal/fault"
	"readyrec/internal/store"
)

// Download 在私有暂存完成并复核代次后调用 send。send 不得持有文件，失败记录中断。
func (s *Service) Download(ctx context.Context, actor, format, by, scene string, send func(io.Reader) error) error {
	if !s.export.TryLock() {
		return busy()
	}
	defer s.export.Unlock()
	view, err := s.view(ctx, "")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(s.db.Dir, ".download-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	if err = s.render(ctx, view, format, by, scene, io.MultiWriter(f, h)); err != nil {
		return err
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	id := store.ID("download")
	err = s.db.Write(ctx, func(c *sql.Conn) error {
		if err := s.confirm(ctx, c, view, true); err != nil {
			return err
		}
		if err := link(ctx, c, "build/"+view.BuildID, "download/"+id); err != nil {
			return err
		}
		_, err := c.ExecContext(ctx, `INSERT INTO downloads(download_id,build_id,generation,actor,recipient_ref,scope_digest,digest,created_us,status)
 VALUES(?,?,?,?,?,?,?,?,'started')`, id, view.BuildID, view.Generation, actor, actor, digest([]byte(by+"/"+scene)), hex.EncodeToString(h.Sum(nil)), s.Now().UnixMicro())
		return err
	})
	if err != nil {
		return err
	}
	status := "sent"
	if err = send(f); err != nil {
		status = "interrupted"
	}
	final, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	saveErr := s.db.Write(final, func(c *sql.Conn) error {
		_, err := c.ExecContext(final, "UPDATE downloads SET status=? WHERE download_id=? AND status='started'", status, id)
		return err
	})
	return errors.Join(err, saveErr)
}

func (s *Service) render(ctx context.Context, v readView, format, by, scene string, w io.Writer) error {
	header := []string{"record_type", "build_id", "generation", "observed_at", "valid_until", "scene", "query_key", "item_id", "rank", "reason"}
	var write func([]string) error
	var finish func() error
	switch format {
	case "csv":
		writer := csv.NewWriter(w)
		write = func(row []string) error {
			for _, cell := range row {
				if strings.HasPrefix(cell, "=") || strings.HasPrefix(cell, "+") || strings.HasPrefix(cell, "-") || strings.HasPrefix(cell, "@") {
					return fault.New(422, "UNSAFE_CSV", "编号含公式起始符，请改用 XLSX")
				}
			}
			return writer.Write(row)
		}
		finish = func() error { writer.Flush(); return writer.Error() }
	case "xlsx":
		file := excelize.NewFile()
		defer file.Close()
		if err := file.SetSheetName("Sheet1", "推荐结果"); err != nil {
			return err
		}
		if _, err := file.NewSheet("汇总"); err != nil {
			return err
		}
		stream, err := file.NewStreamWriter("推荐结果")
		if err != nil {
			return err
		}
		if err = file.SetSheetRow("汇总", "A1", &[]string{"无结果编号", "原因"}); err != nil {
			return err
		}
		line, empty := 0, 1
		write = func(row []string) error {
			if row[0] == "empty" {
				empty++
				return file.SetSheetRow("汇总", "A"+strconv.Itoa(empty), &[]string{row[6], "无可用候选"})
			}
			cells := make([]any, len(row))
			for i, val := range row {
				cells[i] = val
			}
			line++
			return stream.SetRow(fmt.Sprintf("A%d", line), cells)
		}
		finish = func() error {
			if err := stream.Flush(); err != nil {
				return err
			}
			if err := file.SetSheetRow("汇总", "D1", &[]string{"推荐记录数", "空结果数"}); err != nil {
				return err
			}
			if err := file.SetSheetRow("汇总", "D2", &[]int{line - 1, empty - 1}); err != nil {
				return err
			}
			return file.Write(w)
		}
	default:
		return invalid("INVALID_FORMAT", "请选择 CSV 或 XLSX")
	}
	if err := write(header); err != nil {
		return err
	}
	err := s.each(ctx, v, by, scene, 6, func(key string, items, reasons []string) error {
		row := []string{"empty", v.BuildID, strconv.FormatInt(v.Generation, 10), timestamp(v.ObservedAt), timestamp(v.ValidUntil), scene, key, "", "", ""}
		if len(items) == 0 {
			return write(row)
		}
		for i, item := range items {
			row[0], row[7], row[8], row[9] = "result", item, strconv.Itoa(i+1), reasons[i]
			if err := write(row); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return finish()
}
