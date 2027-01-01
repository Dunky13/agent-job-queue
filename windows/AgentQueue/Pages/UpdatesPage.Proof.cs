#if TEST_HOOKS
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Core.Updates;
using AgentQueue.Status;
using AgentQueue.Updates;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Automation.Provider;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Media;
using Windows.Foundation;
using static AgentQueue.Pages.ProofKit;

namespace AgentQueue.Pages;

internal sealed partial class UpdatesPage
{
    private static void Press(Button button) =>
        ((IInvokeProvider)FrameworkElementAutomationPeer.CreatePeerForElement(button).GetPattern(PatternInterface.Invoke)).Invoke();

    private static void Flip(ToggleSwitch toggle) =>
        ((IToggleProvider)FrameworkElementAutomationPeer.CreatePeerForElement(toggle).GetPattern(PatternInterface.Toggle)).Toggle();

    /// <summary>Waits for something the session does on its own (a download that is held, a state that follows a press), and names the step if it never happens.</summary>
    private bool Redrawn()
    {
        Render();
        return true;
    }

    private async Task Until(Func<bool> condition, string step)
    {
        using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(10));
        try
        {
            while (!condition())
            {
                deadline.Token.ThrowIfCancellationRequested();
                await Task.Delay(20, deadline.Token);
            }
        }
        catch (OperationCanceledException)
        {
            throw new TimeoutException($"the proof gave up waiting for: {step}");
        }
        // The session changed on whatever thread did it, and the page follows on its own thread a moment later; the proof looks at what the page shows once it has caught up.
        Render();
        UpdateLayout();
    }

    /// <summary>
    /// The page's proof, through its real controls and UI Automation, over a recorded engine, gate and installer: nothing is read on opening, every state of the update flow
    /// in the page's words, the Mac's version display, the links, the menu's lines, the automatic-check choice and its refusal, and that no press starts anything out of order.
    /// </summary>
    internal async Task<PageProof> ProveAsync()
    {
        var checks = new Dictionary<string, bool>();
        var seen = new Dictionary<string, string>();
        string? error = null;
        try
        {
            await ProveStepsAsync(checks, seen);
        }
        catch (Exception failureOfProof)
        {
            error = failureOfProof.ToString();
        }
        return new PageProof(checks, seen, error);
    }

    private async Task ProveStepsAsync(Dictionary<string, bool> checks, Dictionary<string, string> seen)
    {
        var recorded = service.Recorded ?? throw new InvalidOperationException("The proof needs the recorded updater.");
        var session = recorded.Session;
        var desktop = (RecordingDesktop)this.desktop;
        void Check(string what, bool ok) => checks[what] = ok;
        UpdateOffer offer = RecordedUpdates.Offer;
        UpdateLayout();
        var text = AllText(this);
        seen["page text"] = string.Join(" | ", text);

        Check("the Mac's two card titles, the version in the Mac's display and the Mac's sentence about automatic checks are on the page",
            new[] { UpdateWords.About, UpdateWords.Updates, UpdateWords.Version, "0.1.0 · build 6", UpdateWords.Intro, UpdateWords.Check, UpdateWords.Automatic }.All(t => text.Contains(t)));
        Check("opening the page read nothing from the network", recorded.Engine.Checks == 0);
        Check("the automatic switch is off until it is allowed, named, and Check for Updates is ready", !automatic.IsOn && AutomationProperties.GetName(automatic) == UpdateWords.Automatic && check.IsEnabled && install.Visibility == Visibility.Collapsed && cancel.Visibility == Visibility.Collapsed);
        Check("no sentence names the Mac or a package manager", !text.Any(t => t.Contains("macOS", StringComparison.Ordinal) || t.Contains("package manager", StringComparison.OrdinalIgnoreCase)));
        var order = TabOrder(this, releases);
        seen["tab order"] = string.Join(" > ", order);
        Check("Tab walks the releases link, then Check for Updates…, then the automatic switch", order.Take(3).SequenceEqual(["button " + UpdateWords.Releases, "button " + UpdateWords.Check, "switch " + UpdateWords.Automatic]));

        desktop.Requests.Clear();
        Press(releases);
        Check("the releases link opens the releases page", desktop.Requests.SequenceEqual([("open-address", UpdateBuild.ReleasesPage)]));

        // Checking, then up to date.
        recorded.Engine.Result = UpdateCheck.Current;
        recorded.Engine.HoldCheck = new TaskCompletionSource();
        var said0 = Announce.Log.Count;
        var focusedCheck = check.Focus(FocusState.Programmatic);
        Press(check);
        await Until(() => session.State == UpdateState.Checking, "the check to start");
        UpdateLayout();
        Check("the keyboard moved to a stop that stays when Check turned itself off, and was not lost", focusedCheck && ReferenceEquals(FocusHandoff.Held(XamlRoot), releases));
        Check("while it checks the page says so, shows a bar that is not a percentage, and Check cannot be pressed again", line.Text == UpdateWords.Checking && bar.Visibility == Visibility.Visible && bar.IsIndeterminate && !check.IsEnabled);
        recorded.Engine.HoldCheck.SetResult();
        await Until(() => session.State == UpdateState.Current, "the check to finish");
        Check("the answer of the button is said once, politely, and a redraw does not say it again", Announce.Log.Skip(said0).SequenceEqual([UpdateWords.UpToDate]) && Redrawn() && Announce.Log.Count == said0 + 1);
        Check("a build that is current says it is up to date, in the positive tone, and shows no bar", line.Text == UpdateWords.UpToDate && bar.Visibility == Visibility.Collapsed && check.IsEnabled && recorded.Toasts.Withdrawn > 0);

        // An update is found: the notes, the link, Install and the menu's line.
        recorded.Engine.HoldCheck = null;
        recorded.Engine.Result = UpdateCheck.Newer(offer);
        Press(check);
        await Until(() => session.State == UpdateState.Available, "the update to be found");
        UpdateLayout();
        var label = "Install Update 0.2.0 · build 7…";
        Check("an answer that is available is said once too, and no notification was sent for a button press", Announce.Log.Skip(said0).SequenceEqual([UpdateWords.UpToDate, "Agent Queue 0.2.0 · build 7 is available."]));
        Check("an available update is named by version and build, shows its notes and offers Install", line.Text == "Agent Queue 0.2.0 · build 7 is available." && notes.Text == offer.Notes && install.Visibility == Visibility.Visible && AutomationProperties.GetName(install) == label && installLabel.Text == label);
        Check("a button press found nothing to announce: the person is looking at the answer", recorded.Toasts.Posted.Count == 0);
        Check("the notification-area menu gets Install Update with the same words, and no waiting line", service.Lines == new TrayUpdateLines(label, null));
        desktop.Requests.Clear();
        Press(releaseNotes);
        Check("the release notes link opens the release's own page", desktop.Requests.SequenceEqual([("open-address", offer.ReleaseUrl)]));

        // A failed download says why and leaves Install available; nothing started.
        recorded.Engine.DownloadFails = new UpdateRefusal("The download ended before the size the update feed states.");
        Press(install);
        await Until(() => session.State == UpdateState.Failed, "the download to fail");
        UpdateLayout();
        var said = Announce.Log.Count;
        var failure0 = failure.Text;
        Check("a failed download says what happened and that this build keeps running, once, and Install can be pressed again",
            failure.Text == "Could not install the update. The download ended before the size the update feed states. Agent Queue keeps running this build." && install.Visibility == Visibility.Visible && recorded.Quits == 0 && recorded.Setup.Started == 0);
        Render();
        Check("a redraw says nothing again", Announce.Log.Count == said);
        recorded.Engine.DownloadFails = null;

        // Downloading, with a bar, and Cancel before the gate is asked anything.
        recorded.Engine.HoldDownload = new TaskCompletionSource();
        var focusedInstall = install.Focus(FocusState.Programmatic);
        Press(install);
        await Until(() => session.State == UpdateState.Downloading && session.Progress.Received > 0, "the download to start");
        UpdateLayout();
        Check("the keyboard followed Install to Cancel when Install went", focusedInstall && ReferenceEquals(FocusHandoff.Held(XamlRoot), cancel));
        Check("the bar is named for what is going on, without its percentage", AutomationProperties.GetName(bar) == "Downloading Agent Queue 0.2.0 · build 7…");
        Check("downloading shows the build and the share, a determinate bar and Cancel, and no Install", line.Text.StartsWith("Downloading Agent Queue 0.2.0 · build 7… ", StringComparison.Ordinal) && line.Text.Contains("37%", StringComparison.Ordinal)
            && bar.Visibility == Visibility.Visible && !bar.IsIndeterminate && Math.Abs(bar.Value - 37) < 1 && cancel.Visibility == Visibility.Visible && install.Visibility == Visibility.Collapsed);
        Check("while it downloads the menu has neither line", service.Lines == TrayUpdateLines.None);
        var focusedCancel = cancel.Focus(FocusState.Programmatic);
        Press(cancel);
        await Until(() => session.State == UpdateState.Available, "the download to be cancelled");
        Check("the keyboard went back to Install when Cancel went", focusedCancel && ReferenceEquals(FocusHandoff.Held(XamlRoot), install));
        Check("cancelling the download asks Go nothing and keeps the update available", recorded.Queue.Cancelled == 0 && recorded.Setup.Checked == 0 && install.Visibility == Visibility.Visible && failure.Visibility == Visibility.Collapsed);

        // Go's gate waits for a job that is starting: the Mac's sentence, and the menu's line.
        recorded.Engine.HoldDownload = null;
        recorded.Queue.Waiting = true;
        recorded.Queue.Hold = new TaskCompletionSource();
        Press(install);
        await Until(() => session.State == UpdateState.Waiting, "the gate to say it is waiting");
        UpdateLayout();
        Check("waiting for starting jobs says so in the Mac's words, with Cancel, and the menu shows the same line", line.Text == UpdateWords.WaitingRefused && cancel.Visibility == Visibility.Visible && service.Lines == new TrayUpdateLines(null, UpdateWords.WaitingRefused));
        Press(cancel);
        await Until(() => session.State == UpdateState.Available, "the wait to be cancelled");
        Check("cancelling the wait lifts the drain Go began and nothing restarted", recorded.Queue.Cancelled == 1 && recorded.Quits == 0 && recorded.Setup.Started == 0);

        // The automatic choice: allowed, kept, and refused in words when it cannot be kept.
        Flip(automatic);
        Check("allowing automatic checks is kept", automatic.IsOn && recorded.Settings.Settings.Automatic && session.Automatic);
        recorded.Settings.Fails = true;
        Flip(automatic);
        var sentence = "Could not save this choice. The disk is full.";
        Check("a choice that cannot be kept is not made and says why", automatic.IsOn && session.Automatic && failure.Text == sentence);
        recorded.Settings.Fails = false;
        Flip(automatic);
        Check("turning it off is kept too", !automatic.IsOn && !recorded.Settings.Settings.Automatic);

        // The whole flow: the gate is ready, the installer starts, and the app quits through its ordinary quit.
        recorded.Queue.Waiting = false;
        recorded.Queue.Hold = null;
        Press(install);
        await Until(() => session.State == UpdateState.Starting, "the installer to start");
        UpdateLayout();
        Check("the installer is looked at before each ask of the gate (twice: the cancelled wait and this one) and started once, then the app quits once", recorded.Setup.Checked == 2 && recorded.Setup.Started == 1 && recorded.Quits == 1);
        Check("the page says the installer is starting and the app will reopen", line.Text == UpdateWords.Starting && !check.IsEnabled && install.Visibility == Visibility.Collapsed);
        Check("the update was marked as started for the next start to find installed or not", recorded.Settings.Settings.PendingBuild == 7);
        // Everything the page said out loud, exactly and in order: each event once (a download's percentages never), and an answer again only when the state it answers was left and entered again
        // (Available after the failed download, after the cancelled download and after the cancelled wait: three entries, three sentences).
        const string available = "Agent Queue 0.2.0 · build 7 is available.";
        Check("the page said exactly these things, once each and in this order", Announce.Log.Skip(said0).SequenceEqual([UpdateWords.UpToDate, available, failure0, available, UpdateWords.WaitingRefused, available, sentence, UpdateWords.Starting]));

        // The sentences are readable against the card, 4.5:1 (WCAG 1.4.3).
        var under = Resolve((SolidColorBrush)Ui.Resources["SolidBackgroundFillColorBaseBrush"], new Rgba(0, 0, 0));
        var surface = Resolve((SolidColorBrush)Ui.Resources["CardBackgroundFillColorDefaultBrush"], under);
        var ratios = new Dictionary<string, double>
        {
            ["status"] = Contrast.Ratio(Resolve(line.Foreground, surface), surface),
            ["notes"] = Contrast.Ratio(Resolve(notes.Foreground, surface), surface),
            ["intro"] = Contrast.Ratio(Resolve(intro.Foreground, surface), surface),
        };
        seen["text contrast"] = string.Join(", ", ratios.Select(r => FormattableString.Invariant($"{r.Key} {r.Value:0.00}")));
        Check("every sentence is at least 4.5:1 against the card", ratios.Values.All(r => r >= 4.5));
        _ = check.Focus(FocusState.Programmatic);
        UpdateLayout();
    }

    /// <summary>What the page shows, for the report.</summary>
    internal Dictionary<string, string> Shown()
    {
        UpdateLayout();
        static string Yes(bool value) => value ? "yes" : "no";
        bool Inside(FrameworkElement element) => element.ActualWidth <= 0 || element.TransformToVisual(scroller).TransformPoint(new Point(element.ActualWidth, 0)).X <= scroller.ViewportWidth + 0.5;
        var view = UpdateView.From(service.Session);
        return new()
        {
            ["version"] = versionValue.Text,
            ["line"] = line.Text,
            ["intro"] = intro.Visibility == Visibility.Visible ? intro.Text : "",
            ["notes"] = notes.Visibility == Visibility.Visible ? notes.Text : "",
            ["failure"] = failure.Visibility == Visibility.Visible ? failure.Text : "",
            ["lastInstall"] = lastInstall.Visibility == Visibility.Visible ? lastInstall.Text : "",
            ["install"] = install.Visibility == Visibility.Visible ? installLabel.Text : "",
            ["checkEnabled"] = Yes(check.IsEnabled),
            ["cancelShown"] = Yes(cancel.Visibility == Visibility.Visible),
            ["barShown"] = Yes(bar.Visibility == Visibility.Visible),
            ["barIndeterminate"] = Yes(bar.IsIndeterminate),
            ["barValue"] = Math.Round(bar.Value).ToString(System.Globalization.CultureInfo.InvariantCulture),
            ["automatic"] = Yes(automatic.IsOn),
            ["automaticEnabled"] = Yes(automatic.IsEnabled),
            ["state"] = service.Session.State.ToString(),
            ["menu"] = $"{service.Lines.InstallTitle}|{service.Lines.WaitingLine}",
            ["viewLine"] = view.Line,
            ["announced"] = string.Join(" | ", Announce.Log),
            ["fits"] = Yes(new FrameworkElement[] { releases, check, install, cancel, automatic }.Where(e => e.Visibility == Visibility.Visible).All(Inside)),
            ["horizontalScroll"] = Yes(scroller.ScrollableWidth > 0.5),
        };
    }
}
#endif
