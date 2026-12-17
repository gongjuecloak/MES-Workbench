# MOM FAQ 集成模块

本目录由 momfaq-go 6.0.0 集成而来。工作台通过本地 Go 模块依赖把 FAQ 和 Vue 页面一起编入 EXE。使用工作台根目录的 build.ps1 构建，运行 go test momfaq/... 可单独检查 FAQ 模块。

- 在「平台管理 → FAQ 知识库」打开。直接使用工作台已验证的 SMOM 账号。正式库 zengxin 和 wangciping 为初始管理员，其余账号只读。旧版单独授权不再生效。
- 在「系统管理 → 用户与权限」输入正式库登录账号并核对后添加。移除管理员后该账号恢复只读，不能移除自己。权限按请求校验，刷新页面同步菜单。名单只保存在本机 `_data/config/faq-admins.json`，请限制该目录写入权限。
- 每台电脑的正文、图片、附件、数据库和备份保存在工作台的 _data/faq，日志保存在 _data/logs/faq。更新时保留整个 _data。模块不会扫描或导入原项目。
- 浏览器由工作台跳转到仅监听本机的独立端口。请从工作台进入。阅读链接仅供本机预览，导出前注意检查草稿和待审核条目。
- web/frontend 为 Vue 源码，web/assets 为编译资源。只修改 Go 时无需 Node.js。如重新构建 Vue，请保留 web/assets 下的 icon.svg、manifest.webmanifest、sw.js 和 build.json，Vite 默认会清空输出目录。
