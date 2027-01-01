#if TEST_HOOKS
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Media;
using static AgentQueue.Pages.ProofKit;

namespace AgentQueue.Pages;

internal sealed partial class LearningPage
{
    private Task NextLayoutAsync()
    {
        var next = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void Done(object? sender, object args)
        {
            LayoutUpdated -= Done;
            next.TrySetResult();
        }
        LayoutUpdated += Done;
        return next.Task;
    }

    // What the person types reaches the session when the box says its text changed, which it does after the text is set: the proof waits for that, as a person's next click would.
    private static async Task TypeAsync(TextBox box, string text)
    {
        if (box.Text == text) return;
        var changed = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void Raised(object sender, TextChangedEventArgs args) => changed.TrySetResult();
        box.TextChanged += Raised;
        try
        {
            box.Text = text;
            await Bounded(changed.Task, "the box to say its text changed");
        }
        finally
        {
            box.TextChanged -= Raised;
        }
    }

    // The question that is open, once it is on screen.
    private async Task<ContentDialog> QuestionAsync(string step)
    {
        for (var pass = 0; pass < 50 && asking is not { IsLoaded: true }; pass++) await Bounded(NextLayoutAsync(), step);
        return asking is { IsLoaded: true } open ? open : throw new InvalidOperationException($"The proof gave up waiting for: {step}");
    }

    private static Button? FindButton(DependencyObject root, string label)
    {
        for (var i = 0; i < VisualTreeHelper.GetChildrenCount(root); i++)
        {
            var child = VisualTreeHelper.GetChild(root, i);
            if (child is Button { Content: string text } button && text == label) return button;
            if (FindButton(child, label) is { } found) return found;
        }
        return null;
    }

    // Answers the question that is open: the button the person presses, or Cancel (the question closed without an answer, which is how Escape leaves it).
    private async Task AnswerAsync(ContentDialog dialog, string? label)
    {
        var done = answered ?? throw new InvalidOperationException("No question is open.");
        if (label is not null && FindButton(dialog, label) is { } button) Press(button);
        else dialog.Hide();
        // The question has been answered and what it confirmed has been asked of the session; then the reads and the change it started.
        await Bounded(done.Task, "the question to be answered");
        asking = null;
        await IdleAsync();
    }

