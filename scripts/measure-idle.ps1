#Requires -Version 7.2
<#
.SYNOPSIS
Measure two freshly extracted Windows packages over loopback only.
.DESCRIPTION
Without -Tray this runs the watchdog and background worker. -Tray also
shows two temporary test icons, without creating any startup entry.
Counters include kernel I/O (files, network and device operations).
CPU is a percentage of one logical core. Context switches are a lower
bound for threads seen at both ends, not physical CPU wakeups.
Use trusted Windows release archives. A successful run keeps report.json
under build/perf-<random> and discards the temporary test identities.
Accept only exit code 0 and a final report containing "finish".
#>
[CmdletBinding()]
param(
    [string] $ReleaseDir = (Join-Path $PSScriptRoot '../build/preview'),
    [ValidateRange(10, 900)] [int] $Seconds = 200,
    [ValidateRange(1, 512)] [int] $Files = 128,
    [switch] $Tray
)

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $false
if (!$IsWindows) { throw 'Requires Windows and its Win32 performance counters.' }
function Assert-LabEntry([string]$Path, [switch]$File) {
    $item = Get-Item -LiteralPath $Path -Force -ErrorAction Stop
    if ($item.FullName -ne $Path -or $item.PSIsContainer -eq [bool]$File -or
        ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw 'Unexpected path, file type or reparse point in the benchmark.'
    }
}

$root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).Path
$build = Join-Path $root 'build'
$runName = 'perf-' + [guid]::NewGuid().ToString('N')
$run = Join-Path $build $runName
$private = Join-Path $run 'instances'
Assert-LabEntry $root
if (Test-Path -LiteralPath $build) { Assert-LabEntry $build }
$source = (Resolve-Path -LiteralPath $ReleaseDir).Path
Assert-LabEntry $source
Assert-LabEntry (Join-Path $source 'manifest.json') -File
$manifest = Get-Content -LiteralPath (Join-Path $source 'manifest.json') -Raw | ConvertFrom-Json
if ($manifest.version -notmatch '^\d+\.\d+\.\d+(-rc\.\d+)?$') { throw 'Invalid package version.' }
$roles = @('server','client')
$instances = @{}
$observed = @{}
$report = [ordered]@{
    version = $manifest.version
    commit = $manifest.commit
    go = $manifest.go
    syncthing = $manifest.syncthing.version
    windows = [Environment]::OSVersion.Version.ToString()
    logicalProcessors = [Environment]::ProcessorCount
    begin = [DateTimeOffset]::Now.ToString('o')
    tray = [bool]$Tray
    retainedFiles = $Files
    hashes = @{}
    measurements = @()
    batchCounters = @()
    latencies = @()
}

function Assert-LabLocation([switch]$Create, [switch]$Deep, [switch]$Removed) {
    # Check each parent before descending. Never create through a junction,
    # reuse an old run, or enumerate other build outputs.
    if ($runName -cnotmatch '^perf-[0-9a-f]{32}$' -or $build -ne (Join-Path $root 'build') -or
        $run -ne (Join-Path $build $runName) -or $private -ne (Join-Path $run 'instances')) {
        throw 'Unexpected benchmark location.'
    }
    Assert-LabEntry $root
    if ($Create -and !(Test-Path -LiteralPath $build)) { $null = New-Item -ItemType Directory -Path $build }
    Assert-LabEntry $build
    if ($Create) { $null = New-Item -ItemType Directory -Path $run }
    Assert-LabEntry $run
    if ($Create) { $null = New-Item -ItemType Directory -Path $private }
    if ($Removed) {
        if (Test-Path -LiteralPath $private) { throw 'Temporary instance cleanup incomplete.' }
    } else {
        Assert-LabEntry $private
    }
    if ($Deep -and (Get-ChildItem -LiteralPath $run -Force -Recurse -Attributes ReparsePoint |
        Select-Object -First 1)) { throw 'Unexpected link in the temporary test tree.' }
}

