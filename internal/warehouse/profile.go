package warehouse

import (
	"context"
	"path/filepath"
)

// MetadataDigest 用与 Plan 相同的读入方式固定部署侧元数据的精确字节。
func MetadataDigest(ctx context.Context, path string) (string, error) {
	raw, err := metadata(ctx, filepath.Dir(path), filepath.Base(path), 16<<20)
	if err != nil {
		return "", err
	}
	if _, err := decode(raw); err != nil {
		return "", invalidEvidence
	}
	return digest(raw), nil
}

// ReadObject 读取提交节点上的受信元数据。与计划编译器使用相同的长度、路径及重复键检查。
func ReadObject(path string) (map[string]any, error) {
	raw, err := metadata(context.Background(), filepath.Dir(path), filepath.Base(path), 2<<20)
	if err != nil {
		return nil, err
	}
	value, err := decode(raw)
	obj, ok := value.(map[string]any)
	if err != nil || !ok {
		return nil, invalidEvidence
	}
	return obj, nil
}
