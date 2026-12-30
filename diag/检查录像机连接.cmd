@echo off
setlocal DisableDelayedExpansion
chcp 65001 >nul
set "HL_DIAG_SELF=%~f0"
"%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoLogo -NoProfile -NonInteractive -Command "try { $script=[IO.File]::ReadAllText($env:HL_DIAG_SELF,[Text.Encoding]::UTF8); & ([ScriptBlock]::Create(($script -split '(?m)^#PS_BEGIN\r?$',2)[1])) } catch { Write-Host '检查未完成。请核对文件完整性和 Windows PowerShell 权限。'; exit 1 }"
set "result=%errorlevel%"
if not "%result%"=="0" echo 检查未完成，可在汇流管理页核对运行状态。
echo.
pause
exit /b %result%

#PS_BEGIN
$ErrorActionPreference = 'Stop'
$WarningPreference = 'SilentlyContinue'
$ProgressPreference = 'SilentlyContinue'
[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
$directory = [IO.Path]::GetDirectoryName([IO.Path]::GetDirectoryName($env:HL_DIAG_SELF))
$trustBase = $env:ProgramW6432
if (!$trustBase) { $trustBase=$env:ProgramFiles }
if (!$trustBase -or ![IO.Path]::IsPathRooted($trustBase)) { throw 'installation path' }
$serviceDir=[IO.Path]::Combine($trustBase,'HuiLiuRelay')

function Test-ConnectionOwner([int]$clientPort) {
  # Verify the accepted server endpoint, not just the previous listener.
  # A guard restart may change ownership between the two HTTP requests.
  try {
    $pairs = @(Get-NetTCPConnection -State Established -LocalAddress '127.0.0.1' -LocalPort 18687 -RemoteAddress '127.0.0.1' -RemotePort $clientPort -ErrorAction Stop)
    return ($pairs.Count -eq 1 -and $pairs[0].OwningProcess -eq $managerID -and (Test-Program $managerID $managerPath))
  } catch { return $false }
}

function Read-ServiceAccess {
  $file = [IO.Path]::Combine($serviceDir,'access.key')
  $f = [IO.FileInfo]::new($file)
  if (!$f.Exists -or $f.Length -gt 128 -or ($f.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'access' }
  $value=[IO.File]::ReadAllText($file,[Text.Encoding]::ASCII).Trim()
  if ($value -cnotmatch '^[0-9A-Fa-f]{48}$') { throw 'access' }
  return $value
}

function Read-LocalText([string]$part, [string]$token) {
  $tcp=[Net.Sockets.TcpClient]::new()
  try {
    $tcp.ReceiveTimeout=4500
    $tcp.SendTimeout=4500
    $tcp.Connect('127.0.0.1',18687)
    if (!(Test-ConnectionOwner $tcp.Client.LocalEndPoint.Port)) { throw 'owner' }
    $socket=$tcp.GetStream()
    $method='GET'
    $body=''
    $headers=@('Host: 127.0.0.1:18687','Connection: close')
    if ($serviceMode) { $headers+=('X-HL-Access: '+(Read-ServiceAccess)) }
    if ($token) {
      $method='POST'
      $body='{}'
      $headers+=@('Origin: http://127.0.0.1:18687','Content-Type: application/json','Content-Length: 2',('X-Token: '+$token))
    }
    $wire=[Text.Encoding]::ASCII.GetBytes("$method $part HTTP/1.0`r`n"+($headers -join "`r`n")+"`r`n`r`n"+$body)
    $socket.Write($wire,0,$wire.Length)
    $buffer=[byte[]]::new(16384)
    $data=[IO.MemoryStream]::new()
    try {
      while (($n=$socket.Read($buffer,0,$buffer.Length)) -gt 0) {
        if ($data.Length+$n -gt 3MB) { throw 'size' }
        $data.Write($buffer,0,$n)
      }
      $response=[Text.Encoding]::UTF8.GetString($data.ToArray()) -split "`r`n`r`n",2
      if ($response.Count -ne 2 -or $response[0] -notmatch '^HTTP/1\.[01] 200 ') { throw 'status' }
      return $response[1]
    } finally { $data.Dispose() }
  } finally { $tcp.Close() }
}

function Read-LocalState {
  $page = Read-LocalText '/'
  $secret = [regex]::Match($page, "const\s+token\s*=\s*'([a-f0-9]{48})'").Groups[1].Value
  if (!$secret) { throw 'session' }
  Read-LocalText '/api/state' $secret | ConvertFrom-Json
}

function Test-Program([int]$owner,[string]$expected) {
  if ($owner -lt 1) { return $false }
  try { return ((Get-Process -Id $owner -ErrorAction Stop).Path -eq $expected) }
  catch { return $false }
}

function Test-PortSet($values, [int]$number) {
  foreach ($value in $values) {
    if ($value -eq 'Any' -or [string]$value -eq [string]$number) { return $true }
    if ($value -match '^(\d+)-(\d+)$' -and [int]$Matches[1] -le $number -and [int]$Matches[2] -ge $number) { return $true }
  }
  return $false
}

function Test-IPv4([string]$address) {
  $ip=$null
  return ([Net.IPAddress]::TryParse($address,[ref]$ip) -and $ip.AddressFamily -eq 'InterNetwork' -and $ip.ToString() -eq $address)
}

function Show-FirewallStatus($info) {
  # Map only known states to local text. Never echo API messages or error bodies.
  if ($null -eq $info) { return 'legacy' }
  $labels=@{
    idle='空闲，未在配置规则。'
    checking='正在检查，请稍后刷新。'
    ok='汇流已完成配置，仍需在录像机确认画面。'
    error='未成功。请先在汇流中重试，若仍失败请联系网管。'
    unsupported='当前模式不支持自动配置，请让网管核对入站规则。'
  }
  if ($info.state -is [string] -and $info.state -cin $labels.Keys) {
    Write-Host ('汇流自动配置防火墙　'+$labels[$info.state])
    return $info.state
  }
  Write-Host '汇流自动配置防火墙　状态未知，请在管理页核对。'
  return 'unknown'
}

function Show-Firewall([int]$index,[string]$local,[string]$remote,[int]$port,[string]$autoState) {
  Write-Host ''
  Write-Host 'Windows 防火墙'
  try {
    $profiles = @(Get-NetConnectionProfile -InterfaceIndex $index -ErrorAction Stop)
    if ($profiles.Count -ne 1) { throw 'profile' }
    $kind = [string]$profiles[0].NetworkCategory
    if ($kind -eq 'DomainAuthenticated') { $kind='Domain' }
    if ($kind -notin 'Public','Private','Domain') { throw 'network category' }
    $label = @{ Public='公用'; Private='专用'; Domain='域' }[$kind]
    $policy = Get-NetFirewallProfile -Name $kind -PolicyStore ActiveStore -ErrorAction Stop
    if ([string]$policy.Enabled -ne 'True') {
      Write-Host "当前 $label 网络的防火墙未显示启用，请让网管核对安全策略。"
      return
    }
    $policyBlock=([string]$policy.AllowLocalFirewallRules -eq 'False' -or [string]$policy.AllowInboundRules -eq 'False')
    if ($policyBlock) { Write-Host '当前策略限制本地防火墙规则或入站连接，请让网管核对。' }
    Write-Host "当前使用${label}网络配置。正在检查汇流媒体程序的入站规则…"
    $apps = @(Get-NetFirewallApplicationFilter -PolicyStore ActiveStore -ErrorAction Stop |
      Where-Object { $_.Program -and [Environment]::ExpandEnvironmentVariables($_.Program) -eq $mediaPath })
    $adminBlock=$false; $autoBlock=$false; $allow=$false
    foreach ($app in $apps) {
      $rules = @(Get-NetFirewallRule -AssociatedNetFirewallApplicationFilter $app -PolicyStore ActiveStore -ErrorAction Stop)
      foreach ($rule in $rules) {
        if ($rule.Direction -ne 'Inbound' -or [string]$rule.Enabled -ne 'True') { continue }
        $kinds = ([string]$rule.Profile) -split ',\s*'
        if ($kinds -notcontains 'Any' -and $kinds -notcontains $kind) { continue }
        $filter = $rule | Get-NetFirewallPortFilter -ErrorAction Stop
        if ([string]$filter.Protocol -notin 'TCP','6','Any','256' -or !(Test-PortSet $filter.LocalPort $port)) { continue }
        $address = $rule | Get-NetFirewallAddressFilter -ErrorAction Stop
        $src = @($address.RemoteAddress)
        $dst = @($address.LocalAddress)
        if ($dst -notcontains 'Any' -and $dst -notcontains $local -and $dst -notcontains "$local/32") { continue }
        if ($src -notcontains 'Any' -and $src -notcontains $remote -and $src -notcontains "$remote/32") { continue }
        if ($rule.Action -eq 'Block') {
          if ($rule.Name -like 'TCP Query User*' -and [string]$rule.PolicyStoreSourceType -eq 'Local' -and [string]$filter.Protocol -in 'TCP','6') {
            $autoBlock=$true
          } else { $adminBlock=$true }
        } elseif ($rule.Action -eq 'Allow' -and $src.Count -eq 1 -and $src[0] -ne 'Any' -and
                  [string]$filter.Protocol -in 'TCP','6' -and [string]$filter.LocalPort -eq [string]$port) {
          $allow=$true
        }
      }
    }
    if ($autoBlock) { Write-Host '需核对：Windows 已为当前程序的 MediaMTX 自动生成 TCP 阻止规则，可能拦截录像机。' }
    if ($adminBlock) { Write-Host '检测到其他 TCP 阻止规则，可能由管理员设置，请让网管核对。' }
    if ($allow) { Write-Host "找到指定录像机 $remote 对本程序 TCP $port 的允许规则。仍需在录像机核对画面。" }
    else { Write-Host '未找到同时限定本程序、录像机 IP 和 TCP 端口的专用允许规则。' }
    if ($autoBlock -or $adminBlock -or $policyBlock -or !$allow) {
      if (!$policyBlock -and !$adminBlock -and $autoState -in 'ok','idle') {
        Write-Host '若无法取流，请先在汇流中重试防火墙配置。若仍失败请联系网管。'
      }
      Write-Host "请核对 app\bin\mediamtx.exe 的入站规则，仅允许 $remote 访问本机 TCP $port。"
    }
    Write-Host '这里只核对指定程序的常见规则，其他策略及网段规则还需另查。'
  } catch {
    Write-Host '无法完整读取 Windows 防火墙规则或网络配置，请让网管核对。'
    Write-Host "需核对的程序为 app\bin\mediamtx.exe，来源为 $remote，端口为 TCP $port。"
  }
}

function Show-Diagnosis {
  Write-Host '汇流 · 录像机连接检查'
  Write-Host ''
  try {
    $listeners = @(Get-NetTCPConnection -State Listen -ErrorAction Stop)
    $ui = @($listeners | Where-Object { $_.LocalPort -eq 18687 -and $_.LocalAddress -eq '127.0.0.1' })
  } catch { Write-Host '无法读取本机监听端口。请检查系统网络管理权限。'; return }
  try {
    $service=Get-CimInstance -ClassName Win32_Service -Filter "Name='HuiLiuRelay'" -ErrorAction Stop
  } catch {
    Write-Host '无法核对 Windows 服务。请右键以管理员身份运行本工具。'
    return
  }
  $serviceMode=($null -ne $service)
  if ($serviceMode) {
    Write-Host '运行方式：开机服务'
    if ($service.State -ne 'Running') {
      Write-Host '开机服务尚未运行，请先在 Windows 服务中检查 HuiLiuRelay 的状态。'
      return
    }
    $directory=$serviceDir
  } else { Write-Host '运行方式：桌面模式' }
  $managerPath=[IO.Path]::Combine($directory,'app','HuiLiu.exe')
  if ($serviceMode) { $managerPath=[IO.Path]::Combine($directory,'app','HuiLiuWorker.exe') }
  $mediaPath=[IO.Path]::Combine($directory,'app','bin','mediamtx.exe')
  $guardPath=[IO.Path]::Combine($directory,'启动汇流.exe')
  if (!$ui.Count) {
    if ($serviceMode) { Write-Host '服务正在运行，但管理页尚未启动。请稍后再查，若仍无响应请检查守护状态。' }
    else { Write-Host '汇流管理页尚未启动。请双击「启动汇流.exe」，稍后再检查。' }
    return
  }
  $managerID=[int]$ui[0].OwningProcess
  if ($ui.Count -ne 1 -or !(Test-Program $managerID $managerPath)) {
    Write-Host '无法确认管理端口 18687 属于这份汇流，已停止读取。请核对程序目录或右键以管理员身份运行本工具。'
    return
  }
  if ($serviceMode) {
    try {
      if (!(Test-Program $service.ProcessId $guardPath)) { throw 'service image' }
      $manager=Get-CimInstance -ClassName Win32_Process -Filter "ProcessId=$managerID" -ErrorAction Stop
      if (!$manager -or $manager.ParentProcessId -ne $service.ProcessId -or $manager.SessionId -ne 0) { throw 'service owner' }
    } catch {
      Write-Host '无法确认管理器归属于开机服务，已停止读取。请右键以管理员身份运行本工具。'
      return
    }
  }
  try { $s = Read-LocalState }
  catch {
    if ($serviceMode) { Write-Host '无法读取开机服务状态。请右键以管理员身份运行，或稍后再查。' }
    else { Write-Host '汇流暂未响应。请稍后重试，或打开管理页检查守护状态。' }
    return
  }
  if ([bool]$s.service -ne $serviceMode) { Write-Host '管理页的运行方式与本机服务状态不符，请检查是否启动了多份汇流。'; return }
  Write-Host '管理页已响应。'
  $autoState=Show-FirewallStatus $s.firewall
  if (!$s.guard.online -or ($serviceMode -and $s.guard.guardPid -ne $service.ProcessId) -or !(Test-Program $s.guard.guardPid $guardPath)) {
    Write-Host '未确认当前守护在线。请双击「启动汇流.exe」并查看「守护」。'
  } elseif ($s.guard.paused) { Write-Host '守护已暂停，主程序退出后不会自动恢复。' }
  else { Write-Host '守护在线。' }
  $channels = @($s.channels | Where-Object { $_.enabled -and $_.target -eq 'rtsp' })
  if (!$channels.Count) { Write-Host '没有启用的 RTSP 取流通道。请先添加或启用通道。'; return }
  foreach ($c in $channels) {
    if ($c.id -isnot [string] -or $c.id -cnotmatch '^[a-z][a-z0-9_]{0,23}\z') { continue }
    $item = $s.status.($c.id)
    $label = '通道 '+$c.id
    if (!$item.up) { Write-Host "$label  摄像头未连接，请核对摄像头地址和账号密码。"; continue }
    if (!$item.ready) { Write-Host "$label  摄像头已连接，转发尚未就绪。请查看运行日志。"; continue }
    if ($item.output -is [string] -and $item.output -cmatch '^已连接\s*([0-9]{1,6})\s*个读者\z') {
      Write-Host "$label  有 $($Matches[1]) 个取流连接，可能包含本机预览。"
    } else { Write-Host "$label  视频已就绪，等待读取。" }
  }
  if (!$s.nvr) { Write-Host '当前仅供本机取流。请在「设置录像机」中填写目标录像机 IP。'; return }
  $port=[int]$s.port
  $local=[string]$s.host
  $remote=[string]$s.nvr
  if (!(Test-IPv4 $local) -or !(Test-IPv4 $remote) -or $port -lt 1 -or $port -gt 65535) {
    Write-Host '请重新核对录像机 IP、电脑 IP 和端口。'; return
  }
  Write-Host ''
  Write-Host "目标录像机 $remote    电脑 $local    RTSP 端口 $port"
  $net=$null
  try {
    $ips = @(Get-NetIPAddress -AddressFamily IPv4 -ErrorAction Stop | Where-Object { $_.IPAddress -eq $local -and $_.AddressState -eq 'Preferred' })
    if ($ips.Count -eq 1) { $net=$ips[0]; Write-Host '电脑 IP 与当前网卡一致。' }
    else { Write-Host '电脑 IP 未匹配到唯一可用的网卡，请重新选择。' }
  } catch { Write-Host '无法读取网卡信息，请手动核对电脑 IP。' }
  $stream = @($listeners | Where-Object { $_.LocalPort -eq $port -and $_.LocalAddress -in @('0.0.0.0',$local) })
  if (!$stream.Count) { Write-Host "未发现面向录像机的 TCP $port 监听。请核对端口和运行日志。" }
  elseif ($stream.Count -ne 1 -or !(Test-Program $stream[0].OwningProcess $mediaPath)) {
    Write-Host "无法确认 TCP $port 由当前程序的 MediaMTX 监听。请核对端口占用或进程权限。"
  } else {
    Write-Host "当前程序的 MediaMTX 正在监听 TCP $port。"
    try {
      $peer=@(Get-NetTCPConnection -ErrorAction Stop | Where-Object {
        $_.OwningProcess -eq $stream[0].OwningProcess -and $_.State -eq 'Established' -and
        $_.LocalPort -eq $port -and $_.LocalAddress -eq $local -and $_.RemoteAddress -eq $remote
      })
      if ($peer.Count) { Write-Host '检测到目标录像机的 TCP 连接，请在录像机查看实时画面。' }
      else {
        Write-Host '尚未检测到该录像机的 TCP 连接。请核对自定义取流地址、TCP 选项和取流账号。'
        Write-Host '若「运行日志」里没有对应的录像机请求，请先检查电脑 IP、端口、网络和防火墙。'
      }
    } catch { Write-Host '无法读取已建立的 TCP 连接，请在录像机核对画面。' }
  }
  if ($net) { Show-Firewall $net.InterfaceIndex $local $remote $port $autoState }
}
Show-Diagnosis
