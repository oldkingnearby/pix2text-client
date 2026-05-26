# Pix2Text 助手

Pix2Text 助手是一个面向 Windows 的 Pix2Text 桌面客户端，使用 Wails v3、Svelte 和 Go 开发。它把 Pix2Text 的公式识别、PDF 转 Markdown、依赖安装和系统托盘能力整合到一个轻量桌面应用里。

## 功能

- 从剪贴板读取截图图片，进行公式 OCR 识别。
- 全局快捷键 `Ctrl+Alt+M` 触发剪贴板公式识别。
- 识别结果自动复制回剪贴板，方便粘贴到笔记、论文或 Markdown 编辑器。
- 左侧显示剪贴板图片，右侧显示 Markdown/LaTeX 结果。
- PDF 转 Markdown，支持中英文、仅英文、仅中文三种语言模式。
- PDF 输出目录可选：默认输出到原 PDF 所在目录，也可以指定输出根目录。
- 系统托盘菜单支持显示主窗口、打开命令日志、识别剪贴板图片和退出。
- 独立命令日志窗口，实时显示安装、启动、转换等命令输出。
- 自动安装或修复 Python 3.12、pip、Pix2Text 以及 Pix2Text 服务需要的依赖模块。
- 使用自定义应用图标，窗口、托盘和 Windows 安装包共享同一套图标资源。
- 启动时自动检查更新，也可以从主界面或托盘菜单手动检查更新。

## 运行环境

应用默认使用官方 CPython 安装器安装 Python，而不是 embeddable/portable Python。

默认 Python 版本：

```text
3.12.10
```

默认安装目录：

```text
%LOCALAPPDATA%\Programs\Python\Python312
```

Pix2Text 及依赖通过当前 Python 执行：

```powershell
python -m pip install --upgrade pix2text -i https://pypi.tuna.tsinghua.edu.cn/simple
```

应用启动服务或转换 PDF 时会先校验必要模块。如果日志中出现缺失模块，例如 `No module named 'anyio'`，应用会尝试自动安装对应依赖并重试。

## PDF 转 Markdown

输出规则：

- 未选择输出目录时：在原 PDF 所在目录下创建一个同名文件夹。
- 选择输出目录时：在所选目录下创建一个以 PDF 文件名命名的文件夹。
- Pix2Text 生成的 `output.md` 会复制为 `<pdf-name>.md`。

语言模式：

- `中英文`：传入 `en,ch_sim`
- `英文`：传入 `en`
- `中文`：传入 `ch_sim`

## 开发

需要先安装：

- Go
- Node.js
- Wails v3 CLI

安装前端依赖：

```powershell
cd frontend
npm install
```

启动开发模式：

```powershell
wails3 dev
```

## 构建

```powershell
wails3 build
```

构建后的 Windows 可执行文件位于：

```text
bin\pix2text-client.exe
```

生成 Windows 安装包：

```powershell
wails3 package
```

默认输出：

```text
bin\pix2text-client-amd64-installer.exe
```

## 自动更新

客户端启动后约 30 秒会静默检查更新，托盘菜单 / 主界面也提供「检查更新」按钮。
更新源固定为：

```text
https://hk.oldking.club/ipns/pix2text-client.oldking.club/
```

远端只需要两个文件：

- `version.txt`：纯文本，内容是当前发布版本号（例如 `0.1.0`）
- `pix2text-client-amd64-installer.exe`：NSIS 安装包

客户端先 GET `version.txt`，若与本地 `AppVersion` 不一致就弹窗询问；
用户确认后下载安装包到临时目录，写一个延时 3 秒的 `.bat`
（静默运行 `installer.exe /S` 后自删），随即退出本进程，让 NSIS 接管安装。

发版（打包 + 上传 R2 + 创建 GitHub Release）由本地脚本 `release.ps1` 完成。
该脚本含私有 R2 endpoint，不提交到公开仓库（已在 `.gitignore` 中忽略）。
公开仓库每次同步发布对应的 GitHub Release，安装包既可以从 IPNS 网关下载，
也可以从 [Releases](https://github.com/oldkingnearby/pix2text-client/releases) 下载。

### 发版前需要同步两个地方的版本号

1. `build/config.yml` 的 `info.version`
2. `update.go` 顶部的 `AppVersion`

`release.ps1` 会校验这两处是否一致，不一致时会提示。

## 项目结构

```text
.
├── clipboard.go          # Windows 剪贴板图片读取
├── hotkey_windows.go     # 全局快捷键
├── pix2text.go           # Pix2Text 服务启动、识别、PDF 转换
├── python_runtime.go     # Python/Pix2Text 安装与依赖修复
├── service.go            # Wails 后端服务
├── update.go             # 自动更新检查
├── main.go               # 窗口、托盘和应用入口
└── frontend              # Svelte 前端
```

## 说明

Pix2Text 模型和依赖体积较大，首次安装或首次启动服务可能需要较长时间。遇到问题时可以从托盘菜单打开“命令日志”，查看完整命令输出。

本项目不是 Pix2Text 官方客户端，只是一个 Windows 桌面封装。Pix2Text 项目见 [breezedeus/Pix2Text](https://github.com/breezedeus/Pix2Text)。

## 许可证

[MIT](LICENSE)
