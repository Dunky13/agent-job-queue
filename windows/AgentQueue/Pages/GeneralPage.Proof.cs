#if TEST_HOOKS
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Automation.Provider;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;
using static AgentQueue.Pages.ProofKit;

namespace AgentQueue.Pages;

internal sealed partial class GeneralPage
{
    private readonly TaskCompletionSource firstRead = new(TaskCreationOptions.RunContinuationsAsynchronously);
    private TaskCompletionSource? changeDone;

    // Waits until no read or change is running and none is remembered: yielding to the dispatcher, not sleeping.
    private async Task QuietAsync()
    {
        while (reading || changing || readAgain) await Task.Yield();
    }

    // Runs what the person does and waits for the page to finish what it started.
    private async Task ChangedAsync(Action act, string step)
    {
        changeDone = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        act();
        await Bounded(changeDone.Task, step);
        UpdateLayout();
    }

    /// <summary>
    /// The page's proof, through its real controls and a recorded registry (never the machine's own Run key): the Mac's words in Windows' "sign in",
    /// the switch with its name and its toggle state to UI Automation, the exact keyboard walk, turning the entry on and off with the exact command
    /// written, an entry another tool changed read back as it is (turned off in Startup apps, something else, no installation, unreadable),
    /// a failed write told and announced with the switch marked invalid, and an entry that Startup apps keeps off told as the outcome of asking.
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
        void Check(string what, bool ok) => checks[what] = ok;
        var registry = RecordedLoginRegistry.Current ?? throw new InvalidOperationException("The General proof needs a recorded registry.");
        var recorded = (RecordingDesktop)desktop;
        await Bounded(firstRead.Task, "the sign-in entry to be read once");
        UpdateLayout();
        var peer = (ToggleSwitchAutomationPeer)FrameworkElementAutomationPeer.CreatePeerForElement(toggle);
        var toggled = (IToggleProvider)peer.GetPattern(PatternInterface.Toggle);

        // Windows' words for the Mac's: every sentence says "sign in", none says "log in" or "login".
        var text = AllText(this);
        seen["page text"] = string.Join(" | ", text);
        Check("the card, the row and the Mac's caption are in Windows' words", new[] { "Sign-in", "Open Agent Queue at sign-in", LoginWords.SignIn(LoginWords.Caption) }.All(text.Contains));
        Check("the sentence is the Mac's for an entry that is not there, with 'sign-in'", stateText.Text == "Agent Queue does not open at sign-in. Setup and updates leave it off.");
        Check("nothing on the page says log in or login", !text.Any(t => t.Contains("log in", StringComparison.OrdinalIgnoreCase) || t.Contains("login", StringComparison.OrdinalIgnoreCase)));
        Check("the switch is named for what it does", AutomationProperties.GetName(toggle) == "Open Agent Queue at sign-in" && peer.GetName() == "Open Agent Queue at sign-in");
        Check("the switch is a toggle to UI Automation, off, and usable", peer.GetAutomationControlType() == AutomationControlType.Button && toggled.ToggleState == ToggleState.Off && toggle.IsEnabled);
        seen["switch peer"] = $"{peer.GetAutomationControlType()}, '{peer.GetName()}', {toggled.ToggleState}";
        Check("the Startup apps button is not there while nothing turned the entry off", startupApps.Visibility == Visibility.Collapsed);
        var order = TabOrder(this, refresh);
        seen["tab order"] = string.Join(" > ", order);
        Check("Tab walks Refresh and the switch, in that order and no further", order.SequenceEqual(["button Refresh", "switch Open Agent Queue at sign-in"]));

        // Turning it on writes exactly the installed executable, quoted, with the background flag, and reads the registry back.
        var exe = Environment.ProcessPath!;
        await ChangedAsync(() => toggle.IsOn = true, "the entry to be written");
        seen["writes"] = string.Join("; ", registry.Writes);
        Check("turning the switch on writes the quoted executable and --background", registry.Writes.SequenceEqual([$"write \"{exe}\" --background"]));
        Check("the page shows what the registry now says", toggle.IsOn && stateText.Text == "Agent Queue opens when you sign in." && state?.Kind == LoginKind.Enabled && toggled.ToggleState == ToggleState.On);
        await ChangedAsync(() => toggle.IsOn = false, "the entry to be removed");
        Check("turning it off removes the entry", registry.Writes[^1] == "delete" && !toggle.IsOn && state?.Kind == LoginKind.NotRegistered);

