#if TEST_HOOKS
using AgentQueue.Core.Shell;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Automation.Provider;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;
using Microsoft.UI.Xaml.Media;

namespace AgentQueue.Pages;

// What the launch check reads of Ask agent and the controls it drives, the way a person or a screen reader would: through the controls and their UI Automation
// providers, never through the session's methods.
internal sealed partial class AssistDialog
{
    private readonly TaskCompletionSource ready = new(TaskCreationOptions.RunContinuationsAsynchronously);

    private void NoteReady()
    {
        if (Settled) ready.TrySetResult();
    }

    internal ContentDialog Dialog => dialog;

    internal ScrollViewer Region => scroller;

    /// <summary>Presses Send once the report is on screen, as the person does (a recorded run that captures the answer).</summary>
    internal async Task SendWhenReadyAsync()
    {
        await ProofKit.Bounded(ready.Task, "the report to be on screen before Send");
        Press(ButtonNamed(AssistWords.Send) ?? throw new InvalidOperationException("the dialog has no Send"));
    }

    /// <summary>Waits for the session to be in a state, on the event that changes it; the bound only makes a state that never comes fail.</summary>
    internal async Task Until(Func<bool> condition, string step)
    {
        var done = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        void Check()
        {
            if (condition()) done.TrySetResult();
        }
        void OnChange() => _ = queue.TryEnqueue(Check);
        session.Changed += OnChange;
        try
        {
            Check();
            await ProofKit.Bounded(done.Task, step);
        }
        finally
        {
            session.Changed -= OnChange;
        }
        dialog.UpdateLayout();
    }

    /// <summary>Waits for a state that no event announces (a flyout opening, a dialog closing), bounded so that one that never comes fails the proof.</summary>
    internal static async Task Eventually(Func<bool> condition, string step, TimeSpan? bound = null)
    {
        using var give = new CancellationTokenSource(bound ?? TimeSpan.FromSeconds(10));
        while (!condition())
        {
            try
            {
                await Task.Delay(25, give.Token);
            }
            catch (OperationCanceledException)
            {
                throw new TimeoutException($"the proof gave up waiting for: {step}");
            }
        }
    }

    /// <summary>Whether a state comes within a few seconds: for a check that may be false, so that its failure is a result and not the end of the proof.</summary>
    internal static async Task<bool> Settles(Func<bool> condition, TimeSpan? bound = null)
    {
        try
        {
            await Eventually(condition, "a state a check reads", bound);
            return true;
        }
        catch (TimeoutException)
        {
            return false;
        }
    }

    internal void PickerChoose(int index) => picker!.SelectedIndex = index;

    internal static IEnumerable<T> Descendants<T>(DependencyObject root) where T : DependencyObject
    {
        for (var i = 0; i < VisualTreeHelper.GetChildrenCount(root); i++)
        {
            var child = VisualTreeHelper.GetChild(root, i);
            if (child is T found) yield return found;
            foreach (var inner in Descendants<T>(child)) yield return inner;
        }
    }

    internal static void Press(Button button) =>
        ((IInvokeProvider)FrameworkElementAutomationPeer.CreatePeerForElement(button).GetPattern(PatternInterface.Invoke)).Invoke();

    internal static void Toggle(ToggleSwitch box) => ((IToggleProvider)FrameworkElementAutomationPeer.CreatePeerForElement(box).GetPattern(PatternInterface.Toggle)).Toggle();

    /// <summary>A visible button of the dialog by what it says or what a screen reader is told it is.</summary>
    internal Button? ButtonNamed(string name) =>
        Descendants<Button>(dialog).FirstOrDefault(b => b.Visibility == Visibility.Visible && (AutomationProperties.GetName(b) == name || b.Content as string == name));

    internal string FocusDescription => ProofKit.Describe(FocusManager.GetFocusedElement(dialog.XamlRoot));

    internal bool FocusIsTheRegion => ReferenceEquals(FocusManager.GetFocusedElement(dialog.XamlRoot), scroller);

    internal IReadOnlyList<string> PickerItems => picker is { Visibility: Visibility.Visible } ? [.. picker.Items.Select(i => i.ToString()!)] : [];

    internal string PickerChoice => picker?.SelectedItem?.ToString() ?? "";

    internal bool PickerEnabled => picker is { Visibility: Visibility.Visible, IsEnabled: true };

    internal string CommandText => command?.Text ?? "";

    internal string PromptText => prompt?.Text ?? "";