function Assert-LabRole([string]$Role) {
    Assert-LabLocation
    $dir = Join-Path $private "sfa-$Role-windows-amd64"
    $state = $instances[$Role]
    if ($Role -notin $roles -or $state.dir -ne $dir -or $state.cli -ne (Join-Path $dir "$Role.exe") -or
        $state.gui -ne (Join-Path $dir 'SFA.exe')) { throw 'Refusing an unrelated installation.' }
    Assert-LabEntry $dir
    Assert-LabEntry $state.cli -File
    Assert-LabEntry $state.gui -File
    Assert-LabEntry (Join-Path $dir 'vendor')
    Assert-LabEntry (Join-Path $dir 'vendor/syncthing.exe') -File
    $config = Join-Path $dir 'state'
    if (Test-Path -LiteralPath $config) {
        Assert-LabEntry $config
        $session = Join-Path $config 'session.json'
        if (Test-Path -LiteralPath $session) { Assert-LabEntry $session -File }
    }
}

function Save-LabReport([switch]$Complete) {
    Assert-LabLocation -Deep -Removed:$Complete
    $dest = Join-Path $run 'report.json'
    if (Test-Path -LiteralPath $dest) { Assert-LabEntry $dest -File }
    $json = $report | ConvertTo-Json -Depth 6
    # Create a new file, never truncate through a pre-existing link.
    $tmp = Join-Path $run ('report-' + [guid]::NewGuid().ToString('N') + '.tmp')
    $file = [IO.File]::Open($tmp, [IO.FileMode]::CreateNew, [IO.FileAccess]::Write, [IO.FileShare]::None)
    try {
        $bytes = [Text.Encoding]::UTF8.GetBytes($json)
        $file.Write($bytes, 0, $bytes.Length)
    } finally { $file.Dispose() }
    Assert-LabLocation -Removed:$Complete
    Assert-LabEntry $tmp -File
    [IO.File]::Move($tmp, $dest, $true)
    Assert-LabEntry $dest -File
    if ([IO.File]::ReadAllText($dest) -cne $json) { throw 'Report verification failed.' }
}

function Remove-LabInstances {
    Assert-LabLocation -Deep
    $scope = (Resolve-Path -LiteralPath $private).Path
    if ($scope -ne $private) { throw 'Unexpected instance path. Keeping the test files.' }
    Remove-Item -LiteralPath $scope -Recurse -Force
}

function Get-LabStatus([string]$Role) {
    Assert-LabRole $Role
    $state = $instances[$Role]
    $json = & $state.cli status --json 2>$null
    if ($LASTEXITCODE -eq 0) { $json | ConvertFrom-Json }
}

function Wait-LabConnection([string]$Role, [switch]$Connected) {
    $timer = [Diagnostics.Stopwatch]::StartNew()
    while ($timer.Elapsed.TotalSeconds -lt 100) {
        if ($instances[$Role].main.HasExited) { throw "Test owner for $Role exited during startup." }
        $status = Get-LabStatus $Role
        if ($status -and $status.engine -eq 'ready' -and (!$Connected -or $status.devices[0].connected)) {
            if ($status.cleanup -or $status.mode -ne 'direct' -or $status.address -ne $address -or
                $status.role -ne $Role -or $status.runtime -ne 'desktop') { throw 'Unexpected test configuration.' }
            return $status
        }
        Start-Sleep -Milliseconds 500
    }
    throw "Timed out waiting for $Role."
}

