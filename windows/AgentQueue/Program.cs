using System.Runtime.InteropServices;
using System.Security.Principal;
using AgentQueue.Tray;
using Microsoft.UI.Dispatching;
using Microsoft.UI.Xaml;

namespace AgentQueue;

/// <summary>
/// Holds the lock that keeps one app per user, across sessions: the names are in the <c>Global\</c> namespace and
/// carry the user's SID. It is taken before the XAML runtime starts, so a second launch never loads it.
/// </summary>
internal static class SingleInstance
{
    public static Mutex? Mutex { get; private set; }
    public static EventWaitHandle? ShowRequested { get; private set; }

    /// <summary>True for the first app of this user; false when another is running.</summary>
    public static bool TryClaim()
    {
        var user = WindowsIdentity.GetCurrent().User!.Value;
        Mutex = new Mutex(initiallyOwned: true, $@"Global\AgentQueue.Instance.{user}", out var first);
        ShowRequested = new EventWaitHandle(false, EventResetMode.AutoReset, $@"Global\AgentQueue.ShowWindow.{user}");
        return first;
    }
}

public static class Program
{
    [DllImport("Microsoft.ui.xaml.dll")]
    private static extern void XamlCheckProcessRequirements();

    [STAThread]
    public static void Main()
    {
        if (!SingleInstance.TryClaim())
        {
            // The running app comes to the front: this process is the foreground one, so it may hand the right over.
            _ = NativeMethods.AllowSetForegroundWindow(-1);
            _ = SingleInstance.ShowRequested!.Set();
            return;
        }
        XamlCheckProcessRequirements();
        WinRT.ComWrappersSupport.InitializeComWrappers();
        Application.Start(parameters =>
        {
            SynchronizationContext.SetSynchronizationContext(new DispatcherQueueSynchronizationContext(DispatcherQueue.GetForCurrentThread()));
            _ = new App();
        });
    }
}
