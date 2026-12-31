#if TEST_HOOKS
using System.Text;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;
using static AgentQueue.Pages.ProofKit;

namespace AgentQueue.Pages;

internal sealed partial class SystemPage
{
    // Learning's question is opened by one press and waited for by the flyout's own Opened event, and closed by one press and waited for by its Closed event: a second press never
    // lands on a flyout that is still closing.
    private static async Task OpenQuestionAsync(Button apply, Func<bool> drawn, string step)
    {
        var flyout = (Flyout)apply.Flyout;
        var opened = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void Opened(object? sender, object args) => opened.TrySetResult();
        flyout.Opened += Opened;
        try
        {
            AssistDialog.Press(apply);
            await ProofKit.Bounded(opened.Task, step);
        }
        finally
        {
            flyout.Opened -= Opened;
        }
        // Its content is drawn after it is open.
        await AssistDialog.Eventually(drawn, step);
    }

    private static async Task CloseQuestionAsync(Button apply, Button button, string step)
    {
        var flyout = (Flyout)apply.Flyout;
        var closed = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void Closed(object? sender, object args) => closed.TrySetResult();
        flyout.Closed += Closed;
        try
        {
            AssistDialog.Press(button);
            await ProofKit.Bounded(closed.Task, step);
        }
        finally
        {
            flyout.Closed -= Closed;
        }
    }

    // A text box keeps a line break as a carriage return; the text sent is the report's, with its own line breaks.
    private static string Plain(string text) => text.Replace("\r\n", "\n", StringComparison.Ordinal).Replace('\r', '\n');

    private static string Joined(QueueCommand command) => string.Join(' ', command.Arguments) + (command.Input is null ? "" : " " + command.Input);

    /// <summary>
    /// Ask agent's walkthrough, through its real controls and their UI Automation providers, over the report and the answer Go wrote and a recorded controller and harness
    /// (nothing runs and nothing is changed): the consent state before anything is sent, Include names and the harness picker building the report again, Send held open
    /// (what the dialog says and allows while it waits, that Stop reaches the harness and leaves nothing shown), the answer (each suggestion's effect from the report's
    /// names, an Apply named for it, the keyboard never on one), one operation per Apply with the revision, Learning's question for a merge and a split, a change Go
    /// refuses as stale, and closing and opening again with nothing kept.
    /// </summary>
    internal async Task<PageProof> ProveAssistAsync()
    {
        var checks = new Dictionary<string, bool>();
        var seen = new Dictionary<string, string>();
        string? error = null;
        try
        {
            await ProveAssistStepsAsync(checks, seen);
        }
        catch (Exception failureOfProof)
        {
            // What had passed stays in the report with the failure, so a first run shows how far the dialog got.
            error = failureOfProof.ToString();
        }
        return new PageProof(checks, seen, error);
    }

