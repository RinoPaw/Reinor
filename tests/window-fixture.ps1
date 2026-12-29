$ErrorActionPreference='Stop'
Add-Type -AssemblyName System.Windows.Forms
$form=New-Object Windows.Forms.Form
$form.Text="Reinor fixture $PID"
$form.Width=360
$form.Height=150
$button=New-Object Windows.Forms.Button
$button.Text='Select file'
$button.Width=180
$button.Add_Click({$button.Text='Queued'})
$form.Controls.Add($button)
$form.Show()
$form.Activate()
$form.Refresh()
$hwnd=$form.Handle.ToInt64()
$bridge=Join-Path $PSScriptRoot '..\internal\ui\windows.ps1'
function TestCall($req){
 $p=New-Object Diagnostics.Process
 $p.StartInfo.FileName="$PSHOME\powershell.exe"
 $p.StartInfo.Arguments='-NonInteractive -NoProfile -File "'+$bridge+'"'
 $p.StartInfo.UseShellExecute=$false
 $p.StartInfo.CreateNoWindow=$true
 $p.StartInfo.RedirectStandardInput=$true
 $p.StartInfo.RedirectStandardOutput=$true
 [void]$p.Start()
 $p.StandardInput.WriteLine((ConvertTo-Json -InputObject $req -Compress))
 $p.StandardInput.Close()
 $pending=$p.StandardOutput.ReadToEndAsync()
 $timer=[Diagnostics.Stopwatch]::StartNew()
 while(!$p.HasExited){
 [Windows.Forms.Application]::DoEvents();Start-Sleep -Milliseconds 15
 if($timer.Elapsed.TotalSeconds -gt 15){$p.Kill();throw 'bridge timeout'}
 }
 $r=ConvertFrom-Json -InputObject $pending.Result
 if(!$r){throw 'missing reply'}
 if($r.error -and $r.error -ne 'STALE_STATE'){throw $r.error}
 return $r
}
try{
 $snap=TestCall @{op='capture';window_id=$hwnd;pid=$PID}
 if($snap.mime_type -ne 'image/png' -or !$snap.image.StartsWith('iVBORw0KGgo') -or $snap.physical_width -lt 100){throw 'no window image'}
 Write-Output "CAPTURE $($snap.dpi_context) $($snap.physical_width) x $($snap.physical_height)"
 $s=TestCall @{op='observe';package='powershell';window_id=$hwnd}
 if(!($s.nodes.text -contains 'Select file')){throw 'missing button'}
 $req=@{op='tap';package='powershell';window_id=$hwnd;expected_state=$s.state;text='Select file';wait_text='Queued'}
 $r=TestCall $req
 if(!$r.matched -or !$r.action_accepted -or $button.Text -ne 'Queued'){throw 'unconfirmed click'}
 if((TestCall $req).error -ne 'STALE_STATE'){throw 'stale retry'}
 Write-Output 'PASS: confirmed invocation and stale request rejected'
}finally{$form.Close();$form.Dispose()}
