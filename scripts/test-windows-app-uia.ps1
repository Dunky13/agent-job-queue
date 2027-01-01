# Reads the running app's Queue page the way a screen reader does, through UI Automation, and prints what it
# finds as JSON: each List with its name and the ListItems inside it, with their names and their place in the set.
# Run with Windows PowerShell (powershell.exe), whose .NET Framework ships the UI Automation client.
param([Parameter(Mandatory)][int]$ProcessId, [switch]$Meters, [switch]$Controls, [switch]$Dialog, [switch]$Selected, [switch]$Accelerators, [string]$Focus = '', [switch]$Flyout, [string]$Invoke = '')
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes
$automation = [System.Windows.Automation.AutomationElement]
if ($Dialog) {
  # A message box of that process (a launch that was refused says why in one): waits for it to open, on UI Automation's window-opened event,
  # prints its title and text, and presses OK, which ends the launch.
  Add-Type -ReferencedAssemblies UIAutomationClient, UIAutomationTypes, WindowsBase -TypeDefinition @'
using System;
using System.Threading;
using System.Windows.Automation;
public static class DialogWaiter {
  public static AutomationElement Wait(int processId, int seconds) {
    Condition condition = new AndCondition(
      new PropertyCondition(AutomationElement.ProcessIdProperty, processId),
      new PropertyCondition(AutomationElement.ClassNameProperty, "#32770"));
    ManualResetEvent opened = new ManualResetEvent(false);
    AutomationEventHandler handler = delegate(object sender, AutomationEventArgs args) { opened.Set(); };
    Automation.AddAutomationEventHandler(WindowPattern.WindowOpenedEvent, AutomationElement.RootElement, TreeScope.Children, handler);
    try {
      DateTime deadline = DateTime.UtcNow.AddSeconds(seconds);
      while (true) {
        AutomationElement found = AutomationElement.RootElement.FindFirst(TreeScope.Children, condition);
        if (found != null) return found;
        double left = (deadline - DateTime.UtcNow).TotalMilliseconds;
        if (left <= 0) throw new TimeoutException("no message box opened within " + seconds + " seconds");
        opened.WaitOne((int)left); // the handler is registered before the first look, so a window that opened since is not missed
        opened.Reset();
      }
    } finally { Automation.RemoveAutomationEventHandler(WindowPattern.WindowOpenedEvent, AutomationElement.RootElement, handler); }
  }
}
'@
  $box = [DialogWaiter]::Wait($ProcessId, 30)
  $text = foreach ($label in $box.FindAll('Descendants', (New-Object System.Windows.Automation.PropertyCondition($automation::ControlTypeProperty, [System.Windows.Automation.ControlType]::Text)))) { $label.Current.Name }
  $caption = $box.Current.Name
  $ok = $box.FindFirst('Descendants', (New-Object System.Windows.Automation.PropertyCondition($automation::ControlTypeProperty, [System.Windows.Automation.ControlType]::Button)))
  $ok.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern).Invoke()
  ConvertTo-Json -Compress -InputObject ([pscustomobject]@{ title = $caption; text = (@($text) -join "`n") })
  exit 0
}
if ($Flyout) {
  # The app's flyouts as a screen reader meets them: every top-level window of the process other than the main window (the quick panel, the icon menu's host and the
  # popup its menu is drawn in), each with the controls in its control view (name, type, whether it can be used, whether it holds the keyboard, where it is), and the element
  # that holds the keyboard on the desktop.
  # An element that is not on screen has an infinite rectangle: it is -1 here, not a number a cast refuses.
  function Px($value) { if ([double]::IsInfinity($value) -or [double]::IsNaN($value)) { -1 } else { [int]$value } }
  $own = New-Object System.Windows.Automation.PropertyCondition($automation::ProcessIdProperty, $ProcessId)
  $tops = foreach ($top in $automation::RootElement.FindAll('Children', $own)) {
    if ($top.Current.Name -like '* - Agent Queue') { continue }
    $items = foreach ($element in $top.FindAll('Descendants', [System.Windows.Automation.Automation]::ControlViewCondition)) {
      $box = $element.Current.BoundingRectangle
      [pscustomobject]@{ name = $element.Current.Name; type = $element.Current.ControlType.ProgrammaticName; enabled = $element.Current.IsEnabled; focused = $element.Current.HasKeyboardFocus; x = (Px $box.X); y = (Px $box.Y); width = (Px $box.Width); height = (Px $box.Height) }
    }
    $frame = $top.Current.BoundingRectangle
    [pscustomobject]@{ window = $top.Current.Name; handle = $top.Current.NativeWindowHandle; offscreen = $top.Current.IsOffscreen; x = (Px $frame.X); y = (Px $frame.Y); width = (Px $frame.Width); height = (Px $frame.Height); items = @($items) }
  }
  $focused = $automation::FocusedElement
  ConvertTo-Json -Depth 6 -Compress -InputObject ([pscustomobject]@{ windows = @($tops); focused = [pscustomobject]@{ name = $focused.Current.Name; type = $focused.Current.ControlType.ProgrammaticName; processId = $focused.Current.ProcessId } })
  exit 0
}
if ($Invoke) {
  # Invokes the named control of one of the app's flyouts through UI Automation's Invoke pattern, as a screen reader's "activate" does.
  $own = New-Object System.Windows.Automation.PropertyCondition($automation::ProcessIdProperty, $ProcessId)
  foreach ($top in $automation::RootElement.FindAll('Children', $own)) {
    if ($top.Current.Name -like '* - Agent Queue') { continue }
    $named = New-Object System.Windows.Automation.PropertyCondition($automation::NameProperty, $Invoke)
    $target = $top.FindFirst('Descendants', $named)
    if ($null -eq $target) { continue }
    $target.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern).Invoke()
    ConvertTo-Json -Compress -InputObject ([pscustomobject]@{ invoked = $Invoke })
    exit 0
  }
  throw "no flyout has a control named '$Invoke'."
}
$window = $automation::FromHandle((Get-Process -Id $ProcessId).MainWindowHandle)
if ($Selected) {
  # The sidebar's selected page and whatever else is selected, by name: the page a request or a command put the window on.
  $chosen = $window.FindAll('Descendants', (New-Object System.Windows.Automation.PropertyCondition([System.Windows.Automation.SelectionItemPattern]::IsSelectedProperty, $true)))
  ConvertTo-Json -Compress -InputObject @(foreach ($element in $chosen) { $element.Current.Name })
  exit 0
}
if ($Accelerators) {
  # What a screen reader is told about the keys of each button: its name and its accelerator key.
  $button = New-Object System.Windows.Automation.PropertyCondition($automation::ControlTypeProperty, [System.Windows.Automation.ControlType]::Button)
  ConvertTo-Json -Compress -InputObject @(foreach ($element in $window.FindAll('Descendants', $button)) { [pscustomobject]@{ name = $element.Current.Name; acceleratorKey = $element.Current.AcceleratorKey } })
  exit 0
}
function Find-All($scope, $element, $type) {
  $element.FindAll($scope, (New-Object System.Windows.Automation.PropertyCondition($automation::ControlTypeProperty, $type)))
}
# PositionInSet and SizeOfSet have no managed constants; these are UIA_PositionInSetPropertyId and UIA_SizeOfSetPropertyId.
$position = [System.Windows.Automation.AutomationProperty]::LookupById(30152)
$size = [System.Windows.Automation.AutomationProperty]::LookupById(30153)
if ($Focus) {
  # Puts the keyboard on the named control, as Tab or a screen reader's cursor does, so a real key press that follows reaches it.
  $target = $window.FindAll('Descendants', [System.Windows.Automation.Automation]::ControlViewCondition) | Where-Object { $_.Current.Name -eq $Focus -and $_.Current.IsKeyboardFocusable } | Select-Object -First 1
  if ($null -eq $target) { throw "UI Automation has no keyboard-focusable control named '$Focus'." }
  $target.SetFocus()
  # Where it is on screen, for a case that clicks it with the mouse.
  $box = $target.Current.BoundingRectangle
  ConvertTo-Json -Compress -InputObject ([pscustomobject]@{ name = $Focus; focused = $target.Current.HasKeyboardFocus; x = $box.X; y = $box.Y; width = $box.Width; height = $box.Height })
  exit 0
}
if ($Controls) {
  # The settings pages' controls as a screen reader meets them in the control view: menus, number boxes, the switch and buttons, each with its name, its
  # state and (where it has one) its toggle state, range or value, and its status, which says why its data is not valid. (The managed client has no
  # IsDataValidForForm property to read; the page's own proof reads that one in-process.)
  $control = [System.Windows.Automation.Automation]::ControlViewCondition
  $found = foreach ($element in $window.FindAll('Descendants', $control)) {
    $type = $element.Current.ControlType.ProgrammaticName
    if ($type -notin 'ControlType.ComboBox', 'ControlType.Spinner', 'ControlType.Button', 'ControlType.Edit') { continue }
    $patterns = @($element.GetSupportedPatterns() | ForEach-Object { $_.ProgrammaticName })
    $info = [ordered]@{ name = $element.Current.Name; type = $type; enabled = $element.Current.IsEnabled; status = $element.Current.ItemStatus; help = $element.Current.HelpText; focused = $element.Current.HasKeyboardFocus; toggle = $null; minimum = $null; maximum = $null; value = $null }
    if ($patterns -contains 'TogglePatternIdentifiers.Pattern') { $info.toggle = $element.GetCurrentPattern([System.Windows.Automation.TogglePattern]::Pattern).Current.ToggleState.ToString() }
    if ($patterns -contains 'RangeValuePatternIdentifiers.Pattern') {
      $range = $element.GetCurrentPattern([System.Windows.Automation.RangeValuePattern]::Pattern).Current
      $info.minimum = $range.Minimum; $info.maximum = $range.Maximum; $info.value = $range.Value
    } elseif ($patterns -contains 'ValuePatternIdentifiers.Pattern') {
      $info.value = $element.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern).Current.Value
    }
    [pscustomobject]$info
  }
  ConvertTo-Json -Depth 4 -Compress -InputObject @($found)
  exit 0
}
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
