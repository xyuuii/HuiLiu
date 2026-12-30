"""运行本地打包测试，不访问网络，不运行第三方代码。"""
import hashlib
from pathlib import Path
import struct
import tempfile
import unittest
from unittest.mock import patch
import zipfile

import package as pkg
import prepare_media as media


def sha(data):
    return hashlib.sha256(data).hexdigest()


def put(path, data):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(data)


def pe(machine=0x8664, subsystem=2):
    """A header-only fixture, not a runnable binary."""
    block = bytearray(160)
    block[:2] = b"MZ"
    struct.pack_into("<I4sH", block, 60, 64, b"PE\0\0", machine)
    struct.pack_into("<H", block, 88, 0x20B if machine == 0x8664 else 0x10B)
    struct.pack_into("<H", block, 156, subsystem)
    return bytes(block)


class MediaTests(unittest.TestCase):
    def test_offline_cache_miss_never_downloads(self):
        with tempfile.TemporaryDirectory() as temp, patch("urllib.request.urlopen") as download:
            with self.assertRaises(FileNotFoundError):
                media.fetch(media.MTX, None, Path(temp), offline=True)
            download.assert_not_called()

    def test_only_pinned_member_extracted(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            archive = root / "test.zip"
            with zipfile.ZipFile(archive, "w") as z:
                z.writestr("bin/tool.exe", b"tool")
                z.writestr("../other", b"ignore")
                z.writestr("bin/extra", b"ignore")
            rel = media.Release("fixture", "https://example.invalid/test.zip", sha(archive.read_bytes()),
                                (("bin/tool.exe", "bin/tool.exe", sha(b"tool")),))
            media.extract(rel, archive, root / "out")
            self.assertEqual((root / "out/bin/tool.exe").read_bytes(), b"tool")
            self.assertFalse((root / "other").exists())
            self.assertFalse((root / "out/bin/extra").exists())
            archive.write_bytes(b"wrong archive")
            with self.assertRaisesRegex(ValueError, "SHA-256"):
                media.extract(rel, archive, root / "out")

    def test_corrupt_download_does_not_populate_cache(self):
        from io import BytesIO
        data = BytesIO(b"not a release")
        data.geturl = lambda: media.MTX.url
        with tempfile.TemporaryDirectory() as temp, patch("urllib.request.urlopen", return_value=data):
            with self.assertRaises(ValueError):
                media.fetch(media.MTX, None, Path(temp), offline=False)
            self.assertFalse((Path(temp) / media.MTX.filename).exists())


class PackageTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.build = Path(tmp.name) / "目录 with spaces" / "build"
        self.dist = self.build.parent / "dist"
        self.config = self.build / "client/HuiLiu.Desktop.exe.config"
        for path in ("bin/启动汇流.exe", "bin/app/HuiLiu.exe", "client/HuiLiu.Desktop.exe",
                     "client/WebView2Loader.dll"):
            put(self.build / path, pe())
        for path in ("Microsoft.Web.WebView2.Core.dll", "Microsoft.Web.WebView2.WinForms.dll"):
            put(self.build / "client" / path, pe(0x14c))
        for name in pkg.NOTICES:
            put(self.build / "notices" / name, name.encode())
        put(self.build / "media/licenses/NOTICE.txt", media.notice())
        pins = {}
        for name in media.FILES:
            data = pe() if name.endswith(".exe") else name.encode()
            put(self.build / "media" / name, data)
            pins[name] = sha(data)
        override = patch.dict(pkg.FILES, pins, clear=True)
        override.start()
        self.addCleanup(override.stop)

    def create(self):
        return pkg.package(pkg.ROOT, self.build, self.dist)

    def test_allowlist_manifest_and_templates(self):
        for name in ("client/extra.dll", "client/debug.pdb", "media/bin/other.exe",
                     "bin/app/state.dat", "notices/file.log"):
            put(self.build / name, b"never ship this file")
        put(self.config, b"<configuration/>")
        archive = self.create()
        self.assertEqual(archive.name, "HuiLiu-Desktop-1.4-Windows-x64.zip")
        prefix = "汇流桌面版 1.4/"
        with zipfile.ZipFile(archive) as z:
            self.assertTrue(all(name.startswith(prefix) for name in z.namelist()))
            members = {name.removeprefix(prefix): z.read(name) for name in z.namelist()}
            self.assertEqual(len(members), 25)
            self.assertEqual(members["app/licenses/HuiLiu-LICENSE.txt"], (pkg.ROOT / "LICENSE").read_bytes())
            self.assertNotIn(b"never ship this file", members.values())
            self.assertIn("app/desktop/HuiLiu.Desktop.exe.config", members)
            self.assertIn("app/licenses/WebView2-LICENSE.txt", members)
            self.assertIn("app/bin/ffmpeg.exe", members)
            self.assertIn("app/bin/mediamtx.exe", members)
            checks = members.pop("app/SHA256SUMS.txt").decode("utf-8")
            expected = "".join(f"{sha(d)}  {n}\r\n" for n, d in sorted(members.items()))
            self.assertEqual(checks, expected)
            for name, mode in (("安装开机服务.cmd", "install"), ("工具/卸载开机服务.cmd", "remove")):
                text = members[name].decode("utf-8")
                self.assertIn("HL_MODE=" + mode, text)
                self.assertNotIn("%~dp0ROOT", text)
                self.assertNotIn("\r\r\n", text)
                self.assertIn("\r\n#HL_ACTION\r\n", text)
                self.assertTrue(text.startswith("@echo off\r\n"))

    def test_no_optional_config_and_stable_zip(self):
        archive = self.create()
        with zipfile.ZipFile(archive) as z:
            self.assertEqual(len(z.namelist()), 24)
        expected = sha(archive.read_bytes())
        self.assertEqual(expected, sha(self.create().read_bytes()))

    def test_wrong_media_keeps_last_good_archive(self):
        before = self.create()
        expected = sha(before.read_bytes())
        put(self.build / "media/bin/ffmpeg.exe", pe() + b"modified")
        with self.assertRaisesRegex(ValueError, "媒体文件校验失败"):
            self.create()
        self.assertEqual(expected, sha(before.read_bytes()))

    def test_reject_32bit_loader(self):
        put(self.build / "client/WebView2Loader.dll", pe(0x14c))
        with self.assertRaisesRegex(ValueError, "Windows x64"):
            self.create()

    def test_missing_license(self):
        (self.build / "notices/WebView2-LICENSE.txt").unlink()
        with self.assertRaises(FileNotFoundError):
            self.create()


if __name__ == "__main__":
    unittest.main()
