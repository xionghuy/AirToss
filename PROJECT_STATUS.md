# AirToss 项目现状

版本：1.5 · 更新日期：2026-12-31 · 原名：LanFly · 目标平台：Windows x64

**AirToss 已有可运行的桌面程序。** 一台 Windows 电脑开启共享，其他电脑和手机通过浏览器扫码或输入地址，即可访问共享文件夹、上传下载文件、与主机互发文字。访问端无需安装应用。共享服务、文件和消息都由这台电脑管理，无需云端服务。

按 [README](README.md) 构建后，程序位于 `build/bin/AirToss-1.5.exe`。Windows 托盘、隐藏窗口后下载、文件传输和消息流程已有测试覆盖。iPhone 键盘、主题和已读提醒通过了移动端浏览器模拟测试，仍需在真机 Safari 上复核。

## 1. 运行与退出

1. 打开 `AirToss-1.5.exe`，确认共享目录。每次启动时窗口尺寸为 820 × 590，与可拖动缩小的下限一致。首次使用默认目录为 `%USERPROFILE%\Documents\AirToss`。从 LanFly 升级时先退出旧程序，新版会沿用原有目录和设置，不搬移文件。
2. 在共享尚未开启时选择 PIN 模式，点击「开启共享」。程序分别监听物理 WLAN 和以太网网卡的私有 IPv4 地址，端口固定为 `53721`。优先显示 WLAN 地址，可切换地址、二维码和复制目标。
3. 其他设备扫码或访问 `http://<主机IP>:53721/`。开启共享后每 3 秒检查网卡地址，按差异增减监听，保留有效连接、PIN、会话、消息和原到期时间。全部地址失效时等待恢复，仍可停止共享。地址改变后手机需重新扫码。不同网段需要路由可达，排查步骤见 [README](README.md)。

| 操作 | 窗口和共享状态 |
| --- | --- |
| 点击「×」或按 `Alt+F4` | 隐藏到 Windows 托盘。已开启的共享、连接和传输继续运行。 |
| 左键单击托盘图标，或再次打开 EXE | 恢复已有主窗口，不重复启动。 |
| 右键单击托盘图标 | 根据运行状态提供开启或停止共享操作，也可直接打开共享目录。 |
| 点击「停止共享」 | 程序保留，当前连接和消息清空，已保存的文件保留。 |
| 临时共享到期 | Go 主机停止服务，已连接设备断开，未完成的传输中止。已保存文件保留，隐藏到托盘不影响计时。 |
| 共享中确认更换目录 | 先停止共享，切换目录后重新开启。原连接和消息不保留。 |
| 右键单击托盘图标 →「彻底退出」 | 停止共享、移除托盘图标并退出程序。 |

## 2. 已实现的功能与约定

### 共享文件

- **电脑端**采用双栏布局，目录路径旁依次是打开、更换和刷新。电脑端及支持目录拖放的桌面浏览器可拖入文件夹，保留子目录和空目录，跳过点号开头的项目。桌面端跳过链接，禁止复制文件夹到自身内部。
- **截图与进度**：桌面和支持粘贴图片的浏览器用 `Ctrl+V` 将截图添加到当前目录。桌面走 WebView 专用的 `/api/paste`，无需先开启共享。导入和上传队列按字节合计进度，以最近约 3 秒内的传输速度估算剩余时间。
- **浏览器端**可浏览子目录、返回上级、上传和下载文件、预览图片。ZIP 支持当前目录的 1–2000 个普通文件，或单个文件夹及所有可见子项，包含空目录。登录设备凭一分钟内有效的单次凭据下载流式 ZIP，不在浏览器中缓存整个压缩包。网页没有删除文件的入口或接口。
- **保存规则**：先流式写入临时文件，传输完成后再以正式文件名发布。同名文件自动加编号，不覆盖原文件。列表按修改时间倒序排列。Windows 监控共享目录及子目录，合并 300 毫秒内的变化；不支持系统监控的卷可手动刷新。
- **缩略图**：JPEG、PNG、GIF、WebP、BMP 按需生成 128×128 的 JPEG 列表图，最多同时解码 2 张，内存中保留最多 256 项。超过 64 MiB、3200 万像素或无法解码时显示图标。预览和下载保持原文件。
- **提醒与重试**：成功导入或上传后在界面提示；主机收到连续上传后合并提醒，并尝试发送 Windows 通知。失败记录仅保存在当前页面，重试沿用原目标目录。服务按设备和传输编号记录最近的成功上传（最多 1024 项），避免响应丢失后重复保存。
- **时间信息**：新导入的照片优先用 EXIF 拍摄时间作为 Windows 创建时间；视频优先读取录制时间，再尝试容器时间。修改时间优先采用原文件或浏览器提供的时间。缺失时尝试其他可用时间，均不可用时保留接收时的系统时间。程序不重写媒体内容，也不回填旧文件。
- **iPhone 保存照片**：点击「存相册」打开原图，再长按选择「存储到照片」。也可下载到「文件」。当前不是无交互写入系统相册；实际预览和保存能力取决于浏览器支持的格式。

