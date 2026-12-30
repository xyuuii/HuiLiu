"""按固定清单打包本机编译的汇流桌面版，生成 Windows x64 ZIP。"""
from __future__ import annotations

import argparse
import hashlib
import os
from pathlib import Path
import struct
import sys
import tempfile
import zipfile

from prepare_media import FILES, ROOT, digest_stream, regular_file

TOP = "汇流桌面版 1.4"
ARCHIVE = "HuiLiu-Desktop-1.4-Windows-x64.zip"
MANIFEST = "app/SHA256SUMS.txt"
DESKTOP = ("HuiLiu.Desktop.exe", "Microsoft.Web.WebView2.Core.dll",
           "Microsoft.Web.WebView2.WinForms.dll", "WebView2Loader.dll")
NOTICES = ("Go-LICENSE.txt", "x-sys-LICENSE.txt", "WebView2-LICENSE.txt")


def windows(text: str, encoding="utf-8"):
    return text.replace("\r\n", "\n").replace("\n", "\r\n").encode(encoding)


def startup(enable: bool):
    action = "开启" if enable else "关闭"
    shell = (
        "$ErrorActionPreference='Stop'; "
        "$root=[IO.Path]::GetFullPath((Join-Path $env:HL_TOOLS '..')); "
        "$exe=Join-Path $root '启动汇流.exe'; "
        "$link=Join-Path ([Environment]::GetFolderPath('Startup')) 'HuiLiuPortable.lnk'; "
        "$shell=New-Object -ComObject WScript.Shell; $shortcut=$shell.CreateShortcut($link); "
        "if((Test-Path -LiteralPath $link) -and $shortcut.TargetPath -ne $exe)"
        "{throw '已有其他目录的启动项，请先核实'}; "
    )
    if enable:
        shell += (
            "if(Get-Service -Name HuiLiuRelay -ErrorAction SilentlyContinue)"
            "{throw '已安装开机服务，无需登录自启'}; "
            "if(!(Test-Path -LiteralPath $exe -PathType Leaf) -or "
            "[IO.DriveInfo]::new([IO.Path]::GetPathRoot($exe)).DriveType -ne 'Fixed')"
            "{throw '请先把整个文件夹复制到本机固定磁盘'}; "
            "$shortcut.TargetPath=$exe; $shortcut.WorkingDirectory=$root; "
            "$shortcut.Arguments='--no-browser'; $shortcut.Save(); "
            "if($shell.CreateShortcut($link).TargetPath -ne $exe){throw '未能验证快捷方式'}"
        )
    else:
        shell += ("if(Test-Path -LiteralPath $link){Remove-Item -LiteralPath $link}; "
                  "if(Test-Path -LiteralPath $link){throw '未能移除本程序快捷方式'}")
    return windows(rf'''@echo off
setlocal DisableDelayedExpansion
chcp 65001 >nul
set "HL_TOOLS=%~dp0"
"%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -Command "{shell}"
if errorlevel 1 (
  echo 操作失败，请检查上方提示。
  pause
  exit /b 1
)
echo 已{action}当前用户登录自启。
pause
''')


def command_files(repo: Path):
    def read(name):
        p = repo / name
        regular_file(p)
        return p.read_text(encoding="utf-8-sig")

    wrapper = read("scripts/wrapper.cmd")
    setup = read("scripts/setup.ps1")
    if any(wrapper.count(t) != 1 for t in ("%~dp0ROOT", "HL_MODE=MODE", "\n#HL_ACTION")):
        raise ValueError("安装脚本模板标记缺失或重复")
    result = {}
    for path, mode, root in (("安装开机服务.cmd", "install", "."),
                             ("工具/卸载开机服务.cmd", "remove", "..")):
        text = wrapper.replace("%~dp0ROOT", "%~dp0" + root).replace("HL_MODE=MODE", "HL_MODE=" + mode)
        result[path] = windows(text.rstrip("\n") + "\n" + setup)
    result["工具/检查录像机连接.cmd"] = windows(read("diag/检查录像机连接.cmd"))
    result["使用说明.txt"] = windows(read("docs/windows-guide.txt"), "utf-8-sig")
    result["工具/开启登录自启.cmd"] = startup(True)
    result["工具/关闭登录自启.cmd"] = startup(False)
    result["工具/本机自检.cmd"] = windows(r'''@echo off
setlocal DisableDelayedExpansion
chcp 65001 >nul
"%~dp0..\app\HuiLiu.exe" --selftest
set "result=%errorlevel%"
pause
exit /b %result%
''')
    return result


