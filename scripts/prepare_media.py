"""校验并提取固定版本的 Windows x64 媒体组件，不运行下载的程序。"""
from __future__ import annotations

import argparse
from dataclasses import dataclass
import hashlib
import os
from pathlib import Path
import stat
import sys
import tempfile
import urllib.request
import zipfile

ROOT = Path(__file__).resolve().parents[1]
CHUNK = 1024 * 1024


@dataclass(frozen=True)
class Release:
    name: str
    url: str
    sha256: str
    # Exact upstream member, local relative path, SHA-256 of the extracted bytes.
    members: tuple[tuple[str, str, str], ...]

    @property
    def filename(self):
        return self.url.rsplit("/", 1)[-1]


MTX = Release(
    "MediaMTX 1.23.0",
    "https://github.com/bluenviron/mediamtx/releases/download/v1.23.0/mediamtx_v1.23.0_windows_amd64.zip",
    "4bd2a2d5347c9644faa1479aacfb6bd7d376870f4b27a60de829ac8d3c5a1534",
    (
        ("mediamtx.exe", "bin/mediamtx.exe",
         "337b20b0c3c348dc96f7762734da7a71d1d37e4dfe4dcf291a88ffb467c193f7"),
        ("LICENSE", "licenses/MediaMTX-LICENSE.txt",
         "ecae73b0a23185a35a1222edc0aae5245bb9739420bad0125b0c42e935301a80"),
    ),
)
FFMPEG = Release(
    "FFmpeg 9.1 essentials, Gyan.dev",
    "https://github.com/GyanD/codexffmpeg/releases/download/9.1/ffmpeg-9.1-essentials_build.zip",
    "b9bbbb3acece000cbeec994f856649354e52c773807841e78908374b24d658fd",
    (
        ("ffmpeg-9.1-essentials_build/bin/ffmpeg.exe", "bin/ffmpeg.exe",
         "ed8f66cb877087a96f5bbb40a2944f0e764f2ad8870d5cb647360d912e62bc07"),
        ("ffmpeg-9.1-essentials_build/LICENSE", "licenses/FFmpeg-LICENSE.txt",
         "8ceb4b9ee5adedde47b31e975c1d90c73ad27b6b165a1dcd80c7c545eb65b903"),
        ("ffmpeg-9.1-essentials_build/README.txt", "licenses/FFmpeg-README.txt",
         "693a04eb542211fceb84169b073578311c0fed751d716ff90806e0818c71e780"),
    ),
)
FILES = {dst: digest for rel in (MTX, FFMPEG) for _, dst, digest in rel.members}


def regular_file(path: Path):
    info = path.lstat()
    if (not stat.S_ISREG(info.st_mode) or info.st_size == 0 or
            getattr(info, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT):
        raise ValueError(f"需要非空的普通文件 {path}")


def digest_stream(source, target=None):
    digest = hashlib.sha256()
    for block in iter(lambda: source.read(CHUNK), b""):
        digest.update(block)
        if target is not None:
            target.write(block)
    return digest.hexdigest()


def fetch(release: Release, source: Path | None, cache: Path, offline: bool):
    if source is not None:
        return source
    file = cache / release.filename
    if file.exists():
        return file
    if offline:
        raise FileNotFoundError(f"离线模式缺少 {file}")
    cache.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=cache) as tmp:
        partial = Path(tmp) / "download.zip"
        print(f"下载 {release.name}", flush=True)
        with urllib.request.urlopen(release.url, timeout=120) as response:
            if not response.geturl().startswith("https://"):
                raise ValueError("媒体下载重定向到非 HTTPS 地址")
            with partial.open("xb") as out:
                actual = digest_stream(response, out)
        if actual != release.sha256:
            raise ValueError(f"{release.name} 下载文件校验失败")
        os.replace(partial, file)
    return file


def extract(release: Release, archive: Path, target: Path):
    regular_file(archive)
    with archive.open("rb") as file:
        if digest_stream(file) != release.sha256:
            raise ValueError(f"{release.name} 压缩包 SHA-256 不匹配。请检查版本或删除损坏的缓存")
        file.seek(0)
        with zipfile.ZipFile(file) as z:
            for member, name, expected in release.members:
                if z.namelist().count(member) != 1:
                    raise ValueError(f"压缩包缺少或重复包含 {member}")
                dst = target / name
                dst.parent.mkdir(exist_ok=True, parents=True)
                with z.open(member) as src, dst.open("xb") as out:
                    if digest_stream(src, out) != expected:
                        raise ValueError(f"{member} 文件 SHA-256 不匹配")


def notice():
    lines = [
        "Windows x64 media tools",
        "",
        MTX.name + " (MIT)",
        MTX.url,
        "SHA256  " + MTX.sha256,
        "https://github.com/bluenviron/mediamtx/tree/v1.23.0",
        "See MediaMTX-LICENSE.txt.",
        "",
        FFMPEG.name + " (GPLv3)",
        FFMPEG.url,
        "SHA256  " + FFMPEG.sha256,
        "https://www.gyan.dev/ffmpeg/builds/",
        "Upstream FFmpeg commit identified by the build provider:",
        "https://github.com/FFmpeg/FFmpeg/commit/74e4393595",
        "See FFmpeg-LICENSE.txt and FFmpeg-README.txt for license and build information.",
        "",
        "Other notices: Go-LICENSE.txt, x-sys-LICENSE.txt, WebView2-LICENSE.txt.",
    ]
    return ("\r\n".join(lines) + "\r\n").encode("utf-8")


def prepare(output: Path, cache: Path, offline: bool, mtx=None, ffmpeg=None):
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=output.parent) as tmp:
        staging = Path(tmp)
        for release, archive in ((MTX, mtx), (FFMPEG, ffmpeg)):
            extract(release, fetch(release, archive, cache, offline), staging)
        (staging / "licenses/NOTICE.txt").write_bytes(notice())
        # Validate both releases before replacing any existing media file.
        for name in (*FILES, "licenses/NOTICE.txt"):
            dest = output / name
            dest.parent.mkdir(parents=True, exist_ok=True)
            os.replace(staging / name, dest)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--offline", action="store_true", help="仅使用指定文件或本地缓存")
    parser.add_argument("--mediamtx-zip", type=Path, help="原始 MediaMTX Windows x64 ZIP")
    parser.add_argument("--ffmpeg-zip", type=Path, help="原始 FFmpeg Windows x64 essentials ZIP")
    parser.add_argument("--cache-dir", type=Path, default=ROOT / "build" / "downloads", help="下载缓存目录")
    parser.add_argument("--output-dir", type=Path, default=ROOT / "build" / "media", help="媒体组件输出目录")
    args = parser.parse_args()
    prepare(args.output_dir, args.cache_dir, args.offline, args.mediamtx_zip, args.ffmpeg_zip)
    print(f"媒体组件和授权文件已校验并准备在 {args.output_dir}")


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, zipfile.BadZipFile) as exc:
        sys.exit(str(exc))
