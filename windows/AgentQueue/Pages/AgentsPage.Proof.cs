#if TEST_HOOKS
using System.Text.Json.Nodes;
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

internal sealed partial class AgentsPage
{
    /// <summary>A captured run draws its spinner still, so a frame can settle (the launch check sets it).</summary>
    internal static bool StillSpinner { get; set; }

    private readonly TaskCompletionSource firstRead = new(TaskCreationOptions.RunContinuationsAsynchronously);
    private TaskCompletionSource? done;

    private void Finished(string action, string id)
    {
        done?.TrySetResult();
        TestJournal.Write($"done {action} {id}");
    }

    // Runs what the person does and waits for the page to finish the change it started.
    private async Task ChangedAsync(Action act, string step)
    {
        done = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        act();
        await Bounded(done.Task, step);
        UpdateLayout();
    }

    private AgentRow Row(string id) => rowViews.First(r => r.Id == id);

    private static ToggleState StateOf(ToggleSwitch toggle) => ((IToggleProvider)FrameworkElementAutomationPeer.CreatePeerForElement(toggle).GetPattern(PatternInterface.Toggle)).ToggleState;

    /// <summary>
    /// The page's proof, through its real controls and UI Automation providers, over the answer Go wrote and a recorded controller: every agent Go returned
    /// has a row with its state word, its file and Go's reason; the switches have their names, descriptions and toggle states; the keyboard reaches them in
    /// order; a switch sends the exact command and shows Go's answer; a Refresh during a change is dropped and a second change is refused in words, once;
    /// a change Go refuses is told in Go's words with the Mac's hint, said at once, the files are read again and the switch is marked; a read that fails
    /// keeps the rows; Copy asks the desktop for Go's instructions; and the sentences are readable against the card.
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
        catch (Exception failure)
        {
            // What had passed stays in the report with the failure, so a first run shows how far the page got.
            error = failure.ToString();
        }
        return new PageProof(checks, seen, error);
    }

    private async Task ProveStepsAsync(Dictionary<string, bool> checks, Dictionary<string, string> seen)
    {
        var fixture = (FixtureBackend)backend;
        var recorded = (RecordingDesktop)desktop;
        void Check(string what, bool ok) => checks[what] = ok;
        await Bounded(firstRead.Task, "the agents to be read once");
        UpdateLayout();
        var go = session.Status ?? throw new InvalidOperationException("The Agents proof needs the recorded agents.");
        AgentRow codex = Row("codex"), claude = Row("claude"), gemini = Row("gemini");

        // The Mac's words, in this computer's, and Go's.
        var text = AllText(this);
        seen["page text"] = string.Join(" | ", text);
        Check("the card, its subtitle for this account, the Mac's caption and Other harness are on the page", new[] { AgentsWords.Title, "For this Windows account", AgentsWords.Caption, AgentsWords.OtherTitle, AgentsWords.Disclosure }.All(text.Contains));
        Check("the other-harness sentence names the file Go reads, not the Mac's", otherText.Text == AgentsWords.OtherText(go.Registry) && !otherText.Text.Contains("~/.config", StringComparison.Ordinal));
        Check("no sentence names the Mac", !text.Any(t => t.Contains("macOS", StringComparison.Ordinal) || t.Contains("the Mac", StringComparison.OrdinalIgnoreCase)));
        Check("every agent Go returned has a row, in Go's order, named as Go names it", rowViews.Select(r => r.Id).SequenceEqual(go.Runners.Select(r => r.Id)) && rowViews.Select(r => r.NameText).SequenceEqual(go.Runners.Select(r => r.Name)));
        seen["rows"] = string.Join("; ", rowViews.Select(r => $"{r.NameText}|{r.WordText}|{(r.Toggle.IsOn ? "on" : "off")}|{(r.Toggle.IsEnabled ? "enabled" : "disabled")}|{r.PathText}|{r.ReasonText}"));
        Check("the state is a word beside each switch", rowViews.Select(r => r.WordText).SequenceEqual([AgentsWords.Installed, AgentsWords.NotInstalled, AgentsWords.NotInstalled]));
        Check("each row shows the file Go reads", rowViews.Select(r => r.PathText).SequenceEqual(go.Runners.Select(r => r.Path!)));
        Check("each switch shows what is installed", rowViews.Select(r => r.Toggle.IsOn).SequenceEqual([true, false, false]));
        Check("Go's reason shows under the agent it refuses, and only there", claude.ReasonText == go.Runners[1].Error && codex.ReasonText.Length == 0 && gemini.ReasonText.Length == 0);
        Check("an agent Go gave a reason for cannot be switched, the others can", !claude.Toggle.IsEnabled && codex.Toggle.IsEnabled && gemini.Toggle.IsEnabled);
        Check("Other harness has Go's instructions, collapsed", other.Root.Visibility == Visibility.Visible && instruction.Text == go.Instruction && !disclosure.IsExpanded);
        Check("a settled page shows no failure, no good news and no progress line", error.Visibility == Visibility.Collapsed && notice.Visibility == Visibility.Collapsed
            && updating.Visibility == Visibility.Collapsed && checking.Visibility == Visibility.Collapsed);

        // As UI Automation reads them.
        foreach (var row in rowViews)
        {
            var peer = FrameworkElementAutomationPeer.CreatePeerForElement(row.Toggle);
            seen[row.NameText + " peer"] = $"{peer.GetAutomationControlType()}, '{peer.GetName()}', {StateOf(row.Toggle)}, '{AutomationProperties.GetHelpText(row.Toggle)}'";
        }
        Check("each switch is named for its agent and is a toggle button", go.Runners.Zip(rowViews).All(p => FrameworkElementAutomationPeer.CreatePeerForElement(p.Second.Toggle) is { } peer
            && peer.GetName() == p.First.Name && peer.GetAutomationControlType() == AutomationControlType.Button));
        Check("each switch is helped by its state and its file, as the other pages' controls are", go.Runners.Zip(rowViews).All(p => AutomationProperties.GetHelpText(p.Second.Toggle) == AgentsWords.Help(p.First)));
        Check("a switch's toggle state is the agent's", StateOf(codex.Toggle) == ToggleState.On && StateOf(claude.Toggle) == ToggleState.Off && StateOf(gemini.Toggle) == ToggleState.Off);
        Check("Go's reason is the status of the agent it refuses", AutomationProperties.GetItemStatus(claude.Toggle) == go.Runners[1].Error && AutomationProperties.GetItemStatus(codex.Toggle).Length == 0);

        // Refresh is the app's command, as on the other pages: its keys (Ctrl+R and F5) and the tooltip that names them, and the key UI Automation reports.
        var refreshCommand = AppCommands.Refresh;
        Check("Refresh has the app's accelerators, its tooltip and the key a screen reader is told, as the other pages' Refresh has",
            refresh.KeyboardAccelerators.Count == refreshCommand.Shortcuts.Count && ToolTipService.GetToolTip(refresh) is string tip && tip == "Refresh (Ctrl+R)" && tip == refreshCommand.Tip
            && AutomationProperties.GetAcceleratorKey(refresh) == "Control+R");

        // The keyboard: Tab from Refresh, to the switches that can be used, in the page's order.
        var order = TabOrder(this, refresh);
        seen["tab order"] = string.Join(" > ", order);
        Check("Tab walks Refresh, Codex and Gemini CLI, and skips the switch that cannot be used", order.Take(3).SequenceEqual(["button Refresh", "switch Codex", "switch Gemini CLI"]) && !order.Contains("switch Claude Code"));

        // The files are read when the page opens and on Refresh.
        Check("the files were read once when the page opened", fixture.AgentReads == 1);
        await RefreshNowAsync();
        Check("Refresh reads them again", fixture.AgentReads == 2);

        // Turning a switch: the exact command, Go's answer shown, and the saved sentence said once per save.
        var sent = fixture.Changes.Count;
        var said = Announce.Log.Count;
        await ChangedAsync(() => gemini.Toggle.IsOn = true, "Gemini CLI to be installed");
        seen["install"] = string.Join(" ", fixture.Changes[^1]);
        Check("turning a switch on sends `agents install --runner gemini --json`, once", fixture.Changes.Count == sent + 1 && fixture.Changes[^1].SequenceEqual(["agents", "install", "--runner", "gemini", "--json"]));
        Check("Go's answer is shown: the word, the switch and its toggle state", gemini.WordText == AgentsWords.Installed && gemini.Toggle.IsOn && StateOf(gemini.Toggle) == ToggleState.On && session.Status!.Runners[2].Configured);
        Check("the saved sentence is the Mac's, shown and said once", notice.Visibility == Visibility.Visible && notice.Text == AgentsWords.Saved && Announce.Log.Count == said + 1 && Announce.Log[^1] == AgentsWords.Saved);
        Check("a good-news line has no failure beside it and no progress line after it", error.Visibility == Visibility.Collapsed && updating.Visibility == Visibility.Collapsed);
        await ChangedAsync(() => codex.Toggle.IsOn = false, "Codex to be removed");
        Check("turning an installed agent off sends `agents remove --runner codex --json`", fixture.Changes[^1].SequenceEqual(["agents", "remove", "--runner", "codex", "--json"]) && codex.WordText == AgentsWords.NotInstalled && !codex.Toggle.IsOn);
        Check("the next save is said again, once", Announce.Log.Count == said + 2 && Announce.Log[^1] == AgentsWords.Saved);
        Render();
        Render();
        Check("a redraw says nothing again", Announce.Log.Count == said + 2);

        // A change on its way: one at a time, Refresh does not snap the switch back, a second change is refused in words and said once.
        fixture.HoldChange = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var before = fixture.Changes.Count;
        var reads = fixture.AgentReads;
        said = Announce.Log.Count;
        done = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        gemini.Toggle.IsOn = false;
        Check("the change is sent once and the page says it is updating", fixture.Changes.Count == before + 1 && updating.Visibility == Visibility.Visible && session.Busy == AgentsBusy.Changing);
        Check("the switch shows the position that was asked for while the word still says what is installed", !gemini.Toggle.IsOn && gemini.WordText == AgentsWords.Installed);
        Check("the switches stay usable meanwhile, so the keyboard is not dropped", codex.Toggle.IsEnabled && gemini.Toggle.IsEnabled);
        await RefreshNowAsync();
        Check("Refresh during a change is dropped: nothing is read and the switch is not put back", fixture.AgentReads == reads && !gemini.Toggle.IsOn && gemini.WordText == AgentsWords.Installed);
        codex.Toggle.IsOn = true;
        Check("a second change meanwhile is not sent, is told once as Updating, and its switch goes back", fixture.Changes.Count == before + 1 && Announce.Log.Count == said + 1 && Announce.Log[^1] == AgentsWords.Updating && !codex.Toggle.IsOn);
        fixture.HoldChange.TrySetResult();
        await Bounded(done.Task, "the held change to finish");
        fixture.HoldChange = null;
        UpdateLayout();
        Check("Go's answer lands once the change is over, and the saved sentence is said once more", gemini.WordText == AgentsWords.NotInstalled && !gemini.Toggle.IsOn && Announce.Log.Count == said + 2 && Announce.Log[^1] == AgentsWords.Saved && updating.Visibility == Visibility.Collapsed);

        // Codex goes back in, so a state word of each kind is on the page for the contrast checks below.
        await ChangedAsync(() => codex.Toggle.IsOn = true, "Codex to be installed again");
        Check("an agent that was removed can be installed again", codex.WordText == AgentsWords.Installed && codex.Toggle.IsOn);

        // An agent Go has a reason against is put back, nothing sent or said.
        sent = fixture.Changes.Count;
        said = Announce.Log.Count;
        claude.Toggle.IsOn = true;
        Check("a switch Go has a reason against goes back, and nothing is sent or said", !claude.Toggle.IsOn && fixture.Changes.Count == sent && Announce.Log.Count == said);

        // A read that fails keeps the rows and is told in Go's words alone.
        fixture.FailNextAgents = true;
        await RefreshNowAsync();
        Check("a read that fails says why in the controller's words and leaves the rows", error.Text == "The recorded queue did not answer the agents." && rowViews.Count == 3 && Announce.Log.Count == said + 1 && Announce.Log[^1] == error.Text);
        await RefreshNowAsync();
        Check("the next Refresh takes the failure back", error.Visibility == Visibility.Collapsed && Announce.Log.Count == said + 1);

        // Copy: the disclosure is collapsed like the Mac's, and Copy asks the desktop for Go's instructions.
        Check("the instructions are collapsed, as the Mac's disclosure is", !disclosure.IsExpanded);
        disclosure.IsExpanded = true;
        UpdateLayout();
        Check("Copy is named for what it copies", AutomationProperties.GetName(copy) == AgentsWords.CopyInstructions);
        ((IInvokeProvider)FrameworkElementAutomationPeer.CreatePeerForElement(copy).GetPattern(PatternInterface.Invoke)).Invoke();
        Check("Copy asks the desktop for Go's instructions and nothing else", recorded.Requests.Count == 1 && recorded.Requests[0] == ("copy", go.Instruction));
        disclosure.IsExpanded = false;

        // The sentences are readable in this theme: the caution tone, the good news, the state words and the caption against the card they sit on, 4.5:1 (WCAG 1.4.3).
        var under = Resolve((SolidColorBrush)Ui.Resources["SolidBackgroundFillColorBaseBrush"], new Rgba(0, 0, 0));
        var card = Resolve((SolidColorBrush)Ui.Resources["CardBackgroundFillColorDefaultBrush"], under);
        error.Show("probe");
        notice.Show("probe", Tone.Positive, NoticeLine.Done);
        var ratios = new Dictionary<string, double>
        {
            ["caution text"] = Contrast.Ratio(Resolve(error.Label.Foreground, card), card),
            ["good news"] = Contrast.Ratio(Resolve(notice.Label.Foreground, card), card),
            ["Go's reason"] = Contrast.Ratio(Resolve(claude.ReasonBlock.Foreground, card), card),
            ["installed word"] = Contrast.Ratio(Resolve(codex.WordBlock.Foreground, card), card),
            ["not installed word"] = Contrast.Ratio(Resolve(claude.WordBlock.Foreground, card), card),
            ["caption"] = Contrast.Ratio(Resolve(caption.Foreground, card), card),
        };
        error.Hide();
        notice.Hide();
        seen["text contrast"] = string.Join(", ", ratios.Select(r => FormattableString.Invariant($"{r.Key} {r.Value:0.00}")));
        Check("every sentence and state word is at least 4.5:1 against the card", ratios.Values.All(r => r >= 4.5));

        // The keyboard stays with the agent it was on: across a Refresh, when the list changes around it, and, when its row is gone, with the row in its place.
        UIElement? Focused() => FocusManager.GetFocusedElement(XamlRoot) as UIElement;
        _ = codex.Toggle.Focus(FocusState.Keyboard);
        await RefreshNowAsync();
        Check("a Refresh keeps the keyboard on the agent's own switch", ReferenceEquals(Focused(), codex.Toggle) && ReferenceEquals(Row("codex"), codex));
        var withClaude = fixture.RecordedAgentsJson();
        var withoutClaude = JsonNode.Parse(withClaude)!.AsObject();
        withoutClaude["runners"]!.AsArray().RemoveAt(1);
        _ = gemini.Toggle.Focus(FocusState.Keyboard);
        fixture.ReplaceAgents(withoutClaude.ToJsonString());
        await RefreshNowAsync();
        Check("when the list changes around it the keyboard follows the agent to its new switch", rowViews.Count == 2 && !ReferenceEquals(Row("gemini"), gemini) && ReferenceEquals(Focused(), Row("gemini").Toggle));
        withoutClaude["runners"]!.AsArray().RemoveAt(1);
        _ = Row("gemini").Toggle.Focus(FocusState.Keyboard);
        fixture.ReplaceAgents(withoutClaude.ToJsonString());
        await RefreshNowAsync();
        Check("when its row is gone the keyboard goes to the row in its place", rowViews.Count == 1 && ReferenceEquals(Focused(), Row("codex").Toggle));
        fixture.ReplaceAgents(withClaude);
        await RefreshNowAsync();
        codex = Row("codex");
        claude = Row("claude");
        gemini = Row("gemini");
        Check("the list is back as Go has it", rowViews.Select(r => r.Id).SequenceEqual(["codex", "claude", "gemini"]));

        // A change Go refuses: told in Go's words with the Mac's hint, said at once, the files read again, the switch marked invalid. The page is left like this for the capture.
        fixture.RefuseNextChange = "The controller said no.";
        reads = fixture.AgentReads;
        said = Announce.Log.Count;
        await ChangedAsync(() => codex.Toggle.IsOn = false, "a refused change to be told");
        var sentence = "The controller said no. Refresh status before retrying; some changes may have been saved.";
        Check("a change Go refuses is told in Go's words with the Mac's hint", error.Visibility == Visibility.Visible && error.Text == sentence && notice.Visibility == Visibility.Collapsed);
        Check("and is said at once, once", Announce.Log.Count == said + 1 && Announce.Log[^1] == sentence);
        Check("and the files were read again, so the switch shows what is installed", fixture.AgentReads == reads + 1 && codex.Toggle.IsOn && codex.WordText == AgentsWords.Installed);
        Check("and that switch is marked invalid with the sentence as its status, and no other", !AutomationProperties.GetIsDataValidForForm(codex.Toggle) && AutomationProperties.GetItemStatus(codex.Toggle) == sentence
            && AutomationProperties.GetIsDataValidForForm(gemini.Toggle));
        // A clipboard that refuses is told on its own line: it is not hidden behind Go's failure, said once, and gone with the next Refresh.
        disclosure.IsExpanded = true;
        UpdateLayout();
        recorded.RefuseCopy = "The clipboard is busy.";
        said = Announce.Log.Count;
        ((IInvokeProvider)FrameworkElementAutomationPeer.CreatePeerForElement(copy).GetPattern(PatternInterface.Invoke)).Invoke();
        var copySentence = "Cannot copy the instructions: The clipboard is busy.";
        Check("a copy the clipboard refuses is told on its own line while Go's failure stays on screen", copyNotice.Visibility == Visibility.Visible && copyNotice.Text == copySentence && error.Visibility == Visibility.Visible && error.Text == sentence);
        Check("and is said once, interrupting", Announce.Log.Count == said + 1 && Announce.Log[^1] == copySentence);
        Render();
        Check("a redraw does not say it again", Announce.Log.Count == said + 1);
        await RefreshNowAsync();
        Check("Refresh takes back both lines", copyNotice.Visibility == Visibility.Collapsed && error.Visibility == Visibility.Collapsed);
        recorded.RefuseCopy = "The clipboard is busy.";
        ((IInvokeProvider)FrameworkElementAutomationPeer.CreatePeerForElement(copy).GetPattern(PatternInterface.Invoke)).Invoke();
        await ChangedAsync(() => gemini.Toggle.IsOn = true, "a change after a refused copy");
        Check("a change takes the copy failure back with it, and draws that at once", copyNotice.Visibility == Visibility.Collapsed && gemini.WordText == AgentsWords.Installed);
        disclosure.IsExpanded = false;

        // The page is left showing a refused change for the capture.
        fixture.RefuseNextChange = "The controller said no.";
        await ChangedAsync(() => gemini.Toggle.IsOn = false, "a refused change to be left on the page");
        _ = refresh.Focus(FocusState.Programmatic);
        // The runner's window is short: the capture shows the failure, which is below the fold.
        UpdateLayout();
        error.StartBringIntoView(new BringIntoViewOptions { AnimationDesired = false });
        UpdateLayout();
    }

    /// <summary>What the page shows, for the report.</summary>
    internal Dictionary<string, string> Shown()
    {
        UpdateLayout();
        static string Yes(bool value) => value ? "yes" : "no";
        // Every switch sits inside the page's width, and the page does not scroll sideways: nothing is clipped or pushed out of a narrow window.
        var fits = rowViews.All(r => r.Toggle.ActualWidth > 0 && r.Toggle.TransformToVisual(scroller).TransformPoint(new Point(r.Toggle.ActualWidth, 0)).X <= scroller.ViewportWidth + 0.5);
        return new()
        {
            ["rows"] = string.Join(";", rowViews.Select(r => $"{r.NameText}|{r.WordText}|{(r.Toggle.IsOn ? "on" : "off")}|{(r.Toggle.IsEnabled ? "enabled" : "disabled")}|{r.PathText}|{r.ReasonText}")),
            ["other"] = other.Root.Visibility == Visibility.Visible ? otherText.Text : "",
            ["instruction"] = instruction.Text,
            ["error"] = error.Visibility == Visibility.Visible ? error.Text : "",
            ["saved"] = notice.Text,
            ["checking"] = Yes(checking.Visibility == Visibility.Visible),
            ["updating"] = Yes(updating.Visibility == Visibility.Visible),
            ["caption"] = Yes(caption.Visibility == Visibility.Visible && caption.Text == AgentsWords.Caption),
            ["subtitle"] = agents.Subtitle.Text,
            ["announced"] = string.Join(" | ", Announce.Log),
            ["fits"] = Yes(fits),
            ["horizontalScroll"] = Yes(scroller.ScrollableWidth > 0.5),
        };
    }
}
#endif