    private async Task ProveAssistStepsAsync(Dictionary<string, bool> checks, Dictionary<string, string> seen)
    {
        var stand = ((FixtureBackend)monitor.Backend).RecordedAssist;
        void Check(string what, bool ok) => checks[what] = ok;
        var d = assistDialog ?? throw new InvalidOperationException("the launch did not open Ask agent");
        await d.Until(() => d.Settled, "the report to be on screen");
        var prepared = assist.Prepared!;
        var text = AllText(d.Dialog);
        seen["consent text"] = string.Join(" | ", text);

        // ---- What is shown before anything is sent -------------------------------------------------------------------------------------
        Check("the dialog is Ask agent, with the Mac's sentence under it", d.Dialog.Title is AssistWords.Title && text.Contains(AssistWords.Intro));
        Check("the entry point is a button in the System header, named and helped as the Mac words it", AutomationProperties.GetName(askAgent) == AssistWords.Title && AutomationProperties.GetHelpText(askAgent) == AssistWords.Help);
        Check("nothing has run: the report was asked for, and no harness started and no answer decoded",
            stand.Commands.Count == 1 && stand.Commands[0].Arguments.SequenceEqual(["assist", "prepare", "--json"]) && stand.Harnessed.Count == 0 && stand.Parses == 0);
        Check("the picker lists the harnesses Go can run and shows the one it chose", d.PickerItems.SequenceEqual(["Codex", "Claude Code"]) && d.PickerChoice == "Claude Code");
        Check("the command is the exact line Go prepared, with the empty argument written as one", d.CommandText == AssistCommandLine.Line(prepared.Command) && d.CommandText.Contains("--tools \"\"", StringComparison.Ordinal));
        Check("a built-in preset shows no warning", !d.CustomWarning);
        Check("Include names is off and says what is sent without them", !d.NamesSwitch.IsOn && d.NamesNote == AssistWords.NamesHidden);
        Check("the exact text is the report as Go prepared it, with its size", Plain(d.PromptText) == Plain(prepared.Prompt) && d.ExactHeading == AssistWords.Exact(AssistWords.Size(Encoding.UTF8.GetByteCount(prepared.Prompt), System.Globalization.CultureInfo.CurrentCulture)));
        Check("the command and the text are read-only, selectable and named for a screen reader", d.CommandAndTextAreReadOnly);
        Check("Send can be pressed and is the default, and there is no Stop", d.SendEnabled && d.SendIsDefault && !d.StopShown && d.ButtonNamed(AssistWords.Send) is not null && d.ButtonNamed(AssistWords.Close) is not null);
        Check("Send has the accent fill before it is pressed", d.SendHasAccentFill);
        Check("there is no answer and no failure", assist.Result is null && d.FailureText.Length == 0 && d.RawText.Length == 0);
        Check("the wording is the Mac's, in this computer's (no sentence names the Mac)", !text.Any(t => t.Contains("This Mac", StringComparison.Ordinal) || t.Contains("the Mac", StringComparison.Ordinal)));

        // ---- Include names and the picker build the report again ---------------------------------------------------------------------------
        var first = assist.Prepared;
        AssistDialog.Toggle(d.NamesSwitch);
        await d.Until(() => assist.Phase == AssistPhase.Idle && stand.Commands.Count == 2 && !ReferenceEquals(assist.Prepared, first), "the report to be built again with names");
        Check("Include names builds the report again, with names, for the harness shown", Joined(stand.Commands[1]) == "assist prepare --runner claude --names --json" && d.NamesSwitch.IsOn && d.NamesNote == AssistWords.NamesSent);
        AssistDialog.Toggle(d.NamesSwitch);
        await d.Until(() => assist.Phase == AssistPhase.Idle && stand.Commands.Count == 3, "the report to be built again without names");
        Check("turning it off builds it again without them", Joined(stand.Commands[2]) == "assist prepare --runner claude --json" && !d.NamesSwitch.IsOn && d.NamesNote == AssistWords.NamesHidden);
        // The recorded report always chooses Claude Code, as Go would for that runner: choosing Codex asks for it, and the dialog shows what Go answered.
        d.PickerChoose(0);
        await d.Until(() => assist.Phase == AssistPhase.Idle && stand.Commands.Count == 4, "the report to be built again for Codex");
        Check("choosing a harness asks Go for its report", Joined(stand.Commands[3]) == "assist prepare --runner codex --json");
        Check("none of that ran a harness", stand.Harnessed.Count == 0 && stand.Parses == 0);

        // ---- Send, held open ---------------------------------------------------------------------------------------------------------------
        stand.HoldHarness = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        AssistDialog.Press(d.ButtonNamed(AssistWords.Send)!);
        await d.Until(() => assist.Phase == AssistPhase.Running && stand.Harnessed.Count == 1, "the harness to be running");
        var shownCommand = AssistCommandLine.Line(assist.Prepared!.Command);
        Check("Send started the harness with exactly the shown command and text, once",
            stand.Harnessed.Count == 1 && AssistCommandLine.Line(stand.Harnessed[0].Command) == d.CommandText && d.CommandText == shownCommand && Plain(stand.Harnessed[0].Prompt) == Plain(d.PromptText));
        Check("while it waits the dialog says who it waits for", d.WaitingText == AssistWords.Waiting("Claude Code"));
        Check("Send, the picker and Include names cannot be used meanwhile, and Stop is there", !d.SendEnabled && !d.PickerEnabled && !d.NamesSwitch.IsEnabled && d.StopShown && d.ButtonNamed(AssistWords.Stop) is not null);
        AssistDialog.Press(d.ButtonNamed(AssistWords.Stop)!);
        await d.Until(() => assist.Phase == AssistPhase.Idle, "Stop to end the run");
        Check("Stop reached the harness", stand.HarnessStopped);
        Check("Stop leaves no answer, no failure and nothing decoded, and Send can be pressed again", assist.Result is null && d.FailureText.Length == 0 && d.RawText.Length == 0 && stand.Parses == 0 && d.SendEnabled && !d.StopShown && d.WaitingText.Length == 0);
        // Found on a real PC: after Stop, Send came back without its accent fill.
        Check("Send has the accent fill again after Stop", d.SendHasAccentFill);
        stand.HoldHarness = null;

        // ---- The answer --------------------------------------------------------------------------------------------------------------------
        AssistDialog.Press(d.ButtonNamed(AssistWords.Send)!);
        await d.Until(() => assist.Result is not null, "the answer");
        var answer = assist.Result!;
        var report = assist.Prepared!;
        var effects = answer.Suggestions.Select(s => s.Kind == AssistKind.Note ? null : AssistApply.Effect(s, report)).ToList();
        var said = AllText(d.Dialog);
        seen["answer text"] = string.Join(" | ", said);
        seen["apply names"] = string.Join(" | ", d.ApplyNames);
        Check("the harness ran a second time, with the same text, and Go decoded its answer once", stand.Harnessed.Count == 2 && stand.Harnessed[1].Prompt == stand.Harnessed[0].Prompt && stand.Parses == 1);
        Check("the summary and the heading are shown", d.SummaryText == answer.Summary && said.Contains(AssistWords.Suggestions));
        Check("each suggestion shows its change from the report's names, then the harness's reason and its source",
            effects.Where(e => e is not null).All(e => said.Contains(e!)) && answer.Suggestions.All(s => said.Contains(s.Rationale)) && said.Contains(AssistWords.Source("Claude Code")));
        Check("an Apply is named for its place and what it does, and the names are all different",
            d.ApplyNames.SequenceEqual(effects.Select((e, i) => e is null ? null : AssistWords.ApplyName(i, e)).OfType<string>()) && d.ApplyNames.Distinct().Count() == d.ApplyNames.Count);
        Check("a note has no Apply", !d.HasApply(5) && d.RowCount == answer.Suggestions.Count);
        Check("the harness's words are plain text: a tag in a title stays as it was written", AssistDialog.Descendants<TextBlock>(d.Dialog).Any(t => t.Text == "<b>Browser</b>"));
        Check("the keyboard is on the answer's own region, never on an Apply", d.FocusIsTheRegion && !d.FocusDescription.Contains("Apply", StringComparison.Ordinal));
        Check("Send is no longer the default, so Return cannot ask again or apply anything, and it is still there", d.NoDefaultButton && d.SendEnabled);
        Check("the answer was said to a screen reader once", Announce.Log.Count(l => l == AssistWords.Arrived(answer.Suggestions.Count)) == 1);
        Check("nothing was applied by receiving the answer", stand.Commands.Count == 4);

        // ---- Apply: one operation per click --------------------------------------------------------------------------------------------
        var count = stand.Commands.Count;
        AssistDialog.Press(d.ApplyOf(3));
        await d.Until(() => assist.IsApplied(3), "the limit to be applied");
        Check("Apply on a limit sends that one operation and nothing else", stand.Commands.Count == count + 1 && Joined(stand.Commands[^1]) == "limit 2 --json");
        Check("the row says it was applied, and its Apply cannot be pressed again", d.OutcomeOf(3) == AssistWords.Applied && !d.ApplyOf(3).IsEnabled);

        // Merge and split ask Learning's question first.
        var merge = answer.Suggestions[0];
        await OpenQuestionAsync(d.ApplyOf(0), () => d.Flyouts().Count == 1 && d.FlyoutButton(AssistWords.Cancel) is not null, "Learning's question for the merge");
        var question = AssistWords.ShareLearning(report.Group("g1")!.Label, report.Group("g2")!.Label);
        seen["merge question"] = string.Join(" | ", d.FlyoutText());
        Check("a merge asks Learning's question in Learning's words before anything is sent", d.FlyoutText().Contains(question.Title) && d.FlyoutText().Contains(question.Message) && stand.Commands.Count == count + 1);
        // The flyout moves the keyboard to its Cancel as it opens, which is an event of its own.
        var cancelHasIt = await AssistDialog.Settles(() => FocusManagerFocus(d) is Button { Content: AssistWords.Cancel });
        Check("the question's Cancel has the keyboard, and its accept says what it does", cancelHasIt && d.FlyoutButton(question.Action) is not null);
        await CloseQuestionAsync(d.ApplyOf(0), d.FlyoutButton(AssistWords.Cancel)!, "the question to close");
        Check("Cancel sends nothing and leaves the suggestion to apply", stand.Commands.Count == count + 1 && !assist.IsApplied(0) && d.ApplyOf(0).IsEnabled);
        await OpenQuestionAsync(d.ApplyOf(0), () => d.Flyouts().Count == 1 && d.FlyoutButton(question.Action) is not null, "the question again");
        AssistDialog.Press(d.FlyoutButton(question.Action)!);
        await d.Until(() => assist.IsApplied(0), "the merge to be applied");
        Check("accepting sends the merge with the report's revision, the real ids and nothing else",
            stand.Commands.Count == count + 2 && Joined(stand.Commands[^1]) == $$"""profiles merge {{report.Group("g1")!.Id}} --json {"revision":1,"targetId":"{{report.Group("g2")!.Id}}"}""" && merge.Kind == AssistKind.Merge);
        Check("Go answered with the revision after the sheet's own change, so the sheet's revision is now 2", assist.Revision == 2);

        await OpenQuestionAsync(d.ApplyOf(1), () => d.Flyouts().Count == 1 && d.FlyoutButton(AssistWords.Ungroup(report.Workload("w1")!.Label).Action) is not null, "Learning's question for the split");
        var ungroup = AssistWords.Ungroup(report.Workload("w1")!.Label);
        Check("a split asks Learning's question first, in its words", d.FlyoutText().Contains(ungroup.Title) && d.FlyoutText().Contains(ungroup.Message) && stand.Commands.Count == count + 2);
        AssistDialog.Press(d.FlyoutButton(ungroup.Action)!);
        await d.Until(() => assist.IsApplied(1), "the split to be applied");
        Check("the split is sent with the revision the sheet's own merge made", Joined(stand.Commands[^1]) == $$"""profiles split {{report.Group("g1")!.Id}} --json {"revision":2,"family":"{{report.Workload("w1")!.Family}}"}""" && assist.Revision == 3);

        AssistDialog.Press(d.ApplyOf(2));
        await d.Until(() => assist.IsApplied(2), "the rename to be applied");
        Check("a rename applies at once and keeps the floors the report saw", Joined(stand.Commands[^1]) == $$"""profiles edit {{report.Group("g3")!.Id}} --json {"revision":3,"label":"Go tests","memoryFloorBytes":null,"cpuFloorCores":null}""");
        AssistDialog.Press(d.ApplyOf(4));
        await d.Until(() => assist.IsApplied(4), "the headroom to be applied");
        Check("a headroom with both is two settings in the Mac's order from one click",
            Joined(stand.Commands[^2]) == "settings set headroom.memory 25 --json" && Joined(stand.Commands[^1]) == "settings set headroom.cpu 15 --json");
        AssistDialog.Press(d.ApplyOf(6));
        await d.Until(() => assist.IsApplied(6), "the pin to be applied");
        Check("a pin names the real feature behind the pseudonym the harness saw", Joined(stand.Commands[^1]) == $$"""profiles significance {{report.Group("g1")!.Id}} --json {"revision":4,"feature":"script:deploy-alice-prod","pin":"significant"}""");
        Check("every change was one click, and each row says so", answer.Suggestions.Select((_, i) => i).Where(i => d.HasApply(i)).All(i => d.OutcomeOf(i) == AssistWords.Applied) && stand.Commands.Count == count + 7);

        // ---- A change made elsewhere since the report refuses as stale --------------------------------------------------------------------
        AssistDialog.Press(d.ButtonNamed(AssistWords.Send)!);
        await d.Until(() => assist.Result is not null && !ReferenceEquals(assist.Result, answer), "the answer again");
        Check("asking again clears what the first answer did", d.OutcomeOf(0).Length == 0 && d.ApplyOf(0).IsEnabled && d.FocusIsTheRegion);
        await OpenQuestionAsync(d.ApplyOf(0), () => d.Flyouts().Count == 1 && d.FlyoutButton(question.Action) is not null, "Learning's question once more");
        AssistDialog.Press(d.FlyoutButton(question.Action)!);
        await AssistDialog.Eventually(() => d.OutcomeOf(0).Length > 0, "Go's refusal");
        Check("a revision that is no longer Go's is refused in Go's words, and the suggestion can be tried again",
            d.OutcomeOf(0) == "Learning changed since you opened it; refresh before saving" && !assist.IsApplied(0) && d.ApplyOf(0).IsEnabled);

        // ---- Closing keeps nothing -----------------------------------------------------------------------------------------------------------
        AssistDialog.Press(d.ButtonNamed(AssistWords.Close)!);
        await AssistDialog.Eventually(() => assistDialog is null, "the dialog to close");
        Check("closing keeps nothing of the report or its answers", assist.Prepared is null && assist.Result is null && assist.Outcomes.Count == 0 && assist.Phase == AssistPhase.Idle);
        AssistDialog.Press(askAgent);
        await Task.Yield();
        var reopened = assistDialog ?? throw new InvalidOperationException("Ask agent did not open again");
        await reopened.Until(() => reopened.Settled, "the report again");
        Check("opening it again builds a fresh report and shows no answer", !ReferenceEquals(reopened, d) && assist.Result is null && reopened.RowCount == 0 && stand.Harnessed.Count == 3 && reopened.SendIsDefault);

        // The last state is an answer on screen, which the script reads from outside the process.
        AssistDialog.Press(reopened.ButtonNamed(AssistWords.Send)!);
        await reopened.Until(() => assist.Result is not null, "the final answer");
        Check("the answer is on screen again, with the keyboard on its region", reopened.RowCount == 7 && reopened.FocusIsTheRegion);
        // The state the capture shows differs from the answer capture's by what the person did last, in view: a merge Go refuses as stale (the report's revision is
        // behind the recorded queue's by now), whose sentence shows under the first suggestion.
        await OpenQuestionAsync(reopened.ApplyOf(0), () => reopened.Flyouts().Count == 1 && reopened.FlyoutButton(question.Action) is not null, "Learning's question in the reopened dialog");
        AssistDialog.Press(reopened.FlyoutButton(question.Action)!);
        await AssistDialog.Eventually(() => reopened.OutcomeOf(0).Length > 0, "Go's refusal in the reopened dialog");
        Check("the reopened dialog applies as the first did, and Go's refusal shows under the suggestion", reopened.OutcomeOf(0) == "Learning changed since you opened it; refresh before saving" && !assist.IsApplied(0));
        seen["final apply names"] = string.Join(" | ", reopened.ApplyNames);
    }

    private static object? FocusManagerFocus(AssistDialog dialog) => Microsoft.UI.Xaml.Input.FocusManager.GetFocusedElement(dialog.Dialog.XamlRoot);
}
#endif