function Register-LabProcess([string]$Key, [int]$ProcessId, [string]$Expected) {
    $p = Get-Process -Id $ProcessId
    if ($p.Path -ne $Expected -or !$Expected.StartsWith($private + '\',[StringComparison]::OrdinalIgnoreCase)) {
        throw "Unexpected test process $Key."
    }
    $observed[$Key] = $p
}

function Find-LabChild([int]$Parent, [string]$FileName) {
    $items = @(Get-CimInstance -ClassName Win32_Process -Filter "ParentProcessId=$Parent" -Property ProcessId,Name |
        Where-Object Name -EQ $FileName)
    if ($items.Count -ne 1) { throw "Expected one $FileName in this test family." }
    [int]$items[0].ProcessId
}

function Get-LabRawCounters([switch]$Threads) {
    $filter = ($observed.Values | ForEach-Object { 'IDProcess=' + $_.Id }) -join ' OR '
    if ($Threads) {
        Get-CimInstance -ClassName Win32_PerfRawData_PerfProc_Thread -Filter $filter -Property IDProcess,IDThread,ContextSwitchesPersec,Timestamp_Sys100NS |
            Group-Object -Property IDProcess -AsHashTable -AsString
    } else {
        $properties = @('IDProcess','PrivateBytes','WorkingSetPrivate','WorkingSet','PercentProcessorTime','Timestamp_Sys100NS',
            'IOReadOperationsPersec','IOWriteOperationsPersec','IOOtherOperationsPersec','IOReadBytesPersec','IOWriteBytesPersec')
        Get-CimInstance -ClassName Win32_PerfRawData_PerfProc_Process -Filter $filter -Property $properties |
            Group-Object -Property IDProcess -AsHashTable -AsString
    }
}

function Measure-LabIdle([string]$Phase) {
    Write-Host "Measuring $Phase for $Seconds seconds without requesting application status."
    $begin = Get-LabRawCounters
    $timer = [Diagnostics.Stopwatch]::StartNew()
    $threadsBefore = Get-LabRawCounters -Threads
    Start-Sleep -Seconds ([Math]::Max(0, $Seconds/2 - $timer.Elapsed.TotalSeconds))
    $middle = Get-LabRawCounters
    Start-Sleep -Seconds ([Math]::Max(0, $Seconds - $timer.Elapsed.TotalSeconds))
    $finish = Get-LabRawCounters
    $threadsAfter = Get-LabRawCounters -Threads
    foreach ($key in ($observed.Keys | Sort-Object)) {
        $p = $observed[$key]
        $id = [string]$p.Id
        if ($p.HasExited -or !$begin[$id] -or !$middle[$id] -or !$finish[$id]) { throw "Missing process $key." }
        $a, $m, $b = $begin[$id][0], $middle[$id][0], $finish[$id][0]
        $ticks = $b.Timestamp_Sys100NS - $a.Timestamp_Sys100NS
        if ($ticks -le 0) { throw 'Invalid counter duration.' }
        $threadBase = @{}
        foreach ($t in $threadsBefore[$id]) { $threadBase[[string]$t.IDThread] = $t }
        $rate = 0.0
        $stable = 0
        foreach ($t in $threadsAfter[$id]) {
            $prior = $threadBase[[string]$t.IDThread]
            if (!$prior -or $t.ContextSwitchesPersec -lt $prior.ContextSwitchesPersec) { continue }
            $duration = $t.Timestamp_Sys100NS - $prior.Timestamp_Sys100NS
            if ($duration -le 0) { continue }
            $stable++
            $rate += ($t.ContextSwitchesPersec - $prior.ContextSwitchesPersec) * 1e7 / $duration
        }
        if (!$stable) { throw "Thread counters unavailable for $key." }
        $reads = $b.IOReadOperationsPersec - $a.IOReadOperationsPersec
        $writes = $b.IOWriteOperationsPersec - $a.IOWriteOperationsPersec
        $other = $b.IOOtherOperationsPersec - $a.IOOtherOperationsPersec
        $row = [pscustomobject]@{
            phase = $Phase
            process = $key
            seconds = [math]::Round($ticks / 1e7, 2)
            cpuCorePct = [math]::Round(($b.PercentProcessorTime - $a.PercentProcessorTime) * 100.0 / $ticks, 4)
            privateResidentMiB = [math]::Round((($a.WorkingSetPrivate,$m.WorkingSetPrivate,$b.WorkingSetPrivate | Sort-Object)[1]) / 1MB, 2)
            privateCommitMiB = [math]::Round($b.PrivateBytes / 1MB, 2)
            workingSetMiB = [math]::Round($b.WorkingSet / 1MB, 2)
            reads = $reads
            writes = $writes
            other = $other
            readWriteKiB = [math]::Round((($b.IOReadBytesPersec - $a.IOReadBytesPersec) + ($b.IOWriteBytesPersec - $a.IOWriteBytesPersec)) / 1KB, 1)
            switchesPerSec = [math]::Round($rate,2)
            stableThreads = $stable
        }
        $report.measurements += $row
    }
    foreach ($role in $roles) {
        $status = Get-LabStatus $role
        if (!$status -or $status.pid -ne $observed["$role.worker"].Id -or $status.engine -ne 'ready' -or
            $status.mode -ne 'direct' -or $status.address -ne $address -or $status.devices.Count -ne 1 -or
            !$status.devices[0].connected -or $status.devices[0].pending -ne 0 -or $status.cleanup) {
            throw "Endpoint $role was not idle and connected."
        }
    }
    $report.measurements | Where-Object phase -EQ $Phase |
        Format-Table process,seconds,cpuCorePct,privateResidentMiB,reads,writes,other,switchesPerSec | Out-Host
    # Keep only phases whose final connection and queue state were verified.
    Save-LabReport
}

function Read-LabLog([string]$Path) {
    # The worker keeps the UTF-8 log open across appends and rotation.
    $f = [IO.File]::Open($Path,[IO.FileMode]::Open,[IO.FileAccess]::Read,([IO.FileShare]::ReadWrite -bor [IO.FileShare]::Delete))
    try {
        $reader = [IO.StreamReader]::new($f,[Text.Encoding]::UTF8)
        try { $reader.ReadToEnd() } finally { $reader.Dispose() }
    } finally { $f.Dispose() }
}

function Get-LabFirstQueue([string]$Drop, [object[]]$Events) {
    # QUEUED means a stable file was hashed and its delivery record created.
    # It includes the stability delay, not just the OS notification latency.
    $first = $Events | Where-Object stage -EQ 'QUEUED' | Select-Object -First 1
    $written = [IO.File]::GetLastWriteTimeUtc((Join-Path $Drop $first.file))
    $queued = ([DateTimeOffset]$first.time).UtcDateTime
    [math]::Round(($queued - $written).TotalSeconds, 2)
}

function Get-LabBatchCounters {
    # Two inexpensive process snapshots outside the timed section.
    # PeakWorkingSet64 spans process startup through this snapshot.
    $raw = @{}
    foreach ($key in $observed.Keys) {
        $p = $observed[$key]
        $p.Refresh()
        if ($p.HasExited) { throw "Test process exited during a batch: $key." }
        $raw[$key] = @{
            stamp = [Diagnostics.Stopwatch]::GetTimestamp()
            cpu = $p.TotalProcessorTime
            peak = $p.PeakWorkingSet64
        }
    }
    $raw
}

function Add-LabBatchCounters([string]$Label, [hashtable]$Before) {
    $after = Get-LabBatchCounters
    foreach ($key in ($observed.Keys | Sort-Object)) {
        $a = $Before[$key]
        $b = $after[$key]
        $duration = ($b.stamp - $a.stamp) / [double][Diagnostics.Stopwatch]::Frequency
        $cpu = ($b.cpu - $a.cpu).TotalSeconds
        if ($duration -le 0 -or $cpu -lt 0) { throw "Invalid batch counters for $key." }
        $report.batchCounters += [pscustomobject]@{
            batch = $Label
            process = $key
            seconds = [math]::Round($duration, 3)
            cpuMilliseconds = [math]::Round($cpu * 1000, 2)
            cpuCorePct = [math]::Round($cpu * 100.0 / $duration, 4)
            lifetimePeakWorkingSetBeforeMiB = [math]::Round($a.peak / 1MB, 2)
            lifetimePeakWorkingSetAfterMiB = [math]::Round($b.peak / 1MB, 2)
        }
    }
}

function Send-LabBatch([string]$Label, [int]$Count) {
    Assert-LabLocation -Deep
    $drop = Join-Path $instances.client.dir 'Drop'
    Assert-LabEntry $drop
    $archive = Join-Path $instances.server.dir 'Archive/benchmark'
    $log = Join-Path $instances.client.dir 'state/activity.log'
    $before = Get-LabBatchCounters
    $timer = [Diagnostics.Stopwatch]::StartNew()
    for ($i = 0; $i -lt $Count; $i++) {
        $name = "$Label-$i.bin"
        $payload = [Text.Encoding]::UTF8.GetBytes($name.PadRight(4096,'x'))
        $target = Join-Path $drop $name
        [IO.File]::WriteAllBytes("$target.part", $payload)
        [IO.File]::Move("$target.part", $target)
    }
    do {
        Start-Sleep -Milliseconds 250
        $lines = Read-LabLog $log
        $kept = [regex]::Matches($lines, '"stage":"KEEP".*?"file":"' + $Label + '-[0-9]+\.bin".*?\}\r?\n')
        if ($timer.Elapsed.TotalSeconds -gt 180) { throw "Timed out waiting for $Label." }
    } until ($kept.Count -eq $Count)
    $seconds = [math]::Round($timer.Elapsed.TotalSeconds, 2)
    Add-LabBatchCounters $Label $before
    $events = @((Read-LabLog $log) -split '\n' | Where-Object { $_.Trim().EndsWith('}') } | ConvertFrom-Json | Where-Object file -Like "$Label-*.bin")
    $ids = [Collections.Generic.HashSet[string]]::new()
    foreach ($i in 0..($Count-1)) {
        $name = "$Label-$i.bin"
        $item = @($events | Where-Object file -EQ $name)
        if (($item.stage -join ',') -ne 'QUEUED,ACK,KEEP' -or
            ($item.id | Sort-Object -Unique).Count -ne 1 -or
            $item[0].id -cnotmatch '^[a-f0-9]{64}$' -or !$ids.Add($item[0].id) -or
            [IO.File]::ReadAllText((Join-Path $archive $name)) -cne $name.PadRight(4096,'x') -or
            [IO.File]::ReadAllText((Join-Path $drop $name)) -cne $name.PadRight(4096,'x')) {
            throw "Receipt, source or archive mismatch for $name."
        }
    }
    $firstQueue = Get-LabFirstQueue $drop $events
    $report.latencies += [pscustomobject]@{
        batch = $Label
        files = $Count
        firstQueueSeconds = $firstQueue
        seconds = $seconds
    }
    Write-Host "$Label  $Count x 4 KiB, first QUEUED in $firstQueue s, final KEEP in $seconds s, archives verified."
}

function Get-LabFamily([string]$Role) {
    Assert-LabRole $Role
    $state = $instances[$Role]
    # Include a child created just before startup failed. Filter on the
    # exact executable paths in WMI, with no system-wide name scan.
    $paths = @($state.gui, $state.cli, (Join-Path $state.dir 'vendor/syncthing.exe'))
    $filter = ($paths | ForEach-Object { "ExecutablePath='" + $_.Replace('\','\\').Replace("'","\'") + "'" }) -join ' OR '
    foreach ($item in (Get-CimInstance -ClassName Win32_Process -Filter $filter -Property ProcessId,ExecutablePath)) {
        if ($item.ExecutablePath -notin $paths) { throw 'Unexpected executable in the test process query.' }
        $item
    }
}

function Close-LabTray([string]$Role) {
    Assert-LabRole $Role
    $state = $instances[$Role]
    $p = $state.main
    if ($p.HasExited) { return }
    if ($p.Path -ne $state.gui) { throw 'Unexpected tray process.' }
    # SFA uses a hidden top-level window. CloseMainWindow cannot see it.
    # Match installationFor in native_windows.go and verify its owning PID.
    $bytes = [Text.Encoding]::UTF8.GetBytes($state.gui.ToUpperInvariant())
    $tag = [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($bytes)).Substring(0,16).ToLowerInvariant()
    for ($i = 0; $i -lt 4 -and !$p.HasExited; $i++) {
        [SfaLabTray]::CloseOwned("SFA-$Role-$tag-tray", $p.Id)
        if ($p.WaitForExit(750)) { break }
    }
    if (!$p.HasExited) { throw "Test tray $Role did not close." }
}

function Invoke-LabStop([string]$Role) {
    Assert-LabRole $Role
    $state = $instances[$Role]
    $state.stop = Start-Process -FilePath $state.cli -ArgumentList 'stop' -WorkingDirectory $state.dir -WindowStyle Hidden -PassThru
    if (!$state.stop.WaitForExit(8000)) { throw "Test stop command for $Role timed out." }
    $state.stop.ExitCode
}

function Stop-LabRole([string]$Role) {
    $state = $instances[$Role]
    if (!$state.main) { return }
    $code = $null
    $timer = [Diagnostics.Stopwatch]::StartNew()
    try {
        for ($i = 0; $i -lt 8 -and $timer.Elapsed.TotalSeconds -lt 20; $i++) {
            $v = Get-LabStatus $Role
            $family = @(Get-LabFamily $Role)
            if (!$family.Count) { break }
            if ($v) {
                $owned = @($family | Where-Object { $_.ProcessId -eq $v.pid -and $_.ExecutablePath -eq $state.gui })
                if ($owned.Count -ne 1 -or $v.role -ne $Role -or $v.runtime -ne 'desktop' -or
                    ($observed["$Role.worker"] -and $v.pid -ne $observed["$Role.worker"].Id) -or
                    $v.mode -ne 'direct' -or $v.address -ne $address -or ($Tray -and $v.pid -eq $state.main.Id)) {
                    throw "Unverified $Role worker. No stop sent."
                }
                $code = Invoke-LabStop $Role
                if ($code -eq 0) { break }
            }
            Start-Sleep -Milliseconds 500
        }
    } finally {
        if ($Tray) { Close-LabTray $Role }
    }
    $watch = $observed["$Role.watch"]
    if ($watch -and !$watch.WaitForExit(10000)) { throw "Test watchdog for $Role did not exit." }
    if ($code -ne 0) { throw "No successful stop for $Role. Last exit code [$code]." }
}

function Stop-LabInstances {
    # A startup error in one role must not prevent the other from stopping.
    $errors = [Collections.Generic.List[string]]::new()
    foreach ($role in @('client','server')) {
        if (!$instances.ContainsKey($role) -or !$instances[$role].main) { continue }
        try { Stop-LabRole $role } catch { $errors.Add($_.Exception.Message) }
        try {
            # Startup can fail before watchdog discovery. Give any observed
            # descendants a short, bounded grace period without terminating them.
            for ($i = 0; $i -lt 8; $i++) {
                $remaining = @(Get-LabFamily $role)
                if (!$remaining.Count) { break }
                Start-Sleep -Milliseconds 250
            }
            if ($remaining.Count) { $errors.Add("Test processes still active for $role.") }
        } catch { $errors.Add($_.Exception.Message) }
    }
    foreach ($key in $observed.Keys) {
        if (!$observed[$key].HasExited) { $errors.Add("Still running: $key.") }
    }
    if ($errors.Count) { throw ($errors -join ' ') }
}

if ($Tray -and !('SfaLabTray' -as [type])) {
    Add-Type -TypeDefinition @"
using System;
using System.Runtime.InteropServices;
[assembly: DefaultDllImportSearchPaths(DllImportSearchPath.System32)]
public static class SfaLabTray {
    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    static extern IntPtr FindWindow(string name, string title);
    [DllImport("user32.dll")]
    static extern uint GetWindowThreadProcessId(IntPtr window, out uint process);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    static extern bool PostMessage(IntPtr window, uint message, UIntPtr w, IntPtr l);
    public static void CloseOwned(string name, uint pid) {
        IntPtr window = FindWindow(name, null);
        uint owner;
        if (window != IntPtr.Zero && GetWindowThreadProcessId(window, out owner) != 0 && owner == pid)
            PostMessage(window, 0x10, UIntPtr.Zero, IntPtr.Zero);
    }
}
"@
}

$incomplete = $true
try {
    Assert-LabLocation -Create
    foreach ($role in $roles) {
        $folder = "sfa-$role-windows-amd64"
        $zip = "$folder-v$($manifest.version).zip"
        $path = Join-Path $source $zip
        Assert-LabEntry $path -File
        $digest = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($digest -ne $manifest.packageSHA256.$zip) { throw "Invalid $role package hash." }
        $report.hashes[$role] = $digest
        Assert-LabLocation -Deep
        [IO.Compression.ZipFile]::ExtractToDirectory($path,$private)
        Assert-LabLocation -Deep
        $dir = Join-Path $private $folder
        $instances[$role] = @{ dir=$dir; cli=(Join-Path $dir "$role.exe"); gui=(Join-Path $dir 'SFA.exe') }
    }
    $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback,0)
    $listener.Start()
    $address = '127.0.0.1:' + $listener.LocalEndpoint.Port
    $listener.Stop()
    foreach ($role in $roles) {
        Assert-LabRole $role
        $state = $instances[$role]
        if ($role -eq 'server') {
            $null = & $state.cli setup --mode direct --address $address
        } else {
            $null = & $state.cli setup --invite $serverInvite
        }
        if ($LASTEXITCODE) { throw "Setup failed for $role." }
        $kind = if ($Tray) { 'tray' } else { 'watch' }
        $mode = if ($Tray) { '--login' } else { '--watch' }
        Assert-LabRole $role
        $state.main = Start-Process -FilePath $state.gui -ArgumentList $mode -WorkingDirectory $state.dir -WindowStyle Hidden -PassThru
        $observed["$role.$kind"] = $state.main
        # Start-Process may return before the loader publishes MainModule.
        # Never accept a different image, even during the startup grace period.
        for ($attempt = 0; $attempt -lt 30; $attempt++) {
            $state.main.Refresh()
            if ($state.main.HasExited) { throw "Test owner for $role exited before path verification." }
            $image = $state.main.Path
            if ($image) { break }
            Start-Sleep -Milliseconds 100
        }
        if ($image -ne $state.gui) { throw "Unexpected $role owner path." }

        $status = Wait-LabConnection $role
        $watch = $state.main.Id
        if ($Tray) {
            $watch = Find-LabChild $watch 'SFA.exe'
            Register-LabProcess "$role.watch" $watch $state.gui
        }
        $worker = Find-LabChild $watch 'SFA.exe'
        if ($worker -ne $status.pid) { throw "Unexpected $role worker PID." }
        Register-LabProcess "$role.worker" $worker $state.gui
        $engine = Find-LabChild $worker 'syncthing.exe'
        Register-LabProcess "$role.syncthing" $engine (Join-Path $state.dir 'vendor/syncthing.exe')
        if ($role -eq 'server') {
            $serverInvite = $status.invite
        } else {
            Assert-LabRole 'server'
            $null = & $instances.server.cli add $status.id benchmark
            if ($LASTEXITCODE) { throw 'Pairing failed.' }
        }
    }
    foreach ($role in $roles) {
        $status = Wait-LabConnection $role -Connected
        if ($status.pid -ne $observed["$role.worker"].Id) { throw "Test $role restarted." }
    }
    Write-Host 'Both temporary endpoints connected. Allowing startup to settle.'
    Start-Sleep -Seconds 15
    Measure-LabIdle 'empty'
    Send-LabBatch 'files' $Files
    Start-Sleep -Seconds 15
    Measure-LabIdle 'retained'
    Send-LabBatch 'afteridle' 1
    $expected = if ($Tray) { 8 } else { 6 }
    if ($observed.Count -ne $expected -or $report.measurements.Count -ne 2*$expected -or
        $report.batchCounters.Count -ne 2*$expected -or $report.latencies.Count -ne 2) {
        throw 'Incomplete benchmark results.'
    }
    $incomplete = $false
} finally {
    try { Stop-LabInstances } catch {
        if (!$incomplete) { throw }
        Write-Warning "Additional cleanup failure. $($_.Exception.Message)"
    }
    if ($incomplete) { Write-Warning "Incomplete run $runName. Keeping available test evidence." }
}
Save-LabReport
Remove-LabInstances
$report.finish = [DateTimeOffset]::Now.ToString('o')
Save-LabReport -Complete
Write-Host "Report saved to $run\report.json"
