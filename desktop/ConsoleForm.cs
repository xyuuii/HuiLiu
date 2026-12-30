using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Drawing;
using System.IO;
using System.Threading;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using System.Windows.Forms;
using Microsoft.Web.WebView2.Core;
using Microsoft.Web.WebView2.WinForms;

namespace HuiLiu
{
    internal sealed class ConsoleForm : Form
    {
        readonly EventWaitHandle show;
        readonly NotifyIcon tray;
        readonly ContextMenuStrip menu = new ContextMenuStrip();
        readonly ToolStripMenuItem health;
        readonly WebView2 view = new WebView2();
        readonly Label info = new Label();
        readonly Button retry = new Button();
        readonly System.Windows.Forms.Timer timer = new System.Windows.Forms.Timer { Interval = 400 };
        readonly JavaScriptSerializer json = new JavaScriptSerializer { MaxJsonLength=1024, RecursionLimit=3 };
        DateTime lastUpdate;
        bool connected, starting, shuttingDown, readyToShow, shownHint;
        string queued;

        public ConsoleForm(EventWaitHandle showEvent)
        {
            show=showEvent;
            AutoScaleMode=AutoScaleMode.Dpi;
            AutoScaleDimensions=new SizeF(96,96);
            StartPosition=FormStartPosition.CenterScreen;
            Size=new Size(1300,830);
            MinimumSize=new Size(850,560);
            Text="汇流";
            Icon=Icon.ExtractAssociatedIcon(Application.ExecutablePath);
            BackColor=Color.FromArgb(244,247,251);
            Font=new Font("Microsoft YaHei UI",10);
            info.Text="正在连接本机汇流…";
            info.TextAlign=ContentAlignment.MiddleCenter;
            info.ForeColor=Color.FromArgb(38,64,96);
            info.AutoSize=false;
            info.Height=84;
            retry.Text="重新连接";
            retry.Size=new Size(128,38);
            retry.Visible=false;
            retry.Click+=async (s,e)=>await Connect();
            view.Dock=DockStyle.Fill;
            view.Visible=false;
            view.DefaultBackgroundColor=BackColor;
            Controls.AddRange(new Control[]{view,info,retry});
            Resize+=delegate{LayoutMessage();};
            menu.Font=new Font("Microsoft YaHei UI",9);
            var open=menu.Items.Add("打开汇流", null, (s,e)=>Restore());
            open.Font=new Font(menu.Font,FontStyle.Bold);
            health=new ToolStripMenuItem("正在连接…") { Enabled=false };
            menu.Items.Add(health);
            menu.Items.Add(new ToolStripSeparator());
            menu.Items.Add("录像机设置",null,(s,e)=>Command("settings"));
            menu.Items.Add("守护状态",null,(s,e)=>Command("guard"));
            menu.Items.Add("运行日志",null,(s,e)=>Command("logs"));
            menu.Items.Add(new ToolStripSeparator());
            menu.Items.Add("关于汇流和第三方许可",null,(s,e)=>About());
            menu.Items.Add("退出客户端（保留推流）",null,(s,e)=>Quit());
            tray=new NotifyIcon { Icon=Icon,Text="汇流 · 正在连接",ContextMenuStrip=menu, Visible=true };
            tray.DoubleClick+=(s,e)=>Restore();
            timer.Tick+=(s,e)=>{
                if(show.WaitOne(0)){Restore();if(!readyToShow&&!starting) _=Connect();}
                if(connected&&(DateTime.UtcNow-lastUpdate).TotalSeconds>25) SetHealth("等待状态更新",false);
            };
            timer.Start();
            Shown+=async (s,e)=>{
                var area=Screen.FromControl(this).WorkingArea;
                int ScaleDip(int value) => (int)Math.Round(value * DeviceDpi / 96.0);
                MinimumSize=new Size(Math.Min(ScaleDip(850),area.Width),Math.Min(ScaleDip(560),area.Height));
                var w=ScaleDip(1300);
                var h=ScaleDip(830);
                if(w>area.Width||h>area.Height) WindowState=FormWindowState.Maximized;
                else Bounds=new Rectangle(area.Left+(area.Width-w)/2,area.Top+(area.Height-h)/2,w,h);
                LayoutMessage();
                await Connect();
            };
        }

