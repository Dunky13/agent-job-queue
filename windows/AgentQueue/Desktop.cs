using System.Diagnostics;
using Windows.ApplicationModel.DataTransfer;

namespace AgentQueue;

/// <summary>
/// Something a window asks of the rest of Windows, as the Mac's <c>QueueDesktopRequest</c>: open a file in its
/// default app or put text on the clipboard. Showing a file in Explorer joins them with the Phone access page, the only place
/// the Mac reveals one.
/// </summary>
internal interface IDesktop
{
    void Open(string path);
    void Copy(string text);

    /// <summary>Opens Settings > Apps > Startup, where the user turns an app's sign-in entry on and off. The one address the app opens, so nothing from the queue picks it.</summary>
    void OpenStartupApps();
}

internal sealed class ShellDesktop : IDesktop
{
    public void Open(string path)
    {
        // Only a log file that is there: a path from the queue is never handed to the shell as a program, a shortcut, a folder or
        // an address, whatever its status says.
        if (!string.Equals(Path.GetExtension(path), ".log", StringComparison.OrdinalIgnoreCase)) throw new InvalidOperationException($"{Path.GetFileName(path)} is not a log file.");
        if (!File.Exists(path)) throw new FileNotFoundException($"{path} is not there.", path);
        using var _ = Process.Start(new ProcessStartInfo(path) { UseShellExecute = true });
    }

    public void OpenStartupApps()
    {
        using var _ = Process.Start(new ProcessStartInfo(AgentQueue.Core.Shell.LoginWords.StartupAppsUri) { UseShellExecute = true });
    }

    public void Copy(string text)
    {
        var package = new DataPackage { RequestedOperation = DataPackageOperation.Copy };
        package.SetText(text);
        Clipboard.SetContent(package);
        // Without this the text goes with the app: Flush keeps it on the clipboard after the window closes.
        Clipboard.Flush();
    }
}

/// <summary>What the fixture runs use: it records the requests and starts nothing, so a capture never opens an app.</summary>
internal sealed class RecordingDesktop : IDesktop
{
    private readonly List<(int Count, TaskCompletionSource Done)> waiters = [];

    public List<(string Kind, string Value)> Requests { get; } = [];

    public void Open(string path) => Record("open", path);

    /// <summary>A sentence the next copy is refused with, as a busy clipboard refuses one; the launch check proves the page tells it.</summary>
    public string? RefuseCopy { get; set; }

    public void Copy(string text)
    {
        if (RefuseCopy is { } refusal)
        {
            RefuseCopy = null;
            throw new InvalidOperationException(refusal);
        }
        Record("copy", text);
    }

    public void OpenStartupApps() => Record("startup-apps", AgentQueue.Core.Shell.LoginWords.StartupAppsUri);

    /// <summary>Completes once this many requests have been recorded, so a check waits for the request and does not time it.</summary>
    public Task WhenAsync(int count)
    {
        if (Requests.Count >= count) return Task.CompletedTask;
        var done = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        waiters.Add((count, done));
        return done.Task;
    }

    private void Record(string kind, string value)
    {
        Requests.Add((kind, value));
        foreach (var waiter in waiters.Where(w => Requests.Count >= w.Count).ToList())
        {
            waiter.Done.TrySetResult();
            waiters.Remove(waiter);
        }
    }
}
