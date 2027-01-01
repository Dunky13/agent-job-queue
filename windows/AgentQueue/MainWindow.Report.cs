using System.Runtime.InteropServices;
using AgentQueue.Core.Shell;
using AgentQueue.Pages;
using Microsoft.Win32;

namespace AgentQueue;

public sealed partial class MainWindow
{
    private bool crashLooked;

    // What the app and the computer are; the model is the maker's and the machine's, never the computer's name.
    private static ProblemReport Here()
    {
        string Bios(string value) =>
            Registry.GetValue(@"HKEY_LOCAL_MACHINE\HARDWARE\DESCRIPTION\System\BIOS", value, null) as string ?? "";
        var model = $"{Bios("SystemManufacturer")} {Bios("SystemProductName")}".Trim();
        return new ProblemReport(AppBuild.Version, AppBuild.Number.ToString(System.Globalization.CultureInfo.InvariantCulture),
            $"{RuntimeInformation.OSDescription} ({RuntimeInformation.OSArchitecture})", model.Length > 0 ? model : "unknown");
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

    // The app's own crash log; a recorded run has none unless it names one, so a capture never meets this computer's crashes.
    private string? CrashLogFile => options.CrashLog ?? (options.StatusFixture is null ? Fault.LogPath : null);

    private string CrashMarkerFile => options.CrashLog is { } recorded ? recorded + ".seen" : UiState.Marker("crash-seen");

    // The first time the window is shown, never in a start that shows none: the newest crash not offered yet is offered once.
    private void LookForCrash()
    {
        if (crashLooked || CrashLogFile is not { } log) return;
        crashLooked = true;
        if (Root.IsLoaded) Fault.Run(() => OfferCrashAsync(log));
        else Root.Loaded += (_, _) => Fault.Run(() => OfferCrashAsync(log));
    }

    private async Task OfferCrashAsync(string log)
    {
        var markerFile = CrashMarkerFile;
        (CrashEntry? Offer, string? Marker) found;
        try
        {
            found = await Task.Run(() => CrashLog.Newest(
                File.Exists(log) ? File.ReadAllText(log) : "", File.Exists(markerFile) ? File.ReadAllText(markerFile) : null, Clock.Now()));
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            Fault.Note("The crash log could not be read: " + error.Message);
            return;
        }
        // Another question is open: the crash stays unseen and is looked for at the next time the window is shown.
        if (found.Offer is not null && DialogGate.IsOpen(Root.XamlRoot))
        {
            crashLooked = false;
            return;
        }
        // Seen from now on, whatever the answer.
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
            }
        }
        if (found.Offer is not { } crash)
        {
#if TEST_HOOKS
            CrashSettled = true;
#endif
            return;
        }
        var now = Here();
        var summary = crash.Summary(now);
        var dialog = CrashReportDialog.Create(Root.XamlRoot, summary);
#if TEST_HOOKS
        CrashSummary = summary;
        if (options.PressReport) dialog.Opened += (_, _) => CrashReportDialog.PressReport(dialog);
        else dialog.Opened += (_, _) => CrashSettled = true;
#endif
        if (await DialogGate.ShowAsync(dialog) != Microsoft.UI.Xaml.Controls.ContentDialogResult.Primary) return;
        var copied = true;
        try
        {
            monitor.Backend.Desktop.Copy(crash.FullReport(now));
        }
        catch (Exception error) when (error is System.ComponentModel.Win32Exception or IOException or InvalidOperationException or COMException)
        {
            // The form still opens, with the summary in it; it must not say the report is on the clipboard.
            Fault.Note("The crash report could not be copied: " + error.Message);
            copied = false;
        }
        OpenIssueForm(crash.Environment(now).Url($"Crash: {crash.Signature}", crash.Signature, summary,
            copied ? "Agent Queue quit unexpectedly.\n\nThe full redacted crash report is on my clipboard. Pasted below:\n\n" : "Agent Queue quit unexpectedly.\n\n"));
#if TEST_HOOKS
        (CrashReported, CrashSettled) = (true, true);
#endif
    }

#if TEST_HOOKS
    /// <summary>The summary the crash prompt showed, and whether Report ran to its end; the launch check reads both.</summary>
    internal string? CrashSummary { get; private set; }

    internal bool CrashReported { get; private set; }

    /// <summary>Whether a recorded crash log has been dealt with: nothing to offer, the question on screen, or Report run to its end.</summary>
    internal bool CrashSettled { get; private set; }
#endif
}
