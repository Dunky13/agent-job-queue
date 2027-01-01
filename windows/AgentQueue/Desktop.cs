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

    /// <summary>Opens the prefilled issue form in the browser: this project's new-issue page and no other address.</summary>
    void OpenIssueForm(Uri form);

    /// <summary>Opens Settings > Apps > Startup, where the user turns an app's sign-in entry on and off. The one address the app opens, so nothing from the queue picks it.</summary>
    void OpenStartupApps();

    /// <summary>
    /// Shows the phone-access certificate in File Explorer with the file selected, as the Mac's Show in Finder does. Only the certificate Go makes for this account, in its place (<see cref="AgentQueue.Core.Shell.CertificatePath"/>); any other path is refused.
    /// </summary>
    void Reveal(string path);

    /// <summary>
    /// Shows one of the installed programs in File Explorer, the file selected, or its folder when the file is gone (the usual reason it is named): only
    /// <c>AgentQueue.exe</c>, <c>agent-heavy.exe</c> or <c>agent-remote.exe</c> in the folder this app runs from (<see cref="AgentQueue.Core.Shell.InstalledProgram"/>); any other path is refused.
    /// </summary>
    void RevealProgram(string path);

    /// <summary>Opens the phone address in the browser. Only an <c>https</c> address: nothing else is handed to the shell.</summary>
    void OpenAddress(string url);

    /// <summary>Opens one of the Windows Settings pages the app links to (<see cref="AgentQueue.Core.Shell.SettingsLink"/>), which are fixed addresses.</summary>
    void OpenSettings(AgentQueue.Core.Shell.SettingsLink link);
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

    public void OpenIssueForm(Uri form)
    {
        if (!form.AbsoluteUri.StartsWith(AgentQueue.Core.Shell.ProblemReport.IssuesUrl + "?", StringComparison.Ordinal)) throw new InvalidOperationException("Only this project's issue form is opened.");
        using var _ = Process.Start(new ProcessStartInfo(form.AbsoluteUri) { UseShellExecute = true });
    }

    public void OpenStartupApps()
    {
        using var _ = Process.Start(new ProcessStartInfo(AgentQueue.Core.Shell.LoginWords.StartupAppsUri) { UseShellExecute = true });
    }

    public void Reveal(string path)
    {
        // Only the certificate Go makes for this account, in its place, on a disk of this computer: not another file called root.crt, a network path, or a mapped network drive.
        var local = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData);
        if (!AgentQueue.Core.Shell.CertificatePath.IsTheCertificate(path, local) || new DriveInfo(Path.GetPathRoot(path)!).DriveType == DriveType.Network)
            throw new InvalidOperationException($"{Path.GetFileName(path)} is not this account's phone-access certificate.");
        // What is shown is the path the app computed, never the string it was given: it matched, but not necessarily letter for letter.
        path = AgentQueue.Core.Shell.CertificatePath.Expected(local);
        if (!File.Exists(path)) throw new FileNotFoundException($"{path} is not there.", path);
        // explorer.exe from the Windows directory, never found through the search path; /select, names the file to highlight in its folder.
        var explorer = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.Windows), "explorer.exe");
        // Through the shell, which never lets the child inherit a handle of this app, and so takes no part in the launch gate; it is the full path of explorer.exe all the same.
        using var _ = Process.Start(new ProcessStartInfo(explorer) { UseShellExecute = true, Arguments = "/select,\"" + path + "\"" });
    }

    public void RevealProgram(string path)
    {
        var directory = AppContext.BaseDirectory;
        var program = AgentQueue.Core.Shell.InstalledProgram.Expected(path, directory)
            ?? throw new InvalidOperationException($"{Path.GetFileName(path)} is not one of the programs Agent Queue installs.");
        // explorer.exe from the Windows directory, never found through the search path. A missing program is why the person is here, so its folder opens instead.
        var explorer = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.Windows), "explorer.exe");
        var arguments = File.Exists(program) ? "/select,\"" + program + "\"" : "\"" + Path.TrimEndingDirectorySeparator(Path.GetFullPath(directory)) + "\"";
        // Through the shell, as Reveal's: a direct start can hand Explorer the handles of whatever started this app.
        using var _ = Process.Start(new ProcessStartInfo(explorer) { UseShellExecute = true, Arguments = arguments });
    }

    public void OpenAddress(string url)
    {
        if (!Uri.TryCreate(url, UriKind.Absolute, out var address) || address.Scheme != Uri.UriSchemeHttps || address.Host.Length == 0)
            throw new InvalidOperationException("Only an https address is opened.");
        using var _ = Process.Start(new ProcessStartInfo(address.AbsoluteUri) { UseShellExecute = true });
    }

    public void OpenSettings(AgentQueue.Core.Shell.SettingsLink link)
    {
        using var _ = Process.Start(new ProcessStartInfo(AgentQueue.Core.Shell.PermissionsWords.Uri(link)) { UseShellExecute = true });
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

    public void OpenIssueForm(Uri form) => Record("issue", form.AbsoluteUri);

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

    /// <summary>A sentence the next request to show a file, open an address or open a Settings page is refused with, as Windows refuses one; the launch check proves the page tells it.</summary>
    public string? RefuseNext { get; set; }

    private void Refuse()
    {
        if (RefuseNext is not { } refusal) return;
        RefuseNext = null;
        throw new InvalidOperationException(refusal);
    }

    public void Reveal(string path)
    {
        Refuse();
        Record("reveal", path);
    }

    public void RevealProgram(string path)
    {
        Refuse();
        Record("reveal-program", path);
    }

    public void OpenAddress(string url)
    {
        Refuse();
        Record("open-address", url);
    }

    public void OpenSettings(AgentQueue.Core.Shell.SettingsLink link)
    {
        Refuse();
        Record("settings", AgentQueue.Core.Shell.PermissionsWords.Uri(link));
    }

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
