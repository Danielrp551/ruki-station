<#
.SYNOPSIS
Keeps ruki-station serve running in this user's session, with no window,
started again within minutes if it stops.

.DESCRIPTION
Registers, or replaces, a scheduled task of the user running it, named
'ruki-station serve', that runs the server at logon and, as a watchdog,
every few minutes: a run is not started while one runs, so the watchdog
starts the server again only when it is not running. The server runs with
no time limit. It must run as that user, logged on: the server's keys are
sealed for the user (DPAPI). It needs no administrator rights.

The run goes through conhost --headless, so no console window opens; conhost
answers 0 whatever the server returned, so the task's last result says
nothing: the server's log is where a failure shows. While the user is logged
off the server does not run, since the task runs only in their session.

The server listens on this machine's loopback only. The other machines reach
it through Tailscale Serve, set once, which keeps itself across restarts:
    tailscale serve --bg --https=8443 http://127.0.0.1:47390
and its -ServeHost is then <this machine>.<tailnet>.ts.net:8443.

To remove it:
    Unregister-ScheduledTask -TaskName 'ruki-station serve' -Confirm:$false

.EXAMPLE
powershell -ExecutionPolicy Bypass -File schedule-serve.ps1 -Exe "$env:LOCALAPPDATA\Programs\ruki-station\ruki-station.exe" -Dir 'C:\ruki\remote' -ServeHost 'pc.tail1234.ts.net:8443'
#>
param(
    [Parameter(Mandatory = $true)] [string] $Exe,
    [Parameter(Mandatory = $true)] [string] $Dir,
    [Parameter(Mandatory = $true)] [string] $ServeHost,
    [string] $Listen = '127.0.0.1:47390',
    [ValidateRange(1, 60)] [int] $WatchMinutes = 5,
    [string] $Log = ''
)

$ErrorActionPreference = 'Stop'
if ($Log -eq '') {
    # The program's folder, as the program finds it: RUKI_STATION_HOME, or the
    # default one in the home folder.
    $programDir = if ($env:RUKI_STATION_HOME) { $env:RUKI_STATION_HOME } else { Join-Path $env:USERPROFILE '.ruki-station' }
    $Log = Join-Path $programDir 'serve\serve.log'
}
$name = 'ruki-station serve'
$exePath = (Resolve-Path -LiteralPath $Exe).Path
$dirPath = (Resolve-Path -LiteralPath $Dir).Path
$user = "$env:USERDOMAIN\$env:USERNAME"
New-Item -ItemType Directory -Force -Path (Split-Path -Parent $Log) | Out-Null

$action = New-ScheduledTaskAction -Execute (Join-Path $env:WINDIR 'System32\conhost.exe') `
    -Argument ('--headless "{0}" serve --dir "{1}" --host "{2}" --listen "{3}" --log "{4}"' -f $exePath, $dirPath, $ServeHost, $Listen, $Log)

# At logon, once; and every few minutes from a minute from now, indefinitely,
# as a watchdog: with IgnoreNew, a run that finds the server running starts
# nothing.
$atLogon = New-ScheduledTaskTrigger -AtLogOn -User $user
$watch = New-ScheduledTaskTrigger -Once -At (Get-Date).AddMinutes(1) -RepetitionInterval (New-TimeSpan -Minutes $WatchMinutes)

# ExecutionTimeLimit zero: no limit, as a server runs until stopped.
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
    -StartWhenAvailable -MultipleInstances IgnoreNew -ExecutionTimeLimit ([TimeSpan]::Zero)
$principal = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Limited

Register-ScheduledTask -TaskName $name -Action $action -Trigger @($atLogon, $watch) `
    -Settings $settings -Principal $principal -Force `
    -Description 'Serves a Ruki Station remote to the other machines, over Tailscale (ruki-station serve).' | Out-Null

$task = Get-ScheduledTask -TaskName $name
"Registered '$name' for $user."
"Runs:  $($task.Actions[0].Execute) $($task.Actions[0].Arguments)"
foreach ($t in $task.Triggers) {
    $kind = $t.CimClass.CimClassName -replace 'MSFT_Task', '' -replace 'Trigger', ''
    if (-not $t.Repetition.Interval) {
        "When:  $kind, once"
        continue
    }
    $duration = if ($t.Repetition.Duration) { $t.Repetition.Duration } else { 'indefinitely' }
    "When:  $kind, every $($t.Repetition.Interval), $duration"
}
"Time limit: $($task.Settings.ExecutionTimeLimit) (PT0S is none)"
"Log:   $Log"
