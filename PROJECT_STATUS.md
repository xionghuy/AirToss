# AirToss 项目现状

更新日期：2026-12-31 · 原名：LanFly · 目标平台：Windows x64

**AirToss 已有可运行的桌面程序。** 一台 Windows 电脑开启共享，其他电脑和手机通过浏览器扫码或输入地址，即可访问共享文件夹、上传下载文件、与主机互发文字。访问端无需安装应用。共享服务、文件和消息都由这台电脑管理，无需云端服务。

按 [README](README.md) 构建后，程序位于 `build/bin/AirToss.exe`。Windows 托盘、隐藏窗口后下载、文件传输和消息流程已有测试覆盖。iPhone 键盘、主题和已读提醒通过了移动端浏览器模拟测试，仍需在真机 Safari 上复核。

## 1. 运行与退出

1. 打开 `AirToss.exe`，确认共享目录。首次使用默认目录为 `%USERPROFILE%\Documents\AirToss`。从 LanFly 升级时先退出旧程序，新版会沿用原有目录和设置，不搬移文件。
2. 在共享尚未开启时选择 PIN 模式，点击「开启共享」。程序优先使用 WLAN 的局域网 IPv4 地址，无可用无线地址时使用有线以太网。端口固定为 `53721`。
3. 其他设备连接同一局域网，扫码或访问 `http://<主机IP>:53721/`。切换网络后，停止并重新开启共享，再使用新地址连接。

| 操作 | 窗口和共享状态 |
| --- | --- |
| 点击「×」或按 `Alt+F4` | 隐藏到 Windows 托盘。已开启的共享、连接和传输继续运行。 |
| 左键单击托盘图标，或再次打开 EXE | 恢复已有主窗口，不重复启动。 |
| 点击「停止共享」 | 程序保留，当前连接和消息清空，已保存的文件保留。 |
| 共享中确认更换目录 | 先停止共享，切换目录后重新开启。原连接和消息不保留。 |
| 右键单击托盘图标 →「彻底退出」 | 停止共享、移除托盘图标并退出程序。 |

## 2. 已实现的功能与约定

### 共享文件

- **电脑端**采用晴空蓝双栏布局，左侧为文件，右侧为文字互传。目录路径旁依次是打开、更换和刷新。可拖入文件或多选导入，复制到当前目录，保留原文件。
- **浏览器端**可浏览子目录、返回上级、上传和下载文件、预览图片。移动端用「共享文件」「文字互传」两个标签切换。网页没有删除文件的入口或接口。
- **保存规则**：先流式写入临时文件，传输完成后再以正式文件名发布。同名文件自动加编号，不覆盖原文件。列表按修改时间倒序排列。通过资源管理器直接改动文件后，可手动刷新。
- **时间信息**：新导入的照片优先用 EXIF 拍摄时间作为 Windows 创建时间；视频优先读取录制时间，再尝试容器时间。修改时间优先采用原文件或浏览器提供的时间。缺失时尝试其他可用时间，均不可用时保留接收时的系统时间。程序不重写媒体内容，也不回填旧文件。
- **iPhone 保存照片**：点击「存相册」打开原图，再长按选择「存储到照片」。也可下载到「文件」。当前不是无交互写入系统相册；实际预览和保存能力取决于浏览器支持的格式。

### 文字与提醒

电脑可向全部设备或指定设备发消息，浏览器发送给主机。电脑收到文字后自动复制到系统剪贴板；桌面输入框支持 `Ctrl+Enter`。每次共享在内存中保留最近 **100 条**消息，每条最多 **64 KiB**。

浏览器用 `localStorage` 的 `airtoss:last-read` 记录设备 ID 和最近已读来信的时间，不保存消息正文。同一连接中，查看后刷新不会重新亮红点；未读消息刷新后仍提醒。浏览器禁止站点存储时，已读标记只能保留到当前页面关闭或刷新。

### 配置与主题

| 项目 | 当前规则 |
| --- | --- |
| 配置文件 | `%APPDATA%\AirToss\settings.json`，保存共享目录、PIN 模式与桌面主题。 |
| PIN | 默认无需 PIN；随机模式每次开启共享生成 4 位数字；固定模式始终是 `0000`。共享开启后显示当前状态，停止后才能切换模式。 |
| 桌面与普通浏览器 | 桌面首次读取 Windows 应用配色，以后记住手动选择；已连接的普通浏览器跟随桌面。 |
| iPhone | 电脑端或 iPhone 任一开启深色，网页即为深色；仅两端均为浅色时显示白色。 |
| 安卓浏览器 | 跟随浏览器工具栏和键盘调整页面可用高度。高度不超过 560 像素时收起设备卡片，不超过 340 像素时将输入框和发送按钮并排显示。 |
| iPhone 键盘 | PIN 验证成功、聊天输入结束或发送成功后恢复页面位置，文件列表与消息区独立滚动。 |

共享使用 HTTP 和 WebSocket，适用于可信局域网。已连接的设备可以查看和下载共享目录内的文件，也可以上传文件。固定 `0000` 是便捷模式；临时共享需要区分访问者时可选随机 PIN。

## 3. 技术结构与代码入口

桌面端和浏览器端使用同一套 Vue 界面。桌面通过 Wails 调用 Go 方法；浏览器通过 HTTP 读写数据。WebSocket 负责通知状态变化，前端收到通知后重新拉取状态和当前目录。前端构建结果嵌入 EXE，修改网页后需重新打包才能在正式程序中生效。

