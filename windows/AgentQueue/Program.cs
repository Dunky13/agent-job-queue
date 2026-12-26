using System.Runtime.InteropServices;
using AgentQueue.Tray;
using Microsoft.UI.Dispatching;
using Microsoft.UI.Xaml;

namespace AgentQueue;

/// <summary>
/// Keeps one app per user, across sessions. The lock is an exclusively opened file in the user's own profile
/// (<c>%LOCALAPPDATA%</c>), which no other user can create, hold or squat, and which the system releases if the app
/// dies. It is taken before the XAML runtime starts, so a second launch never loads it. The running app writes its
/// process and session ids into the locked file itself, so there is no moment when the lock exists without them.
/// A second launch in the same session grants the running app the foreground and writes a request file it watches;
/// one from another session cannot show a window there, so it says so and ends.
/// </summary>
internal static class SingleInstance
{
    private const int SharingViolation = 0x20; // the low word of the HRESULT for ERROR_SHARING_VIOLATION
    private static FileStream? held;
    private static FileSystemWatcher? watcher;

    private static string StateDirectory => Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "AgentQueue", "app");
    private static string LockPath => Path.Combine(StateDirectory, "instance.lock");
    private const string ShowRequestName = "show-request";

    /// <summary>True for the first app of this user; false when another is running. Only a sharing violation means "held".</summary>
    public static bool TryClaim()
    {
        Directory.CreateDirectory(StateDirectory);
        try
        {
            // Others may read it (to learn who holds it) but not write it or take the lock.
            held = new FileStream(LockPath, FileMode.OpenOrCreate, FileAccess.ReadWrite, FileShare.Read);
        }
        catch (IOException error) when ((error.HResult & 0xFFFF) == SharingViolation)
        {
            return false;
        }
        var identity = System.Text.Encoding.UTF8.GetBytes($"{Environment.ProcessId} {System.Diagnostics.Process.GetCurrentProcess().SessionId}");
        held.SetLength(0);
        held.Write(identity);
        held.Flush();
        return true;
    }

    /// <summary>
    /// Tells a second launch what to do about the running app: show its window (same session, and the running app may
    /// take the foreground), or say it runs in another session of this account.
    /// </summary>
    public static void AskFirstToShow()
    {
        using var reader = new FileStream(LockPath, FileMode.Open, FileAccess.Read, FileShare.ReadWrite);
        var fields = new StreamReader(reader).ReadToEnd().Split(' ');
        if (fields.Length == 2 && int.TryParse(fields[0], System.Globalization.NumberStyles.None, System.Globalization.CultureInfo.InvariantCulture, out var pid)
            && int.TryParse(fields[1], System.Globalization.NumberStyles.None, System.Globalization.CultureInfo.InvariantCulture, out var session))
        {
            if (session != System.Diagnostics.Process.GetCurrentProcess().SessionId)
            {
                _ = NativeMessage.Show("Agent Queue", "Agent Queue is already running for this Windows account in another sign-in session. Use it there, or sign out of that session to start it here.");
                return;
            }
            _ = NativeMethods.AllowSetForegroundWindow(pid); // only the running app, not every process
        }
        try
        {
            File.WriteAllText(Path.Combine(StateDirectory, ShowRequestName), "");
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            // The running app is there; it is only this request that could not be left for it, which is not a lock problem.
            _ = NativeMessage.Show("Agent Queue", "Agent Queue is already running, but this launch could not ask it to show its window: " + error.Message);
        }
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
                // A sign-in launch finding the app running has nothing to show or to wake: the person did not ask for the window.
                if (!Environment.GetCommandLineArgs().Skip(1).Contains(StartupOptions.BackgroundFlag)) SingleInstance.AskFirstToShow();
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