    internal bool CommandAndTextAreReadOnly => command is { IsReadOnly: true } && prompt is { IsReadOnly: true } && AutomationProperties.GetName(command) == AssistWords.Command && AutomationProperties.GetName(prompt) == AssistWords.ReportName;

    internal bool CustomWarning => custom is { IsOpen: true, Visibility: Visibility.Visible };

    internal string CustomText => custom?.Message ?? "";

    internal ToggleSwitch NamesSwitch => names!;

    internal string NamesNote => namesNote?.Text ?? "";

    internal string ExactHeading => exactHeading?.Text ?? "";

    internal bool SendEnabled => dialog.IsPrimaryButtonEnabled;

    internal bool SendIsDefault => dialog.DefaultButton == ContentDialogButton.Primary;

    /// <summary>Whether Send is drawn in the accent fill: a different fill from the Close button's, which is a plain button.</summary>
    internal bool SendHasAccentFill => ButtonNamed(AssistWords.Send)?.Background is SolidColorBrush send && ButtonNamed(AssistWords.Close)?.Background is SolidColorBrush plain && send.Color != plain.Color;

    internal bool NoDefaultButton => dialog.DefaultButton == ContentDialogButton.None;

    internal bool StopShown => dialog.SecondaryButtonText.Length > 0;

    internal string WaitingText => progress.Visibility == Visibility.Visible ? waiting.Text : "";

    internal string FailureText => failure.Visibility == Visibility.Visible ? failure.Message : "";

    internal string RawText => raw.Visibility == Visibility.Visible ? raw.Text : "";

    internal string SummaryText => results.Visibility == Visibility.Visible && summary.Visibility == Visibility.Visible ? summary.Text : "";

    internal int RowCount => suggestionRows.Count;

    /// <summary>What a screen reader is told each Apply is, in the answer's order: only a suggestion that changes something has one.</summary>
    internal IReadOnlyList<string> ApplyNames => [.. suggestionRows.Where(r => r.Apply is not null).Select(r => AutomationProperties.GetName(r.Apply!))];

    internal Button ApplyOf(int index) => suggestionRows.Single(r => r.Index == index).Apply ?? throw new InvalidOperationException($"suggestion {index} has no Apply");

    internal bool HasApply(int index) => suggestionRows.Single(r => r.Index == index).Apply is not null;

    internal string OutcomeOf(int index)
    {
        var row = suggestionRows.Single(r => r.Index == index);
        return row.Outcome.Visibility == Visibility.Visible ? row.Outcome.Text : "";
    }

    /// <summary>The open flyouts' presenters: Learning's question is one.</summary>
    internal IReadOnlyList<FlyoutPresenter> Flyouts() =>
        [.. VisualTreeHelper.GetOpenPopupsForXamlRoot(dialog.XamlRoot).Select(p => p.Child).OfType<FlyoutPresenter>()];

    internal IReadOnlyList<string> FlyoutText() => [.. Flyouts().SelectMany(f => ProofKit.AllText(f))];

    internal Button? FlyoutButton(string name) => Flyouts().SelectMany(f => Descendants<Button>(f)).FirstOrDefault(b => b.Content as string == name);

    /// <summary>The recorded page state that the launch check's script asserts and reads back against what UI Automation reports from outside the process.</summary>
    internal Dictionary<string, string> Shown() => new()
    {
        ["phase"] = session.Phase.ToString(),
        ["title"] = dialog.Title?.ToString() ?? "",
        ["picker"] = string.Join(", ", PickerItems),
        ["pickerChoice"] = PickerChoice,
        ["command"] = CommandText,
        ["custom"] = CustomWarning ? "yes" : "no",
        ["names"] = names is { IsOn: true } ? "on" : "off",
        ["namesNote"] = NamesNote,
        ["exact"] = ExactHeading,
        ["send"] = SendEnabled ? "yes" : "no",
        ["sendIsDefault"] = SendIsDefault ? "yes" : "no",
        ["stop"] = StopShown ? "yes" : "no",
        ["failure"] = FailureText,
        ["raw"] = RawText,
        ["summary"] = SummaryText,
        ["suggestions"] = RowCount.ToString(System.Globalization.CultureInfo.InvariantCulture),
        ["applyNames"] = string.Join(" | ", ApplyNames),
        ["focus"] = FocusDescription,
        ["focusIsRegion"] = FocusIsTheRegion ? "yes" : "no",
    };
}
#endif