        // What another tool did while the app ran, read back as it is.
        registry.ChangedElsewhere(login.Command, [3, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8]);
        await ReadAsync();
        UpdateLayout();
        seen["turned off"] = stateText.Text;
        Check("an entry the user turned off in Startup apps shows the switch off, and says why", !toggle.IsOn && stateText.Text == LoginWords.TurnedOff && state?.Kind == LoginKind.TurnedOffInStartupApps);
        Check("and the switch cannot be used, so it never undoes the user's choice", !toggle.IsEnabled && registry.Writes.Count == 2);
        Check("and the page offers Startup apps", startupApps.Visibility == Visibility.Visible && AutomationProperties.GetName(startupApps) == "Open Startup apps");
        var withButton = TabOrder(this, refresh);
        seen["tab order with the button"] = string.Join(" > ", withButton);
        Check("Tab walks Refresh and the Startup apps button, the disabled switch is skipped", withButton.SequenceEqual(["button Refresh", "button Open Startup apps"]));
        _ = startupApps.Focus(FocusState.Keyboard);
        ((IInvokeProvider)FrameworkElementAutomationPeer.CreatePeerForElement(startupApps).GetPattern(PatternInterface.Invoke)).Invoke();
        Check("the button asks Windows for Startup apps and nothing else", recorded.Requests.Count == 1 && recorded.Requests[0] == ("startup-apps", "ms-settings:startupapps"));
        registry.ChangedElsewhere(null, null);
        await ReadAsync();
        UpdateLayout();
        Check("once the entry is gone the switch is usable again and the button is hidden", toggle.IsEnabled && !toggle.IsOn && startupApps.Visibility == Visibility.Collapsed);

        registry.ChangedElsewhere("\"C:\\Other place\\AgentQueue.exe\"", null);
        await ReadAsync();
        Check("an entry that starts something else shows the switch off, and says so", !toggle.IsOn && toggle.IsEnabled && stateText.Text == LoginWords.Different);
        await ChangedAsync(() => toggle.IsOn = true, "the entry to be written over");
        Check("turning the switch on writes it again over the other command", state?.Kind == LoginKind.Enabled && registry.Writes[^1] == $"write \"{exe}\" --background");

        // A copy that is not the installed one is not the one to start at sign-in.
        registry.ChangedElsewhere(null, null);
        registry.InstalledAt = null;
        await ReadAsync();
        UpdateLayout();
        Check("a copy that is not installed says the Mac's sentence in Windows' words and the switch cannot be used", !toggle.IsEnabled && !toggle.IsOn && stateText.Text == "This copy of Agent Queue cannot be a sign-in item. Open the installed app to change it.");
        registry.InstalledAt = exe[..exe.LastIndexOf('\\')];

        // Failures are told, announced, and the switch is marked invalid.
        registry.FailNextWrite = true;
        await ReadAsync();
        var said = Announce.Log.Count;
        await ChangedAsync(() => toggle.IsOn = true, "a failed write to be told");
        Check("a write that fails is told in the Mac's words", error.Text == "Could not change the sign-in item. Access to the registry key is denied.");
        Check("and announced, and the switch shows what the registry says and is marked invalid", Announce.Log.Count == said + 1 && Announce.Log[^1] == error.Text && !toggle.IsOn && !AutomationProperties.GetIsDataValidForForm(toggle) && AutomationProperties.GetItemStatus(toggle) == error.Text);
        await ReadAsync(explicitRead: false);
        Check("the window coming back keeps a failure the person may not have read", error.Visibility == Visibility.Visible && !AutomationProperties.GetIsDataValidForForm(toggle));
        await ReadAsync();
        Check("the person's own next read (Refresh) mends it", error.Visibility == Visibility.Collapsed && AutomationProperties.GetIsDataValidForForm(toggle));

