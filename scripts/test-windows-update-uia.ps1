# Presses a button of the running app, or waits for one, through UI Automation: the way a person reaches Check for Updates and Install on the About and updates page.
# Run with Windows PowerShell (powershell.exe), whose .NET Framework ships the UI Automation client. The name is a wildcard pattern, so a sentence with a middle dot or an
# ellipsis needs no non-ASCII characters on a command line.
param([Parameter(Mandatory)][int]$ProcessId, [Parameter(Mandatory)][string]$Name, [switch]$Invoke, [int]$Seconds = 60)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes
$automation = [System.Windows.Automation.AutomationElement]
$buttons = New-Object System.Windows.Automation.PropertyCondition($automation::ControlTypeProperty, [System.Windows.Automation.ControlType]::Button)
$deadline = (Get-Date).AddSeconds($Seconds)
$seen = @()
$texts = @()
while ($true) {
  $handle = (Get-Process -Id $ProcessId -ErrorAction Stop).MainWindowHandle
  if ($handle -ne [IntPtr]::Zero) {
    $window = $automation::FromHandle($handle)
    $found = @($window.FindAll('Descendants', $buttons) | Where-Object { $_.Current.Name -like $Name -and $_.Current.IsEnabled -and -not $_.Current.IsOffscreen })
    $seen = @($window.FindAll('Descendants', $buttons) | ForEach-Object { $_.Current.Name })
    $texts = @($window.FindAll('Descendants', (New-Object System.Windows.Automation.PropertyCondition($automation::ControlTypeProperty, [System.Windows.Automation.ControlType]::Text))) | ForEach-Object { $_.Current.Name } | Where-Object { $_ })
    if ($found.Count -ge 1) {
      if ($Invoke) { $found[0].GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern).Invoke() }
      Write-Output $found[0].Current.Name
      exit 0
    }
  }
  if ((Get-Date) -gt $deadline) { Write-Error "No usable button named '$Name' within $Seconds seconds. Buttons seen: $($seen -join ' | '). Text seen: $($texts -join ' | ')"; exit 1 }
  Start-Sleep -Milliseconds 250 # polling for a button, with a deadline
}