def sources(build: Path):
    files = {
        "启动汇流.exe": build / "bin/启动汇流.exe",
        "app/HuiLiu.exe": build / "bin/app/HuiLiu.exe",
    }
    for name in DESKTOP:
        files["app/desktop/" + name] = build / "client" / name
    config = build / "client/HuiLiu.Desktop.exe.config"
    if config.exists() or config.is_symlink():
        files["app/desktop/" + config.name] = config
    for name in NOTICES:
        files["app/licenses/" + name] = build / "notices" / name
    for name in (*FILES, "licenses/NOTICE.txt"):
        files["app/" + name] = build / "media" / name
    for name, path in files.items():
        regular_file(path)
        if not path.resolve().is_relative_to(build.resolve()):
            raise ValueError(f"构建输入位于目录以外 {name}")
        if path.suffix.lower() in (".exe", ".dll"):
            check_pe(path)
    return files


def check_pe(path: Path):
    # The two managed WebView2 assemblies may use PE32 (AnyCPU).
    with path.open("rb") as file:
        header = file.read(64)
        if len(header) == 64 and header[:2] == b"MZ":
            file.seek(struct.unpack_from("<I", header, 60)[0])
            pe = file.read(94)
            if len(pe) == 94 and pe[:4] == b"PE\0\0":
                machine = struct.unpack_from("<H", pe, 4)[0]
                magic = struct.unpack_from("<H", pe, 24)[0]
                subsystem = struct.unpack_from("<H", pe, 92)[0]
                if path.name in DESKTOP[1:3] and (machine, magic) == (0x14C, 0x10B):
                    return
                if (machine, magic) == (0x8664, 0x20B):
                    if path.name not in ("启动汇流.exe", "HuiLiu.Desktop.exe") or subsystem == 2:
                        return
    raise ValueError(f"Windows x64 文件格式不正确 {path.name}")


def add(z: zipfile.ZipFile, name: str, data: Path | bytes):
    info = zipfile.ZipInfo(TOP + "/" + name, date_time=(1980, 1, 1, 0, 0, 0))
    info.create_system = 3
    info.external_attr = 0o100644 << 16
    info.compress_type = zipfile.ZIP_DEFLATED
    with z.open(info, "w") as dest:
        if isinstance(data, bytes):
            dest.write(data)
            return hashlib.sha256(data).hexdigest()
        with data.open("rb") as source:
            return digest_stream(source, dest)


def package(repo: Path, build: Path, dist: Path):
    # No directory walks: never package runtime profiles, test files, debug symbols or logs.
    files = sources(build) | command_files(repo)
    regular_file(repo / "LICENSE")
    files["app/licenses/HuiLiu-LICENSE.txt"] = repo / "LICENSE"
    pins = {"app/" + name: expected for name, expected in FILES.items()}
    dist.mkdir(exist_ok=True, parents=True)
    output = dist / ARCHIVE
    with tempfile.TemporaryDirectory(dir=dist) as tmp:
        staging = Path(tmp) / ARCHIVE
        hashes = {}
        with zipfile.ZipFile(staging, "x") as z:
            for name in sorted(files):
                hashes[name] = add(z, name, files[name])
                if name in pins and pins[name] != hashes[name]:
                    raise ValueError(f"媒体文件校验失败 {name}，请重新准备媒体依赖")
            # The Windows installer reads UTF-8 without a BOM. Paths are relative to TOP.
            manifest = windows("".join(f"{digest}  {name}\n" for name, digest in hashes.items()))
            hashes[MANIFEST] = add(z, MANIFEST, manifest)
        with zipfile.ZipFile(staging) as z:
            if z.namelist() != [TOP + "/" + name for name in hashes]:
                raise ValueError("打包清单不一致")
            for name, digest in hashes.items():
                with z.open(TOP + "/" + name) as member:
                    if digest_stream(member) != digest:
                        raise ValueError(f"回读校验失败 {name}")
        os.replace(staging, output)
    return output


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--build-dir", type=Path, default=ROOT / "build", help="构建目录")
    parser.add_argument("--dist-dir", type=Path, default=ROOT / "dist", help="压缩包输出目录")
    args = parser.parse_args()
    output = package(ROOT, args.build_dir, args.dist_dir)
    with output.open("rb") as f:
        print(output)
        print("SHA256", digest_stream(f))


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, zipfile.BadZipFile) as exc:
        sys.exit(str(exc))
