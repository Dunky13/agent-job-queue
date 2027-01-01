#if TEST_HOOKS
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Flyouts;

internal sealed partial class TrayMenuHost
{
    private TaskCompletionSource? openedSignal, closedSignal;

    internal int Opens { get; private set; }

    /// <summary>Completes when the next menu has opened, on the flyout's own event.</summary>
    internal Task ExpectOpened()
    {
        openedSignal = new(TaskCreationOptions.RunContinuationsAsynchronously);
        return openedSignal.Task;
    }

    /// <summary>Completes when the next menu has closed and what it chose has been run.</summary>
    internal Task ExpectClosed()
    {
        closedSignal = new(TaskCreationOptions.RunContinuationsAsynchronously);
        return closedSignal.Task;
    }

    /// <summary>Whether the last menu closed because another window took the activation.</summary>
    internal bool LastLostActivation => lostActivation;

    internal IntPtr Handle => handle;

    /// <summary>The open menu's rows as a person reads them: the text, the key it shows and whether it can be chosen, or a separator.</summary>
    internal IReadOnlyList<string> Rows => flyout is null ? [] : [.. flyout.Items.Select(item => item switch
    {
        MenuFlyoutItem entry => $"{entry.Text}|{entry.KeyboardAcceleratorTextOverride}|{(entry.IsEnabled ? "enabled" : "disabled")}",
        _ => "-",
    })];

    /// <summary>Chooses a row as UI Automation's Invoke does.</summary>
    internal void Choose(string text) =>
        new Microsoft.UI.Xaml.Automation.Peers.MenuFlyoutItemAutomationPeer(flyout!.Items.OfType<MenuFlyoutItem>().First(i => i.Text == text)).Invoke();
}
#endif
