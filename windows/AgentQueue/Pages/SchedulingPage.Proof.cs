#if TEST_HOOKS
using System.Globalization;
using System.Text.Json.Nodes;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Automation.Provider;
using Microsoft.UI.Xaml.Controls;
using static AgentQueue.Pages.ProofKit;

namespace AgentQueue.Pages;

internal sealed partial class SchedulingPage
{
    private static readonly string[] SpinParts = ["UpSpinButton", "DownSpinButton"];
    private readonly TaskCompletionSource firstRead = new(TaskCreationOptions.RunContinuationsAsynchronously);
    private TaskCompletionSource? done;

    // Waits until no read or save is running and none is remembered: yielding to the dispatcher, not sleeping.
    private async Task QuietAsync()
    {
        while (reading || saving || changing || readAgain) await Task.Yield();
    }

    // A change as the daemon makes it: the recorded queue is replaced and read, and the page has drawn what it announced when this returns.
    private async Task ReplaceAsync(JsonObject status)
    {
        var announced = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void Announced() => announced.TrySetResult();
        monitor.Changed += Announced;
        try
        {
            ((FixtureBackend)monitor.Backend).Replace(status.ToJsonString());
            _ = monitor.RefreshAsync();
            await Bounded(announced.Task, "the monitor to announce a replaced status");
        }
        finally
        {
            monitor.Changed -= Announced;
        }
        UpdateLayout();
        await Task.Yield();
    }

    // The frame is the caution color of the theme the page is in while the control is refused; otherwise it draws nothing.
    private bool HasCautionBorder(FrameworkElement control) =>
        control.Parent is Border { BorderBrush: Microsoft.UI.Xaml.Media.SolidColorBrush found }
        && ThemeBrush(Ui.Resources, ActualTheme == ElementTheme.Dark ? "Dark" : "Light", "AqCautionBrush") is { } caution && found.Color.Equals(caution.Color);

    private static JsonObject Edit(string raw, Action<JsonObject> edit)
    {
        var root = JsonNode.Parse(raw)!.AsObject();
        edit(root);
        return root;
    }

    // Runs what the person does and waits for the page to finish what it started; the page signals when a change or a save is over.
    private async Task DoneAfterAsync(Action act, string step)
    {
        done = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        act();
        await Bounded(done.Task, step);
        UpdateLayout();
    }

    /// <summary>
    /// The page's proof, through its real controls and UI Automation providers: Go's choices and range are what the controls offer, the controls
    /// have their names and values, the keyboard reaches them in order, a value outside Go's range or that is no whole number is refused with Go's
    /// sentence, never sent, marked invalid and announced once per event, a saved headroom is sent with the Mac's arguments and read back, a newer
    /// value replaces one not sent yet, a failed save and a refused change are told in words and the control goes back to Go's value, and every
    /// state the Mac has (reading, unreadable, no scheduler, offline) is drawn.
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
        var fixture = (FixtureBackend)monitor.Backend;
        void Check(string what, bool ok) => checks[what] = ok;
        var original = monitor.LatestRaw ?? throw new InvalidOperationException("The Scheduling proof needs a recorded status.");
        await Bounded(firstRead.Task, "the headroom to be read once");
        UpdateLayout();
        var recorded = settings ?? throw new InvalidOperationException("The Scheduling proof needs the recorded headroom.");

        // The Mac's words, every sentence of the page.
        var text = AllText(this);
        seen["page text"] = string.Join(" | ", text);
        foreach (var (title, subtitle, row, caption) in new[] { SchedulingWords.Parallel, SchedulingWords.Mode })
            Check($"{title}: title, subtitle, row and the Mac's caption in this computer's words", new[] { title, subtitle, row, Words.Platform(caption) }.All(text.Contains));
        Check("Headroom: title, subtitle, both rows", new[] { SchedulingWords.Headroom.Title, SchedulingWords.Headroom.Subtitle, SchedulingWords.Headroom.Memory, SchedulingWords.Headroom.Cpu }.All(text.Contains));
        Check("the headroom caption ends with Go's range sentence", headroomCaption.Text == $"Extra jobs start only while this much stays free. It never holds back the jobs the limit allows. {recorded.Range.Text}");
        Check("the page says nothing the Mac does not, and no sentence names the Mac", !text.Any(t => t.Contains("the Mac", StringComparison.OrdinalIgnoreCase)));
        Check("the over-headroom notice has its numbers, spelled as the job rows spell them", overHeadroom.Visibility == Visibility.Visible && overHeadroom.Text.Contains("1.2 GiB of memory is free (7%)", StringComparison.Ordinal));

