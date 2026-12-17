// Package web 把前端静态资源编进二进制，产出物只有单个 exe。
package web

import "embed"

// Assets 是 assets/ 目录（index.html / app.js / style.css）。
//
//go:embed all:assets
var Assets embed.FS
