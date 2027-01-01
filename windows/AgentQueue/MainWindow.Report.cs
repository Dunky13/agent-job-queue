using System.Runtime.InteropServices;
using System.Text;
using AgentQueue.Core.Shell;
using AgentQueue.Pages;
using Microsoft.UI.Xaml.Controls;
using Microsoft.Win32;

namespace AgentQueue;

public sealed partial class MainWindow
{
    private bool crashLooked, startupSettled, leaving;

    /// <summary>A quit has begun: a crash not yet asked about stays unseen, for the next start.</summary>
    internal void StopAsking() => leaving = true;

    // What the app and the computer are; the model is the maker's and the machine's, never the computer's name.
    private static ProblemReport Here()
    {
        string Bios(string value) =>
            Registry.GetValue(@"HKEY_LOCAL_MACHINE\HARDWARE\DESCRIPTION\System\BIOS", value, null) as string ?? "";
        return new ProblemReport(AppBuild.Version, AppBuild.Number.ToString(System.Globalization.CultureInfo.InvariantCulture),
            $"{RuntimeInformation.OSDescription} ({RuntimeInformation.OSArchitecture})", ProblemReport.Clean($"{Bios("SystemManufacturer")} {Bios("SystemProductName")}"));
    }

    /// <summary>Report a Problem…: the prefilled issue form in the browser. The app sends nothing itself.</summary>
    internal void ReportProblem() => OpenIssueForm(Here().Url());

    private void OpenIssueForm(Uri form)
    {
        try
        {
            monitor.Backend.Desktop.OpenIssueForm(form);
        }
        catch (Exception error) when (error is System.ComponentModel.Win32Exception or InvalidOperationException)
        {
            _ = NativeMessage.Show("Agent Queue", $"Cannot open the browser: {error.Message}{Environment.NewLine}{Environment.NewLine}Report the problem at {ProblemReport.IssuesUrl}");
        }
    }

    // The app's own record of its crashes; a recorded run has none unless it names one, so a capture never meets this computer's crashes.
    private string? CrashFile => options.CrashLog ?? (options.StatusFixture is null ? Fault.ReportPath : null);

    private string CrashMarkerFile => options.CrashLog is { } recorded ? recorded + ".seen" : UiState.Marker("crash-seen");

    /// <summary>Whether the start has its first answer about setup, before which the setup page may still come up.</summary>
    internal void StartupSettled()
    {
        startupSettled = true;
        LookForCrash();
    }

    // Once, the first time the window is there for it: never in a start that shows none, never over the setup page or another question. When it cannot ask now,
    // it looks again at the next time the window is shown or the setup page goes.
    private void LookForCrash()
    {
        if (crashLooked || !startupSettled || CrashFile is not { } file) return;
        if (leaving || !AppWindow.IsVisible || setupPage.Visible)
        {
            CrashDone();
            return;
        }
        crashLooked = true;
        if (Root.IsLoaded) Fault.Run(() => OfferCrashAsync(file));
        else Root.Loaded += (_, _) => Fault.Run(() => OfferCrashAsync(file));
    }

    private async Task OfferCrashAsync(string file)
    {
        var markerFile = CrashMarkerFile;
        (CrashEntry? Offer, string? Marker) found;
        try
        {
            found = await Task.Run(() => CrashLog.Newest(Tail(file), File.Exists(markerFile) ? File.ReadAllText(markerFile) : null, Clock.Now()));
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            Fault.Note("The crash record could not be read: " + error.Message);
            CrashDone();
            return;
        }
#if TEST_HOOKS
        if (options.CrashBehindQuestion) _ = DialogGate.ShowAsync(new ContentDialog { XamlRoot = Root.XamlRoot, Title = "A question of the window", CloseButtonText = "Close" });
#endif
        // A quit began, the window went, the setup page came or another question is open meanwhile: the crash stays unseen.
        if (found.Offer is not null && (leaving || !AppWindow.IsVisible || setupPage.Visible || DialogGate.IsOpen(Root.XamlRoot)))
        {
            crashLooked = false;
            CrashDone();
            return;
        }
        // Seen from now on, whatever the answer. A mark that cannot be kept means no question, which would otherwise come back at every start.
        if (found.Marker is { } marker)
        {
            try
            {
                Directory.CreateDirectory(Path.GetDirectoryName(Path.GetFullPath(markerFile))!);
                File.WriteAllText(markerFile, marker);
            }
            catch (Exception error) when (error is IOException or UnauthorizedAccessException)
            {
                Fault.Note("The crash could not be marked as seen: " + error.Message);
                CrashDone();
                return;
            }
        }
        if (found.Offer is not { } crash)
        {
            CrashDone();
            return;
        }
        await AskAboutCrashAsync(crash);
        CrashDone();
    }