        void LayoutMessage()
        {
            info.Bounds=new Rectangle(12,Math.Max(30,ClientSize.Height/2-info.Height),Math.Max(10,ClientSize.Width-24),info.Height);
            retry.Location=new Point((ClientSize.Width-retry.Width)/2,info.Bottom+10);
        }

        void SetHealth(string label,bool online)
        {
            connected=online;
            health.Text=label;
            tray.Text="汇流 · "+label;
        }

        void Fail(string text)
        {
            if(shuttingDown||IsDisposed)return;
            readyToShow=false;
            starting=false;
            info.Text=text;
            info.Visible=retry.Visible=true;
            view.Visible=false;
            SetHealth("管理页未连接",false);
        }

        async Task Connect()
        {
            if(starting||shuttingDown||IsDisposed)return;
            starting=true;
            readyToShow=false;
            info.Visible=true;
            info.Text="正在连接本机汇流…";
            view.Visible=retry.Visible=false;
            try
            {
                if(view.CoreWebView2==null)
                {
                    string cache=Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),"HuiliuPortable","DesktopWebView");
                    var options=new CoreWebView2EnvironmentOptions { AllowSingleSignOnUsingOSPrimaryAccount=false };
                    var environment=await CoreWebView2Environment.CreateAsync(null,cache,options);
                    if(IsDisposed||shuttingDown)return;
                    await view.EnsureCoreWebView2Async(environment);
                    if(IsDisposed||shuttingDown)return;
                    Configure(view.CoreWebView2);
                }
                var url=await Program.GetEntry();
                if(!shuttingDown&&!IsDisposed)view.CoreWebView2.Navigate(url);
            }
            catch(WebView2RuntimeNotFoundException){Fail("这台电脑缺少 Microsoft Edge WebView2 运行时。\n请安装 Evergreen Runtime 后重新连接。后台推流可独立运行。");}
            catch(UnauthorizedAccessException){Fail("请使用安装汇流服务时的 Windows 账户打开客户端。");}
            catch(Exception ex){Fail("无法打开本机管理页。请检查汇流后台与 WebView2 是否正常。\n"+ex.GetType().Name);}
        }

        void Configure(CoreWebView2 web)
        {
            var prefs=web.Settings;
            prefs.AreDevToolsEnabled=false;
            prefs.AreDefaultContextMenusEnabled=false;
            prefs.AreHostObjectsAllowed=false;
            prefs.AreBrowserAcceleratorKeysEnabled=false;
            prefs.IsPasswordAutosaveEnabled=false;
            prefs.IsGeneralAutofillEnabled=false;
            prefs.IsStatusBarEnabled=false;
            prefs.IsZoomControlEnabled=false;
            prefs.IsWebMessageEnabled=true;
            web.NewWindowRequested+=(s,e)=>e.Handled=true;
            web.DownloadStarting+=(s,e)=>e.Cancel=true;
            web.NavigationStarting+=(s,e)=>e.Cancel=!Program.Trusted(e.Uri);
            web.FrameNavigationStarting+=(s,e)=>e.Cancel=true;
            web.PermissionRequested+=(s,e)=>{
                e.State=CoreWebView2PermissionState.Deny;
                e.SavesInProfile=false;
            };
            web.ProcessFailed+=(s,e)=>{
                if(e.ProcessFailedKind==CoreWebView2ProcessFailedKind.BrowserProcessExited ||
                   e.ProcessFailedKind==CoreWebView2ProcessFailedKind.RenderProcessExited)
                    Fail("客户端显示进程已停止，请重新连接。若仍无法打开，请退出客户端后重新启动。");
            };
            web.NavigationCompleted+=(s,e)=>{
                if(shuttingDown||IsDisposed)return;
                starting=false;
                if(!e.IsSuccess||e.HttpStatusCode>=400||!Program.Trusted(web.Source))
                {
                    Fail("管理会话未建立，请重新连接。");
                    return;
                }
                readyToShow=true;
                info.Visible=retry.Visible=false;
                view.Visible=true;
                view.Focus();
            };
            web.WebMessageReceived+=(s,e)=>{
                if(shuttingDown||e.Source!="http://127.0.0.1:18687/")return;
                try
                {
                    var msg=json.Deserialize<Dictionary<string,object>>(e.TryGetWebMessageAsString());
                    if(msg==null||!msg.TryGetValue("type",out var kind))return;
                    if((string)kind=="about"){BeginInvoke(new Action(About));return;}
                    if((string)kind=="reauth"){BeginInvoke(new Action(async ()=>await Connect()));return;}
                    if((string)kind!="status")return;
                    int count=(int)msg["enabled"], ready=(int)msg["ready"];
                    if(count<0||count>100000||ready<0||ready>count)return;
                    bool online=(bool)msg["online"];
                    string mode=(bool)msg["service"]?"开机服务":"桌面模式";
                    string guard=!(bool)msg["guard"]?"守护离线":(bool)msg["paused"]?"守护暂停":"守护正常";
                    lastUpdate=DateTime.UtcNow;
                    SetHealth(online?$"{mode} · {ready}/{count} 路就绪 · {guard}":"管理连接中断",online);
                    if(online && queued!=null){string next=queued;queued=null;BeginInvoke(new Action(()=>Command(next)));}
                }
                catch(InvalidOperationException){}
                catch(ArgumentException){}
                catch(InvalidCastException){}
                catch(KeyNotFoundException){}
                catch(NullReferenceException){}
            };
            view.KeyDown+=(s,e)=>{
                var key=e.KeyData;
                if(Supports(key)){e.Handled=true;e.SuppressKeyPress=true;BeginInvoke(new Action(()=>Shortcut(key)));}
            };
        }

        void Restore()
        {
            if(!Visible)Show();
            if(WindowState==FormWindowState.Minimized)WindowState=FormWindowState.Normal;
            BringToFront();
            Activate();
        }

        async void Command(string command)
        {
            Restore();
            if(!readyToShow){queued=command;if(!starting)await Connect();return;}
            if(command!="logs"&&command!="settings"&&command!="guard")return;
            try {await view.CoreWebView2.ExecuteScriptAsync("window.huiLiuCommand?.('"+command+"')");}
            catch(Exception){Fail("暂时无法打开该窗口，请重新连接。");}
        }
        void About()
        {
            Restore();
            using(var about=new AboutForm(Icon))about.ShowDialog(this);
        }
        void Quit(){shuttingDown=true;Close();}
        static bool Supports(Keys k)=> k==(Keys.Control|Keys.L)||k==(Keys.Control|Keys.Oemcomma)||
            k==(Keys.Control|Keys.G)||k==(Keys.Control|Keys.Q)||k==Keys.F1;
        void Shortcut(Keys k)
        {
            if(k==Keys.F1)About();
            else if(k==(Keys.Control|Keys.L))Command("logs");
            else if(k==(Keys.Control|Keys.G))Command("guard");
            else if(k==(Keys.Control|Keys.Oemcomma))Command("settings");
            else if(k==(Keys.Control|Keys.Q))Quit();
        }
        protected override bool ProcessCmdKey(ref Message msg,Keys k)
        {
            if(!Supports(k))return base.ProcessCmdKey(ref msg,k);
            Shortcut(k);return true;
        }
        protected override void OnFormClosing(FormClosingEventArgs e)
        {
            if(!shuttingDown&&e.CloseReason==CloseReason.UserClosing){
                e.Cancel=true;
                Hide();
                if(!shownHint){
                    tray.ShowBalloonTip(1800,"汇流已收起","双击托盘图标重新打开，后台继续推流。",ToolTipIcon.Info);
                    shownHint=true;
                }
            } else shuttingDown=true;
            base.OnFormClosing(e);
        }
        protected override void Dispose(bool disposing)
        {
            if(disposing&&!IsDisposed){shuttingDown=true;timer.Dispose();tray.Visible=false;tray.Dispose();menu.Dispose();}
            base.Dispose(disposing);
        }
    }
}
