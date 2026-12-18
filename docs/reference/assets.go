// Package reference 只嵌入公开协议和迁移，现场配置、样本及文档不得进入二进制。
package reference

import "embed"

// Assets 是审核后的唯一契约源，禁止另存 SQL 副本。
//
//go:embed db/*.sql api/*.openapi.yaml api/spark-*.schema.json api/course-task.schema.json api/model-plan.schema.json
var Assets embed.FS
