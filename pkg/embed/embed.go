package embed

import (
	"embed"
	"io/fs"
)

// public 目录是前端构建产物（make build-frontend-integrate / CI release /
// Dockerfile 填充），不入库；仓库只跟踪 public/.gitkeep 占位，保证全新 clone
// 后 go build ./... 可通过。all: 前缀会把 .gitkeep 等点文件一并匹配，避免空目录
// 下报 "pattern all:public: no matching files found"。
//
//go:embed all:public
var publicFS embed.FS

func GetPublicFS() fs.FS {
	sub, _ := fs.Sub(publicFS, "public")
	return sub
}

func GetDocsFS() fs.FS {
	return nil
}
