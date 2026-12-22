# Read-only Windows directory handle inspection. Reports holders; never stops processes.
[CmdletBinding()]
param(
  [Parameter(Mandatory = $true, Position = 0)]
  [string]$Path,
  [ValidateRange(0, 120)]
  [int]$WatchSeconds = 0
)

$ErrorActionPreference = "Stop"
$directory = [IO.Path]::GetFullPath($Path)
if (-not [IO.Directory]::Exists($directory)) {
  [Console]::Error.WriteLine("Directory not found: $directory")
  exit 1
}

Add-Type @'
using System;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;

public static class DirectoryLockHolders {
  [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
  private static extern SafeFileHandle CreateFile(
    string path, uint access, uint share, IntPtr security,
    uint disposition, uint attributes, IntPtr template);

  [DllImport("ntdll.dll")]
  private static extern int NtQueryInformationFile(
    SafeFileHandle handle, out IoStatusBlock status, IntPtr result, int length, int kind);

  [StructLayout(LayoutKind.Sequential)]
  private struct IoStatusBlock {
    public IntPtr Status;
    public IntPtr Information;
  }

  public static int[] Owners(string path) {
    using (var handle = CreateFile(path, 0x80, 7, IntPtr.Zero, 3, 0x02000000, IntPtr.Zero)) {
      if (handle.IsInvalid) {
        throw new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error());
      }
      IntPtr buffer = Marshal.AllocHGlobal(65536);
      try {
        IoStatusBlock status;
        int result = NtQueryInformationFile(handle, out status, buffer, 65536, 47);
        if (result != 0) {
          throw new System.ComponentModel.Win32Exception(result);
        }
        int count = Marshal.ReadInt32(buffer);
        var owners = new int[count];
        for (int i = 0; i < count; i++) {
          owners[i] = Marshal.ReadIntPtr(buffer, (i + 1) * IntPtr.Size).ToInt32();
        }
        return owners;
      } finally {
        Marshal.FreeHGlobal(buffer);
      }
    }
  }
}
'@

function Get-Holders([string]$Directory) {
  try {
    $ids = [DirectoryLockHolders]::Owners($Directory) |
      Where-Object { $_ -ne $PID } |
      Sort-Object -Unique
    return @($ids)
  } catch {
    Write-Output "Could not inspect handles for $Directory`: $($_.Exception.Message)"
    return @()
  }
}

function Write-Holders([int[]]$Ids) {
  if ($Ids.Count -eq 0) {
    Write-Output "No other process has an open handle to $directory."
    return
  }
  Write-Output "Processes holding an open handle to $directory (read-only inspection):"
  foreach ($id in $Ids) {
    $info = Get-CimInstance Win32_Process -Filter "ProcessId = $id" -ErrorAction SilentlyContinue
    if ($null -eq $info) {
      Write-Output "  PID $id (exited or unavailable)"
      continue
    }
    Write-Output "  PID $($info.ProcessId)  $($info.Name)"
    Write-Output "    Exe: $($info.ExecutablePath)"
    Write-Output "    Cmd: $($info.CommandLine)"
  }
  Write-Output "Verify the executable and command line before cleanup. Do not stop unrelated external services or reused PIDs."
}

$timer = [System.Diagnostics.Stopwatch]::StartNew()
$last = $null
$first = $true
while ($true) {
  if (-not [IO.Directory]::Exists($directory)) {
    Write-Output "Directory no longer exists: $directory"
    break
  }
  $holders = Get-Holders $directory
  $key = $holders -join ","
  if ($first -or $key -ne $last) {
    if ($WatchSeconds -gt 0) {
      Write-Output ("[{0:0.00}s]" -f ($timer.ElapsedMilliseconds / 1000))
    }
    Write-Holders $holders
    $last = $key
    $first = $false
  }
  if ($WatchSeconds -eq 0 -or $timer.Elapsed.TotalSeconds -ge $WatchSeconds) {
    break
  }
  Start-Sleep -Milliseconds 150
}
