$ErrorActionPreference='Stop'
$cmd=Get-Item './检查录像机连接.cmd'
$contents=[IO.File]::ReadAllText($cmd.FullName)
$env:ProgramW6432='/tmp/Program Files'
$env:HL_DIAG_SELF='/tmp/中文 and ! ()/工具/检查录像机连接.cmd'
$wrapper=($contents -split '\r?\n')[4].Split('-Command "')[1].TrimEnd('"')
$wrapper=$contents.Substring($contents.IndexOf('-Command "')+10).Split('"')[0]
if($wrapper.Length -lt 130){throw 'short wrapper'}
[void][ScriptBlock]::Create($wrapper)
$code=($contents -split '(?m)^#PS_BEGIN\r?$',2)[1]
[void][ScriptBlock]::Create($code)
$funcs=$code.Substring(0,$code.LastIndexOf('Show-Diagnosis'))
$funcs=$funcs.Replace('[Net.Sockets.TcpClient]::new()','(New-FixtureClient)')
. ([ScriptBlock]::Create($funcs))
function Get-CimInstance($ClassName,$Filter) {
 if ($mode -eq 'badServiceQuery'){throw 'no query'}
 if (!$mode.StartsWith('svc')){return}
 if ($ClassName -eq 'Win32_Service' -and $Filter -ceq "Name='HuiLiuRelay'") {
   return [pscustomobject]@{State=$(if ($mode -eq 'svcOff'){'Stopped'}else{'Running'});ProcessId=112}
 }
 if ($ClassName -eq 'Win32_Process' -and $Filter -eq 'ProcessId=100') {
   return [pscustomobject]@{ParentProcessId=$(if($mode -eq 'svcOrphan'){419}else{112});SessionId=$(if($mode -eq 'svcInteractive'){1}else{0})}
 }
 throw 'unexpected query'
}
function Get-NetTCPConnection ($State,$LocalAddress,$RemoteAddress,$LocalPort,$RemotePort) {
  if($mode -eq 'noAccess'){throw 'mock-net'}
  if($mode -in 'noProcess','svcNoUI'){return}
  if($State -eq 'Established') {
    if($LocalPort -ne 18687 -or $RemotePort -ne 11228 -or $LocalAddress -ne '127.0.0.1' -or $RemoteAddress -ne '127.0.0.1'){throw 'tuple'}
    $owner=100
    if($mode -eq 'svcSwitched' -or ($mode -eq 'svcRelaunch' -and $script:sends)){ $owner=101 }
    return [pscustomobject]@{OwningProcess=$owner}
  }
  [pscustomobject]@{OwningProcess=100;LocalPort=18687;LocalAddress='127.0.0.1'}
  [pscustomobject]@{OwningProcess=111;LocalPort=18554;LocalAddress='0.0.0.0'}
  if(!$State -and $mode -ne 'noPeer'){[pscustomobject]@{OwningProcess=111;LocalPort=18554;LocalAddress='192.168.0.2';RemoteAddress='192.168.0.3';State='Established'}}
}
function Get-Process ($Id){
 $testroot=if ($mode.StartsWith('svc')){$serviceDir}else{'/tmp/中文 and ! ()'}
 if($Id -eq 100){
   if($mode -eq 'svcNoRights'){throw 'access denied'}
   [pscustomobject]@{Path=$(if($mode -eq 'other'){ 'xyz' }else{[IO.Path]::Combine($testroot,'app',$(if($mode.StartsWith('svc')){'HuiLiuWorker.exe'}else{'HuiLiu.exe'}))})}
 }
 if($Id -eq 111){[pscustomobject]@{Path=$(if($mode -eq 'otherMtx'){ 'abc' }else{[IO.Path]::Combine($testroot,'app','bin','mediamtx.exe')})}}
 if($Id -eq 112){[pscustomobject]@{Path=$(if($mode -eq 'svcOther'){ 'xyz' }else{[IO.Path]::Combine($testroot,'启动汇流.exe')})}}
}
function Read-ServiceAccess {
 $script:keyReads++
 if($mode -eq 'svcNoKey'){throw 'key'}
 return ('b'*48)
}
function New-FixtureClient {
 $client=[pscustomobject]@{Client=[pscustomobject]@{LocalEndPoint=[pscustomobject]@{Port=11228}};ReceiveTimeout=0;SendTimeout=0;wire='';received=$false}
 $client|Add-Member -MemberType ScriptMethod -Name Connect -Value {param($ip,$p) if($p -ne 18687 -or $ip -ne '127.0.0.1' -or $mode -eq 'timeout'){throw 'unreachable'}}
 $client|Add-Member -MemberType ScriptMethod -Name Close -Value {}
 $client|Add-Member -MemberType ScriptMethod -Name GetStream -Value {return $this}
 $client|Add-Member -MemberType ScriptMethod -Name Write -Value {
  param($buf,$idx,$len)
  $this.wire=[Text.Encoding]::ASCII.GetString($buf,$idx,$len)
  $script:sends++
  $want=$mode.StartsWith('svc')
  if($this.wire.Contains('X-HL-Access: '+('b'*48)) -ne $want){throw 'access header'}
 }
 $client|Add-Member -MemberType ScriptMethod -Name Read -Value {
  param($buf,$idx,$len)
  if ($this.received){return 0}
  $this.received=$true
  $value="HTTP/1.0 200 OK`r`nContent-Type: text/plain`r`n`r`n"
  if ($this.wire.StartsWith('GET / HTTP/1.0')) {
    $value+="const token='aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa';"
  } else {
    if (!$this.wire.Contains('X-Token: '+('a'*48)) -or !$this.wire.StartsWith('POST /api/state HTTP/1.0') -or !$this.wire.EndsWith("`r`n`r`n{}")){throw 'request'}
    $result=@{service=($mode.StartsWith('svc') -and $mode -ne 'svcMismatch');guard=@{guardPid=112;online=$true;paused=$false};port=18554;host='192.168.0.2';nvr='192.168.0.3';channels=@(@{id='cam01';enabled=$true;target='rtsp';cameraUser='SECRET';source='SECRET'});status=@{cam01=@{output='已连接 2 个读者';up=$true;ready=$true}}}
    $auto=@{
     fwIdle='idle';fwChecking='checking';fwOK='ok';fwError='error';fwUnsupported='unsupported'
     fwUnknown='SECRET';fwArray=@('ok','SECRET');fwAdmin='ok';fwPolicy='ok';fwNoInbound='checking'
     fwClean='ok';fwNone='idle';fwDisabled='error';svcWorking='ok'
    }
    if ($auto.ContainsKey($mode)){
      $result.firewall=@{state=$auto[$mode];message="SECRET rtsp://user:pass123@192.168.0.1/path"}
    }
    if($mode -eq 'noPeer'){$result.status.cam01.output='RTSP 已就绪'}
    if($mode -in 'noNvr','fwNone'){$result.nvr=''}
    if($mode -eq 'paused'){$result.guard.paused=$true}
    if($mode -in 'disabled','fwDisabled'){$result.channels[0].enabled=$false}
    $value+=($result|ConvertTo-Json -Depth 7)
  }
  $bytes=[Text.Encoding]::UTF8.GetBytes($value)
  $bytes.CopyTo($buf,$idx)
  return $bytes.Length
 }
 return $client
}
function Get-NetIPAddress($AddressFamily){[pscustomobject]@{IPAddress='192.168.0.2';AddressState='Preferred';InterfaceIndex=3}}
function Get-NetConnectionProfile($InterfaceIndex){[pscustomobject]@{NetworkCategory='Public'}}
function Get-NetFirewallProfile($Name,$PolicyStore){[pscustomobject]@{Enabled='True';AllowLocalFirewallRules=($mode -ne 'fwPolicy');AllowInboundRules=($mode -ne 'fwNoInbound')}}
function Get-NetFirewallApplicationFilter($PolicyStore){
 if($mode -eq 'noPermission'){ throw 'firewall' }
 [pscustomobject]@{Program=$mediaPath}
}
function Get-NetFirewallRule($AssociatedNetFirewallApplicationFilter,$PolicyStore){
 [pscustomobject]@{Name='TCP Query User{mock}';PolicyStoreSourceType=$(if($mode -eq 'fwAdmin'){'GroupPolicy'}else{'Local'});Profile=$(if($mode -in 'private','fwClean'){'Private'}else{'Public'});Direction='Inbound';Enabled='True';Action='Block'}
 [pscustomobject]@{Name='QA';Profile='Any';Direction='Inbound';Enabled='True';Action='Allow'}
}
function Get-NetFirewallPortFilter{process{
 [pscustomobject]@{LocalPort=$(if($_.Action -eq 'Block'){'Any'}else{'18554'});Protocol='TCP'}
}}
function Get-NetFirewallAddressFilter{process{
 [pscustomobject]@{LocalAddress='Any';RemoteAddress=$(if($_.Action -eq 'Block'){'Any'}elseif($mode -eq 'wrongIP'){'192.168.0.7'}else{'192.168.0.3'})}
}}
$expected=@{normal='守护在线。|已响应。|自动生成 TCP 阻止规则|找到指定录像机|检测到目标录像机|有 2 个取流连接';other='无法确认管理端口';noPermission='无法完整读取 Windows';timeout='暂未响应';wrongIP='未找到同时限定';private='找到指定录像机';noPeer='等待读取|尚未检测到该录像机';noNvr='仅供本机';otherMtx='无法确认 TCP';noAccess='无法读取本机';noProcess='尚未启动';disabled='没有启用的 RTSP';paused='守护已暂停'}
$expected+=@{svcWorking='开机服务|管理页已响应|守护在线|找到指定录像机';svcOff='开机服务尚未运行';svcNoRights='管理员';svcNoUI='服务正在运行';svcOther='无法确认管理器归属';svcNoKey='无法读取开机服务状态';svcOrphan='无法确认管理器归属';svcInteractive='无法确认管理器归属';svcSwitched='无法读取开机服务状态';svcRelaunch='无法读取开机服务状态';svcMismatch='运行方式与本机服务状态不符';badServiceQuery='无法核对 Windows 服务'}
$expected+=@{
  fwIdle='空闲|先在汇流中重试';fwChecking='正在检查，请稍后刷新';fwOK='汇流已完成配置|先在汇流中重试'
  fwUnsupported='不支持自动配置';fwError='未成功|先在汇流中重试';fwUnknown='状态未知';fwArray='状态未知'
  fwAdmin='管理员设置|网管核对';fwPolicy='当前策略限制';fwNoInbound='当前策略限制'
  fwClean='汇流已完成配置|找到指定录像机';fwNone='空闲|仅供本机取流';fwDisabled='没有启用|未成功'
}
foreach($k in $expected.Keys){
 $script:sends=0;$script:keyReads=0
 $mode=$k
 $log=Show-Diagnosis 6>&1 | Out-String
 foreach($test in ($expected[$mode] -split '\|')){if(!$log.Contains($test)){throw "Missing $test in $mode $log"}}
 if($log -match 'SECRET|aaaaaaa|bbbbbbb' -or ($mode -eq 'private' -and $log.Contains('阻止规则'))){throw "forbidden $log"}
 if($mode -in 'fwAdmin','fwPolicy','fwNoInbound','fwClean','fwChecking','fwUnsupported' -and $log.Contains('先在汇流中重试')){throw "unexpected retry $mode"}
 if($mode -eq 'fwAdmin' -and $log.Contains('自动生成 TCP')){throw "admin rule misclassified"}
 if($mode -eq 'normal' -and $log.Contains('汇流自动配置防火墙')){throw "legacy response incorrectly identified"}
 if ($mode -in 'svcWorking','svcMismatch'){
   if($script:keyReads -ne 2 -or $script:sends -ne 2){throw 'expected two authenticated requests'}
 }elseif($mode -eq 'svcRelaunch'){
   if($script:keyReads -ne 1 -or $script:sends -ne 1){throw 'request sent after ownership change'}
 }elseif($mode -eq 'svcNoKey'){
   if($script:keyReads -ne 1 -or $script:sends){throw 'request sent without key'}
 }elseif($script:keyReads -or (($mode.StartsWith('svc') -or $mode -in 'other','badServiceQuery') -and $script:sends)){throw 'unexpected read or transmission'}
 "PASS $mode"
}