        // Go's choices and the queue's own value.
        var limits = limitBox.Items.OfType<ComboBoxItem>().ToList();
        var modes = modeBox.Items.OfType<ComboBoxItem>().ToList();
        seen["limit"] = string.Join(",", limits.Select(i => $"{i.Content}{(i.IsEnabled ? "" : " (not selectable)")}")) + $" selected {(limitBox.SelectedItem as ComboBoxItem)?.Content}";
        seen["mode"] = string.Join(",", modes.Select(i => $"{i.Content}{(i.IsEnabled ? "" : " (not selectable)")}")) + $" selected {(modeBox.SelectedItem as ComboBoxItem)?.Content}";
        Check("the limit offers Go's choices, 1 to 8", string.Join(",", limits.Select(i => i.Content)) == "1,2,3,4,5,6,7,8");
        Check("the limit shows the queue's own limit", (limitBox.SelectedItem as ComboBoxItem)?.Tag is 1);
        Check("a choice Go does not offer is shown but cannot be chosen", !limits[0].IsEnabled && limits.Skip(1).All(i => i.IsEnabled));
        Check("the modes are Go's, Fixed and Adaptive", string.Join(",", modes.Select(i => i.Content)) == "Fixed,Adaptive");
        Check("the mode shows the scheduler's own mode", (modeBox.SelectedItem as ComboBoxItem)?.Tag is "adaptive");
        Check("both menus are usable while the queue answers", limitBox.IsEnabled && modeBox.IsEnabled);
        Check("the limit's help is the Mac's, with Go's range", AutomationProperties.GetHelpText(limitBox) == "How many jobs run at a time, 1 to 8. Lowering the limit lets active jobs finish.");
        Check("the headroom boxes show Go's values, bounded by Go's range", memoryBox.Value == recorded.HeadroomMemory && cpuBox.Value == recorded.HeadroomCpu
            && memoryBox.Minimum == recorded.Range.Min && memoryBox.Maximum == recorded.Range.Max && cpuBox.Minimum == recorded.Range.Min && cpuBox.Maximum == recorded.Range.Max);
        Check("the headroom boxes are named for what they set", AutomationProperties.GetName(memoryBox) == "Memory headroom" && AutomationProperties.GetName(cpuBox) == "CPU headroom");
        // WinUI names a number box's spin buttons "Increase" and "Decrease" alone, which two boxes make four of the same name.
        seen["spin buttons"] = string.Join(" | ", new[] { memoryBox, cpuBox }.SelectMany(box => SpinParts.Select(part => Ui.PartName(box, part))));
        Check("the spin buttons are named with their field", Ui.PartName(memoryBox, "UpSpinButton") == "Increase Memory headroom" && Ui.PartName(memoryBox, "DownSpinButton") == "Decrease Memory headroom"
            && Ui.PartName(cpuBox, "UpSpinButton") == "Increase CPU headroom" && Ui.PartName(cpuBox, "DownSpinButton") == "Decrease CPU headroom");
        Check("the headroom boxes say Go's range", AutomationProperties.GetHelpText(memoryBox) == recorded.Range.Text);

