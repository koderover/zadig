param(
    [Parameter(Mandatory = $true)][string]$Token,
    [string]$ServerUrl = '__ZADIG_SERVER_URL__',
    [string]$DownloadUrl,
    [string]$ResourceUrl = '__ZADIG_RESOURCE_URL__',
    [string]$Version = '__ZADIG_AGENT_VERSION__',
    [string]$WorkDir,
    [switch]$Upgrade
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$installTimer = [Diagnostics.Stopwatch]::StartNew()
function Show-InstallStage([string]$message) {
  Write-Host ('[{0:HH:mm:ss}] {1}' -f (Get-Date), $message)
}
Show-InstallStage 'Checking system and permissions...'
if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT) { throw 'This installer requires Windows; use install.sh on Linux or macOS' }
$architecture = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
if ($architecture -ne 'AMD64') { throw "Unsupported Windows CPU architecture: $architecture; this release supports amd64" }
if (-not $DownloadUrl) {
  if ($Version -notmatch '^[a-zA-Z0-9][a-zA-Z0-9._+-]*$') { throw 'Invalid agent release version' }
  $DownloadUrl = $ResourceUrl.TrimEnd('/') + '/zadig-agent-windows-amd64-v' + $Version + '.exe'
}
foreach ($rawUrl in @($ServerUrl, $DownloadUrl)) {
    $parsed = $null
    if (-not [Uri]::TryCreate($rawUrl, [UriKind]::Absolute, [ref]$parsed) -or $parsed.Scheme -notin @('http', 'https') -or -not $parsed.Host -or $parsed.UserInfo -or $parsed.Query -or $parsed.Fragment) { throw 'Installation requires an HTTP(S) URL without credentials, query or fragment' }
}
$principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { throw 'Run PowerShell as administrator' }
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
$agentHome = $HOME
$agent = Join-Path $agentHome 'zadig-agent.exe'
$service = Get-Service -Name zadig-agent -ErrorAction SilentlyContinue
function Get-RunningAgent {
  $agents = @(Get-CimInstance Win32_Process -Filter "Name = 'zadig-agent.exe'")
  if ($agents.Count -gt 1) { throw 'Multiple Zadig Agent processes found; stop them before installing' }
  if ($agents.Count -eq 1) {
    if (-not $agents[0].ExecutablePath) { throw 'Cannot verify the running agent executable' }
    return $agents[0]
  }
}
if ($service) {
  $config = Get-CimInstance Win32_Service -Filter "Name = 'zadig-agent'"
  if ($config.StartName -notin @('LocalSystem', 'NT AUTHORITY\SYSTEM')) { throw 'Existing service uses another account; configure LocalSystem before updating, keeping its executable and agent configuration' }
  $agent = if ($config.PathName -match '^"([^"]+)"') { $Matches[1] } else { ($config.PathName -split '\s+', 2)[0] }
  $settingsArg = [regex]::Match($config.PathName, '(?:^|\s)--settings\s+(?:"([^"]+)"|(\S+))')
  if (-not $settingsArg.Success) { throw 'Existing service settings path is missing; repair the service command before updating' }
  $settings = if ($settingsArg.Groups[1].Success) { $settingsArg.Groups[1].Value } else { $settingsArg.Groups[2].Value }
  if (-not [IO.Path]::IsPathRooted($agent) -or -not [IO.Path]::IsPathRooted($settings)) { throw 'Existing service paths must be absolute' }
  if ((Get-Item -Force -LiteralPath $settings).Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Refusing linked service settings' }
  $registered = Get-Content -Raw -LiteralPath $settings | ConvertFrom-Json
  $agentHome = $registered.home
  if (-not [IO.Path]::IsPathRooted($agentHome) -or $registered.user -ne 'LocalSystem' -or $registered.backend -ne 'windows' -or -not [string]::Equals($registered.executable, $agent, [StringComparison]::OrdinalIgnoreCase) -or -not [string]::Equals((Join-Path $agentHome '.zadig-agent\service.json'), $settings, [StringComparison]::OrdinalIgnoreCase)) { throw 'Existing service settings do not match the service command; repair them before updating' }
} else {
  # Older CMD and PowerShell commands installed here regardless of the caller's profile.
  $legacy = 'C:\Users\Administrator\zadig-agent.exe'
  $running = Get-RunningAgent
  if ($running) {
    if ($running.ExecutablePath -notin @($agent, $legacy)) { throw 'Agent runs from another path; stop it before installing' }
    $agent = $running.ExecutablePath
    $owner = Invoke-CimMethod -InputObject $running -MethodName GetOwnerSid
    if ($owner.ReturnValue -ne 0) { throw 'Cannot identify the running agent account' }
    if ($owner.Sid -ne [Security.Principal.WindowsIdentity]::GetCurrent().User.Value) {
      $profile = Get-CimInstance Win32_UserProfile -Filter "SID = '$($owner.Sid)'"
      if ($profile.LocalPath -ne (Split-Path -Parent $legacy)) { throw 'Run the installer as the original agent user' }
      $agentHome = $profile.LocalPath
    }
  } elseif ($agent -ne $legacy -and (Test-Path -LiteralPath $legacy)) {
    if (Test-Path -LiteralPath $agent) { throw 'Two agent installations found; remove the unused copy before installing' }
    $agent = $legacy
    $agentHome = Split-Path -Parent $legacy
  }
  $settings = Join-Path $agentHome '.zadig-agent\service.json'
}
$autoStart = if ($service) { $service.StartType -eq 'Automatic' } else { $true }
$download = "$agent.download-$([guid]::NewGuid().ToString('N')).exe"
foreach ($path in @($agentHome, (Split-Path -Parent $agent), (Split-Path -Parent $settings))) {
  if ((Test-Path -LiteralPath $path) -and ((Get-Item -Force -LiteralPath $path).Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw "Refusing linked agent directory: $path" }
}
if (Test-Path -LiteralPath $agent) {
  $existing = Get-Item -Force -LiteralPath $agent
  if ($existing.PSIsContainer -or ($existing.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw 'Refusing to replace a directory or linked agent executable' }
}
function Stop-ExistingAgent($tool, $service, $existingProcess) {
  Show-InstallStage 'Stopping the existing agent and waiting for exit...'
  & $tool stop
  if ($LASTEXITCODE -ne 0) { throw 'Could not stop the existing agent' }
  if ($service) {
    $service.Refresh()
    if ($service.Status -ne 'Stopped') {
      if ($service.Status -ne 'StopPending') { Stop-Service -Name zadig-agent }
      $service.WaitForStatus('Stopped', [TimeSpan]::FromSeconds(60))
    }
  }
  $deadline = [DateTime]::UtcNow.AddSeconds(60)
  while ($true) {
    $running = Get-RunningAgent
    if (-not $running) { break }
    if ($running.ProcessId -ne $existingProcess.ProcessId -or $running.CreationDate -ne $existingProcess.CreationDate) { throw 'Agent restarted during installation; stop it before retrying' }
    if ([DateTime]::UtcNow -ge $deadline) { throw 'Existing agent did not exit within 60 seconds; executable unchanged' }
    Start-Sleep -Seconds 1
  }
  & $tool wait-for-stop
  if ($LASTEXITCODE -ne 0) { throw 'Existing agent has not stopped' }
}
function Wait-AgentHeartbeat {
  Show-InstallStage 'Waiting for the new agent to connect to Zadig...'
  $since = [DateTime]::UtcNow
  $reportAt = 5
  while ([DateTime]::UtcNow -lt $since.AddSeconds(60)) {
    if (Test-Path -LiteralPath $disconnect) { throw 'Agent disconnected while waiting for a heartbeat' }
    $file = Get-Item -LiteralPath $agentConfig -ErrorAction SilentlyContinue
    $status = 'pending'
    if ($file) {
      $contents = Get-Content -Raw -LiteralPath $agentConfig -ErrorAction SilentlyContinue
      if ($contents -match '(?m)^status: (init|registered|running|abnormal|stop)\r?$') { $status = $Matches[1] }
      if ($status -eq 'running') {
        $process = Get-RunningAgent
        if ($process -and $process.ExecutablePath -eq $agent) {
          if ($contents -match '(?m)^heartbeat_pid: (\d+)\r?$') {
            if ($process.ProcessId -eq [int]$Matches[1]) { return }
          } elseif ($file.LastWriteTimeUtc -gt $since) { return }
        }
        $status = 'waiting for matching heartbeat'
      }
    }
    $elapsed = [int][Math]::Floor(([DateTime]::UtcNow - $since).TotalSeconds)
    if ($elapsed -ge $reportAt) {
      Show-InstallStage "Waiting for heartbeat (${elapsed}s, status: $status)..."
      $reportAt = $elapsed + 5
    }
    Start-Sleep -Seconds 1
  }
  throw 'New agent did not confirm a heartbeat within 60 seconds'
}
function Restore-Agent {
  Show-InstallStage 'Restoring the previous agent...'
  $current = Get-RunningAgent
  if ($replaced) {
    if ($current -and $current.ExecutablePath -ne $agent) { throw 'Another agent is running' }
    $currentService = Get-Service -Name zadig-agent -ErrorAction SilentlyContinue
    Stop-ExistingAgent $agent $currentService $current
    if ($currentService -and -not $service) {
      & $agent service uninstall
      if ($LASTEXITCODE -ne 0) { throw 'Could not remove the new service' }
    }
    foreach ($path in @($agentConfig, $settings)) {
      if ($saved.ContainsKey($path)) { [IO.File]::WriteAllBytes($path, $saved[$path]) }
      else { [IO.File]::Delete($path) }
    }
    [IO.File]::Replace($backup, $agent, [NullString]::Value)
  } elseif ($current) {
    throw 'Agent is still running; inspect its status before retrying'
  }
  [IO.File]::Delete((Join-Path $agentHome '.zadig-agent\.stop'))
  if ($wasDisconnected) { [IO.File]::WriteAllText($disconnect, '') }
  else { [IO.File]::Delete($disconnect) }
  if ($existingProcess -and -not $wasDisconnected) {
    if ($service) { Start-Service -Name zadig-agent }
    else { Start-Process -FilePath $agent -ArgumentList 'start' -WorkingDirectory $agentHome }
  }
  Show-InstallStage 'Previous executable restored.'
}
$agentConfig = Join-Path $agentHome '.zadig-agent\agent_config.yaml'
$disconnect = Join-Path $agentHome '.zadig-agent\.disconnected'
$backup = $null
$rollback = $false
$replaced = $false
$waitingForHeartbeat = $false
$previousProfile = $env:USERPROFILE
Push-Location -LiteralPath $agentHome
try {
  $env:USERPROFILE = $agentHome
  Show-InstallStage 'Downloading Zadig Agent (windows/amd64)...'
  $downloadTimer = [Diagnostics.Stopwatch]::StartNew()
  $request = [Net.HttpWebRequest]::CreateHttp($DownloadUrl)
  $request.AllowAutoRedirect = $false
  $request.Headers['X-Zadig-Agent-Token'] = $Token
  $request.AutomaticDecompression = [Net.DecompressionMethods]::GZip
  $response = $request.GetResponse()
  try {
    if ($response.StatusCode -ne [Net.HttpStatusCode]::OK) { throw "Agent download returned HTTP $([int]$response.StatusCode); use a direct download URL" }
    # AutomaticDecompression returns decoded bytes, not the compressed Content-Length.
    $totalBytes = 0L
    if (-not [long]::TryParse($response.Headers['X-Zadig-File-Size'], [ref]$totalBytes)) {
      $totalBytes = $response.ContentLength
    }
    $stream = $response.GetResponseStream()
    $buffer = New-Object byte[] 131072
    $nextUpdate = 0
    $output = [IO.File]::Open($download, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write)
    $ProgressPreference = 'Continue'
    try {
      while (($count = $stream.Read($buffer, 0, $buffer.Length)) -gt 0) {
        $output.Write($buffer, 0, $count)
        if ($downloadTimer.ElapsedMilliseconds -ge $nextUpdate) {
          $percent = if ($totalBytes -gt 0) { [Math]::Min(100.0, [Math]::Floor(100.0 * $output.Position / $totalBytes)) } else { -1 }
          Write-Progress -Activity 'Downloading Zadig Agent' -Status ('{0:F2} MiB written' -f ($output.Position / 1MB)) -PercentComplete $percent
          $nextUpdate = $downloadTimer.ElapsedMilliseconds + 500
        }
      }
    } finally {
      $output.Dispose()
      Write-Progress -Activity 'Downloading Zadig Agent' -Completed
      $ProgressPreference = 'SilentlyContinue'
    }
  } finally { $response.Dispose() }
  Show-InstallStage ('Download complete ({0:F1}s).' -f $downloadTimer.Elapsed.TotalSeconds)
  & $download upgrade-probe | Out-Null
  if ($LASTEXITCODE -ne 0) { throw 'Downloaded agent failed its startup check' }
  $existingProcess = Get-RunningAgent
  if ($existingProcess -and $existingProcess.ExecutablePath -ne $agent) { throw 'Running agent path changed; retry installation' }
  if (Test-Path -LiteralPath $agent) {
    Show-InstallStage 'Backing up the existing agent...'
    $backup = "$agent.previous-$([guid]::NewGuid().ToString('N'))"
    [IO.File]::Copy($agent, $backup)
    $wasDisconnected = Test-Path -LiteralPath $disconnect
    $rollback = $true
  }
  if ($existingProcess -or $service -or $backup) {
    Stop-ExistingAgent $download $service $existingProcess
  }
  if (Get-RunningAgent) { throw 'Agent is still running; executable unchanged' }
  Show-InstallStage 'Installing the executable...'
  if ($backup) {
    # Snapshot only after the old agent has stopped writing its configuration.
    $saved = @{}
    foreach ($path in @($agentConfig, $settings)) {
      if (Test-Path -LiteralPath $path) { $saved[$path] = [IO.File]::ReadAllBytes($path) }
    }
    [IO.File]::Replace($download, $agent, [NullString]::Value)
    $replaced = $true
  } else {
    Move-Item -LiteralPath $download -Destination $agent
  }
  $agentArgs = @('install', '--service-user', 'LocalSystem', "--auto-start=$autoStart", '--server-url', $ServerUrl, '--token', $Token)
  if ($WorkDir -and -not (Test-Path -LiteralPath (Join-Path $agentHome '.zadig-agent\agent_config.yaml') -PathType Leaf)) {
    $agentArgs += @('--work-dir', $WorkDir)
  }
  Show-InstallStage 'Running agent setup...'
  & $agent @agentArgs
  if ($LASTEXITCODE -ne 0) { throw 'Agent installation/start failed' }
  if ($backup) {
    $waitingForHeartbeat = $true
    Wait-AgentHeartbeat
    $rollback = $false
    Show-InstallStage 'Heartbeat confirmed. Removing installation backup...'
    Remove-Item -LiteralPath $backup -Force -ErrorAction Continue
  }
  Show-InstallStage ('Installer finished in {0:F1}s.' -f $installTimer.Elapsed.TotalSeconds)
} catch {
  if ($rollback) {
    Write-Warning "Installation failed. Recovery file: $backup"
    try {
      if ($waitingForHeartbeat -and (Test-Path -LiteralPath $disconnect)) { $wasDisconnected = $true }
      Restore-Agent
    } catch { Write-Warning "Recovery failed: $_" }
  }
  throw
} finally {
  $env:USERPROFILE = $previousProfile
  Pop-Location
  Remove-Item -LiteralPath $download -Force -ErrorAction SilentlyContinue
}
