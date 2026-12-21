package core

import (
	"context"
	"database/sql"
	"encoding/json"
)

type receiptKey struct{}

// ReceiptWriter 在最后一次元数据写入的事务中记录幂等回执和审计。
// 不在此回调中执行外部 I/O，也不从连接池申请第二个连接。
type ReceiptWriter func(*sql.Tx, int, []byte) error

// WithReceipt 只为一次本地操作附加回执写入器。后台任务不继承请求的上下文。
func WithReceipt(ctx context.Context, record ReceiptWriter) context.Context {
	return context.WithValue(ctx, receiptKey{}, record)
}

// Commit 将受控响应和业务状态一起提交，调用方负责 defer tx.Rollback()。
func Commit(ctx context.Context, tx *sql.Tx, status int, result any) error {
	if record, ok := ctx.Value(receiptKey{}).(ReceiptWriter); ok {
		b, err := json.Marshal(result)
		if err != nil {
			return err
		}
		if err = record(tx, status, append(b, '\n')); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SaveResult 用于以所写对象本身作为响应的管理操作。201 新建，200 更新。
// 预览、密钥及未脱敏的内部对象不能用作回执。
func (s *Store) SaveResult(ctx context.Context, p, kind, id string, value any, status int) error {
	return s.SaveWithResponse(ctx, p, kind, id, value, status != 201, status, value)
}

// SaveWithResponse 将实际资源与可回放的响应分开，避免在回执中保留内部数据。
func (s *Store) SaveWithResponse(ctx context.Context, p, kind, id string, value any, update bool, status int, response any) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = save(ctx, tx, p, kind, id, value, update); err != nil {
		return err
	}
	return Commit(ctx, tx, status, response)
}