        // As UI Automation reads them.
        foreach (var (name, control, kind) in new (string, FrameworkElement, AutomationControlType)[]
        {
            (SchedulingWords.PickerLimitName, limitBox, AutomationControlType.ComboBox),
            (SchedulingWords.PickerMode, modeBox, AutomationControlType.ComboBox),
            ("Memory headroom", memoryBox, AutomationControlType.Spinner),
            ("CPU headroom", cpuBox, AutomationControlType.Spinner),
        })
        {
            var peer = FrameworkElementAutomationPeer.CreatePeerForElement(control);
            seen[name + " peer"] = $"{peer.GetAutomationControlType()}, '{peer.GetName()}'";
            Check($"{name} is named for UI Automation", peer.GetName() == name);
            Check($"{name} is a {kind}", peer.GetAutomationControlType() == kind || (kind == AutomationControlType.Spinner && peer.GetAutomationControlType() is AutomationControlType.Edit or AutomationControlType.Spinner));
        }
        var range = FrameworkElementAutomationPeer.CreatePeerForElement(memoryBox).GetPattern(PatternInterface.RangeValue) as IRangeValueProvider;
        seen["memory headroom range"] = $"{range?.Minimum}..{range?.Maximum} = {range?.Value}";
        Check("a headroom box exposes its range and value to UI Automation", range is { IsReadOnly: false } && range.Minimum == recorded.Range.Min && range.Maximum == recorded.Range.Max && range.Value == recorded.HeadroomMemory);

        // The keyboard: Tab from Refresh, in the page's order and no further.
        var order = TabOrder(this, refresh);
        seen["tab order"] = string.Join(" > ", order);
        Check("Tab walks Refresh, the limit, the mode, the memory and the CPU headroom, in that order and no further",
            order.SequenceEqual(["button Refresh", "combo " + SchedulingWords.PickerLimitName, "combo " + SchedulingWords.PickerMode, "number Memory headroom", "number CPU headroom"]));
        _ = scroller.ChangeView(0, 0, null, disableAnimation: true);

        // The headroom is read when the page opens and on Refresh, and the poll does not read it.
        var reads = fixture.SettingsReads;
        Check("the headroom was read once when the page opened", reads == 1);
        await monitor.RefreshAsync();
        await monitor.RefreshAsync();
        Check("an update of the queue does not read the headroom again", fixture.SettingsReads == reads);
        await RefreshNowAsync();
        Check("Refresh reads the headroom again", fixture.SettingsReads == reads + 1);

        // A value Go refuses: its own sentence, never sent, the box marked invalid, said once per event.
        var sent = fixture.Changes.Count;
        var said = Announce.Log.Count;
        memoryBox.Value = 99;
        Check("a headroom above Go's range is refused with Go's sentence", error.Text == recorded.Range.MemoryError && error.Visibility == Visibility.Visible);
        Check("and is not sent", fixture.Changes.Count == sent);
        Check("and the box is marked invalid, with the sentence as its status", !AutomationProperties.GetIsDataValidForForm(memoryBox) && AutomationProperties.GetItemStatus(memoryBox) == recorded.Range.MemoryError);
        Check("and the person's own value stays in the box", memoryBox.Value == 99);
        Check("and its frame takes the sentence's color, until it is mended", HasCautionBorder(memoryBox) && !HasCautionBorder(cpuBox));
        Check("and is announced", Announce.Log.Count == said + 1 && Announce.Log[^1] == recorded.Range.MemoryError);
        memoryBox.Value = 98;
        Check("the same refusal again is announced again", Announce.Log.Count == said + 2 && Announce.Log[^1] == recorded.Range.MemoryError);
        // A refused control's frame follows a change of theme while the refusal is on screen: the page is put in the other theme and the frame is read there.
        var wasDark = ActualTheme == ElementTheme.Dark;
        RequestedTheme = wasDark ? ElementTheme.Light : ElementTheme.Dark;
        UpdateLayout();
        await Task.Yield();
        Check("the frame of a refused control takes the other theme's caution color when the theme changes", (ActualTheme == ElementTheme.Dark) != wasDark && HasCautionBorder(memoryBox));
        RequestedTheme = ElementTheme.Default;
        UpdateLayout();
        await Task.Yield();
        Check("and the first theme's when it changes back", (ActualTheme == ElementTheme.Dark) == wasDark && HasCautionBorder(memoryBox));
        cpuBox.Value = 4;
        Check("a CPU headroom below the range gets the CPU sentence", error.Text == recorded.Range.CpuError && !AutomationProperties.GetIsDataValidForForm(cpuBox));
        memoryBox.Value = 12.5;
        Check("a headroom that is not a whole percent is refused", error.Text == recorded.Range.MemoryError && fixture.Changes.Count == sent);
        memoryBox.Value = double.NaN;
        Check("a headroom that is no number is refused", error.Text == recorded.Range.MemoryError && fixture.Changes.Count == sent && Announce.Log.Count == said + 5);

