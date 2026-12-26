# Reads the running app's Queue page the way a screen reader does, through UI Automation, and prints what it
# finds as JSON: each List with its name and the ListItems inside it, with their names and their place in the set.
# Run with Windows PowerShell (powershell.exe), whose .NET Framework ships the UI Automation client.
param([Parameter(Mandatory)][int]$ProcessId, [switch]$Meters)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes
$automation = [System.Windows.Automation.AutomationElement]
$window = $automation::FromHandle((Get-Process -Id $ProcessId).MainWindowHandle)
function Find-All($scope, $element, $type) {
  $element.FindAll($scope, (New-Object System.Windows.Automation.PropertyCondition($automation::ControlTypeProperty, $type)))
}
# PositionInSet and SizeOfSet have no managed constants; these are UIA_PositionInSetPropertyId and UIA_SizeOfSetPropertyId.
$position = [System.Windows.Automation.AutomationProperty]::LookupById(30152)
$size = [System.Windows.Automation.AutomationProperty]::LookupById(30153)
$lists = foreach ($list in (Find-All 'Descendants' $window ([System.Windows.Automation.ControlType]::List))) {
  [pscustomobject]@{
    name  = $list.Current.Name
    items = @(foreach ($item in (Find-All 'Children' $list ([System.Windows.Automation.ControlType]::ListItem))) {
      [pscustomobject]@{
        name     = $item.Current.Name
        type     = $item.Current.ControlType.ProgrammaticName
        invokable = (@($item.GetSupportedPatterns() | ForEach-Object { $_.ProgrammaticName }) -contains 'InvokePatternIdentifiers.Pattern')
        selectable = (@($item.GetSupportedPatterns() | ForEach-Object { $_.ProgrammaticName }) -contains 'SelectionItemPatternIdentifiers.Pattern')
        position = $item.GetCurrentPropertyValue($position)
        size     = $item.GetCurrentPropertyValue($size)
      }
    })
  }
}
if ($Meters) {
  # The System page's meters: progress bars with a name and the range value pattern (the used share, read-only, from 0 to 1), next to its lists.
  $bars = foreach ($bar in (Find-All 'Descendants' $window ([System.Windows.Automation.ControlType]::ProgressBar))) {
    $range = $bar.GetCurrentPattern([System.Windows.Automation.RangeValuePattern]::Pattern)
    [pscustomobject]@{
      name     = $bar.Current.Name
      value    = $range.Current.Value
      minimum  = $range.Current.Minimum
      maximum  = $range.Current.Maximum
      readOnly = $range.Current.IsReadOnly
    }
  }
  # What each list item holds in the control view (the view a screen reader walks): its children's names and types.
  $control = [System.Windows.Automation.Automation]::ControlViewCondition
  $withChildren = foreach ($list in @($lists)) {
    [pscustomobject]@{
      name  = $list.name
      items = @(foreach ($item in @($list.items)) {
        $element = Find-All 'Descendants' $window ([System.Windows.Automation.ControlType]::ListItem) | Where-Object { $_.Current.Name -eq $item.name } | Select-Object -First 1
        $kids = if ($element) { @($element.FindAll('Descendants', $control)) } else { @() }
        [pscustomobject]@{
          name = $item.name; type = $item.type; position = $item.position; size = $item.size
          children = @(foreach ($kid in $kids) { [pscustomobject]@{ name = $kid.Current.Name; type = $kid.Current.ControlType.ProgrammaticName } })
        }
      })
    }
  }
  ConvertTo-Json -Depth 8 -Compress -InputObject ([pscustomobject]@{ meters = @($bars); lists = @($withChildren) })
  exit 0
}
ConvertTo-Json -Depth 5 -Compress -InputObject @($lists)