### 文字与提醒

电脑可向全部设备或指定设备发消息，浏览器发送给主机。电脑收到文字后自动复制到系统剪贴板；桌面输入框支持 `Ctrl+Enter`。发送按钮和快捷键共用发送锁，重试复用请求编号。主机在最近 **100 条**消息内按发送者和编号去重，每条最多 **64 KiB**。

浏览器用 `localStorage` 的 `airtoss:last-read` 记录设备 ID 和最近已读来信的时间，不保存消息正文。同一连接中，查看后刷新不会重新亮红点；未读消息刷新后仍提醒。浏览器禁止站点存储时，已读标记只能保留到当前页面关闭或刷新。

### 配置与主题

| 项目 | 当前规则 |
| --- | --- |
| 配置文件 | `%APPDATA%\AirToss\settings.json`，保存共享目录、PIN 模式、临时共享开关和分钟数、桌面主题。 |
| 共享时长 | 与 PIN 码复用同一个下拉控件，提供「30 分钟」「60 分钟」「不限时」（默认），选中即保存。共享中切换时长重新计时，选「不限时」保留连接。旧版已保存的自定义时长沿用至重新选择。界面根据主机到期时间本地更新。 |
| PIN | 默认无需 PIN；随机模式每次开启共享生成 4 位数字；固定模式始终是 `0000`。共享开启后显示当前状态，停止后才能切换模式。 |
| 桌面与普通浏览器 | 桌面首次读取 Windows 应用配色，以后记住手动选择；已连接的普通浏览器跟随桌面。 |
| iPhone | 电脑端或 iPhone 任一开启深色，网页即为深色；仅两端均为浅色时显示白色。 |
| 安卓浏览器 | 跟随浏览器工具栏和键盘调整页面可用高度。高度不超过 560 像素时收起设备卡片，不超过 340 像素时将输入框和发送按钮并排显示。 |
| iPhone 键盘 | PIN 验证成功、聊天输入结束或发送成功后恢复页面位置，文件列表与消息区独立滚动。 |

共享使用 HTTP 和 WebSocket，适用于可信局域网。已连接的设备可以查看和下载共享目录内的文件，也可以上传文件。固定 `0000` 是便捷模式；临时共享需要区分访问者时可选随机 PIN。

## 3. 技术结构与代码入口

桌面端和浏览器端使用同一套 Vue 界面。桌面通过 Wails 调用 Go 方法；浏览器通过 HTTP 读写数据。WebSocket 分开推送 `state` 和 `files`，消息和主题变更只更新状态，目录变化只刷新列表。前端构建结果嵌入 EXE，修改网页后需重新打包才能在正式程序中生效。