        // Startup apps keeps the entry off even though the switch was turned on: that is the outcome, and it is said.
        registry.ChangedElsewhere(null, [3, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8]);
        await ReadAsync();
        said = Announce.Log.Count;
        _ = toggle.Focus(FocusState.Keyboard);
        var focusedBefore = ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), toggle);
        await ChangedAsync(() => toggle.IsOn = true, "the outcome of asking while Startup apps keeps it off");
        Check("the keyboard was on the switch, and moves to Startup apps when the switch turns itself off", focusedBefore && !toggle.IsEnabled && ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), startupApps));
        Check("turning it on while Startup apps keeps it off is told, and the switch stays off", !toggle.IsOn && error.Text == LoginWords.TurnedOff && Announce.Log.Count == said + 1 && state?.Kind == LoginKind.TurnedOffInStartupApps);

        // The person turns the entry on in Startup apps and comes back to the window: the page shows what the registry says now, the outcome that no
        // longer holds goes, and the keyboard, which was on Startup apps, goes back to the switch.
        registry.ChangedElsewhere(login.Command, [2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0]);
        await ReadAsync(explicitRead: false);
        UpdateLayout();
        Check("coming back after turning the entry on in Startup apps shows it on, with no stale failure", toggle.IsOn && toggle.IsEnabled && startupApps.Visibility == Visibility.Collapsed && error.Visibility == Visibility.Collapsed && AutomationProperties.GetIsDataValidForForm(toggle));
        Check("and the keyboard goes from the vanished Startup apps button to the switch", ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), toggle));

        // A read that began before a change and answers after it is dropped; a read asked for while a change is written does not read at all.
        registry.ChangedElsewhere(null, null);
        await ReadAsync();
        registry.ReadHeld = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        registry.HoldRead = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var releaseRead = registry.HoldRead;
        var stale = ReadAsync(explicitRead: false);
        // The held read is the one that started first: nothing else happens until the registry has it.
        await Bounded(registry.ReadHeld.Task, "the registry to hold the older read");
        await ChangedAsync(() => toggle.IsOn = true, "the entry to be written while an older read is held");
        releaseRead.TrySetResult();
        await Bounded(stale, "the held read to answer");
        Check("a read that began before a change and answered after it does not undo what the change showed", toggle.IsOn && state?.Kind == LoginKind.Enabled && stateText.Text == "Agent Queue opens when you sign in.");
        await ChangedAsync(() => toggle.IsOn = false, "the entry to be removed again");
        registry.HoldWrite = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var releaseWrite = registry.HoldWrite;
        changeDone = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        toggle.IsOn = true;
        var readsBefore = registry.Reads;
        await ReadAsync();
        Check("a read asked for while a change is being written reads nothing: the change reads for itself", registry.Reads == readsBefore && changing);
        releaseWrite.TrySetResult();
        await Bounded(changeDone.Task, "the held write to finish");
        await Bounded(QuietAsync(), "the remembered read to run");
        Check("and the change's own read-back is what is shown", toggle.IsOn && state?.Kind == LoginKind.Enabled);

        // A read asked for while an older read is in flight, which is then dropped, is not lost with it: another tool changed the entry after the change read it back.
        registry.ChangedElsewhere(null, null);
        await ReadAsync();
        registry.ReadHeld = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        registry.HoldRead = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var releaseSecond = registry.HoldRead;
        var staleSecond = ReadAsync(explicitRead: false);
        await Bounded(registry.ReadHeld.Task, "the registry to hold the older read");
        await ChangedAsync(() => toggle.IsOn = true, "the entry to be written while an older read is held, again");
        registry.ChangedElsewhere(login.Command, [3, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8]);
        await ReadAsync();
        releaseSecond.TrySetResult();
        await Bounded(staleSecond, "the held read to answer");
        await Bounded(QuietAsync(), "the remembered read to run");
        Check("a read asked for while an older read was in flight still runs when that one is dropped", state?.Kind == LoginKind.TurnedOffInStartupApps && !toggle.IsEnabled);
        registry.ChangedElsewhere(null, null);
        await ReadAsync();

        // The keyboard on the switch, and the registry cannot be read: the switch turns itself off, and the keyboard goes to Refresh (Startup apps is not there).
        _ = toggle.Focus(FocusState.Keyboard);
        registry.Unreadable = true;
        said = Announce.Log.Count;
        await ReadAsync();
        UpdateLayout();
        Check("a registry that cannot be read says so once, in the state line, and the switch cannot be used", !toggle.IsEnabled && stateText.Text == "Could not read the sign-in item. Access to the registry key is denied." && error.Visibility == Visibility.Collapsed);
        Check("and the keyboard goes from the switch to Refresh", ReferenceEquals(FocusManager.GetFocusedElement(XamlRoot), refresh));
        Check("and says it to a screen reader", Announce.Log.Count == said + 1 && Announce.Log[^1] == stateText.Text && AutomationProperties.GetItemStatus(toggle) == stateText.Text);
        await ReadAsync(explicitRead: false);
        Check("the window coming back does not say it again", Announce.Log.Count == said + 1);
        await ReadAsync();
        Check("Refresh does", Announce.Log.Count == said + 2);
        registry.Unreadable = false;
        await ReadAsync();
        Check("and it recovers when it can", toggle.IsEnabled && error.Visibility == Visibility.Collapsed && AutomationProperties.GetIsDataValidForForm(toggle));

        // The sentences are readable in this theme: 4.5:1 against the card (WCAG 1.4.3).
        var under = Resolve((Microsoft.UI.Xaml.Media.SolidColorBrush)Ui.Resources["SolidBackgroundFillColorBaseBrush"], new Rgba(0, 0, 0));
        var cardColor = Resolve((Microsoft.UI.Xaml.Media.SolidColorBrush)Ui.Resources["CardBackgroundFillColorDefaultBrush"], under);
        error.Show("probe");
        var ratios = new[] { Contrast.Ratio(Resolve(error.Label.Foreground, cardColor), cardColor), Contrast.Ratio(Resolve(stateText.Foreground, cardColor), cardColor) };
        error.Hide();
        seen["text contrast"] = string.Join(", ", ratios.Select(r => r.ToString("0.00", System.Globalization.CultureInfo.InvariantCulture)));
        Check("the notice and the state sentence are at least 4.5:1 against the card", ratios.All(r => r >= 4.5));

        // Leave the page as it opens, for the capture: the entry is off, as the recording began.
        registry.ChangedElsewhere(null, null);
        await ReadAsync();
        _ = refresh.Focus(FocusState.Programmatic);
        UpdateLayout();
    }

    /// <summary>What the page shows, for the report.</summary>
    internal Dictionary<string, string> Shown() => new()
    {
        ["toggle"] = toggle.IsOn ? "on" : "off",
        ["enabled"] = toggle.IsEnabled ? "yes" : "no",
        ["state"] = stateText.Text,
        ["error"] = error.Text,
        ["startupApps"] = startupApps.Visibility == Visibility.Visible ? "shown" : "hidden",
    };
}
#endif
