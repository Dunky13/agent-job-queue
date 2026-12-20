using System.Diagnostics;
using Windows.ApplicationModel.DataTransfer;

namespace AgentQueue;

/// <summary>
/// Something a window asks of the rest of Windows, as the Mac's <c>QueueDesktopRequest</c>: open a file in its
/// default app, show it selected in Explorer, or put text on the clipboard.
/// </summary>
internal interface IDesktop
{
    void Open(string path);
    void Reveal(string path);
    void Copy(string text);
}

internal sealed class ShellDesktop : IDesktop
{
    public void Open(string path)
    {
        using var _ = Process.Start(new ProcessStartInfo(path) { UseShellExecute = true });
    }

    public void Reveal(string path)
    {
        // Explorer selects the file when it is there; with a missing file it shows the folder, and with neither it opens nothing.
        var target = File.Exists(path) || Directory.Exists(path) ? path : null;
        var folder = Path.GetDirectoryName(path);
        var arguments = target is not null ? $"/select,\"{target}\"" : folder is not null && Directory.Exists(folder) ? $"\"{folder}\"" : null;
        if (arguments is null) return;
        using var _ = Process.Start(new ProcessStartInfo("explorer.exe", arguments) { UseShellExecute = false });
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

    public void Reveal(string path) => Record("reveal", path);

    public void Copy(string text) => Record("copy", text);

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
