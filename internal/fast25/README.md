# 工作台条码状态查询

Windows x64 工作台在进程内运行页面查询和工序实测。Go 构建时嵌入 Workbench.Status.dll，首次使用时将校验过的模块加载到工作台进程，使用系统 .NET Framework 4 和 WebView2。工作台不启动额外的条码查询程序。

从仓库根目录先运行 `internal/fast25/build.ps1 -Test`，再构建工作台。需要 Node.js、WebView2 SDK 和 .NET Framework 编译器。生产实测版构建时通过 -DesktopDefaults 指定本机的配置文件，格式见 mes.example.json。仅包含网页根地址、责任人员、是否启用扫码和并发设置。请勿放入密码、令牌或个人配置。默认构建仅查询。

离线联调使用无预设的构建和 `go test -tags status_integration -run TestEmbeddedWorkflow ./internal/fast25`，测试只访问本机模拟的流程卡。

当前启用本机正式库查询。本机内网正式库使用工作台账号密码登录时，同步登录同一内网的 MES 页面。密码只用于当次登录，不写入配置。条码模块不显示独立窗口。令牌登录无法建立页面会话、遇到验证码或会话失效时，条码页提示重新登录，保留已有反馈。每批最多 10000 条，可选择 1 至 12 路并行查询。点击实测才会扫描选定条码。扫码可能生成接收或责任记录，程序不点击生产提交。切换账号、停止、改动输入或超过 30 分钟后需重新查询。