        // A value Go accepts: sent with the Mac's arguments, read back, said in Go's sentence.
        await DoneAfterAsync(() => memoryBox.Value = 25, "a headroom to be saved");
        seen["saved"] = notice.Text;
        Check("a headroom inside the range is sent as `settings set headroom.memory 25 --json`", fixture.Changes.Count == sent + 1 && fixture.Changes[^1].SequenceEqual(["settings", "set", "headroom.memory", "25", "--json"]));
        Check("and Go's sentence is shown, and said", notice.Text == "Memory headroom saved. The next admission decision uses it." && Announce.Log[^1] == notice.Text && error.Visibility == Visibility.Collapsed);
        Check("and the frame draws nothing again", !HasCautionBorder(memoryBox));
        Check("and the box is valid again and shows Go's reading", AutomationProperties.GetIsDataValidForForm(memoryBox) && memoryBox.Value == 25 && settings!.HeadroomMemory == 25);
        Check("the other box's earlier refusal is mended too", AutomationProperties.GetIsDataValidForForm(cpuBox));

        // Held-down steps: one write at a time, and a newer value replaces one not sent yet.
        fixture.HoldChange = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var before = fixture.Changes.Count;
        await DoneAfterAsync(() =>
        {
            memoryBox.Value = 26;
            memoryBox.Value = 27;
            memoryBox.Value = 28;
            fixture.HoldChange.TrySetResult();
        }, "stepped headroom values to be saved");
        fixture.HoldChange = null;
        var steps = fixture.Changes.Skip(before).Select(c => c[3]).ToList();
        seen["steps"] = string.Join(",", steps);
        Check("a newer value replaces one that was not sent yet", steps.SequenceEqual(["26", "28"]));

        // Go accepted a change and only the read-back failed: that is a failed read, not a failed save, and the box keeps what was sent.
        fixture.FailNextSettings = true;
        await DoneAfterAsync(() => memoryBox.Value = 29, "a save whose read-back fails");
        Check("a save Go accepted is not told as failed when only its read-back failed", error.Text == "Could not read the headroom. The recorded queue did not answer the headroom." && !error.Text.StartsWith("Could not save", StringComparison.Ordinal));
        Check("and the saved sentence stays beside the read failure", notice.Visibility == Visibility.Visible && notice.Text == "Memory headroom saved. The next admission decision uses it.");
        Check("and the box keeps the value that was sent, valid, and the page knows it", memoryBox.Value == 29 && settings!.HeadroomMemory == 29 && AutomationProperties.GetIsDataValidForForm(memoryBox));

        // A read that started before a save and answers after it carries the value from before: it is dropped, not shown.
        fixture.HoldSettings = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var held = fixture.HoldSettings;
        var readsBefore = fixture.SettingsReads;
        var late = ReadSettingsAsync();
        await DoneAfterAsync(() => memoryBox.Value = 31, "a save while an older read is held");
        await ReadSettingsAsync(); // asked for while the older read is still in flight: remembered
        held.TrySetResult();
        await Bounded(late, "the held read to answer");
        await Bounded(QuietAsync(), "the remembered read to run");
        Check("a read that began before a save and answered after it does not replace what the save wrote", settings!.HeadroomMemory == 31 && memoryBox.Value == 31);
        Check("and a read asked for meanwhile still runs: the held read, the save's read-back and that one", fixture.SettingsReads == readsBefore + 3);

        // A Refresh or a poll while a save is on its way must not put the older value back in the box being saved.
        fixture.HoldChange = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        done = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        memoryBox.Value = 33;
        await RefreshNowAsync();
        await monitor.RefreshAsync();
        Check("a Refresh and a poll during a save leave the value being saved in the box", memoryBox.Value == 33 && settings!.HeadroomMemory == 31);
        fixture.HoldChange.TrySetResult();
        await Bounded(done.Task, "the held save to finish");
        fixture.HoldChange = null;
        Check("and the save lands", settings!.HeadroomMemory == 33 && memoryBox.Value == 33);

