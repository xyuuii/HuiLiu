using System;
using System.Diagnostics;
using System.Drawing;
using System.IO;
using System.Security.Principal;
using System.Threading;
using System.Threading.Tasks;
using System.Windows.Forms;

namespace HuiLiu
{
    internal static class Program
    {
        internal static readonly string Root = Path.GetFullPath(Path.Combine(AppDomain.CurrentDomain.BaseDirectory, "..", ".."));
        internal static readonly string Launcher = Path.Combine(Root, "启动汇流.exe");

        [STAThread]
        static int Main(string[] args)
        {
            Application.EnableVisualStyles();
            Application.SetCompatibleTextRenderingDefault(false);
            if (args.Length != 1 || args[0] != "--show")
            {
                try { Process.Start(new ProcessStartInfo(Launcher) { WorkingDirectory = Root, UseShellExecute = false }); return 0; }
                catch { MessageBox.Show("请完整解压后双击根目录的「启动汇流.exe」。", "汇流"); return 1; }
            }
            var identity = WindowsIdentity.GetCurrent().User.Value;
            using (var show = new EventWaitHandle(false, EventResetMode.AutoReset,
                @"Local\HuiLiu.Desktop.Show." + identity, out bool first))
            {
                if (!first) { show.Set(); return 0; }
                try
                {
                    using (var form = new ConsoleForm(show)) Application.Run(form);
                    return 0;
                }
                catch (Exception e)
                {
                    MessageBox.Show("无法打开汇流客户端，请检查软件包和 WebView2 运行时。\n" + e.GetType().Name,
                        "汇流", MessageBoxButtons.OK, MessageBoxIcon.Warning);
                    return 1;
                }
            }
        }

        // Only the verified, fixed local HTTP endpoint may be used. Authentication
        // tickets are read privately over a pipe. Never persist them or log URLs.
        internal static bool Trusted(string address)
        {
            if (!Uri.TryCreate(address, UriKind.Absolute, out var u) ||
                u.Scheme != "http" || u.Host != "127.0.0.1" || u.Port != 18687 ||
                u.UserInfo.Length != 0 || u.Query.Length != 0 || u.Fragment.Length != 0) return false;
            return u.AbsolutePath == "/" || u.AbsolutePath.StartsWith("/_open/",StringComparison.Ordinal);
        }

        internal static async Task<string> GetEntry()
        {
            for (int round = 0; round < 4; round++)
            {
                var url = await Task.Run(() =>
                {
                    var info = new ProcessStartInfo(Launcher, "--desktop-entry") {
                        WorkingDirectory = Root, RedirectStandardOutput = true,
                        UseShellExecute = false, CreateNoWindow = true
                    };
                    using (var p = Process.Start(info))
                    {
                        if (!p.WaitForExit(5500)) { try { p.Kill(); } catch { } return null; }
                        if (p.ExitCode == 4) throw new UnauthorizedAccessException();
                        if (p.ExitCode != 0) return null;
                        var line = p.StandardOutput.ReadLine();
                        return Trusted(line) ? line : null;
                    }
                });
                if (url != null) return url;
                if(round < 3) await Task.Delay(650);
            }
            throw new InvalidOperationException("本机管理器暂未就绪");
        }
    }
}