    /// <summary>
    /// The changes through the real controls and the dialogs: corrections and the numbers in them, pins, the merge selection and its question, split and reset asking first with
    /// Cancel the default, each change sent once with the revision the person was looking at, and what it said shown above the page, said once and kept until the person takes it
    /// away, with the keyboard where it was.
    /// </summary>
    private async Task ProveChangesAsync(Dictionary<string, bool> checks, Dictionary<string, string> seen, RecordedLearning recorded)
    {
        void Check(string what, bool ok) => checks[what] = ok;
        string Said() => outcome.Visible() ? outcome.Text : "";
        string LastChange() => recorded.Changes.Count == 0 ? "" : $"{recorded.Changes[^1].Operation} {recorded.Changes[^1].Payload}";

        // ---- A job's link opens a group with parameters ----
        var sig = recorded.UseParameters();
        OpenGroup(sig);
        await IdleAsync();
        Check("a group opened from a link is open beside the list with its parameters", session.Selected == sig && inspector.ShowsContent && inspector.TitleText == "project · go tests" && inspector.ParameterNames.Count == 3);
        seen["actions"] = string.Join(" | ", inspector.ActionKeys);
        Check("each parameter has the Mac's buttons by its state: Unpin where pinned, Pin and Ignore where not", inspector.Action("pin:flag:-race:clear") is Button { Content: "Unpin" }
            && inspector.Action("pin:scope:all:pin") is Button { Content: "Pin" } && inspector.Action("pin:scope:all:ignore") is Button { Content: "Ignore" });
        Check("a parameter's buttons say which parameter they are for", AutomationProperties.GetName(inspector.Action("pin:scope:all:pin")!) == "Pin scope:all" && AutomationProperties.GetName(inspector.Action("pin:flag:-race:clear")!) == "Unpin flag:-race");
        Check("the corrections' controls are named for what they hold", AutomationProperties.GetName(inspector.NameBox) == "Name" && AutomationProperties.GetName(inspector.MemoryBox) == "Minimum RAM"
            && AutomationProperties.GetName(inspector.CpuBox) == "Minimum CPU" && AutomationProperties.GetName(inspector.UnitBox) == "RAM unit" && AutomationProperties.GetName(inspector.SaveButton) == "Save Corrections");
        Check("the corrections start from the group: its name, and a minimum left to automatic is blank", inspector.NameBox.Text == "project · go tests" && inspector.MemoryBox.Text == "" && inspector.CpuBox.Text == ""
            && inspector.MemoryBox.PlaceholderText == "Automatic" && (string)((ComboBoxItem)inspector.UnitBox.SelectedItem).Content == "GiB");

        // ---- A pin: sent once with the revision the person was looking at, said above the page, and the keyboard goes to the same row ----
        var pin = (Button)inspector.Action("pin:scope:all:pin")!;
        _ = pin.Focus(FocusState.Keyboard);
        var sent = recorded.Changes.Count;
        var told = Announce.Log.Count;
        var rev = session.Detail!.Revision;
        Press(pin);
        await IdleAsync();
        seen["pin"] = LastChange();
        Check("a pin is sent once with its target and the revision of the group the person was looking at", recorded.Changes.Count == sent + 1 && LastChange() == $"significance {{\"revision\":{rev},\"feature\":\"scope:all\",\"pin\":\"significant\"}}" && recorded.Changes[^1].Id == sig);
        Check("Go's sentence for it is shown above the page", Said() == "Pin saved. Estimates follow it from the next job." && outcomeBanner.Visibility == Visibility.Visible && outcomeBanner.ActualHeight > 0);
        Check("it is told to a screen reader once", Announce.Log.Skip(told).Count(m => m == "Pin saved. Estimates follow it from the next job.") == 1);
        Check("the group is the one Go answered, at its revision, with the pin in it", session.Detail!.Revision == rev + 1 && inspector.Action("pin:scope:all:clear") is Button { Content: "Unpin" });
        Check("the keyboard goes to the same row's button, which now takes the pin back", ReferenceEquals(Held, inspector.Action("pin:scope:all:clear")));

        // A read does not take what a change said away.
        await session.RefreshAsync();
        await IdleAsync();
        Check("a refresh leaves what the change said", Said() == "Pin saved. Estimates follow it from the next job.");
        Press((Button)inspector.Action("pin:scope:subset:ignore")!);
        await IdleAsync();
        Check("ignoring sends ignored, and the sentence is Go's, which replaces the last", LastChange() == $"significance {{\"revision\":{rev + 1},\"feature\":\"scope:subset\",\"pin\":\"ignored\"}}" && Said() == "Pin saved. Estimates follow it from the next job."
            && inspector.Action("pin:scope:subset:clear") is Button { Content: "Stop Ignoring" });
        Press((Button)inspector.Action("pin:scope:subset:clear")!);
        await IdleAsync();
        Check("taking a pin back sends an explicit null and says Go's sentence for it", LastChange() == $"significance {{\"revision\":{rev + 2},\"feature\":\"scope:subset\",\"pin\":null}}" && Said() == "Pin cleared. Significance follows the measured runs again.");

        // ---- The numbers of the corrections ----
        await TypeAsync(inspector.NameBox, "Parameters");
        await TypeAsync(inspector.MemoryBox, "1.024");
        sent = recorded.Changes.Count;
        told = Announce.Log.Count;
        Press(inspector.SaveButton);
        await IdleAsync();
        seen["ambiguous"] = Said();
        Check("a number that could be a thousand or a fraction is refused with how to write each and never sent", Said() == LearningNumbers.Hint("1.024", ".") && recorded.Changes.Count == sent && outcome.Visible());
        Check("the refusal is told once", Announce.Log.Skip(told).Count(m => m == LearningNumbers.Hint("1.024", ".")) == 1);
        await TypeAsync(inspector.MemoryBox, "abc");
        Press(inspector.SaveButton);
        await IdleAsync();
        Check("text that is no number is refused with Go's sentence for the field and never sent", Said() == session.Rules!.MemoryNumberInvalid && recorded.Changes.Count == sent);
        await TypeAsync(inspector.MemoryBox, "1.5");
        await TypeAsync(inspector.CpuBox, "0,25");
        Press(inspector.SaveButton);
        await IdleAsync();
        Check("a comma is a decimal sign too, and the correction is sent with the exact bytes", LastChange() == $"edit {{\"revision\":{rev + 3},\"label\":\"Parameters\",\"memoryFloorBytes\":1610612736,\"cpuFloorCores\":0.25}}");
        Check("what Go said is shown, and the fields show what Go answered", Said() == "Workload corrections saved." && inspector.NameBox.Text == "Parameters" && inspector.MemoryBox.Text == "1.5" && inspector.CpuBox.Text == "0.25");
        Check("a number shown is never one the page refuses: 1.125 GiB reads 1.1250", LearningNumbers.Text(1.125, ".") == "1.1250" && LearningNumbers.Parse(LearningNumbers.Text(1.125, ".")).Refusal is null);
        inspector.UnitBox.SelectedItem = inspector.UnitBox.Items.OfType<ComboBoxItem>().First(i => (string)i.Content == "MiB");
        Check("a unit switch converts the number", inspector.MemoryBox.Text == "1536" && session.Draft.Unit == MemoryUnit.Mib);
        inspector.UnitBox.SelectedItem = inspector.UnitBox.Items.OfType<ComboBoxItem>().First(i => (string)i.Content == "GiB");
        Check("and back", inspector.MemoryBox.Text == "1.5");

        // ---- A row's buttons act on the group as it is now: after a correction was saved, with no reopening ----
        var first4 = session.Detail!.Members[0].Family;
        Press((Button)inspector.Action($"add:{first4}")!);
        Check("a workload added after a correction was saved is picked at the revision of the group on screen", session.Merge.Items.Count == 1 && session.Merge.Items[0].Revision == session.Detail.Revision && session.Merge.Items[0].Identity == first4);
        Press(clearSelection);
        var revNow = session.Detail.Revision;
        sent = recorded.Changes.Count;
        Press((Button)inspector.Action($"split:{first4}")!);
        var splitNow = await QuestionAsync("the split question after a correction");
        await AnswerAsync(splitNow, "Split");
        seen["split after save"] = LastChange();
        Check("a workload split after a correction was saved is sent at the revision of the group on screen, and Go takes it", recorded.Changes.Count == sent + 1 && LastChange() == $"split {{\"revision\":{revNow},\"family\":\"{first4}\"}}"
            && Said() == "Workload ungrouped. Its measurements are preserved and it stays out of automatic grouping.");
        OpenGroup(sig);
        await IdleAsync();

        // ---- At a narrow width a refusal and its group stay, and the keyboard has a visible target ----
        session.SetNarrow(true);
        UpdateLayout();
        await TypeAsync(inspector.NameBox, "Narrow");
        _ = inspector.SaveButton.Focus(FocusState.Keyboard);
        recorded.FailNextChange = "Learning changed since you opened it; refresh before saving";
        Press(inspector.SaveButton);
        await IdleAsync();
        Check("a refusal and its group stay when the window is narrow, above the group", InspectorIsAPage && session.Selected == sig && Said().StartsWith("Could not confirm the correction.", StringComparison.Ordinal) && outcomeBanner.ActualHeight > 0);
        Check("the keyboard is on the group after a refusal, where it was", ReferenceEquals(Held, inspector.SaveButton));
        Press(dismiss);
        Check("the keyboard goes to the group when the refusal is dismissed, because the list is under it", ReferenceEquals(Held, inspector.CloseButton) && !outcome.Visible());
        var narrowPin = (Button)inspector.Action("pin:scope:all:clear")!;
        _ = narrowPin.Focus(FocusState.Keyboard);
        sent = recorded.Changes.Count;
        Press(narrowPin);
        await IdleAsync();
        // What this change said is what must still be above the group later; it is read from the screen when it is said, not written down here.
        var lastSaid = Said();
        Check("after a change at this width the change was sent, it said something, and the keyboard is on the group",
            recorded.Changes.Count == sent + 1 && LastChange().StartsWith("significance ", StringComparison.Ordinal) && lastSaid.Length > 0 && IsInside(Held, inspectorHost) && InspectorIsAPage);
        session.SetNarrow(false);
        UpdateLayout();

        // ---- Unsaved corrections survive a refresh and a narrow window ----
        await TypeAsync(inspector.NameBox, "Kept while refreshing");
        await session.RefreshAsync();
        await IdleAsync();
        session.SetNarrow(true);
        UpdateLayout();
        Check("a refresh keeps what was typed", inspector.NameBox.Text == "Kept while refreshing" && session.HasUnsavedCorrections);
        Check("a narrow window keeps the group and what was typed, and the group is the page", session.Selected == sig && inspector.NameBox.Text == "Kept while refreshing" && InspectorIsAPage);
        Check("what a change said is above the group when the group is the page", outcomeBanner.Visibility == Visibility.Visible && outcomeBanner.ActualHeight > 0 && Said() == lastSaid);
        session.SetNarrow(false);
        UpdateLayout();
        var ring = (ProgressRing)((StackPanel)refresh.Content).Children[0];
        var width = refresh.ActualWidth;
        var slowRead = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        recorded.HoldNext = slowRead;
        Press(refresh);
        await Task.Yield();
        Check("Refresh shows it is working while it reads, and stays on", ring.IsActive && ring.Opacity > 0 && refresh.IsEnabled && refresh.ActualWidth == width);
        slowRead.SetResult();
        await IdleAsync();
        // A still ring changes no layout, so there is no layout event to wait on.
        for (var pass = 0; pass < 1000 && ring.IsActive; pass++) await Task.Yield();
        Check("and stops when the read has ended, at the width it had", !ring.IsActive && ring.Opacity == 0 && refresh.ActualWidth == width);
        Press(inspector.ReloadButton);
        await IdleAsync();
        Check("Reload Group is the person starting again: the fields are the group's and the sentence is gone", inspector.NameBox.Text == "Parameters" && !session.HasUnsavedCorrections);
        Check("what a change said is taken away by Reload Group", !outcome.Visible());

        // ---- A change on its way: everything that acts is off, nothing is replaced, and the keyboard comes back ----
        await TypeAsync(inspector.NameBox, "Held");
        _ = inspector.SaveButton.Focus(FocusState.Keyboard);
        var hold = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        recorded.HoldChange = hold;
        sent = recorded.Changes.Count;
        var reads = recorded.ListReads;
        Press(inspector.SaveButton);
        await Task.Yield();
        Check("while a change is on its way the buttons that act are off and its fields are read-only", session.Changing && !inspector.SaveButton.IsEnabled && !inspector.ResetButton.IsEnabled && inspector.NameBox.IsReadOnly && !mergeButton.IsEnabled);
        Check("the keyboard waits on Close meanwhile", ReferenceEquals(Held, inspector.CloseButton));
        Press(refresh);
        rows.Values.First(r => r.Profile.Id != sig).Activate();
        OpenGroup(rows.Values.First(r => r.Profile.Id != sig).Profile.Id);
        await Task.Yield();
        Check("a group asked for meanwhile, by a row or by a job's link, does not move the keyboard", ReferenceEquals(Held, inspector.CloseButton));
        Check("a refresh asked meanwhile reads nothing", recorded.ListReads == reads);
        Check("a group asked for meanwhile is not opened, and says so", session.Selected == sig && Said() == LearningWords.OpenWhenDone);
        hold.SetResult();
        await IdleAsync();
        Check("when it is done its own sentence is shown, the controls are back, and the keyboard is on Save again", Said() == "Workload corrections saved." && inspector.SaveButton.IsEnabled && ReferenceEquals(Held, inspector.SaveButton) && recorded.Changes.Count == sent + 1);
        Check("the list is read once to show what it did, and opens and closes nothing", recorded.ListReads == reads + 1 && session.Selected == sig);

        // ---- Merge: the selection, and the question that comes first ----
        var bench = RowOf("Go bench");
        var build = RowOf("Go build");
        var pick = bench.PickButton;
        Check("a row's add button is named for what it adds to and the group", AutomationProperties.GetName(pick) == "Add to merge selection: Go bench");
        Press(pick);
        Check("adding a group shows the selection, the Merge button and Clear", selectionBar.Visibility == Visibility.Visible && selectionText.Text == "To merge: 1 group" && bench.IsPicked
            && AutomationProperties.GetName(bench.PickButton) == "Remove from merge selection: Go bench" && mergeButton.IsEnabled && clearSelection.IsEnabled);
        Press(build.PickButton);
        Check("a second group joins it", selectionText.Text == "To merge: 2 groups");
        Press(clearSelection);
        Check("Clear empties the selection and puts the way in back under the list", selectionBar.Visibility == Visibility.Collapsed && !bench.IsPicked && mergeHint.Visibility == Visibility.Visible && mergeHint.Text == "Add groups to the selection, or Ctrl+click them, to merge them.");

        // ---- Ctrl+click picks, and a workload has the group row's context menu ----
        var spoken = Announce.Log.Count;
        var openBefore = session.Selected;
        bench.OnTapped(bench, control: true);
        Check("a Ctrl+click picks a group for a merge, says what is picked and opens nothing", bench.IsPicked && session.Selected == openBefore && Announce.Log.Skip(spoken).Count(m => m == "To merge: 1 group") == 1);
        bench.OnTapped(bench, control: true);
        Check("a second Ctrl+click puts it back, and says so", !bench.IsPicked && session.Merge.IsEmpty && Announce.Log.Skip(spoken).Count(m => m == SelectionWords.Cleared) == 1);
        Check("a Learning row has the chevron and is drawn differently under the pointer, as a Queue row", bench.ShowsChevron && QueuePage.HoverShows(bench, bench.Card, bench.PointerOver));
        // The split above took the one listed workload of this group: it is recorded anew and read again (opening the group that is open reads nothing).
        recorded.UseParameters();
        Press(inspector.ReloadButton);
        await IdleAsync();
        var member = session.Detail!.Members[0];
        FrameworkElement MemberItem() => inspector.MemberItems[0];
        List<MenuFlyoutItem> MemberMenu() => MemberItem().ContextFlyout is MenuFlyout flyout ? flyout.Items.OfType<MenuFlyoutItem>().ToList() : [];
        Check("a workload has the context menu with the Mac's items", MemberMenu().Select(i => i.Text).SequenceEqual(((string[])["Add to Merge Selection", "Split into Its Own Group…"]).Take(session.Detail.Profile.MemberCount > 1 ? 2 : 1)));
        // The menu is opened, as a person would, and its first item invoked; the answer is there once the menu has closed.
        async Task PickFromMenuAsync()
        {
            var menu = (MenuFlyout)MemberItem().ContextFlyout;
            var opened = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
            var closed = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
            menu.Opened += (_, _) => opened.TrySetResult();
            menu.Closed += (_, _) => closed.TrySetResult();
            menu.ShowAt(MemberItem());
            await Bounded(opened.Task, "the workload's menu to open");
            new MenuFlyoutItemAutomationPeer(MemberMenu()[0]).Invoke();
            await Bounded(closed.Task, "the workload's menu to close");
            await Task.Yield();
            UpdateLayout();
        }
        await PickFromMenuAsync();
        Check("the menu picks the workload, and then offers to take it out", selectionText.Text == "To merge: 1 workload" && MemberMenu()[0].Text == "Remove from Merge Selection");
        inspector.MemberTapped(member.Family, MemberItem(), MemberItem(), control: true);
        UpdateLayout();
        Check("a Ctrl+click on a workload takes it out again", session.Merge.IsEmpty);
        await PickFromMenuAsync();
        Check("a pick from the open menu leaves the keyboard on that workload's button", ReferenceEquals(Held, inspector.Action($"add:{member.Family}")));
        Press(clearSelection);
        Press(bench.PickButton);
        Press(build.PickButton);

        sent = recorded.Changes.Count;
        Press(mergeButton);
        // A second press in the same turn opens no second dialog, and ends nothing.
        Press(mergeButton);
        var question = await QuestionAsync("the merge question to open");
        Check("only one question is open at a time, and the gate says so", DialogGate.IsOpen(XamlRoot) && ReferenceEquals(asking, question));
        seen["merge question"] = $"{question.Title} | {question.PrimaryButtonText} | {question.CloseButtonText}";
        Check("the merge asks first, saying how many and what happens, with Cancel the default", (string)question.Title == "Merge 2 items?" && question.PrimaryButtonText == "Merge" && question.CloseButtonText == "Cancel" && question.DefaultButton == ContentDialogButton.Close);
        var asked = AllText(question);
        Check("the question names the group kept and what moves into it", asked.Contains("Everything else selected moves into ‘Go bench’ with its history, keeping that name and the highest minimums. Future runs share one estimate. Active jobs continue.")
            && asked.Contains("Group: Go bench (kept)") && asked.Contains("Group: Go build"));
        await AnswerAsync(question, null);
        Check("Cancel sends nothing and keeps the selection", recorded.Changes.Count == sent && selectionText.Text == "To merge: 2 groups");

        Press(mergeButton);
        question = await QuestionAsync("the merge question to open again");
        var keep = FindCombo(question);
        keep.SelectedItem = keep.Items.OfType<ComboBoxItem>().First(i => (string)i.Content == "Go build");
        var kept = rows.Values.First(r => r.TitleText == "Go build").Profile.Id;
        var pickRevision = session.Catalog!.Revision;
        var absorbed = rows.Values.First(r => r.TitleText == "Go bench").Profile.Id;
        var groupsBefore = recorded.GroupCount;
        told = Announce.Log.Count;
        await AnswerAsync(question, "Merge");
        seen["merge"] = LastChange();
        Check("the merge is sent with the group to keep, the groups that move into it and the revision of the page the person looked at", recorded.Changes.Count == sent + 1 && recorded.Changes[^1].Operation == "combine" && recorded.Changes[^1].Id == kept
            && recorded.Changes[^1].Payload == $"{{\"revision\":{pickRevision},\"profileIds\":[\"{absorbed}\"],\"families\":[]}}");
        Check("Go's sentence is shown, the groups are one fewer, the selection is empty and the kept group is open", Said() == "Selected groups and workloads merged. History and minimum reservations are preserved." && recorded.GroupCount == groupsBefore - 1
            && selectionBar.Visibility == Visibility.Collapsed && session.Selected == kept && inspector.Visibility == Visibility.Visible);
        Check("it is told once", Announce.Log.Skip(told).Count(m => m == Said()) == 1);
        Check("the keyboard is somewhere on the page", Held is not null && IsInside(Held, this));

        // A merge asked while something else is read says why, and is never silently dropped.
        Press(RowOf("Go tests").PickButton);
        Press(rows.Values.First(r => r.TitleText == "Go build").PickButton);
        sent = recorded.Changes.Count;
        Press(mergeButton);
        question = await QuestionAsync("the merge question for the busy case");
        var slow = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        recorded.HoldNext = slow;
        _ = session.RefreshAsync();
        var done = answered!;
        Press(FindButton(question, "Merge")!);
        await Bounded(done.Task, "the question to be answered");
        asking = null;
        await Task.Yield();
        Check("a confirmed merge while the list is being read says why it was not sent", recorded.Changes.Count == sent && Said() == LearningWords.Busy);
        slow.SetResult();
        await IdleAsync();
        Press(clearSelection);
        Check("the selection can be cleared again once the read is over", selectionBar.Visibility == Visibility.Collapsed);

        // ---- Split and reset ask first, with Cancel the default ----
        recorded.UseParameters();
        session.SetNarrow(false);
        OpenGroup(sig);
        await IdleAsync();
        var family = session.Detail!.Members[0].Family;
        var split = (Button)inspector.Action($"split:{family}")!;
        Check("a workload of a group of several has Split, named for it", (string)split.Content == "Split" && AutomationProperties.GetName(split).StartsWith("Split into its own group: ", StringComparison.Ordinal));
        sent = recorded.Changes.Count;
        Press(split);
        question = await QuestionAsync("the split question to open");
        Check("the split asks first in the Mac's words, with Cancel the default", (string)question.Title == "Split this workload out?" && question.PrimaryButtonText == "Split" && question.CloseButtonText == "Cancel" && question.DefaultButton == ContentDialogButton.Close
            && AllText(question).Any(t => t.StartsWith("Move ‘", StringComparison.Ordinal) && t.EndsWith("It stays out of automatic grouping, and active jobs continue.", StringComparison.Ordinal)));
        await AnswerAsync(question, null);
        Check("Cancel splits nothing", recorded.Changes.Count == sent);
        var revision = session.Detail!.Revision;
        Press((Button)inspector.Action($"split:{family}")!);
        question = await QuestionAsync("the split question to open again");
        await AnswerAsync(question, "Split");
        seen["split"] = LastChange();
        Check("the split is sent for the workload with the revision of the group the question was asked on", recorded.Changes[^1].Operation == "split" && recorded.Changes[^1].Id == sig && recorded.Changes[^1].Payload == $"{{\"revision\":{revision},\"family\":\"{family}\"}}");
        Check("the new group is open, with Go's sentence and the way back to the group it came from", session.Selected != sig && Said() == "Workload ungrouped. Its measurements are preserved and it stays out of automatic grouping."
            && inspector.BackLink.Visibility == Visibility.Visible && (string)inspector.BackLink.Content == "Back to project · go tests");
        Check("the keyboard is somewhere in the page after the workload it was on is gone", Held is not null && IsInside(Held, this));

        var original = session.UngroupedFrom!.Value.Id;
        _ = inspector.BackLink.Focus(FocusState.Keyboard);
        new HyperlinkButtonAutomationPeer(inspector.BackLink).Invoke();
        await IdleAsync();
        Check("the way back opens that group and takes the sentence away", session.Selected == original && !outcome.Visible() && inspector.BackLink.Visibility == Visibility.Collapsed);
        Check("the keyboard is on Close of the group the way back opened, not where the link was", ReferenceEquals(Held, inspector.CloseButton));

        sent = recorded.Changes.Count;
        Press(inspector.ResetButton);
        Press(inspector.ResetButton);
        question = await QuestionAsync("the reset question to open");
        Check("reset asks first in the Mac's words, with a destructive button that is not the default", (string)question.Title == "Reset measured runs?" && question.PrimaryButtonText == "Reset" && question.DefaultButton == ContentDialogButton.Close
            && question.PrimaryButtonStyle is not null && AllText(question).Contains(LearningWords.ResetBody));
        await AnswerAsync(question, null);
        Check("Cancel resets nothing, and the gate is open again", recorded.Changes.Count == sent && !DialogGate.IsOpen(XamlRoot));
        revision = session.Detail!.Revision;
        Press(inspector.ResetButton);
        question = await QuestionAsync("the reset question to open again");
        await AnswerAsync(question, "Reset");
        seen["reset"] = LastChange();
        Check("the reset is sent with the revision of the group", LastChange() == $"reset {{\"revision\":{revision},\"confirm\":true}}" && recorded.Changes[^1].Id == original);
        Check("Go's sentence is shown and the group has no measured runs", Said() == "Measurements reset. Naming, grouping and minimum reservations are preserved." && session.Detail!.Profile.SuccessCount == 0);

        // A change made elsewhere since is refused by Go, in its own words, and is never overwritten.
        recorded.FailNextChange = "Learning changed since you opened it; refresh before saving";
        await TypeAsync(inspector.NameBox, "Refused");
        told = Announce.Log.Count;
        var listReads = recorded.ListReads;
        Press(inspector.SaveButton);
        await IdleAsync();
        seen["refused"] = Said();
        Check("a refusal is Go's sentence with what to do, above the page, once", Said() == "Could not confirm the correction. Learning changed since you opened it; refresh before saving Reload to check whether it was applied before retrying. Your edits are preserved."
            && Announce.Log.Skip(told).Count(m => m == Said()) == 1);
        Check("the person's edits are kept and the list is read once to see whether the change was applied", inspector.NameBox.Text == "Refused" && recorded.ListReads == listReads + 1);
        Press(dismiss);
        Check("the person takes it away", !outcome.Visible() && outcomeBanner.Visibility == Visibility.Collapsed);

        // Escape with the keyboard on Dismiss closes the group, and the sentence goes with it: the keyboard goes to a row that is on screen, not into what is gone.
        recorded.FailNextChange = "Learning changed since you opened it; refresh before saving";
        Press(inspector.SaveButton);
        await IdleAsync();
        _ = dismiss.Focus(FocusState.Keyboard);
        Check("Escape on the sentence's Dismiss closes the group, and the keyboard is on the list", ReferenceEquals(Held, dismiss) && inspector.PressEscape() && session.Selected is null && !outcome.Visible() && Held is not null && IsInside(Held, pane));
        OpenGroup(sig);
        await IdleAsync();
        Check("the way to a group's controls is by name and role: Save, Reset and Reload are buttons", new Button[] { inspector.SaveButton, inspector.ResetButton, inspector.ReloadButton }.All(b => FrameworkElementAutomationPeer.CreatePeerForElement(b).GetAutomationControlType() == AutomationControlType.Button));
        Check("the group's text is Go's, as text, in the page at the end", AllText(this).All(t => !t.Contains("Mac", StringComparison.Ordinal)));
        Check("the proof ends with the corrections not sent and the page as it was", !session.Changing && !session.InFlight);
    }

    private static ComboBox FindCombo(DependencyObject root) => FindComboIn(root) ?? throw new InvalidOperationException("The question has no group to keep.");

    private static ComboBox? FindComboIn(DependencyObject root)
    {
        for (var i = 0; i < VisualTreeHelper.GetChildrenCount(root); i++)
        {
            var child = VisualTreeHelper.GetChild(root, i);
            if (child is ComboBox box) return box;
            if (FindComboIn(child) is { } found) return found;
        }
        return null;
    }
}
#endif
