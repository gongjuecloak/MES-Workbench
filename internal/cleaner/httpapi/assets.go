package httpapi

// 内嵌的页面资源：index.html / app.css / app.js。
// 三者拆开只为源码好维护，编译后仍然全部在 exe 里，分发还是单文件。

import "embed"

//go:embed static
var staticFS embed.FS
