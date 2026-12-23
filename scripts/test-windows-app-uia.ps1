# Reads the running app's Queue page the way a screen reader does, through UI Automation, and prints what it
# finds as JSON: each List with its name and the ListItems inside it, with their names and their place in the set.
# Run with Windows PowerShell (powershell.exe), whose .NET Framework ships the UI Automation client.
param([Parameter(Mandatory)][int]$ProcessId)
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
ConvertTo-Json -Depth 5 -Compress -InputObject @($lists)
