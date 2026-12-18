// Package web 提供与服务一同发布的同源管理控制台。
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var assets embed.FS

// FS 的根目录是构建后的静态资源。未构建时只含占位文件。
var FS = frontend()

func frontend() fs.FS {
	root, err := fs.Sub(assets, "dist")
	if err != nil {
		panic(err) // 编译时固定的目录名，出错意味着应用装配有误。
	}
	return root
}
