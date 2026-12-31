# AirToss

Windows 局域网文件和文字互传。电脑端是 Go + Wails 窗口，手机和其他电脑直接用浏览器，Vue 资源内嵌在 EXE 中。

## 从源码运行

在 Windows x64 上准备 Git、Go 1.26.12 或更高版本、Node.js 22.12 或更高版本（含 npm）。运行桌面程序还需要 WebView2 Runtime。首次构建需要联网下载依赖，无需单独安装 Wails CLI。

在 PowerShell 中运行：

```powershell
git clone https://github.com/xionghuy/AirToss.git
cd AirToss
powershell.exe -NoProfile -ExecutionPolicy RemoteSigned -File .\build.ps1
.\build\bin\AirToss.exe
```

第三行的执行策略只对本次构建生效。如果本机允许执行脚本，也可以直接运行 `.\build.ps1`。

## 继续开发

- [backend/](backend/) 是 Go 模块，包含桌面程序、共享服务和测试。桌面窗口与共享启停从 [main.go](backend/main.go) 开始，传输和消息逻辑见 [files.go](backend/files.go) 和 [share.go](backend/share.go)。
- [frontend/](frontend/) 是 Vue 项目，桌面和浏览器共用 [App.vue](frontend/src/App.vue)，调用方式见 [api.ts](frontend/src/api.ts)。
- 首次运行 [构建脚本](build.ps1) 会安装前端依赖、检查类型、打包网页、使用 [backend/resources/](backend/resources/) 下的图标和清单生成 Windows 资源、运行 Go 测试并生成 EXE。
- 修改代码后，先从托盘「彻底退出」再执行 `.\build.ps1 -SkipInstall`。如果前端依赖有变化，请执行完整的 `.\build.ps1`。
- 首次构建后，可在仓库根目录执行 `go -C backend test ./...`，或在 `backend/` 中执行 `go test ./...`。Go 会嵌入 `backend/dist/`；修改页面后可在根目录运行 `npm.cmd run build --prefix frontend` 更新它。

更多代码入口、Windows 原生测试命令和手机验收步骤见 [项目现状与开发交接](PROJECT_STATUS.md)。

## 使用方法

1. 双击 `build/bin/AirToss.exe`。首次使用默认目录为 `%USERPROFILE%\Documents\AirToss`。「共享目录」后面显示本机路径，路径右侧的三个图标依次用于打开目录、更换目录、刷新当前目录。
2. 点击「开启共享」。电脑优先使用 WLAN，没有可用无线地址时自动使用有线以太网，端口固定为 `53721`。手机连接同一局域网后扫码，其他电脑也可以在浏览器输入窗口显示的 `http://IP:53721/`。切换网络后请停止再开启共享。若 Windows 询问防火墙访问权限，选择所用的专用网络。
3. 将一个或多个文件拖到蓝色虚线区域，或点击选择文件。文件复制到当前浏览的共享目录，原文件不移动；同名文件会自动编号。文件夹图标用于打开资源管理器。外部手动添加文件后可点刷新。
4. 手机在「共享文件」中点「上传文件」，可多选照片、视频或文档，传输时请保持页面在前台。在 iPhone 上点图片旁的「存相册」，长按原图并选择「存储到照片」。如需保存原文件，点「下载到『文件』」。其他文件点箭头下载。在「文字互传」发送和复制多行文字，电脑支持 Ctrl + Enter。
5. 点击窗口右上角的「×」或按 Alt+F4，AirToss 会隐藏到系统托盘，共享和传输继续运行。左键单击托盘图标或再次打开 AirToss.exe 可恢复主界面。右键单击托盘图标，选择「彻底退出」可关闭程序并停止共享。只想断开连接时，点击「停止共享」即可。

从 LanFly 升级时，先退出旧版，再打开 AirToss。首次启动会沿用之前的共享目录、PIN 模式和配色，不移动原文件。

新上传或拖入的照片优先用 EXIF 拍摄时间作为 Windows 创建时间，MOV、MP4 等视频优先用录制时间，其次用容器时间。修改时间优先保留浏览器或本机提供的文件修改时间。缺少某项时间时使用其他可用的原始时间，都没有时才使用接收时间。没有时区的拍摄时间按共享电脑本地时间解释。文件列表显示修改时间，旧文件不会被自动改写。

共享未开启时，在二维码左侧选择 PIN 码模式：随机生成（每次开启共享时重新生成 4 位数字）、固定密码（始终为 `0000`，不可修改）或无需 PIN 码（默认）。模式自动保存，开启共享后原位显示本次 PIN 码或「已关闭」。

首次使用时配色取自 Windows 应用模式。点击电脑端标题栏的月亮或太阳图标切换深浅色，普通浏览器跟随电脑端，下次打开会记住上次选择。iPhone 上，电脑或手机任一开启深色模式，网页就显示深色；两边均为浅色时才显示白色。

共享目录内的文件对已连接的设备可见，网页可上传和下载，不能删除。仅在可信局域网中使用 HTTP。电脑收到其他设备发来的文字后会自动复制到剪贴板，仅保留本次共享的最近 100 条消息，每条最多 64 KiB。设备名使用 Windows 电脑名，共享目录、PIN 码模式和配色保存在 `%APPDATA%\AirToss\settings.json`。
