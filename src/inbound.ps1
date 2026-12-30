# Executed only from the embedded, fixed script. No values are evaluated as code.
$ErrorActionPreference='Stop'
$WarningPreference='SilentlyContinue'
$ProgressPreference='SilentlyContinue'
$program=$env:HL_PROGRAM
$id='HuiLiu-RTSP-'+$env:HL_RULEID
$owner='HuiLiu managed RTSP '+$env:HL_RULEID
$port=[int]$env:HL_PORT
$remote=$env:HL_RECORDER
$local=$env:HL_LOCAL
$write=$env:HL_WRITE -eq '1'
$resolve=$env:HL_RESOLVE -eq '1'
$ledger='HKLM:\SOFTWARE\HuiLiuRelay\Firewall\'+$env:HL_RULEID

function Find-Rule([string]$name,[string]$store='PersistentStore'){
  # Missing is normal. Do not convert permission, provider or service failures to "not found".
  try { Get-NetFirewallRule -PolicyStore $store -Name $name -ErrorAction Stop }
  catch { if ($_.CategoryInfo.Category -ne 'ObjectNotFound'){throw} }
}
function Is-Program($rule) {
  $app=$rule|Get-NetFirewallApplicationFilter
  return ($app.Program -and [Environment]::ExpandEnvironmentVariables([string]$app.Program) -eq $program)
}
function Owned($rule){
  return ($rule -and $rule.Name -ceq $id -and $rule.Description -ceq $owner -and
    $rule.Direction -eq 'Inbound' -and $rule.Action -eq 'Allow' -and (Is-Program $rule))
}
function Is-One($arr,[string]$ip) {
  return (@($arr).Count -eq 1 -and ([string]$arr -eq $ip -or [string]$arr -eq "$ip/32"))
}
function Matches-Rule($rule){
  if (!(Owned $rule) -or [string]$rule.Enabled -ne 'True' -or [string]$rule.Profile -ne 'Any'){return $false}
  $addr=$rule|Get-NetFirewallAddressFilter
  $ports=$rule|Get-NetFirewallPortFilter
  return ((Is-One $addr.LocalAddress $local) -and (Is-One $addr.RemoteAddress $remote) -and
    [string]$ports.Protocol -in 'TCP','6' -and [string]$ports.LocalPort -eq [string]$port -and
    [string]$ports.RemotePort -eq 'Any' -and $rule.EdgeTraversalPolicy -eq 'Block')
}
function Is-AutoBlock($rule) {
  if (!$rule -or !$rule.Name -or $rule.Name -notmatch '^TCP Query User\{[a-fA-F0-9-]{36}\}(.+)$'){return $false}
  if ($Matches[1] -ne $program -or $rule.Action -ne 'Block' -or $rule.Direction -ne 'Inbound' -or
      [string]$rule.PolicyStoreSourceType -ne 'Local' -or !(Is-Program $rule)){return $false}
  $p=$rule|Get-NetFirewallPortFilter
  $a=$rule|Get-NetFirewallAddressFilter
  return ([string]$p.Protocol -in 'TCP','6' -and [string]$p.LocalPort -eq 'Any' -and
    [string]$p.RemotePort -eq 'Any' -and [string]$a.RemoteAddress -eq 'Any' -and [string]$a.LocalAddress -eq 'Any')
}
function Remembered{
 if(Test-Path -LiteralPath $ledger){
   $receipt=Get-ItemProperty -LiteralPath $ledger -ErrorAction Stop
   foreach($entry in $receipt.Paused){if($entry){$entry}}
 }
}
function Restore-Auto {
  $names=@(Remembered)
  foreach($name in $names) {
    if ($name -notmatch '^TCP Query User\{[a-fA-F0-9-]{36}\}(.+)$' -or $Matches[1] -ne $program){throw 'unexpected receipt'}
    $r=Find-Rule ([WildcardPattern]::Escape($name))
    if (!$r){continue}
    if (!(Is-AutoBlock $r) -or $r.Name -ne $name){throw 'changed auto rule'}
    if ([string]$r.Enabled -ne 'True'){$r | Enable-NetFirewallRule |Out-Null}
    if ([string](Find-Rule ([WildcardPattern]::Escape($name))).Enabled -ne 'True'){throw 'restore'}
  }
  if($names.Count -gt 0){Remove-ItemProperty -LiteralPath $ledger -Name Paused -ErrorAction Stop}
  if(Test-Path -LiteralPath $ledger){
    $item=Get-Item -LiteralPath $ledger
    if(!$item.SubKeyCount -and !$item.ValueCount){Remove-Item -LiteralPath $ledger -ErrorAction Stop}
  }
}
function Is-Port($filter) {
 foreach($p in $filter.LocalPort) {
   if($p -eq 'Any' -or [string]$p -eq [string]$port){return $true}
   if($p -match '^(\d+)-(\d+)$' -and $port -ge [int]$Matches[1] -and $port -le [int]$Matches[2]){return $true}
 }
 return $false
}
function Applies($addresses,[string]$ip) {
 foreach($a in $addresses){
  if($a -eq 'Any' -or $a -eq $ip -or $a -eq "$ip/32"){return $true}
  if($a -notmatch '^\d+\.\d+\.\d+\.\d+(/32)?$'){return $true}
 }
 return $false
}
try {
  $old=Find-Rule $id
  if ($old -and !(Owned $old)){exit 26}
  if (!$remote) {
    if(!$write) {if($old -or (Remembered)){exit 28};exit 0}
    if($old){$old|Remove-NetFirewallRule}
    Restore-Auto
    if((Find-Rule $id) -or (Find-Rule $id 'ActiveStore')){exit 20}
    exit 0
  }
  if($port -ne 554 -and ($port -lt 1024 -or $port -gt 65535 -or $port -eq 18687)){exit 26}
  if ($old -and !(Matches-Rule $old)){
    if(!$write){exit 28}
    $old|Remove-NetFirewallRule
    $old=$null
  }
  if(!$old){
    if(!$write){exit 28}
    New-NetFirewallRule -PolicyStore PersistentStore -Name $id -DisplayName 'HuiLiu RTSP (TCP)' -Description $owner -Direction Inbound -Program $program -Action Allow -Protocol TCP -LocalPort $port -LocalAddress $local -RemoteAddress $remote -Enabled True -Profile Any -EdgeTraversalPolicy Block | Out-Null
  }
  if(!(Matches-Rule (Find-Rule $id))){throw 'verification'}
  $nic=Get-NetIPAddress -AddressFamily IPv4 -IPAddress $local -ErrorAction SilentlyContinue|Select-Object -First 1
  if(!$nic){exit 23}
  $profile=Get-NetConnectionProfile -InterfaceIndex $nic.InterfaceIndex -ErrorAction SilentlyContinue|Select-Object -First 1
  if(!$profile){exit 23}
  $kind=[string]$profile.NetworkCategory
  if ($kind -eq 'DomainAuthenticated'){$kind='Domain'}
  if ($kind -notin 'Public','Private','Domain'){exit 32}
  $pol=Get-NetFirewallProfile -Name $kind -PolicyStore ActiveStore
  if ([string]$pol.Enabled -ne 'True'){exit 31}
  if ([string]$pol.AllowLocalFirewallRules -eq 'False' -or [string]$pol.AllowInboundRules -eq 'False'){exit 25}
  if(!(Matches-Rule (Find-Rule $id 'ActiveStore'))){exit 25}
  $conflicts=@()
  $otherAllow=$false
  $apps=@(Get-NetFirewallApplicationFilter -PolicyStore ActiveStore | Where-Object {$_.Program -and [Environment]::ExpandEnvironmentVariables([string]$_.Program) -eq $program})
  foreach ($app in $apps){
   foreach($r in @(Get-NetFirewallRule -PolicyStore ActiveStore -AssociatedNetFirewallApplicationFilter $app)){
    if ($r.Name -eq $id -or $r.Direction -ne 'Inbound' -or [string]$r.Enabled -ne 'True'){continue}
    $prof=([string]$r.Profile) -split ',\s*'
    if ($prof -notcontains 'Any' -and $prof -notcontains $kind){continue}
    $filter=$r|Get-NetFirewallPortFilter
    if([string]$filter.Protocol -notin 'TCP','6','Any','256'){continue}
    if($r.Action -eq 'Allow'){$otherAllow=$true; continue}
    if (!(Is-Port $filter)){continue}
    $addr=$r|Get-NetFirewallAddressFilter
    if(!(Applies $addr.RemoteAddress $remote) -or !(Applies $addr.LocalAddress $local)){continue}
    if(!(Is-AutoBlock $r)){exit 24}
    $conflicts += $r.Name
   }
  }
  if ($conflicts.Count -gt 0) {
   if ($otherAllow){exit 26}
   if (!$resolve -or !$write){exit 27}
   foreach($name in ($conflicts|Sort-Object -Unique)) {
     $escaped=[WildcardPattern]::Escape($name)
     $r=Find-Rule $escaped
     if(!(Is-AutoBlock $r) -or $r.Name -ne $name){throw 'block changed'}
     if(!(Test-Path -LiteralPath $ledger)){New-Item -Path $ledger -Force|Out-Null}
     [string[]]$receipt=@(@(Remembered)+@($name)|Sort-Object -Unique)
     New-ItemProperty -Path $ledger -Name Paused -PropertyType MultiString -Value $receipt -Force|Out-Null
     $r|Disable-NetFirewallRule|Out-Null
     if([string](Find-Rule $escaped 'ActiveStore').Enabled -eq 'True'){throw 'still blocked'}
   }
   if(!(Matches-Rule (Find-Rule $id 'ActiveStore'))){throw 'lost rule'}
  }
  exit 0
} catch {
  if ($write -and $resolve){try{Restore-Auto}catch{}}
  if(!$write){exit 32}
  exit 20
}