| 入口 | 职责 |
| --- | --- |
| [main.go](backend/main.go) | Wails 窗口、单实例、配置迁移、服务启停、剪贴板及桌面文件操作。 |
| [network_windows.go](backend/network_windows.go) | 物理网卡选择、逐地址监听和二维码、网络变化检测与恢复。 |
| [tray_windows.go](backend/tray_windows.go) | Windows 托盘图标、左键恢复、右键启停和打开目录、彻底退出、窗口关闭拦截。 |
| [share.go](backend/share.go) | 登录和会话、在线设备、消息分发、WebSocket 通知、网页与 HTTP 接口。 |
| [files.go](backend/files.go) | 共享目录访问、文件列表、下载预览、临时文件与重名处理。 |
| [events_windows.go](backend/events_windows.go) | 递归监控目录、合并刷新和接收通知、临时共享定时器。 |
| [transfer.go](backend/transfer.go) · [transfers.ts](frontend/src/transfers.ts) | 文件夹展开、传输队列、失败重试和上传去重。 |
| [archive.go](backend/archive.go) · [thumbnail.go](backend/thumbnail.go) | ZIP 下载凭据、流式打包及图片缩略图缓存。 |
| [ShareTimer.vue](frontend/src/ShareTimer.vue) | 共享时长下拉选项和本地倒计时。 |
| [timestamps_windows.go](backend/timestamps_windows.go) · [movie.go](backend/movie.go) | 读取 EXIF、QuickTime 和视频容器时间，设置 Windows 文件时间。 |
| [App.vue](frontend/src/App.vue) · [api.ts](frontend/src/api.ts) | 桌面与访客界面、连接重试、传输进度、文字、主题和键盘处理。 |
| [PhotoViewer.vue](frontend/src/PhotoViewer.vue) · [ChoicePicker.vue](frontend/src/ChoicePicker.vue) | iPhone 原图预览与保存引导、PIN 模式和收件设备选择。 |
| [style.css](frontend/src/style.css) · [dark.css](frontend/src/dark.css) | 双栏布局、移动端适配及深色主题。 |

浏览器主要接口：`POST /api/login` 建立会话，`GET /api/state` 获取状态，`/api/live` 建立 WebSocket，`GET /api/files` 浏览目录，`GET /api/file` 预览、下载或请求缩略图（`thumb=1`），`POST /api/folder` 创建目录，`POST /api/upload` 上传，`POST /api/archive` 创建下载凭据，`GET /api/archive` 下载 ZIP，`POST /api/message` 发送文字。

## 4. 构建与验证

运行需要 Windows x64 和 WebView2 Runtime。构建使用 Go 1.26.12 或更高版本、Wails v2、Vue 3、TypeScript 和 Vite 7，准备 Node.js 22.12 以上及 npm。依赖版本见 [backend/go.mod](backend/go.mod) 和 [frontend/package.json](frontend/package.json)。

在项目根目录打开 PowerShell。构建文件名始终包含版本号，旧版本可以并存。重建同一版本时，若目标程序正在运行，脚本会提示退出。切换版本前先从托盘「彻底退出」旧版。

```powershell
.\build.ps1               # 首次构建，安装前端依赖
# 或者依赖已安装时：
.\build.ps1 -SkipInstall
```

[构建脚本](build.ps1) 先校验版本号和前端类型，再用 Vite 将网页打包到 `backend/dist/`，供 Go 嵌入。随后脚本用 `backend/resources/` 中的图标和清单生成 Windows 资源，运行 Go 测试，最后生成 `build/bin/AirToss-X.Y.exe`。`frontend/node_modules`、`backend/dist`、`backend/*.syso` 和 `build/bin` 均为构建产物。本地设计稿 `design/` 和试验脚本 `.test/` 不参与构建。

| 验证项目 | 已有结果与复核入口 |
| --- | --- |
| Go 自动化测试 | 覆盖两个回环地址上的 HTTP 和 WebSocket、断网重连、文件夹导入、外部变化、上传和消息去重、递归 ZIP 与会话隔离、缩略图、计时停止、媒体时间、PIN 和旧配置迁移。前端构建后运行 `go -C backend test ./...`。 |
| Windows 原生验证 | [native_windows_test.go](backend/native_windows_test.go) 覆盖 WebView2 文件夹拖放、截图粘贴、外部新增文件自动刷新、隐藏到托盘后继续下载和合并接收提醒、退出时停止共享。 |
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
6. 手机分别连接两个 Wi-Fi，点击电脑端「连接检测」后在 30 秒内刷新首页。核对电脑是否收到请求，并确认实际上传、下载和消息收发。两个回环地址上的测试不能替代真实路由器的跨网段验证。
