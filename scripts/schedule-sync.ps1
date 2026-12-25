<#
.SYNOPSIS
Runs ruki-station sync, or with -Group workspace or -Group config that
group's cycle, every few minutes in this user's session, with no window, and
logs what each cycle did.

.DESCRIPTION
Registers, or replaces, a scheduled task of the user running it, named
'ruki-station sync', that runs one synchronization cycle every -Minutes and
once at logon, while the user is logged on. It must run as that
user, logged on: the machine's identity is sealed for the user (DPAPI), and a
network share is reached with the user's saved credentials. It needs no
administrator rights.

Each run goes through conhost --headless, so no console window opens, and
appends to the log what the cycle did (see ruki-station sync --log). conhost
answers 0 whatever the cycle returned, so the task's last result says
nothing: the log is where a failure shows. A run still going after ten
minutes is stopped; a run is not started while another runs; laptops run it
on battery too.

With -Group workspace (or -Workspace, as before) it registers a second task,
'ruki-station workspace sync',
that runs `ruki-station workspace sync --unattended`: it gives way to a
person's command waiting for the workspace's lock, and files a program keeps
rewriting wait to settle. Register it only once that machine's first preview
is approved (ruki-station workspace preview, then workspace sync --approve):
before that every run stops, logged. Give -Exe a release that has the
workspace group: an older one, as memory's task may keep, would fail each
run before its log, unseen, so the script refuses it. A workspace cycle stops
itself at its eight minutes, past them only to finish what it began (a
batch's puts, the merges it made, files being written); a run the task stops
at ten minutes loses nothing, and a first synchronization goes on over many
runs.

-Group config registers a third, 'ruki-station config sync', which runs
`ruki-station config sync --unattended` as the workspace's does, logged in
.ruki-station\config\sync.log; register it, too, only once that machine's
first config preview is approved. After a cycle that ends well it brings
together the settings of the profiles that machine enabled (config apply
--enable), for a minute and a half at the most.
After such a cycle, too, it scans the repositories below the workspace root,
at most every six hours, and clones those of owners said yes to (ruki-station
repos clone) that the other machines have and this one lacks, one at a time,
never on battery nor on a metered connection, starting none after the
seventh minute; after a cycle that failed or was cut it does neither.

To remove it:
    Unregister-ScheduledTask -TaskName 'ruki-station sync' -Confirm:$false
    Unregister-ScheduledTask -TaskName 'ruki-station workspace sync' -Confirm:$false
    Unregister-ScheduledTask -TaskName 'ruki-station config sync' -Confirm:$false

.EXAMPLE
powershell -ExecutionPolicy Bypass -File schedule-sync.ps1 -Exe "$env:LOCALAPPDATA\Programs\ruki-station\ruki-station.exe"

.EXAMPLE
powershell -ExecutionPolicy Bypass -File schedule-sync.ps1 -Group workspace -Exe "$env:LOCALAPPDATA\Programs\ruki-station\ruki-station.exe"

.EXAMPLE
powershell -ExecutionPolicy Bypass -File schedule-sync.ps1 -Group config -Exe "$env:LOCALAPPDATA\Programs\ruki-station\ruki-station.exe"
#>
param(
    [Parameter(Mandatory = $true)] [string] $Exe,
    [ValidateRange(1, 1440)] [int] $Minutes = 5,
    [switch] $Workspace,
    [ValidateSet('memory', 'workspace', 'config', 'conversations', IgnoreCase = $false)] [string] $Group = '',
    [string] $Log = ''
)

$ErrorActionPreference = 'Stop'
if ($Workspace) {
    if ($Group -ne '' -and $Group -ne 'workspace') {
        throw "-Workspace and -Group $Group name two groups: give one."
    }
    $Group = 'workspace'
}
if ($Group -eq '') { $Group = 'memory' }
# The program's folder, as the program finds it: RUKI_STATION_HOME, or the
# default one in the home folder.
$programDir = if ($env:RUKI_STATION_HOME) { $env:RUKI_STATION_HOME } else { Join-Path $env:USERPROFILE '.ruki-station' }
if ($Group -eq 'workspace') {
    $name = 'ruki-station workspace sync'
    $verb = 'workspace sync --unattended'
    $what = 'Keeps the workspace files under the root the same on every machine (ruki-station workspace sync).'
    if ($Log -eq '') { $Log = Join-Path $programDir 'workspace\sync.log' }
} elseif ($Group -eq 'conversations') {
    $name = 'ruki-station conversations sync'
    $verb = 'conversations sync --unattended'
    $what = 'Keeps Claude Code''s conversations the same on every machine (ruki-station conversations sync).'
    if ($Log -eq '') { $Log = Join-Path $programDir 'talk\sync.log' }
} elseif ($Group -eq 'config') {
    $name = 'ruki-station config sync'
    $verb = 'config sync --unattended'
    $what = 'Keeps the declarations of the AI tools'' configuration the same on every machine (ruki-station config sync).'
    if ($Log -eq '') { $Log = Join-Path $programDir 'config\sync.log' }
} else {
    $name = 'ruki-station sync'
    $verb = 'sync'
    $what = 'Keeps Claude Code memory the same on every machine (ruki-station sync).'
    if ($Log -eq '') { $Log = Join-Path $programDir 'sync\sync.log' }
}
$exePath = (Resolve-Path -LiteralPath $Exe).Path
if ($Group -ne 'memory') {
    # A release without the group answers with its general usage, on stderr,
    # before any log: the task's runs would all fail unseen, conhost
    # dropping stderr. Its help must be the group's sync's own, naming the
    # flag the task gives it: the general usage names the workspace's
    # (found by the independent review of step 14c3: a release with no
    # config group passed).
    $ErrorActionPreference = 'Continue'
    $help = & $exePath $Group sync --help 2>&1 | Out-String
    $ErrorActionPreference = 'Stop'
    if ($help -cnotmatch "(?m)^usage: ruki-station $Group sync \[.*--unattended") {
        throw "$exePath has no '$Group sync --unattended': give -Exe a release that has the $Group group (ruki-station version names it)."
    }
}
$user = "$env:USERDOMAIN\$env:USERNAME"

$action = New-ScheduledTaskAction -Execute (Join-Path $env:WINDIR 'System32\conhost.exe') `
    -Argument ('--headless "{0}" {1} --log "{2}"' -f $exePath, $verb, $Log)

# Every few minutes from a minute from now, indefinitely (a repetition with no
# duration does not end), and once at logon, so a cycle runs as soon as the
# user is back. Each trigger that repeats is a series of its own, so the one
# at logon must not: it would start a second series at every logon, and with
# it two cycles every few minutes. While the user is logged off nothing runs,
# since the task runs only in their session.
$atLogon = New-ScheduledTaskTrigger -AtLogOn -User $user
$fromNow = New-ScheduledTaskTrigger -Once -At (Get-Date).AddMinutes(1) -RepetitionInterval (New-TimeSpan -Minutes $Minutes)

$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries `
    -StartWhenAvailable -MultipleInstances IgnoreNew -ExecutionTimeLimit (New-TimeSpan -Minutes 10)
$principal = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Limited

Register-ScheduledTask -TaskName $name -Action $action -Trigger @($atLogon, $fromNow) `
    -Settings $settings -Principal $principal -Force `
    -Description $what | Out-Null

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
"Log:   $Log"
