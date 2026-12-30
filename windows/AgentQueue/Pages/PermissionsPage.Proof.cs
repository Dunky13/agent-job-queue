#if TEST_HOOKS
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Automation.Provider;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Media;
using Windows.Foundation;
using static AgentQueue.Pages.ProofKit;

namespace AgentQueue.Pages;

internal sealed partial class PermissionsPage
{
    private readonly TaskCompletionSource firstRead = new(TaskCreationOptions.RunContinuationsAsynchronously);

    private static void Press(Button button) =>
        ((IInvokeProvider)FrameworkElementAutomationPeer.CreatePeerForElement(button).GetPattern(PatternInterface.Invoke)).Invoke();

    private string LocalText => local.Visibility == Visibility.Visible ? local.Message : "";

    /// <summary>
    /// The page's proof, through its real controls and UI Automation, over the answers Go wrote and Windows' recorded answer: the Mac's card title and what Windows
    /// controls, each row's word and sentence (Go's, as written) in every state, nothing claimed while a read is on its way or after one failed, the links to the
    /// Settings pages, a refused link told in words once, the keyboard, and the sentences readable against the card.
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
        var recordedQueue = (FixtureBackend)backend;
        var recorded = (RecordingDesktop)desktop;
        void Check(string what, bool ok) => checks[what] = ok;
        await Bounded(firstRead.Task, "both rows to have an answer");
        UpdateLayout();

        var text = AllText(this);
        seen["page text"] = string.Join(" | ", text);
        Check("the Mac's card title, the two things Windows controls and the links are on the page", new[] { PermissionsWords.Title, PermissionsWords.Intro, PermissionsWords.FirewallName, PermissionsWords.NotificationsName }.All(text.Contains)
            && AutomationProperties.GetName(openSecurity) == PermissionsWords.OpenSecurity && AutomationProperties.GetName(openNotifications) == PermissionsWords.OpenNotifications);
        Check("no sentence names the Mac or what only macOS asks", !text.Any(t => t.Contains("macOS", StringComparison.Ordinal) || t.Contains("the Mac", StringComparison.OrdinalIgnoreCase) || t.Contains("Documents", StringComparison.Ordinal)));
        Check("opening the page asked Go once, with the firewall looked at", recordedQueue.RemoteReads == 1 && recordedQueue.RemoteChecks == 1 && recordedQueue.Remote[0].Arguments.SequenceEqual(["status", "--json", "--check-firewall"]));
        Check("the firewall row is Go's sentence as Go wrote it, with the word for its state", firewallRow.WordText == "Allowed" && text.Contains(firewallRow.SentenceText) && firewallRow.SentenceText.Contains("8443", StringComparison.Ordinal));
        Check("the notifications row is what Windows said", notificationsRow.WordText.Length > 0 && notificationsRow.WordText != PermissionsWords.Checking && !reading);
        seen["rows"] = $"{firewallRow.Title}|{firewallRow.WordText}|{firewallRow.SentenceText}; {notificationsRow.Title}|{notificationsRow.WordText}|{notificationsRow.SentenceText}";

        // As UI Automation reads them: each row is one group named for its title, its word and its sentence.
        var peer = FrameworkElementAutomationPeer.CreatePeerForElement(firewallRow);
        Check("a row is one group to a screen reader, named for its title, word and sentence", peer.GetAutomationControlType() == AutomationControlType.Group && peer.GetName() == $"{firewallRow.Title}. {firewallRow.WordText}. {firewallRow.SentenceText}");
        Check("Refresh has the app's accelerators, its tooltip and the key a screen reader is told",
            refresh.KeyboardAccelerators.Count == AppCommands.Refresh.Shortcuts.Count && ToolTipService.GetToolTip(refresh) is string tip && tip == AppCommands.Refresh.Tip && AutomationProperties.GetAcceleratorKey(refresh) == "Control+R");
        var order = TabOrder(this, refresh);
        seen["tab order"] = string.Join(" > ", order);
        Check("Tab walks Refresh, then the two links, in the page's order", order.Take(3).SequenceEqual(["button Refresh", "button " + PermissionsWords.OpenSecurity, "button " + PermissionsWords.OpenNotifications]));

        // The links ask the desktop for the two fixed Settings pages, and nothing else.
        recorded.Requests.Clear();
        Press(openSecurity);
        Press(openNotifications);
        Check("the links open Windows Security and Notification settings, as ms-settings addresses", recorded.Requests.SequenceEqual([("settings", "ms-settings:windowsdefender"), ("settings", "ms-settings:notifications")]));
        recorded.RefuseNext = "Windows Settings did not start.";
        var said = Announce.Log.Count;
        Press(openNotifications);
        var sentence = "Cannot open Windows Settings: Windows Settings did not start.";
        Check("a link Windows refuses is told in words, once, and the rows stay as they were", LocalText == sentence && Announce.Log.Count == said + 1 && Announce.Log[^1] == sentence && firewallRow.WordText == "Allowed");
        Render();
        Check("a redraw says nothing again", Announce.Log.Count == said + 1);
        await RefreshNowAsync();
        Check("Refresh takes that line back and asks Go again with the firewall looked at", LocalText.Length == 0 && recordedQueue.RemoteReads == 2 && recordedQueue.RemoteChecks == 2);

