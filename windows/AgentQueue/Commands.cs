using System.Diagnostics;
using AgentQueue.Core.Shell;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Input;
using Windows.System;

namespace AgentQueue;

/// <summary>
/// Registers a command's keys from <see cref="AppCommands"/>, once, on the element that owns the command: the window's grid for Settings and
/// Close Window, each page's Refresh button for Refresh, the detail for Done. Accelerators are global to the window by default, so a key
/// works wherever the keyboard is, and a button's own accelerator shows in its tooltip.
/// </summary>
internal static class Commands
{
    // VK_OEM_COMMA: the VirtualKey enumeration has no name for it.
    private const VirtualKey OemComma = (VirtualKey)0xBC;

    /// <summary>
    /// Adds an accelerator for each of the command's keys. With <paramref name="run"/>, the key runs it (which records itself) and is handled when it says so; without
    /// one the element's own invoke pattern (a button's Click) runs.
    /// </summary>
    public static void Bind(UIElement element, AppCommand command, Func<bool>? run = null)
    {
        foreach (var shortcut in command.Shortcuts)
        {
            var accelerator = new KeyboardAccelerator
            {
                Key = shortcut.Key switch
                {
                    ShortcutKey.Comma => OemComma,
                    ShortcutKey.W => VirtualKey.W,
                    ShortcutKey.R => VirtualKey.R,
                    ShortcutKey.F5 => VirtualKey.F5,
                    ShortcutKey.Escape => VirtualKey.Escape,
                    _ => throw new InvalidOperationException($"{shortcut.Key} has no virtual key."),
                },
                Modifiers = shortcut.Control ? VirtualKeyModifiers.Control : VirtualKeyModifiers.None,
            };
            if (run is not null)
            {
                accelerator.Invoked += (_, args) => args.Handled = run();
            }
            element.KeyboardAccelerators.Add(accelerator);
        }
        if (command.Shortcuts.Count > 0) AutomationProperties.SetAcceleratorKey(element, command.Shortcuts[0].AcceleratorKey);
    }

    /// <summary>The file a test-hook build writes each command it runs to (<c>--command-log</c>), which the launch check waits on.</summary>
    public static string? LogPath { get; set; }

    /// <summary>Notes that a command ran. Only a test-hook build writes anything.</summary>
    [Conditional("TEST_HOOKS")]
    public static void Record(AppCommand command)
    {
        if (LogPath is { } path) File.AppendAllText(path, command.Id + "\n");
    }
}
