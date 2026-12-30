# Windows x64 依赖与本地打包

汇流自有代码采用 [MITNC-1.1](../LICENSE) 许可，属于源码可见（source-available）项目。该许可对满足特定行为条件的主体设有限制，不符合 [OSI 开源定义第 5 条](https://opensource.org/osd)。第三方组件继续适用各自的许可。

本说明用于从干净源码准备本地安装包。请从项目根目录运行命令。无需其他版本的汇流程序或已部署电脑上的配置。

## 工具与组件

| 组件 | 固定版本或要求 | 在项目中的用途 |
| --- | --- | --- |
| Python | 3.10 及以上，标准库 | 校验、提取、测试和打包 |
| Go | 1.26 及以上，目标 Windows amd64，关闭 CGO | 构建主程序、守护和服务 |
| [golang.org/x/sys](https://pkg.go.dev/golang.org/x/sys@v0.51.0) | v0.51.0 | Windows 系统接口，版本见 `src/go.mod` 和 `src/go.sum` |
| .NET SDK | 支持 C# 10 和 .NET Framework 4.8 引用程序集 | 构建 WinForms 桌面窗口 |
| [Microsoft.Web.WebView2](https://www.nuget.org/packages/Microsoft.Web.WebView2/1.0.3537.50) | 1.0.3537.50 | 管理界面，使用 x64 原生加载器和两个托管 DLL |
| [MediaMTX](https://github.com/bluenviron/mediamtx/releases/tag/v1.23.0) | v1.23.0，Windows amd64 | 接入摄像头并向录像机提供 RTSP |
| [FFmpeg](https://github.com/GyanD/codexffmpeg/releases/tag/9.1) | Gyan.dev 9.1 essentials，Windows x64 | 视频转码、叠字和截图 |

桌面电脑需要 .NET Framework 4.8 或兼容的更高版本，以及 [WebView2 Runtime](https://learn.microsoft.com/zh-cn/microsoft-edge/webview2/concepts/distribution)。压缩包包含 SDK 的加载器和控件，运行时由目标系统提供。离线环境可提前准备微软的 Evergreen 独立安装程序。

构建用的 [rsrc 0.10.2](https://github.com/akavel/rsrc) 通过 go.mod 固定，负责将图标资源写入 Windows 可执行文件。原始图标由 scripts/icon.py 在本机生成。构建工具本体不随包分发。

## 一次构建

从仓库根目录运行 python3 -B scripts/build.py。构建脚本会生成图标，核验 Go 模块，按锁文件恢复 NuGet 包，编译 Go 和 C#，复制许可，最后校验媒体组件并打包。使用已有的两个上游原始压缩包时，可传 --media-offline --cache-dir 目录。此选项只控制媒体下载，Go 和 NuGet 仍需访问各自的依赖或缓存。

## 准备媒体组件

联网构建时运行以下命令。

```sh
python scripts/prepare_media.py
```

脚本将两个上游 ZIP 缓存到 `build/downloads/`。下载前后均不会执行其中的程序。下载的 ZIP 和提取出的每个文件都要通过脚本内固定的 SHA-256 校验。已有同名缓存不匹配时会停止，请检查文件来源，再更换损坏的缓存。

| 上游下载文件 | ZIP 的 SHA-256 |
| --- | --- |
| [mediamtx_v1.23.0_windows_amd64.zip](https://github.com/bluenviron/mediamtx/releases/download/v1.23.0/mediamtx_v1.23.0_windows_amd64.zip) | `4bd2a2d5347c9644faa1479aacfb6bd7d376870f4b27a60de829ac8d3c5a1534` |
| [ffmpeg-9.1-essentials_build.zip](https://github.com/GyanD/codexffmpeg/releases/download/9.1/ffmpeg-9.1-essentials_build.zip) | `b9bbbb3acece000cbeec994f856649354e52c773807841e78908374b24d658fd` |

离线构建时，将原始 ZIP 放到缓存目录，再运行 `python scripts/prepare_media.py --offline`。也可指定两个原始文件。

```sh
python scripts/prepare_media.py --offline --mediamtx-zip media/mediamtx_v1.23.0_windows_amd64.zip --ffmpeg-zip media/ffmpeg-9.1-essentials_build.zip
```

`--cache-dir` 更改下载缓存，`--output-dir` 更改媒体文件输出目录。`--offline` 只约束媒体准备步骤。完全离线的开发环境还需预先准备 Go 模块及 NuGet 缓存。

## 本地出包

先编译 Go 和桌面客户端，并准备版权文件。请在空的构建目录开始，以免夹带同名的过期构建产物。Go 的两个入口使用同一份源码。桌面项目使用 `desktop/packages.lock.json` 锁定 NuGet 依赖。打包时需要以下文件。

```text
build/
  bin/
    启动汇流.exe
    app/HuiLiu.exe
  client/
    HuiLiu.Desktop.exe
    HuiLiu.Desktop.exe.config    如编译器生成则一并收录
    Microsoft.Web.WebView2.Core.dll
    Microsoft.Web.WebView2.WinForms.dll
    WebView2Loader.dll
  media/
    bin/
      mediamtx.exe
      ffmpeg.exe
    licenses/
      MediaMTX-LICENSE.txt
      FFmpeg-LICENSE.txt
      FFmpeg-README.txt
      NOTICE.txt
  notices/
    Go-LICENSE.txt
    x-sys-LICENSE.txt
    WebView2-LICENSE.txt
```

Go 的版权文件取自所用工具链的 `GOROOT/LICENSE`。x/sys 版权文件取自锁定版本的模块目录。WebView2 的版权文件应合并相应 NuGet 版本内的 LICENSE 和 NOTICE。更改依赖版本时请同步更新锁文件、下载地址、校验值、许可和兼容性测试。

```sh
python -B scripts/test_package.py
python -B scripts/package.py
```

测试脚本不联网，使用临时夹具检查归档清单、版本校验和失败时保留原包的行为。打包脚本还需仓库内的 `LICENSE`、 `docs/windows-guide.txt`、`scripts/wrapper.cmd`、`scripts/setup.ps1` 及 `diag/检查录像机连接.cmd`。可通过 `--build-dir`、`--dist-dir` 指定构建目录和输出目录。

输出为 `dist/HuiLiu-Desktop-1.4-Windows-x64.zip`，顶层目录是 `汇流桌面版 1.4`。打包时将自有许可原文复制到 `app/licenses/HuiLiu-LICENSE.txt`，供关于页读取。客户端集中放在 `app/desktop/`。服务安装程序读取 `app/SHA256SUMS.txt`，其中路径相对顶层目录，使用 UTF-8 无 BOM 和双空格分隔。打包脚本固定 ZIP 条目时间和顺序，按清单收录并在替换旧包前回读验证。同一工具链、相同输入内容下可比较构建结果。校验值用于检查内容是否一致，不能证明发布者身份。

## 公开源码前的检查

- 只纳入有权公开的源文件、构建和测试脚本、依赖锁文件、许可和文档。保留项目自身的 `LICENSE` 全文，核对版权归属。排除可执行文件、依赖缓存、安装包、日志、配置、访问凭据、真实设备资料和本地测试截图，另查提交历史。
- [MediaMTX 采用 MIT 许可](https://github.com/bluenviron/mediamtx/blob/main/LICENSE)。[Go](https://go.dev/LICENSE) 和 [x/sys](https://github.com/golang/sys/blob/master/LICENSE) 的许可要求保留相应版权及免责声明。随软件再分发时，应保留适用的第三方声明。
- 本地使用的 [Gyan.dev 构建](https://www.gyan.dev/ffmpeg/builds/) 自带的 README 标注 GPLv3。公开提供含该 FFmpeg 的 ZIP 前，请按 [GPLv3 第 5、6 节](https://raw.githubusercontent.com/FFmpeg/FFmpeg/master/COPYING.GPLv3) 和 [FFmpeg 官方说明](https://ffmpeg.org/legal.html) 复核独立程序的组合方式、对应源码和所需构建材料的提供方式。包内 NOTICE 所列上游提交仅用于标明来源，未核实其是否覆盖该构建的全部对应源码。
- 公开提供含 WebView2 组件的二进制包前，还应单独核对该版本 SDK 许可、第三方声明和微软对运行时再分发的要求。当前流程仅生成本地测试包，不执行上传或发布。
