using System.Runtime.InteropServices;
using Microsoft.UI.Dispatching;
using Microsoft.UI.Xaml;

namespace AgentQueue;

public static class Program
{
    [DllImport("Microsoft.ui.xaml.dll")]
    private static extern void XamlCheckProcessRequirements();

    [STAThread]
    public static int Main()
    {
        var args = Environment.GetCommandLineArgs().Skip(1).ToList();
        // The installer's and the uninstaller's request to the running app: no window, no XAML, never the app itself, and silent, because a message box
        // would stop a silent install (ADR 0015).
        if (AgentQueue.Core.Shell.QuitCommand.IsCommand(args))
            return AgentQueue.Core.Shell.QuitCommand.TryParse(args, out var wait, out _) ? SingleInstance.RequestQuit(AgentQueue.Core.Shell.QuitCommand.Bounded(wait)) : AgentQueue.Core.Shell.QuitCommand.Usage;
        // The first launch becomes the app; a later one sends its request to it and ends. Twice around: an app that was quitting when this launch
        // looked has released the lock by the time the connection gave up, and this launch is then the app.
        for (var attempt = 0; ; attempt++)
        {
            try
            {
                if (SingleInstance.TryClaim()) break;
                if (SingleInstance.Forward(args) is { } status) return status;
            }
            catch (Exception error) when (error is UnauthorizedAccessException or IOException)
            {
                // Before any fault handler exists, a launch that cannot take its lock says why and ends.
                _ = NativeMessage.Show("Agent Queue", "Agent Queue could not start its single-instance guard: " + error.Message);
                return 1;
            }
            if (attempt == 1)
            {
                _ = NativeMessage.Show("Agent Queue", "Agent Queue is running but did not answer. Quit it from the notification area and start it again.");
                return 1;
            }
        }
        XamlCheckProcessRequirements();
        WinRT.ComWrappersSupport.InitializeComWrappers();
        Application.Start(parameters =>
        {
            SynchronizationContext.SetSynchronizationContext(new DispatcherQueueSynchronizationContext(DispatcherQueue.GetForCurrentThread()));
            _ = new App();
        });
        // Application.Start returns only once the app's own quit has stopped the helpers and asked it to exit. The process ends here, whatever thread is left, and the lock goes
        // with it; if this hangs, the quit's watchdog ends the process.
        Environment.Exit(0);
        return 0;
    }
}