        // A value waiting to be sent that Refresh took back is not left in the box once the save settles: the box shows what the save made of it.
        fixture.HoldChange = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        done = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        memoryBox.Value = 35;
        memoryBox.Value = 36;
        await RefreshNowAsync();
        fixture.HoldChange.TrySetResult();
        await Bounded(done.Task, "the held save to finish");
        fixture.HoldChange = null;
        Check("a settled save draws its own box, whatever was waiting behind it", settings!.HeadroomMemory == 35 && memoryBox.Value == 35);

        // A failed save is told in the Mac's words and Go's value shows again.
        fixture.RefuseNextChange = "The controller said no.";
        await DoneAfterAsync(() => cpuBox.Value = 30, "a refused save to be told");
        Check("a save Go refuses is told in the Mac's words", error.Text == "Could not save the headroom. The controller said no." && notice.Visibility == Visibility.Collapsed);
        Check("and the box goes back to Go's value and is marked invalid", cpuBox.Value == recorded.HeadroomCpu && !AutomationProperties.GetIsDataValidForForm(cpuBox) && Announce.Log[^1] == error.Text);
        memoryBox.Value = 99;
        await RefreshNowAsync();
        Check("Refresh takes back a refused value and clears the failure", memoryBox.Value == 35 && error.Visibility == Visibility.Collapsed && AutomationProperties.GetIsDataValidForForm(memoryBox) && AutomationProperties.GetIsDataValidForForm(cpuBox));

        // The limit and the mode: the Mac's commands, Go's refusals told as Go says them.
        before = fixture.Changes.Count;
        await DoneAfterAsync(() => limitBox.SelectedItem = limits[1], "the limit to be changed");
        Check("choosing a limit sends `limit 2 --json`", fixture.Changes.Count == before + 1 && fixture.Changes[^1].SequenceEqual(["limit", "2", "--json"]));
        Check("and the menu goes back to the queue's own limit when the queue did not change", (limitBox.SelectedItem as ComboBoxItem)?.Tag is 1);
        await DoneAfterAsync(() => modeBox.SelectedItem = modes[0], "the mode to be changed");
        Check("choosing a mode sends `scheduling fixed --json`", fixture.Changes[^1].SequenceEqual(["scheduling", "fixed", "--json"]));
        fixture.RefuseNextChange = "Lowering the limit is not allowed right now.";
        await DoneAfterAsync(() => limitBox.SelectedItem = limits[2], "a refused limit to be told");
        Check("a limit Go refuses is told in Go's sentence, said, and marks the menu invalid", error.Text == "Lowering the limit is not allowed right now." && Announce.Log[^1] == error.Text && !AutomationProperties.GetIsDataValidForForm(limitBox));
        Check("and the menu shows the queue's limit again", (limitBox.SelectedItem as ComboBoxItem)?.Tag is 1);
        fixture.HoldChange = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        before = fixture.Changes.Count;
        done = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        limitBox.SelectedItem = limits[1];
        limitBox.SelectedItem = limits[2];
        Check("a second change while one is on its way is refused in words and not sent", error.Text == SchedulingWords.StillApplying && fixture.Changes.Count == before + 1);
        fixture.HoldChange.TrySetResult();
        await Bounded(done.Task, "the held change to finish");
        fixture.HoldChange = null;
        await RefreshNowAsync();

