using System;
using System.Drawing;
using System.IO;
using System.Windows.Forms;

namespace HuiLiu
{
    internal sealed class AboutForm : Form
    {
        internal AboutForm(Icon icon)
        {
            Text="关于汇流和第三方许可";
            Icon=icon;
            Font=new Font("Microsoft YaHei UI",10);
            BackColor=Color.White;
            ForeColor=Color.FromArgb(30,50,74);
            StartPosition=FormStartPosition.CenterParent;
            MinimizeBox=MaximizeBox=false;
            ShowInTaskbar=false;
            ClientSize=new Size(680,510);
            MinimumSize=new Size(520,400);
            Padding=new Padding(22);
            var grid=new TableLayoutPanel{Dock=DockStyle.Fill,ColumnCount=1,RowCount=6};
            grid.RowStyles.Add(new RowStyle(SizeType.AutoSize));
            grid.RowStyles.Add(new RowStyle(SizeType.AutoSize));
            grid.RowStyles.Add(new RowStyle(SizeType.AutoSize));
            grid.RowStyles.Add(new RowStyle(SizeType.AutoSize));
            grid.RowStyles.Add(new RowStyle(SizeType.Percent,100));
            grid.RowStyles.Add(new RowStyle(SizeType.AutoSize));
            grid.ColumnStyles.Add(new ColumnStyle(SizeType.Percent,100));
            grid.Controls.Add(new Label{AutoSize=true,Font=new Font(Font.FontFamily,17,FontStyle.Bold), Text="汇流   1.4", ForeColor=Color.FromArgb(28,83,193)});
            grid.Controls.Add(new Label{AutoSize=true, Text="© 2026 xyuuii     ·     自有源码采用 MITNC-1.1（No Capture）许可。",Margin=new Padding(3,6,3,6)});
            grid.Controls.Add(new Label{AutoSize=true,Text="Ctrl + L  运行日志       Ctrl + G  守护状态       Ctrl + ,  录像机设置",Margin=new Padding(3,2,3,10)});
            var list=new ComboBox{Dock=DockStyle.Top,DropDownStyle=ComboBoxStyle.DropDownList};
            string[] files={"MediaMTX-LICENSE.txt","HuiLiu-LICENSE.txt","FFmpeg-LICENSE.txt","FFmpeg-README.txt","WebView2-LICENSE.txt","Go-LICENSE.txt","x-sys-LICENSE.txt","NOTICE.txt"};
            list.Items.AddRange(new object[]{"MediaMTX   ·   MIT   ·   2019 aler9","汇流   ·   MITNC-1.1","FFmpeg   ·   GPLv3","FFmpeg   ·   构建信息","Microsoft WebView2   ·   SDK 许可","Go   ·   BSD","Go x/sys   ·   BSD","第三方来源与校验"});
            grid.Controls.Add(list);
            var content=new TextBox{Dock=DockStyle.Fill,Multiline=true,ReadOnly=true,ScrollBars=ScrollBars.Vertical,Font=new Font("Consolas",10),BackColor=Color.FromArgb(246,249,253),ForeColor=ForeColor,BorderStyle=BorderStyle.FixedSingle,Margin=new Padding(3,6,3,8)};
            grid.Controls.Add(content);
            list.SelectedIndexChanged+=(s,e)=>{
                try {
                    string path=Path.Combine(Program.Root,"app","licenses",files[list.SelectedIndex]);
                    content.Text=File.ReadAllText(path).Replace("\r\n","\n").Replace("\n","\r\n");
                    content.Select(0,0);content.ScrollToCaret();
                } catch(IOException){content.Text="无法读取许可文件，请检查 app\\licenses 目录。";}
                  catch(UnauthorizedAccessException){content.Text="没有权限读取许可文件。";}
            };
            list.SelectedIndex=0;
            var close=new Button{Text="关闭",DialogResult=DialogResult.OK,Anchor=AnchorStyles.Right,Size=new Size(90,32)};
            grid.Controls.Add(close);
            AcceptButton=CancelButton=close;
            Controls.Add(grid);
            Load+=delegate{
                var area=Screen.FromControl(this).WorkingArea;
                double factor=DeviceDpi/96.0;
                ClientSize=new Size(Math.Min((int)(680*factor),area.Width-24),Math.Min((int)(510*factor),area.Height-86));
                close.Size=new Size((int)(90*factor),(int)(32*factor));
                CenterToParent();
            };
        }
    }
}