    // The end of the file is enough: what is cut off is older than what is read.
    private static string Tail(string file)
    {
        const int Most = 1 << 20;
        if (!File.Exists(file)) return "";
        using var stream = new FileStream(file, FileMode.Open, FileAccess.Read, FileShare.ReadWrite);
        if (stream.Length > Most) stream.Seek(-Most, SeekOrigin.End);
        using var reader = new StreamReader(stream, Encoding.UTF8);
        return reader.ReadToEnd();
    }

    private async Task AskAboutCrashAsync(CrashEntry crash)
    {
        var now = Here();
        var summary = crash.Summary(now);
        var dialog = CrashReportDialog.Create(Root.XamlRoot, summary);
#if TEST_HOOKS
        CrashSummary = summary;
        if (options.PressReport) CrashReportDialog.Press(dialog, "PrimaryButton", CrashTrace.Add, CrashDone);
        else CrashReportDialog.WhenShown(dialog, CrashDone);
#endif
        if (await DialogGate.ShowAsync(dialog) != ContentDialogResult.Primary) return;
        var copied = true;
        try
        {
            monitor.Backend.Desktop.Copy(crash.FullReport(now));
        }
        catch (Exception error) when (error is System.ComponentModel.Win32Exception or IOException or InvalidOperationException or COMException)
        {
            Fault.Note("The crash report could not be copied: " + error.Message);
            copied = false;
        }
        if (!copied)
        {
            // Said before the form opens, so that nobody pastes what the clipboard still holds into a public issue.
            var failed = CrashReportDialog.CopyFailed(Root.XamlRoot);
#if TEST_HOOKS
            CopyFailureSaid = true;
            if (options.PressReport) CrashReportDialog.Press(failed, "CloseButton", CrashTrace.Add, CrashDone);
#endif
            _ = await DialogGate.ShowAsync(failed);
        }
        OpenIssueForm(crash.Environment(now).Url($"Crash: {crash.Signature}", crash.Signature, summary,
            copied ? "Agent Queue quit unexpectedly.\n\nThe full redacted crash report is on my clipboard. Pasted below:\n\n" : "Agent Queue quit unexpectedly.\n\n",
            copied ? "[truncated: the full report is on your clipboard]" : "[truncated]"));
#if TEST_HOOKS
        CrashReported = true;
#endif
    }

    // For the launch check: a recorded crash record has been dealt with.
    partial void CrashDone();

#if TEST_HOOKS
    partial void CrashDone() => CrashSettled = true;

    /// <summary>The summary the crash prompt showed, whether a failed copy was said, and whether Report ran to its end; the launch check reads them.</summary>
    internal string? CrashSummary { get; private set; }

    internal bool CopyFailureSaid { get; private set; }

    /// <summary>How far each press of the crash dialogs got.</summary>
    internal List<string> CrashTrace { get; } = [];

    internal bool CrashReported { get; private set; }

    /// <summary>Whether the record has been dealt with: nothing to offer, not now, the question on screen, or Report run to its end.</summary>
    internal bool CrashSettled { get; private set; }
#endif
}
