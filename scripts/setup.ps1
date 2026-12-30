$ErrorActionPreference='Stop'
$target = $env:HL_ROOT
$exe = Join-Path $target 'app\HuiLiu.exe'
if (!(Test-Path -LiteralPath $exe -PathType Leaf)) {throw '请先完整解压软件包。'}
$user = [Security.Principal.WindowsIdentity]::GetCurrent()
$admin = ([Security.Principal.WindowsPrincipal]::new($user)).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
$remove = ($env:HL_MODE -eq 'remove')
if (Get-Process -Name 'HuiLiu.Desktop' -ErrorAction SilentlyContinue) {throw '请从系统托盘退出汇流客户端，再继续。'}
[string[]]$arguments = if($remove){@('--remove-service')}else{@('--install-service',$user.User.Value)}
if (!$remove) {
 if (Get-Service -Name HuiLiuRelay -ErrorAction SilentlyContinue) { throw '已有开机服务。如需升级，请先用原安装包的「工具\卸载开机服务.cmd」保留配置卸载，再安装新版。' }
 if (Get-Process -Name 'HuiLiu','启动汇流' -ErrorAction SilentlyContinue) {
   throw '请先在任务管理器中退出桌面版，先结束「启动汇流.exe」，再结束 HuiLiu.exe。此操作会短暂中断转发。'
 }
 $startup=[Environment]::GetFolderPath('Startup')
 $shortcut=if($startup){Join-Path $startup 'HuiLiuPortable.lnk'}else{''}
 if ($shortcut -and (Test-Path -LiteralPath $shortcut)) { throw '请先在原版「工具」中运行「关闭登录自启.cmd」，避免重复启动。' }
 Write-Host '安装到本机 Program Files，Windows 启动后自动推流。首次安装将导入当前账户的桌面版配置。保存录像机设置时会自动为该 IP 和 TCP 端口配置防火墙。'
} else {
 Write-Host '将停止推流并卸载开机服务，保留加密配置和日志。'
}
if($admin){
 & $exe @arguments
 $code=$LASTEXITCODE
} else {
 $process=Start-Process -FilePath $exe -Verb RunAs -ArgumentList $arguments -PassThru -Wait
 $code=$process.ExitCode
}
if ($code -ne 0) {throw '操作未完成，请检查管理员授权、安装目录以及 18687 端口是否被占用。'}
if (!$remove) {
 & $exe --seed-service
 if ($LASTEXITCODE -ne 0) {throw '已注册服务，但无法确认配置导入。请双击「启动汇流.exe」核对原通道。'}
 Write-Host '开机服务已开启。请双击「启动汇流.exe」检查画面、守护和运行日志。'
 Write-Host '服务的媒体程序在 Program Files\HuiLiuRelay\app\bin 下。若录像机不出画面，请以管理员身份运行「工具\检查录像机连接.cmd」。'
} else {
 Write-Host '已卸载开机服务，双击启动程序可用桌面版。'
}