| 入口 | 职责 |
| --- | --- |
| [main.go](backend/main.go) | Wails 窗口、单实例、配置迁移、网卡选择、二维码、服务启停、剪贴板及桌面文件操作。 |
| [tray_windows.go](backend/tray_windows.go) | Windows 托盘图标、左键恢复、右键退出、窗口关闭拦截。 |
| [share.go](backend/share.go) | 登录和会话、在线设备、消息分发、WebSocket 通知、网页与 HTTP 接口。 |
| [files.go](backend/files.go) | 共享目录访问、文件列表、下载预览、临时文件与重名处理。 |
| [timestamps_windows.go](backend/timestamps_windows.go) · [movie.go](backend/movie.go) | 读取 EXIF、QuickTime 和视频容器时间，设置 Windows 文件时间。 |
| [App.vue](frontend/src/App.vue) · [api.ts](frontend/src/api.ts) | 桌面与访客界面、连接重试、传输进度、文字、主题和键盘处理。 |
| [PhotoViewer.vue](frontend/src/PhotoViewer.vue) · [ChoicePicker.vue](frontend/src/ChoicePicker.vue) | iPhone 原图预览与保存引导、PIN 模式和收件设备选择。 |
| [style.css](frontend/src/style.css) · [dark.css](frontend/src/dark.css) | 双栏布局、移动端适配及深色主题。 |

浏览器主要接口：`POST /api/login` 建立会话，`GET /api/state` 获取状态，`/api/live` 建立 WebSocket，`GET /api/files` 浏览目录，`GET /api/file` 预览或下载，`POST /api/upload` 上传，`POST /api/message` 发送文字。

## 4. 构建与验证

运行需要 Windows x64 和 WebView2 Runtime。构建使用 Go 1.26.12 或更高版本、Wails v2、Vue 3、TypeScript 和 Vite 7，准备 Node.js 22.12 以上及 npm。依赖版本见 [backend/go.mod](backend/go.mod) 和 [frontend/package.json](frontend/package.json)。

在项目根目录打开 PowerShell。若正在运行同路径的 AirToss，先从托盘「彻底退出」，再覆盖构建产物。

```powershell
.\build.ps1               # 首次构建，安装前端依赖
# 或者依赖已安装时：
.\build.ps1 -SkipInstall
```

[构建脚本](build.ps1) 先检查前端类型，再用 Vite 将网页打包到 `backend/dist/`，供 Go 嵌入。随后脚本用 `backend/resources/` 中的图标和清单生成 Windows 资源，运行 Go 测试，最后生成 `build/bin/AirToss.exe`。`frontend/node_modules`、`backend/dist`、`backend/*.syso` 和 `build/bin` 均为构建产物。本地设计稿 `design/` 和试验脚本 `.test/` 不参与构建。

| 验证项目 | 已有结果与复核入口 |
| --- | --- |
| Go 自动化测试 | 通过。覆盖同名并发上传、文件导入、媒体时间、PIN、旧配置迁移、消息与设备隔离等。前端构建后在仓库根目录运行 `go -C backend test ./...`。 |
| Windows 原生验证 | [native_windows_test.go](backend/native_windows_test.go) 覆盖 WebView2 拖放、关闭到托盘后继续下载和退出时停止共享。另已在本机验证托盘恢复、单实例和右键菜单。 |
| 移动端模拟 | Chrome 模拟安卓浏览器底栏、键盘和横竖屏切换，验证输入框和发送按钮可见、点击后消息送达模拟接口。模拟 iPhone 验证主题组合、PIN 重试、键盘收起、草稿保留和刷新后的红点。 |
| 真机待复核 | Safari 原生键盘动画、顶部与底部配色、长按存相册，以及真实照片和视频经浏览器上传后能保留哪些时间信息。 |

两个 Windows 原生测试需要显式启用，并分别运行：

```powershell
$env:AIRTOSS_NATIVE_CHECK = '1'
go -C backend test -tags 'desktop,production' -run '^TestHiddenDesktop$' -timeout 35s -count=1 .
Remove-Item Env:AIRTOSS_NATIVE_CHECK

$env:AIRTOSS_TRAY_CHECK = '1'
go -C backend test -tags 'desktop,production' -run '^TestTrayShare$' -timeout 30s -count=1 .
Remove-Item Env:AIRTOSS_TRAY_CHECK
```

## 5. 下一轮真机验收

安卓手机打开「文字互传」，分别在浏览器底栏显示和收起、输入法展开和收起、横屏和竖屏时发送文字。确认按钮完整可点、电脑收到文字，切换方向时草稿保留。

1. 电脑开启浅色和随机 PIN，iPhone 开启深色后扫码。确认 PIN 页和连接后的页面均为深色；手机切回浅色后显示白色。
2. 输入 PIN 并登录，确认标题和设备卡片完整显示。在文字互传页分别测试发送、手动收起键盘和切换标签，确认底部无异常留白，未发送草稿仍在。
3. 电脑发送文字，手机查看后刷新，确认红点不再出现；再发一条未读消息，确认刷新后仍有提醒。
4. 上传一张带 EXIF 的照片和一段 MOV 视频，在 Windows 文件属性中分别核对创建时间与修改时间。再从 iPhone 打开原图，验证长按存入照片。
5. 下载期间关闭电脑端主窗口，确认连接继续；左键恢复窗口，最后从托盘彻底退出，确认手机断开连接。
