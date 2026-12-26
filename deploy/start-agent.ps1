param([ValidatePattern('^[a-zA-Z0-9_.-]{1,64}$')][string]$Device)
$ErrorActionPreference = 'Stop'
$root = Join-Path $env:LOCALAPPDATA 'Reinor'
$exe = Join-Path $root 'reinor-agent.exe'
if (-not (Test-Path -LiteralPath $exe)) { exit 2 }
# Use the existing enrollment and inherit the operator's proxy configuration.
$agentArgs = @('run')
if ($Device) { $agentArgs += @('--device', $Device) }
if (Get-Process -Name 'reinor-agent' -ErrorAction SilentlyContinue) { exit 0 }
Start-Process -FilePath $exe -ArgumentList $agentArgs -WorkingDirectory $root -WindowStyle Hidden -RedirectStandardError (Join-Path $root 'join-agent-live.stderr.log') -RedirectStandardOutput (Join-Path $root 'join-agent-live.stdout.log') | Out-Null
'REINOR_AGENT_START_ISSUED'