        // The Mac's states.
        await ReplaceAsync(Edit(original, root => root["queue"]!["actions"]!["scheduling"]!["visible"] = false));
        Check("a queue that does not offer the mode hides it, as the Mac hides the picker", mode.Root.Visibility == Visibility.Collapsed && parallel.Root.Visibility == Visibility.Visible);
        await ReplaceAsync(Edit(original, root => root["scheduler"]!.AsObject().Remove("overHeadroomText")));
        Check("no over-headroom text: no notice", overHeadroom.Visibility == Visibility.Collapsed);
        await ReplaceAsync(JsonNode.Parse(original)!.AsObject());
        Check("the recorded queue comes back as it was", mode.Root.Visibility == Visibility.Visible && overHeadroom.Visibility == Visibility.Visible);
        fixture.FailNextStatus = true;
        await monitor.RefreshAsync();
        UpdateLayout();
        Check("a read that fails turns the menus off, as the Mac does", monitor.Error is not null && !limitBox.IsEnabled && !modeBox.IsEnabled);
        await monitor.RefreshAsync();
        Check("the next read turns them on again", limitBox.IsEnabled && modeBox.IsEnabled);
        fixture.FailNextSettings = true;
        await RefreshNowAsync();
        Check("a headroom read that fails is told in the Mac's words, and the boxes stay", error.Text == "Could not read the headroom. The recorded queue did not answer the headroom." && headroomRows.Visibility == Visibility.Visible && Announce.Log[^1] == error.Text);
        var kept = settings;
        settings = null;
        reading = true;
        ShowHeadroom();
        Check("while the headroom is read the page says so", headroomState.Visibility == Visibility.Visible && headroomState.Text == "Reading the headroom…" && headroomRows.Visibility == Visibility.Collapsed);
        reading = false;
        ShowHeadroom();
        Check("a headroom that could not be read is the Mac's sentence", headroomState.Text == "The headroom could not be read. Use Refresh to try again.");
        settings = kept;
        await RefreshNowAsync();
        Check("Refresh reads it and the page recovers", headroomRows.Visibility == Visibility.Visible && error.Visibility == Visibility.Collapsed);

        // The sentences are readable in this theme: the caution tone and the quiet text against the card they sit on, 4.5:1 (WCAG 1.4.3).
        var under = Resolve((Microsoft.UI.Xaml.Media.SolidColorBrush)Ui.Resources["SolidBackgroundFillColorBaseBrush"], new Rgba(0, 0, 0));
        var card = Resolve((Microsoft.UI.Xaml.Media.SolidColorBrush)Ui.Resources["CardBackgroundFillColorDefaultBrush"], under);
        error.Show("probe");
        notice.Show("probe", Tone.Neutral, NoticeLine.Done);
        var ratios = new Dictionary<string, double>
        {
            ["caution text"] = Contrast.Ratio(Resolve(error.Label.Foreground, card), card),
            ["quiet text"] = Contrast.Ratio(Resolve(notice.Label.Foreground, card), card),
            ["caption"] = Contrast.Ratio(Resolve(headroomCaption.Foreground, card), card),
        };
        error.Hide();
        notice.Hide();
        seen["text contrast"] = string.Join(", ", ratios.Select(r => FormattableString.Invariant($"{r.Key} {r.Value:0.00}")));
        Check("the notice and caption text are at least 4.5:1 against the card", ratios.Values.All(r => r >= 4.5));
        Check("the page is listening to the monitor", listening);

        // Put the recorded headroom back, then leave the page showing a refusal, so the capture after the proof shows the invalid state.
        await DoneAfterAsync(() => memoryBox.Value = recorded.HeadroomMemory, "the recorded headroom to be put back");
        Check("the recorded headroom is back", settings!.HeadroomMemory == recorded.HeadroomMemory && memoryBox.Value == recorded.HeadroomMemory);
        memoryBox.Value = 99;
        _ = refresh.Focus(FocusState.Programmatic);
        // The runner's window is short: the capture shows the refusal, which is below the fold.
        UpdateLayout();
        error.StartBringIntoView(new BringIntoViewOptions { AnimationDesired = false });
        UpdateLayout();
    }

    /// <summary>What the page shows, for the report.</summary>
    internal Dictionary<string, string> Shown() => new()
    {
        ["limit"] = (limitBox.SelectedItem as ComboBoxItem)?.Content?.ToString() ?? "",
        ["mode"] = (modeBox.SelectedItem as ComboBoxItem)?.Content?.ToString() ?? "",
        ["memory"] = memoryBox.Value.ToString(CultureInfo.InvariantCulture),
        ["cpu"] = cpuBox.Value.ToString(CultureInfo.InvariantCulture),
        ["notice"] = overHeadroom.Text,
        ["error"] = error.Text,
        ["saved"] = notice.Text,
        ["footer"] = footer.Text,
    };
}
#endif
