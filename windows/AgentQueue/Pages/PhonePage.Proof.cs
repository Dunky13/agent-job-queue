#if TEST_HOOKS
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Automation.Provider;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;
using Microsoft.UI.Xaml.Media;
using Windows.Foundation;
using static AgentQueue.Pages.ProofKit;

namespace AgentQueue.Pages;

internal sealed partial class PhonePage
{
    private readonly TaskCompletionSource firstRead = new(TaskCreationOptions.RunContinuationsAsynchronously);
    private readonly List<bool> helperRequests = [];
    private TaskCompletionSource? done;

    private void Finished(string action)
    {
        done?.TrySetResult();
        TestJournal.Write($"done {action}");
    }

    // Runs what the person does and waits for the page to finish the change it started.
    private async Task ChangedAsync(Action act, string step)
    {
        done = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        act();
        await Bounded(done.Task, step);
        UpdateLayout();
    }

    private static void Press(Button button) =>
        ((IInvokeProvider)FrameworkElementAutomationPeer.CreatePeerForElement(button).GetPattern(PatternInterface.Invoke)).Invoke();

    private static ToggleState StateOf(ToggleSwitch box) => ((IToggleProvider)FrameworkElementAutomationPeer.CreatePeerForElement(box).GetPattern(PatternInterface.Toggle)).ToggleState;

    private string FailureText => failure.Visibility == Visibility.Visible ? failure.Message : "";

    private string GoodText => good.Visibility == Visibility.Visible ? good.Message : "";

    private string FirewallText => firewall.Visibility == Visibility.Visible ? firewall.Message : "";

    private string LocalText => local.Visibility == Visibility.Visible ? local.Message : "";

