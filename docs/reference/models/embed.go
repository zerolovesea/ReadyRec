// Package models 只嵌入可部署的单步模型注册和工厂，示例数据与实验脚本不进入程序。
package models

import "embed"

// Files 由本机训练适配器在每个私有尝试目录内展开。
//
//go:embed __init__.py registry.py next_item.py
var Files embed.FS
