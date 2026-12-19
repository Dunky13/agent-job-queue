using System.Runtime.InteropServices;
using AgentQueue.Tray;
using Microsoft.UI.Dispatching;
using Microsoft.UI.Xaml;

namespace AgentQueue;

/// <summary>
/// Keeps one app per user, across sessions. The lock is an exclusively opened file in the user's own profile
/// (<c>%LOCALAPPDATA%</c>), which no other user can create, hold or squat, and which the system releases if the app
/// dies. It is taken before the XAML runtime starts, so a second launch never loads it. A second launch asks the
/// first to show its window by writing a request file the first watches, after granting it the foreground.
/// </summary>
internal static class SingleInstance
{
    private static FileStream? held;
    private static FileSystemWatcher? watcher;

    private static string StateDirectory => Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "AgentQueue", "app");
    private static string LockPath => Path.Combine(StateDirectory, "instance.lock");
    private static string ProcessPath => Path.Combine(StateDirectory, "instance.pid");
    private const string ShowRequestName = "show-request";

    /// <summary>True for the first app of this user; false when another is running.</summary>
    public static bool TryClaim()
    {
        Directory.CreateDirectory(StateDirectory);
        try
        {
            held = new FileStream(LockPath, FileMode.OpenOrCreate, FileAccess.ReadWrite, FileShare.None);
        }
        catch (IOException)
        {
            return false; // another app of this user holds it
        }
        File.WriteAllText(ProcessPath, Environment.ProcessId.ToString(System.Globalization.CultureInfo.InvariantCulture));
        return true;
    }

    /// <summary>Lets the running app take the foreground and asks it to show its window.</summary>
    public static void AskFirstToShow()
    {
        if (int.TryParse(File.ReadAllText(ProcessPath), System.Globalization.NumberStyles.None, System.Globalization.CultureInfo.InvariantCulture, out var pid))
            _ = NativeMethods.AllowSetForegroundWindow(pid); // only the running app, not every process
        File.WriteAllText(Path.Combine(StateDirectory, ShowRequestName), "");
    }

    /// <summary>Calls <paramref name="show"/> whenever a later launch asks for the window.</summary>
    public static void Watch(Action show)
    {
        watcher = new FileSystemWatcher(StateDirectory, ShowRequestName) { NotifyFilter = NotifyFilters.FileName | NotifyFilters.LastWrite };
        FileSystemEventHandler handler = (_, _) =>
        {
            try { File.Delete(Path.Combine(StateDirectory, ShowRequestName)); }
            catch (IOException) { /* a second request is already being handled */ }
            show();
        };
        watcher.Created += handler;
        watcher.Changed += handler;
        watcher.EnableRaisingEvents = true;
    }

    public static void Release()
    {
        watcher?.Dispose();
        held?.Dispose();
    }
}

public static class Program
{
    [DllImport("Microsoft.ui.xaml.dll")]
    private static extern void XamlCheckProcessRequirements();

    [STAThread]
    public static void Main()
    {
        try
        {
            if (!SingleInstance.TryClaim())
            {
                SingleInstance.AskFirstToShow();
                return;
            }
        }
        catch (Exception error) when (error is UnauthorizedAccessException or IOException)
        {
            // Before any fault handler exists, a launch that cannot take its lock says why and ends.
            _ = NativeMessage.Show("Agent Queue", "Agent Queue could not claim its single-instance lock: " + error.Message);
            Environment.Exit(1);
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