    /// <summary>
    /// The page's walkthrough, through its real controls and UI Automation providers, over the answers Go wrote and a recorded controller, in the Mac's order: the
    /// page as it opens before any setup, a password Go refuses (stays on screen, marks its field, enables nothing), the password saved and access turned on (the
    /// password goes to the controller on standard input and nowhere else, the helper supervisor is told), copying the address and opening it, showing the certificate
    /// in Explorer, the switch off and on again, a declined administrator prompt, a change on its way, Windows Firewall in each state Go can report, a read that
    /// fails, the poll, and the sentences readable against the card.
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
            // What had passed stays in the report with the failure, so a first run shows how far the page got.
            error = failureOfProof.ToString();
        }
        return new PageProof(checks, seen, error);
    }

    private async Task ProveStepsAsync(Dictionary<string, bool> checks, Dictionary<string, string> seen)
    {
        var recordedQueue = (FixtureBackend)backend;
        var recorded = (RecordingDesktop)desktop;
        void Check(string what, bool ok) => checks[what] = ok;
        await Bounded(firstRead.Task, "the phone access to be read once");
        UpdateLayout();

        // The page as it opens before any setup: the Mac's words in the Mac's order, in this computer's.
        var text = AllText(this);
        seen["page text"] = string.Join(" | ", text);
        Check("the three cards, the switch and the Mac's words are on the page", new[] { PhoneWords.Access, PhoneWords.Allow, PhoneWords.SignIn, PhoneWords.Username, PhoneWords.NewPassword, PhoneWords.NoSpecial, PhoneWords.Connect, PhoneWords.NoAddress, PhoneWords.SetPassword, PhoneWords.Vpn }.All(text.Contains));
        Check("the four steps are there, in the Mac's order and words", Enumerable.Range(0, 4).All(i => text.Contains(PhoneWords.Step(i).Title) && text.Contains(PhoneWords.Step(i).Explanation)));
        Check("the first step names Explorer, not the Mac's share sheet, Finder or AirDrop, and no sentence names the Mac",
            !PhoneWords.Step(0).Explanation.Contains("Finder", StringComparison.Ordinal) && !PhoneWords.Step(0).Explanation.Contains("AirDrop", StringComparison.Ordinal) && !text.Any(t => t.Contains("Share certificate", StringComparison.Ordinal) || t.Contains("macOS", StringComparison.Ordinal) || t.Contains("the Mac", StringComparison.OrdinalIgnoreCase)));
        Check("the cards come in the Mac's order: Remote access, Phone sign-in, Connect from your phone", text.IndexOf(PhoneWords.Access) < text.IndexOf(PhoneWords.SignIn) && text.IndexOf(PhoneWords.SignIn) < text.IndexOf(PhoneWords.Connect));
        Check("before setup the state word is Off and the switch is off, and it cannot be used", word.Text == PhoneWords.Off && !toggle.IsOn && !toggle.IsEnabled);
        Check("the first-time note is there, and what the switch will ask of Windows", setPassword.Visibility == Visibility.Visible && adminNote.Visibility == Visibility.Visible && adminNote.Text == PhoneWords.AdministratorNote);
        Check("the username is the one Go names, and the box has the Mac's placeholder", username.Text == "agent" && password.PlaceholderText == PhoneWords.Hint);
        Check("the address is not there before setup, and nor is the certificate", noAddress.Visibility == Visibility.Visible && address.Visibility == Visibility.Collapsed && certificateRow.Visibility == Visibility.Collapsed);
        Check("a settled page shows no failure, no good news and no firewall warning", FailureText.Length == 0 && GoodText.Length == 0 && FirewallText.Length == 0 && LocalText.Length == 0);
        Check("the button is the Mac's, and cannot be pressed with nothing typed", saveButton.Content is PhoneWords.SaveEnable && !saveButton.IsEnabled);
        Check("opening the page read the status once, and Go looked at Windows Firewall then", recordedQueue.RemoteReads == 1 && recordedQueue.RemoteChecks == 1);

        // As UI Automation reads them.
        var toggled = FrameworkElementAutomationPeer.CreatePeerForElement(toggle);
        seen["switch peer"] = $"{toggled.GetAutomationControlType()}, '{toggled.GetName()}', {StateOf(toggle)}, '{AutomationProperties.GetHelpText(toggle)}'";
        Check("the switch is named for what it does, helped by its state word, and is off", toggled.GetName() == PhoneWords.Allow && AutomationProperties.GetHelpText(toggle) == PhoneWords.Off && StateOf(toggle) == ToggleState.Off);
        Check("the password box is named, and the buttons are named for what they say",
            AutomationProperties.GetName(password) == PhoneWords.NewPassword && AutomationProperties.GetName(refresh) == "Refresh");
        Check("Refresh has the app's accelerators, its tooltip and the key a screen reader is told, as the other pages' Refresh has",
            refresh.KeyboardAccelerators.Count == AppCommands.Refresh.Shortcuts.Count && ToolTipService.GetToolTip(refresh) is string tip && tip == AppCommands.Refresh.Tip && AutomationProperties.GetAcceleratorKey(refresh) == "Control+R");
        var order = TabOrder(this, refresh);
        seen["tab order before setup"] = string.Join(" > ", order);
        Check("Tab walks Refresh and the password box, and skips what cannot be used", order.Take(2).SequenceEqual(["button Refresh", "password New password"]) && !order.Contains("switch Allow phone access"));

        // The poll reads the status and nothing more; Refresh reads it with the firewall looked at again.
        await PollAsync();
        Check("a poll reads the status without asking for the firewall to be looked at", recordedQueue.RemoteReads == 2 && recordedQueue.RemoteChecks == 1 && recordedQueue.Remote[^1].Arguments.SequenceEqual(["status", "--json"]));
        await RefreshNowAsync();
        Check("Refresh reads it again with the firewall looked at", recordedQueue.RemoteReads == 3 && recordedQueue.RemoteChecks == 2 && recordedQueue.Remote[^1].Arguments.SequenceEqual(["status", "--json", "--check-firewall"]));

        // A password Go refuses: told in Go's words, said once, the field marked, nothing enabled; the typed text stays so it can be corrected.
        const string refusal = "Use at least 4 characters. No special characters required.";
        recordedQueue.RefuseNextPassword = true;
        var said = Announce.Log.Count;
        var sent = recordedQueue.Remote.Count;
        password.Password = "abc";
        // The box reports a change on its own time; the proof draws what it typed at once.
        Render();
        Check("typing enables the button, and Go, not the page, decides what a password is", saveButton.IsEnabled);
        await ChangedAsync(() => Press(saveButton), "the refused password to be told");
        Check("the one command sent is configure, with no arguments of its own", recordedQueue.Remote.Count == sent + 1 && recordedQueue.Remote[^1].Arguments.SequenceEqual(["configure"]));
        Check("the password went on standard input as JSON and is in no argument", recordedQueue.Remote[^1].Input == "{\"password\":\"abc\"}" && recordedQueue.Remote.All(c => c.Arguments.All(a => !a.Contains("abc", StringComparison.Ordinal))));
        Check("Go's refusal is on the page in Go's words, said once, interrupting", FailureText == refusal && Announce.Log.Count == said + 1 && Announce.Log[^1] == refusal && failure.Severity == InfoBarSeverity.Error);
        Check("access was not turned on, and the helper supervisor was told nothing", !toggle.IsOn && word.Text == PhoneWords.Attention && helperRequests.Count == 0);
        Check("the refused password marks its field invalid with Go's sentence as its status, and the text stays", !AutomationProperties.GetIsDataValidForForm(password) && AutomationProperties.GetItemStatus(password) == refusal && password.Password == "abc");
        Render();
        Check("a redraw says nothing again", Announce.Log.Count == said + 1);

        // The password saved and access turned on: configure, then enable, in that order, with the password only on the first one's standard input.
        said = Announce.Log.Count;
        sent = recordedQueue.Remote.Count;
        password.Password = "correct horse";
        Render();
        await ChangedAsync(() => Press(saveButton), "the password to be saved and access turned on");
        seen["commands"] = string.Join("; ", recordedQueue.Remote.Skip(sent).Select(c => string.Join(' ', c.Arguments) + (c.Input is null ? "" : " <stdin>")));
        Check("saving sends configure and then enable, and nothing else", recordedQueue.Remote.Count == sent + 2 && recordedQueue.Remote[sent].Arguments.SequenceEqual(["configure"]) && recordedQueue.Remote[sent + 1].Arguments.SequenceEqual(["enable"]));
        Check("the password is on the standard input of configure only, and in no argument of any command", recordedQueue.Remote[sent].Input == "{\"password\":\"correct horse\"}" && recordedQueue.Remote[sent + 1].Input is null
            && recordedQueue.Remote.All(c => c.Arguments.All(a => !a.Contains("horse", StringComparison.Ordinal))));
        Check("Go's answer is shown: the switch is on and the service is available", toggle.IsOn && StateOf(toggle) == ToggleState.On && word.Text == PhoneWords.Running && session.Status!.Running);
        Check("the Mac's good news is shown and said once, and the refusal has gone", GoodText == PhoneWords.SavedEnabled && Announce.Log.Count == said + 1 && Announce.Log[^1] == PhoneWords.SavedEnabled && FailureText.Length == 0 && good.Severity == InfoBarSeverity.Success);
        Check("the box is emptied, the field is valid again, and the button now updates the password", password.Password.Length == 0 && AutomationProperties.GetIsDataValidForForm(password) && saveButton.Content is PhoneWords.Update);
        Check("the helper supervisor was told that phone access is on, once", helperRequests.SequenceEqual([true]));
        Check("the first-time notes are gone, and the Mac's four steps stay", setPassword.Visibility == Visibility.Collapsed && adminNote.Visibility == Visibility.Collapsed);
        Check("the address is Go's, with copy, open and the certificate", address.Text == "https://192.168.1.20:8443/" && address.Visibility == Visibility.Visible && noAddress.Visibility == Visibility.Collapsed && openButton.IsEnabled && certificateRow.Visibility == Visibility.Visible);
        Check("the password is nowhere on the page, in what was said or in what was sent as an argument", !AllText(this).Any(t => t.Contains("horse", StringComparison.Ordinal)) && !Announce.Log.Any(t => t.Contains("horse", StringComparison.Ordinal)));
        var onOrder = TabOrder(this, refresh);
        seen["tab order on"] = string.Join(" > ", onOrder);
        Check("Tab walks Refresh, the switch, the password box, Copy address, Open and Show in Explorer, in the page's order",
            onOrder.Take(6).SequenceEqual(["button Refresh", "switch Allow phone access", "password New password", "button Copy address", "button Open", "button Show in Explorer"]));

        // Copy address and Open: what the Mac does. Show in Explorer asks for the file Go names.
        recorded.Requests.Clear();
        Press(copyButton);
        Check("Copy address puts the address on the clipboard and says Copied", recorded.Requests.SequenceEqual([("copy", "https://192.168.1.20:8443/")]) && copyLabel.Text == PhoneWords.Copied && AutomationProperties.GetName(copyButton) == PhoneWords.Copied);
        Press(openButton);
        Check("Open asks the desktop for the address, the https one", recorded.Requests.Count == 2 && recorded.Requests[1] == ("open-address", "https://192.168.1.20:8443/"));
        Press(revealButton);
        Check("Show in Explorer asks the desktop for the certificate Go names", recorded.Requests.Count == 3 && recorded.Requests[2] == ("reveal", session.Status!.CertificatePath) && session.Status.CertificatePath.EndsWith("root.crt", StringComparison.Ordinal));
        recorded.RefuseNext = "File Explorer did not start.";
        said = Announce.Log.Count;
        Press(revealButton);
        var revealFailure = "Cannot show the certificate: File Explorer did not start.";
        Check("a request Windows refuses is told on its own line, said once, and Go's state stays", LocalText == revealFailure && Announce.Log.Count == said + 1 && Announce.Log[^1] == revealFailure && toggle.IsOn);
        recorded.RefuseCopy = "The clipboard is busy.";
        Press(copyButton);
        Check("a copy the clipboard refuses is told in the Mac's words for the address", LocalText == "Cannot copy the address: The clipboard is busy.");
        await RefreshNowAsync();
        Check("Refresh takes that line back", LocalText.Length == 0);

        // Turning the switch off: Go's disable, the Mac's sentence, the helper supervisor told.
        await ChangedAsync(() => toggle.IsOn = false, "access to be turned off");
        Check("turning the switch off sends disable and nothing else", recordedQueue.Remote[^1].Arguments.SequenceEqual(["disable"]) && recordedQueue.Remote[^1].Input is null);
        Check("Go's answer is shown with the Mac's sentence, said once, and the note about the prompt is back", !toggle.IsOn && word.Text == PhoneWords.Off && GoodText == PhoneWords.Disabled && adminNote.Visibility == Visibility.Visible && Announce.Log[^1] == PhoneWords.Disabled);
        Check("the helper supervisor was told that phone access is off", helperRequests.SequenceEqual([true, false]));
        Check("the address stays, as the password is saved: the button offers Save password and enable again, and Open waits for the service", address.Visibility == Visibility.Visible && saveButton.Content is PhoneWords.SaveEnable && !openButton.IsEnabled);

        // A declined administrator prompt: Go's sentence, nothing turned on, the helper supervisor told nothing, the switch put back.
        recordedQueue.DeclineNextEnable = true;
        said = Announce.Log.Count;
        var told = helperRequests.Count;
        await ChangedAsync(() => toggle.IsOn = true, "the declined prompt to be told");
        var declined = session.EffectiveError!;
        seen["declined"] = declined;
        Check("turning it on sends enable once", recordedQueue.Remote[^1].Arguments.SequenceEqual(["enable"]));
        Check("a declined prompt is Go's sentence, said once, and the page does not claim access is on", declined.StartsWith("Windows Firewall access was declined", StringComparison.Ordinal) && FailureText == declined && !toggle.IsOn && Announce.Log.Count == said + 1);
        Check("the helper supervisor was told nothing, and the switch is marked with Go's sentence", helperRequests.Count == told && !AutomationProperties.GetIsDataValidForForm(toggle) && AutomationProperties.GetItemStatus(toggle) == declined);
        await ChangedAsync(() => toggle.IsOn = true, "access to be turned on again");
        Check("turning it on again works, the failure is gone, and the helper supervisor is told", toggle.IsOn && FailureText.Length == 0 && word.Text == PhoneWords.Running && GoodText == PhoneWords.Enabled && helperRequests[^1]);

        // A change on its way: one at a time, the poll and Refresh are dropped, a second change is refused in words and the switch goes back.
        recordedQueue.HoldRemoteChange = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var reads = recordedQueue.RemoteReads;
        sent = recordedQueue.Remote.Count;
        said = Announce.Log.Count;
        done = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        toggle.IsOn = false;
        Check("the change is sent once and the page says it is applying it", recordedQueue.Remote.Count == sent + 1 && word.Text == PhoneWords.Applying && session.Busy == PhoneBusy.Changing);
        Check("the switch shows the position that was asked for while Go works", !toggle.IsOn && session.Status!.Enabled);
        await PollAsync();
        await RefreshNowAsync();
        Check("a poll and a Refresh meanwhile are dropped: nothing is read and the switch is not put back", recordedQueue.RemoteReads == reads && !toggle.IsOn);
        toggle.IsOn = true;
        Check("a second change meanwhile is not sent, is told once in words, and its switch goes back", recordedQueue.Remote.Count == sent + 1 && Announce.Log.Count == said + 1 && Announce.Log[^1] == PhoneWords.Applying && !toggle.IsOn);
        recordedQueue.HoldRemoteChange.TrySetResult();
        await Bounded(done.Task, "the held change to finish");
        recordedQueue.HoldRemoteChange = null;
        UpdateLayout();
        Check("Go's answer lands once the change is over", !toggle.IsOn && word.Text == PhoneWords.Off && GoodText == PhoneWords.Disabled);

        // Windows Firewall in each state Go can report: its sentence as Go wrote it, a warning only while access is on.
        recordedQueue.ShowPhoneState("blocked");
        await RefreshNowAsync();
        var blocked = session.Status!.FirewallRule!.Message;
        Check("a firewall that defeats the rule is Go's sentence in a warning titled Windows Firewall, with the state word saying what the service does",
            FirewallText == blocked && firewall.Title == PhoneWords.FirewallTitle && firewall.Severity == InfoBarSeverity.Warning && word.Text == PhoneWords.Running);
        recordedQueue.ShowPhoneState("saved");
        await RefreshNowAsync();
        Check("with access off the firewall is not warned about on this page", FirewallText.Length == 0);
        recordedQueue.ShowPhoneState("attention");
        await RefreshNowAsync();
        Check("a service that did not come up is Needs attention with Go's words, in the caution tone", FailureText == "Remote service is not running" && word.Text == PhoneWords.Attention);
        recordedQueue.ShowPhoneState("public");
        await RefreshNowAsync();
        Check("a network the rule does not cover is Go's own notice", FailureText == session.Status!.Error && FailureText.Contains("Private", StringComparison.Ordinal));
        recordedQueue.ShowPhoneState("unchecked");
        await RefreshNowAsync();
        Check("a rule nobody looked at is not claimed to be anything", FirewallText.Length == 0 && FailureText.Length == 0);

        // A read that fails keeps what the page has and says why in the controller's words.
        recordedQueue.FailNextRemote = true;
        said = Announce.Log.Count;
        await RefreshNowAsync();
        Check("a read that fails says why in the controller's words and keeps the status", FailureText == "The recorded queue did not answer the phone access." && session.Status!.Running && Announce.Log.Count == said + 1);
        await RefreshNowAsync();
        Check("the next read takes the failure back", FailureText.Length == 0);

        // The poll: every five seconds while the page and the window are on screen, and not otherwise.
        PollEnabled = true;
        UpdatePolling();
        Check("the page polls every 5 seconds while it and the window are on screen", poll.IsEnabled && poll.Interval == TimeSpan.FromSeconds(5));
        loaded = false;
        UpdatePolling();
        Check("and stops when the page is left", !poll.IsEnabled);
        loaded = true;
        PollEnabled = false;
        UpdatePolling();
        Check("a captured run does not poll, so no read comes between the steps of a proof", !poll.IsEnabled);

        // The sentences are readable in this theme against the card they sit on, 4.5:1 (WCAG 1.4.3).
        var under = Resolve((SolidColorBrush)Ui.Resources["SolidBackgroundFillColorBaseBrush"], new Rgba(0, 0, 0));
        var card = Resolve((SolidColorBrush)Ui.Resources["CardBackgroundFillColorDefaultBrush"], under);
        var ratios = new Dictionary<string, double>();
        foreach (var (what, fixtureState) in new[] { ("available word", "ready"), ("waiting word", "attention"), ("off word", "saved") })
        {
            recordedQueue.ShowPhoneState(fixtureState);
            await RefreshNowAsync();
            ratios[what] = Contrast.Ratio(Resolve(word.Foreground, card), card);
        }
        ratios["note"] = Contrast.Ratio(Resolve(adminNote.Foreground, card), card);
        ratios["address"] = Contrast.Ratio(Resolve(address.Foreground, card), card);
        seen["text contrast"] = string.Join(", ", ratios.Select(r => FormattableString.Invariant($"{r.Key} {r.Value:0.00}")));
        Check("every state word and note is at least 4.5:1 against the card", ratios.Values.All(r => r >= 4.5));

        // The page is left as it is when everything is well, for the capture.
        recordedQueue.ShowPhoneState("ready");
        await RefreshNowAsync();
        _ = refresh.Focus(FocusState.Programmatic);
        Check("the page ends with access available and nothing to say but good news", toggle.IsOn && word.Text == PhoneWords.Running && FailureText.Length == 0);
        UpdateLayout();
    }

    /// <summary>What the page shows, for the report.</summary>
    internal Dictionary<string, string> Shown()
    {
        UpdateLayout();
        static string Yes(bool value) => value ? "yes" : "no";
        // Every control sits inside the page's width, and the page does not scroll sideways: nothing is clipped or pushed out of a narrow window.
        bool Inside(FrameworkElement element) => element.Visibility != Visibility.Visible || element.ActualWidth <= 0 || element.TransformToVisual(scroller).TransformPoint(new Point(element.ActualWidth, 0)).X <= scroller.ViewportWidth + 0.5;
        var fits = new FrameworkElement[] { toggle, password, saveButton, copyButton, openButton, revealButton, address }.All(Inside);
        return new()
        {
            ["word"] = word.Text,
            ["switch"] = toggle.IsOn ? "on" : "off",
            ["switchEnabled"] = Yes(toggle.IsEnabled),
            ["switchName"] = AutomationProperties.GetName(toggle),
            ["switchHelp"] = AutomationProperties.GetHelpText(toggle),
            ["adminNote"] = Yes(adminNote.Visibility == Visibility.Visible),
            ["setPassword"] = Yes(setPassword.Visibility == Visibility.Visible),
            ["failure"] = FailureText,
            ["firewall"] = FirewallText,
            ["good"] = GoodText,
            ["username"] = username.Text,
            ["button"] = saveButton.Content as string ?? "",
            ["buttonEnabled"] = Yes(saveButton.IsEnabled),
            ["address"] = address.Visibility == Visibility.Visible ? address.Text : "",
            ["noAddress"] = Yes(noAddress.Visibility == Visibility.Visible),
            ["openEnabled"] = Yes(openButton.IsEnabled),
            ["reveal"] = Yes(certificateRow.Visibility == Visibility.Visible),
            ["announced"] = string.Join(" | ", Announce.Log),
            ["fits"] = Yes(fits),
            ["horizontalScroll"] = Yes(scroller.ScrollableWidth > 0.5),
        };
    }
}
#endif