        // Each state Go can report, in Go's sentence.
        foreach (var (state, word, tone) in new[] { ("saved", "Not needed", Tone.Neutral), ("off", "Not needed", Tone.Neutral), ("blocked", "Blocked", Tone.Caution), ("unchecked", "Not checked", Tone.Neutral), ("ready", "Allowed", Tone.Positive) })
        {
            recordedQueue.ShowPhoneState(state);
            await RefreshNowAsync();
            var now = status!;
            var expected = PermissionsWords.Firewall(now, false, null);
            Check($"with the status {state}, the firewall row says {word}" + (now.FirewallRule is null ? "" : " in Go's own sentence"),
                firewallRow.WordText == word && expected.Tone == tone && (now.FirewallRule is null || firewallRow.SentenceText == now.FirewallRule.Message));
        }
        recordedQueue.ShowPhoneState("blocked");
        await RefreshNowAsync();
        Check("a firewall that defeats the rule is told as Blocked with Go's sentence, in the caution tone", firewallRow.WordText == "Blocked" && firewallRow.SentenceText.Contains("Block rule", StringComparison.Ordinal));

        // A read that fails claims nothing: no state, and why.
        recordedQueue.FailNextRemote = true;
        await RefreshNowAsync();
        Check("a read that fails shows Unknown and says why, not the state as it was", firewallRow.WordText == PermissionsWords.Unknown && firewallRow.SentenceText == "The recorded queue did not answer the phone access.");
        recordedQueue.ShowPhoneState("ready");
        await RefreshNowAsync();
        Check("the next read tells the truth again", firewallRow.WordText == "Allowed");

        // The sentences are readable in this theme against the card, 4.5:1 (WCAG 1.4.3).
        var under = Resolve((SolidColorBrush)Ui.Resources["SolidBackgroundFillColorBaseBrush"], new Rgba(0, 0, 0));
        var surface = Resolve((SolidColorBrush)Ui.Resources["CardBackgroundFillColorDefaultBrush"], under);
        var ratios = new Dictionary<string, double>();
        foreach (var state in new[] { "ready", "blocked", "saved" })
        {
            recordedQueue.ShowPhoneState(state);
            await RefreshNowAsync();
            ratios["firewall word " + state] = Contrast.Ratio(Resolve(firewallRow.WordBlock.Foreground, surface), surface);
            ratios["firewall sentence " + state] = Contrast.Ratio(Resolve(firewallRow.SentenceBlock.Foreground, surface), surface);
        }
        ratios["notifications word"] = Contrast.Ratio(Resolve(notificationsRow.WordBlock.Foreground, surface), surface);
        seen["text contrast"] = string.Join(", ", ratios.Select(r => FormattableString.Invariant($"{r.Key} {r.Value:0.00}")));
        Check("every word and sentence is at least 4.5:1 against the card", ratios.Values.All(r => r >= 4.5));

        recordedQueue.ShowPhoneState("ready");
        await RefreshNowAsync();
        _ = refresh.Focus(FocusState.Programmatic);
        UpdateLayout();
    }

    /// <summary>What the page shows, for the report.</summary>
    internal Dictionary<string, string> Shown()
    {
        UpdateLayout();
        static string Yes(bool value) => value ? "yes" : "no";
        bool Inside(FrameworkElement element) => element.ActualWidth <= 0 || element.TransformToVisual(scroller).TransformPoint(new Point(element.ActualWidth, 0)).X <= scroller.ViewportWidth + 0.5;
        return new()
        {
            ["title"] = card.Root.Visibility == Visibility.Visible ? PermissionsWords.Title : "",
            ["firewallWord"] = firewallRow.WordText,
            ["firewallSentence"] = firewallRow.SentenceText,
            ["notificationsWord"] = notificationsRow.WordText,
            ["notificationsSentence"] = notificationsRow.SentenceText,
            ["firewallName"] = AutomationProperties.GetName(firewallRow),
            ["notificationsName"] = AutomationProperties.GetName(notificationsRow),
            ["local"] = LocalText,
            ["announced"] = string.Join(" | ", Announce.Log),
            ["fits"] = Yes(new FrameworkElement[] { openSecurity, openNotifications }.All(Inside)),
            ["horizontalScroll"] = Yes(scroller.ScrollableWidth > 0.5),
        };
    }
}
#endif
