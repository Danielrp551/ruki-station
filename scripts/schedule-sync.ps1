<#
.SYNOPSIS
Runs ruki-station sync every few minutes in this user's session, with no
window, and logs what each cycle did.

.DESCRIPTION
Registers, or replaces, a scheduled task of the user running it, named
'ruki-station sync', that runs one synchronization cycle at logon and every
-Minutes after, for as long as the user is logged on. It must run as that
user, logged on: the machine's identity is sealed for the user (DPAPI), and a
network share is reached with the user's saved credentials. It needs no
administrator rights.

Each run goes through conhost --headless, so no console window opens, and
appends to the log what the cycle did (see ruki-station sync --log). conhost
answers 0 whatever the cycle returned, so the task's last result says
nothing: the log is where a failure shows. A run still going after ten
minutes is stopped; a run is not started while another runs; laptops run it
on battery too.

To remove it:
    Unregister-ScheduledTask -TaskName 'ruki-station sync' -Confirm:$false

.EXAMPLE
powershell -ExecutionPolicy Bypass -File schedule-sync.ps1 -Exe "$env:LOCALAPPDATA\Programs\ruki-station\ruki-station.exe"
#>
param(
    [Parameter(Mandatory = $true)] [string] $Exe,
    [ValidateRange(1, 1440)] [int] $Minutes = 5,
    [string] $Log = (Join-Path $env:USERPROFILE '.ruki-station\sync\sync.log')
)

$ErrorActionPreference = 'Stop'
$name = 'ruki-station sync'
$exePath = (Resolve-Path -LiteralPath $Exe).Path
$user = "$env:USERDOMAIN\$env:USERNAME"

$action = New-ScheduledTaskAction -Execute (Join-Path $env:WINDIR 'System32\conhost.exe') `
    -Argument ('--headless "{0}" sync --log "{1}"' -f $exePath, $Log)

# At logon, then every few minutes for as long as the user is logged on; and
# from a minute from now, so it runs without logging on again. A repetition
# with no duration repeats indefinitely.
$every = New-ScheduledTaskTrigger -Once -At (Get-Date) -RepetitionInterval (New-TimeSpan -Minutes $Minutes)
$atLogon = New-ScheduledTaskTrigger -AtLogOn -User $user
$atLogon.Repetition = $every.Repetition
$fromNow = New-ScheduledTaskTrigger -Once -At (Get-Date).AddMinutes(1) -RepetitionInterval (New-TimeSpan -Minutes $Minutes)

$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
    -StartWhenAvailable -MultipleInstances IgnoreNew -ExecutionTimeLimit (New-TimeSpan -Minutes 10)
$principal = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Limited

Register-ScheduledTask -TaskName $name -Action $action -Trigger @($atLogon, $fromNow) `
    -Settings $settings -Principal $principal -Force `
    -Description 'Keeps Claude Code memory the same on every machine (ruki-station sync).' | Out-Null

$task = Get-ScheduledTask -TaskName $name
"Registered '$name' for $user."
"Runs:  $($task.Actions[0].Execute) $($task.Actions[0].Arguments)"
foreach ($t in $task.Triggers) {
    $duration = if ($t.Repetition.Duration) { $t.Repetition.Duration } else { 'indefinitely' }
    "When:  $($t.CimClass.CimClassName -replace 'MSFT_Task', '' -replace 'Trigger', ''), every $($t.Repetition.Interval), $duration"
}
"Log:   $Log"
