"""Build the Windows x64 desktop client, relay, service and reproducible ZIP layout."""
from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess as sp
import sys

from icon import write_icon
from package import package
from prepare_media import prepare

ROOT=Path(__file__).resolve().parents[1]
BUILD=ROOT/"build"
SRC=ROOT/"src"

def run(args, cwd=ROOT, env=None):
    print("+", " ".join(map(str,args)), flush=True)
    sp.run(args, cwd=cwd, check=True, env=env)

def go_output(*args):
    return sp.check_output(["go",*args],cwd=SRC,text=True).strip()

def build(skip_media=False, cache=None, offline=False):
    write_icon(BUILD/"HuiLiu.ico")
    notices=BUILD/"notices"
    notices.mkdir(parents=True,exist_ok=True)
    run(["go","mod","download"],SRC)
    run(["go","mod","verify"],SRC)
    shutil.copyfile(Path(go_output('env','GOROOT'))/'LICENSE',notices/'Go-LICENSE.txt')
    sys_path=Path(go_output("list","-m","-f","{{.Dir}}","golang.org/x/sys"))
    shutil.copyfile(sys_path/'LICENSE',notices/'x-sys-LICENSE.txt')
    env=dict(os.environ,GOOS="windows",GOARCH="amd64",CGO_ENABLED="0",GOAMD64="v1")
    # Go embeds this COFF resource at link time. Never commit the intermediate file.
    resource=SRC/"huiliu_windows_amd64.syso"
    if resource.exists():
        raise RuntimeError(f"{resource.name} 已存在，请检查是否有另一项构建正在运行")
    try:
        run(["go","tool","rsrc","-arch","amd64","-ico","../build/HuiLiu.ico","-o",resource.name],SRC)
        for name,flags in (("app/HuiLiu.exe",""),("启动汇流.exe"," -H=windowsgui -X main.role=guard")):
            out=BUILD/"bin"/name
            out.parent.mkdir(parents=True,exist_ok=True)
            run(["go","build","-mod=readonly","-trimpath","-buildvcs=false","-ldflags=-s -w"+flags,"-o",out,"."],SRC,env)
    finally:
        resource.unlink(missing_ok=True)
    project=ROOT/"desktop/HuiLiu.Desktop.csproj"
    run(["dotnet","restore",project,"--locked-mode"])
    run(["dotnet","build",project,"--configuration","Release","--no-restore"])
    assets=json.loads((project.parent/"obj/project.assets.json").read_text(encoding="utf-8-sig"))
    rel=next(v["path"] for k,v in assets["libraries"].items() if k.lower().startswith("microsoft.web.webview2/"))
    sdk=next(Path(folder)/rel for folder in assets["packageFolders"] if (Path(folder)/rel/"NOTICE.txt").is_file())
    (notices/"WebView2-LICENSE.txt").write_bytes((sdk/"LICENSE.txt").read_bytes()+b"\r\n\r\n"+(sdk/"NOTICE.txt").read_bytes())
    if not skip_media:
        prepare(BUILD/"media",cache or BUILD/"downloads",offline)
    return package(ROOT,BUILD,ROOT/"dist")

if __name__=="__main__":
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument("--cache-dir",type=Path,help="上游媒体组件 ZIP 缓存")
    p.add_argument("--media-offline",action="store_true",help="仅从缓存读取两个媒体组件")
    p.add_argument("--use-prepared-media",action="store_true",help="打包前使用已准备好的 build/media，仅校验")
    opts=p.parse_args()
    try: print(build(opts.use_prepared_media,opts.cache_dir,opts.media_offline))
    except (StopIteration,RuntimeError,sp.CalledProcessError,ValueError,OSError) as exc:sys.exit(f"构建未完成 {exc}")
