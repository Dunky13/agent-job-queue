using System.Globalization;
using System.Text;
using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using Microsoft.UI.Dispatching;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Media;

namespace AgentQueue.Pages;

/// <summary>
/// Ask agent, in the Mac's order and words (<c>AssistSheet</c> in <c>native/Assist/Assist.swift</c>) as a Windows 11 dialog: answers first (the failure, the start of an
/// answer that was not valid, the suggestions), then what will be sent (the harness picker, the exact command line, the warning for a command that is not a built-in
/// preset, Include names, the exact text and its size), and Send. Go decides every part of it (ADR 0007, ADR 0014): <see cref="AssistSession"/> holds what it said
/// and what each button may do, and this only draws it. The harness runs only after the person's Send.
/// <list type="bullet">
/// <item>Keyboard: once an answer shows, Send is no longer the default button and the keyboard goes to the answer's own region, never to an Apply, so a key pressed
/// for Send cannot apply a suggestion; each suggestion is applied by its own click (ADR 0007).</item>
/// <item>Merge and split ask Learning's question first, in a flyout on their Apply (a dialog cannot open over a dialog); the other kinds apply at once.</item>
/// <item>The harness's words (a title, a reason, the summary, the start of an invalid answer) are plain text, never markup.</item>
/// </list>
/// </summary>
internal sealed partial class AssistDialog
{
    private const double ContentWidth = 600;

    private readonly AssistSession session;
    private readonly ContentDialog dialog;
    private readonly DispatcherQueue queue = DispatcherQueue.GetForCurrentThread();
    private readonly ScrollViewer scroller = new() { IsTabStop = true, VerticalScrollBarVisibility = ScrollBarVisibility.Auto, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled, HorizontalAlignment = HorizontalAlignment.Stretch };
    private readonly StackPanel body = Ui.Column(Ui.Space(3));
    private readonly InfoBar failure = new() { Severity = InfoBarSeverity.Error, IsClosable = false, IsOpen = false, Visibility = Visibility.Collapsed };
    private readonly TextBox raw = Block(RawLabel, 120);
    private readonly StackPanel results = Ui.Column(Ui.Space(3));
    private readonly TextBlock summary = Ui.Text(""), none = Ui.Secondary(AssistWords.NoSuggestions, caption: false);
    private readonly StackPanel rows = Ui.Column(Ui.Space(2));
    private readonly StackPanel consent = Ui.Column(Ui.Space(3));
    private readonly StackPanel progress = Ui.Row(Ui.Space(2));
    private readonly TextBlock waiting = Ui.Secondary("", caption: false);
    private readonly ProgressRing ring = new() { IsActive = true, Width = 16, Height = 16 };

    // What the consent part and the answer were built from: they are rebuilt only for another report or answer, so a press of a button keeps its place.
    private AssistPrepared? shownPrepared;
    private AssistResult? shownResult;
    private ComboBox? picker;
    private ToggleSwitch? names;
    private TextBlock? namesNote, exactHeading;
    private InfoBar? custom;
    private TextBox? command, prompt;
    private bool rendering;
    private readonly List<SuggestionRow> suggestionRows = [];
    private string announcedFailure = "";

    internal const string RawLabel = AssistWords.RawName;

    private sealed record SuggestionRow(int Index, Button? Apply, TextBlock Outcome, string? Effect);

    public AssistDialog(AssistSession session, XamlRoot root)
    {
        this.session = session;
        dialog = new ContentDialog
        {
            XamlRoot = root,
            Title = AssistWords.Title,
            PrimaryButtonText = AssistWords.Send,
            CloseButtonText = AssistWords.Close,
            DefaultButton = ContentDialogButton.Primary,
            IsPrimaryButtonEnabled = false,
        };
        // A dialog is 548 pixels wide by default: the Mac's sheet is 680 points.
        dialog.Resources["ContentDialogMaxWidth"] = ContentWidth + 160;
        dialog.Resources["ContentDialogMinWidth"] = ContentWidth;

        BuildConsent();
        consent.Visibility = Visibility.Collapsed;
        var intro = Ui.Secondary(AssistWords.Intro, caption: false);
        failure.Margin = new Thickness(0);
        results.Children.Add(Ui.Text(AssistWords.Suggestions, "BodyStrongTextBlockStyle"));
        results.Children.Add(summary);
        results.Children.Add(none);
        results.Children.Add(rows);
        // Answers first, so they are in view when they arrive.
        foreach (UIElement item in new UIElement[] { failure, raw, results, consent }) body.Children.Add(item);
        raw.Visibility = results.Visibility = Visibility.Collapsed;
        summary.IsTextSelectionEnabled = true;
        AutomationProperties.SetName(scroller, AssistWords.Title);
        scroller.Content = body;
        scroller.Width = ContentWidth;
        void Fit(XamlRoot sender, XamlRootChangedEventArgs args) => scroller.MaxHeight = Math.Max(240, sender.Size.Height - 300);
        Fit(root, null!);
        root.Changed += Fit;

        AutomationProperties.SetAccessibilityView(ring, AccessibilityView.Raw);
#if TEST_HOOKS
        // A frame cannot settle around a ring that turns: a captured run draws it still.
        if (AgentsPage.StillSpinner)
        {
            ring.IsIndeterminate = false;
            ring.Value = 25;
        }
#endif
        AutomationProperties.SetLiveSetting(waiting, AutomationLiveSetting.Polite);
        progress.Children.Add(ring);
        progress.Children.Add(waiting);
        progress.Visibility = Visibility.Collapsed;

        var content = Ui.Column(Ui.Space(3));
        foreach (UIElement item in new UIElement[] { intro, scroller, progress }) content.Children.Add(item);
        dialog.Content = content;

        // Send and Stop do not close the dialog: it stays to show what they did.
        dialog.PrimaryButtonClick += (_, args) =>
        {
            args.Cancel = true;
            Fault.Run(session.SendAsync);
        };
        dialog.SecondaryButtonClick += (_, args) =>
        {
            args.Cancel = true;
            session.Stop();
        };
        dialog.Closing += (_, args) =>
        {
            // Close, Escape: a running harness is stopped and nothing of the report or its answer is kept.
            if (args.Result == ContentDialogResult.None) session.Close();
            else args.Cancel = true;
        };
        session.Changed += OnChanged;
        dialog.Closed += (_, _) =>
        {
            session.Changed -= OnChanged;
            root.Changed -= Fit;
        };
    }

    /// <summary>Opens the dialog and asks Go for the report; it returns when the dialog has closed.</summary>
    public async Task ShowAsync()
    {
        Render();
        // Go is asked once the dialog is on screen, so what it answers lands in a dialog whose buttons exist.
        dialog.Opened += (_, _) => Fault.Run(session.OpenAsync);
        await DialogGate.ShowAsync(dialog);
    }

    // The session says what changed from the thread it was changed on, which is this one unless a test or a callback says otherwise.
    private void OnChanged()
    {
        if (queue.HasThreadAccess) Render();
        else _ = queue.TryEnqueue(Render);
    }

    private static TextBox Block(string name, double height) => Automated(new TextBox
    {
        IsReadOnly = true,
        TextWrapping = TextWrapping.Wrap,
        AcceptsReturn = true,
        Height = height,
        FontFamily = new FontFamily("Cascadia Mono, Consolas"),
        FontSize = 12,
    }, name);

    private static TextBox Automated(TextBox box, string name)
    {
        ScrollViewer.SetVerticalScrollBarVisibility(box, ScrollBarVisibility.Auto);
        AutomationProperties.SetName(box, name);
        return box;
    }

    private void Render()
    {
        if (rendering) return;
        rendering = true;
        try
        {
            var phase = session.Phase;
            var prepared = session.Prepared;
            var answered = session.Result is not null;

            progress.Visibility = phase is AssistPhase.Preparing or AssistPhase.Running ? Visibility.Visible : Visibility.Collapsed;
            waiting.Text = phase == AssistPhase.Running ? AssistWords.Waiting(session.RunnerName) : phase == AssistPhase.Preparing ? AssistWords.Building : "";

            var problem = session.Error ?? "";
            failure.Message = problem;
            failure.IsOpen = problem.Length > 0;
            failure.Visibility = problem.Length > 0 ? Visibility.Visible : Visibility.Collapsed;
            raw.Text = session.RawOutput ?? "";
            raw.Visibility = session.RawOutput is null ? Visibility.Collapsed : Visibility.Visible;

            if (!ReferenceEquals(shownResult, session.Result)) ShowResult(session.Result, prepared);
            ShowConsent(prepared, phase);
            UpdateRows(phase);

            // Send is the main action until an answer shows; after that Return must not ask again, and it is not the way to anything else either.
            dialog.IsPrimaryButtonEnabled = phase == AssistPhase.Idle && prepared is not null;
            dialog.DefaultButton = answered ? ContentDialogButton.None : ContentDialogButton.Primary;
            // The accent fill is Send's own until an answer shows. Left to the dialog's default-button state alone it is lost for good once Stop (which shares the row) has been
            // pressed and has gone, so the style carries it too.
            dialog.PrimaryButtonStyle = answered ? null : Ui.Style("AccentButtonStyle");
            dialog.SecondaryButtonText = phase == AssistPhase.Running ? AssistWords.Stop : "";

            // A failure is said once, as the outcome of what the person just did.
            if (problem != announcedFailure)
            {
                announcedFailure = problem;
                if (problem.Length > 0)
                {
                    Announce.Say(failure, problem, refusal: true);
                    _ = scroller.Focus(FocusState.Programmatic);
                }
            }
        }
        finally
        {
            rendering = false;
        }
#if TEST_HOOKS
        NoteReady();
#endif
    }

    private void ShowResult(AssistResult? result, AssistPrepared? prepared)
    {
        var arrived = result is not null && !ReferenceEquals(shownResult, result);
        shownResult = result;
        rows.Children.Clear();
        suggestionRows.Clear();
        results.Visibility = result is null ? Visibility.Collapsed : Visibility.Visible;
        if (result is null || prepared is null) return;
        summary.Text = result.Summary;
        summary.Visibility = result.Summary.Length > 0 ? Visibility.Visible : Visibility.Collapsed;
        none.Visibility = result.Suggestions.Count == 0 ? Visibility.Visible : Visibility.Collapsed;
        for (var i = 0; i < result.Suggestions.Count; i++) AddRow(i, result.Suggestions[i], prepared);
        if (arrived)
        {
            // The answer is said, and the keyboard goes to its own region: never to an Apply, so the key that sent the report cannot apply a suggestion.
            Announce.Say(scroller, AssistWords.Arrived(result.Suggestions.Count), refusal: false);
            _ = scroller.Focus(FocusState.Programmatic);
        }
    }

    private void AddRow(int index, AssistSuggestion suggestion, AssistPrepared prepared)
    {
        string? effect = null, refused = null;
        if (suggestion.Kind != AssistKind.Note)
        {
            try
            {
                effect = AssistApply.Effect(suggestion, prepared);
            }
            catch (ClientException error)
            {
                refused = error.Message;
            }
        }

        var head = new Grid { ColumnSpacing = Ui.Space(2) };
        head.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        head.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        head.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var kind = Ui.Chip(suggestion.Kind.Wire());
        kind.VerticalAlignment = VerticalAlignment.Top;
        head.Children.Add(kind);
        // The change itself, from the report's names; the harness's title only says why. A note, which changes nothing, shows the harness's title.
        var said = Ui.Text(effect ?? refused ?? suggestion.Title, "BodyStrongTextBlockStyle", refused is not null ? Ui.ToneStyle(Tone.Critical) : null);
        said.IsTextSelectionEnabled = true;
        Grid.SetColumn(said, 1);
        head.Children.Add(said);

        Button? apply = null;
        if (effect is not null)
        {
            apply = Ui.IconButton(NoticeLine.Done, AssistWords.Apply);
            apply.VerticalAlignment = VerticalAlignment.Top;
            // Unique in the dialog and says what it does; the effect is also its help.
            AutomationProperties.SetName(apply, AssistWords.ApplyName(index, effect));
            AutomationProperties.SetHelpText(apply, effect);
            ToolTipService.SetToolTip(apply, effect);
            if (AssistApply.Confirmation(suggestion, prepared) is { } ask) apply.Flyout = Confirmation(index, ask);
            else apply.Click += (_, _) => Fault.Run(() => session.ApplyAsync(index));
            Grid.SetColumn(apply, 2);
            head.Children.Add(apply);
        }

        var card = Ui.Column(Ui.Space(1));
        card.Children.Add(head);
        if (effect is not null) card.Children.Add(Selectable(Ui.Text(suggestion.Title, "CaptionTextBlockStyle")));
        card.Children.Add(Selectable(Ui.Secondary(suggestion.Rationale)));
        card.Children.Add(Ui.Secondary(AssistWords.Source(session.RunnerName)));
        var outcome = Selectable(Ui.Text("", "CaptionTextBlockStyle"));
        outcome.Visibility = Visibility.Collapsed;
        card.Children.Add(outcome);
        rows.Children.Add(new Border { Child = card, Padding = new Thickness(Ui.Space(3)), CornerRadius = Ui.Radius("S"), Style = Ui.Style("AqRowCardStyle") });
        suggestionRows.Add(new SuggestionRow(index, apply, outcome, effect));
    }

    private static TextBlock Selectable(TextBlock text)
    {
        text.IsTextSelectionEnabled = true;
        return text;
    }

    // Learning's own question for a merge or a split, as a flyout on the button, whose Cancel has the keyboard: the second click is the person's.
    private Flyout Confirmation(int index, (string Title, string Message, string Action) ask)
    {
        var flyout = new Flyout();
        var panel = Ui.Column(Ui.Space(2));
        panel.MaxWidth = 380;
        panel.Children.Add(Ui.Text(ask.Title, "BodyStrongTextBlockStyle"));
        panel.Children.Add(Ui.Text(ask.Message));
        var accept = Ui.Named(new Button { Content = ask.Action, Style = Ui.Style("AccentButtonStyle") }, ask.Action);
        var cancel = Ui.Named(new Button { Content = AssistWords.Cancel }, AssistWords.Cancel);
        accept.Click += (_, _) =>
        {
            flyout.Hide();
            Fault.Run(() => session.ApplyAsync(index));
        };
        cancel.Click += (_, _) => flyout.Hide();
        flyout.Opened += (_, _) => _ = cancel.Focus(FocusState.Programmatic);
        var buttons = Ui.Row(Ui.Space(2));
        buttons.Children.Add(accept);
        buttons.Children.Add(cancel);
        panel.Children.Add(buttons);
        flyout.Content = panel;
        return flyout;
    }

    // What each suggestion's button may do now, and what it did: in place, so a button that has the keyboard keeps it.
    private void UpdateRows(AssistPhase phase)
    {
        var outcomes = session.Outcomes;
        foreach (var row in suggestionRows)
        {
            if (row.Apply is not null) row.Apply.IsEnabled = phase == AssistPhase.Idle && !session.IsApplied(row.Index);
            if (!outcomes.TryGetValue(row.Index, out var outcome))
            {
                row.Outcome.Visibility = Visibility.Collapsed;
                continue;
            }
            var applied = session.IsApplied(row.Index);
            var changed = row.Outcome.Text != outcome || row.Outcome.Visibility != Visibility.Visible;
            row.Outcome.Text = outcome;
            row.Outcome.Style = Ui.ToneCaptionStyle(applied ? Tone.Positive : Tone.Critical);
            row.Outcome.Visibility = Visibility.Visible;
            // What Apply did is said once, as the outcome of the click.
            if (changed) Announce.Say(row.Outcome, outcome, refusal: !applied);
        }
    }

    // What will be sent. The controls are built once and filled from each report, so the one that has the keyboard keeps it when the report is built again.
    private void BuildConsent()
    {
        picker = new ComboBox { Header = AssistWords.Harness, HorizontalAlignment = HorizontalAlignment.Stretch };
        AutomationProperties.SetName(picker, AssistWords.Harness);
        picker.SelectionChanged += (_, _) =>
        {
            // Only the person's choice builds the report again: drawing the one Go chose is not a choice.
            if (rendering || shownPrepared is not { } report || picker.SelectedIndex < 0 || picker.SelectedIndex >= report.Runners.Count || report.Runners[picker.SelectedIndex].Id == report.Runner) return;
            var chosen = report.Runners[picker.SelectedIndex].Id;
            Fault.Run(() => session.PrepareAsync(chosen));
        };
        consent.Children.Add(picker);

        consent.Children.Add(Ui.Text(AssistWords.Command, "BodyStrongTextBlockStyle"));
        command = Block(AssistWords.Command, double.NaN);
        command.MaxHeight = 120;
        consent.Children.Add(command);

        custom = new InfoBar { Severity = InfoBarSeverity.Warning, IsClosable = false, IsOpen = false, Visibility = Visibility.Collapsed, Message = AssistWords.Custom };
        consent.Children.Add(custom);

        names = new ToggleSwitch { Header = AssistWords.IncludeNames, OnContent = "", OffContent = "" };
        AutomationProperties.SetName(names, AssistWords.IncludeNames);
        names.Toggled += (_, _) =>
        {
            if (rendering || names.IsOn == session.IncludeNames) return;
            var on = names.IsOn;
            Fault.Run(() => session.SetIncludeNamesAsync(on));
        };
        consent.Children.Add(names);
        namesNote = Ui.Secondary(AssistWords.NamesHidden);
        consent.Children.Add(namesNote);

        exactHeading = Ui.Text("", "BodyStrongTextBlockStyle");
        consent.Children.Add(exactHeading);
        prompt = Block(AssistWords.ReportName, 200);
        consent.Children.Add(prompt);
    }

    // What Go prepared, as it is: the exact command line and the exact text with its size.
    private void ShowConsent(AssistPrepared? prepared, AssistPhase phase)
    {
        consent.Visibility = prepared is null ? Visibility.Collapsed : Visibility.Visible;
        var idle = phase == AssistPhase.Idle;
        picker!.IsEnabled = names!.IsEnabled = idle;
        namesNote!.Text = session.IncludeNames ? AssistWords.NamesSent : AssistWords.NamesHidden;
        if (names.IsOn != session.IncludeNames) names.IsOn = session.IncludeNames;
        if (prepared is null || ReferenceEquals(shownPrepared, prepared))
        {
            shownPrepared = prepared;
            return;
        }
        shownPrepared = prepared;
        picker.ItemsSource = prepared.Runners.Select(r => r.Name).ToList();
        picker.SelectedIndex = prepared.Runners.FindIndex(r => r.Id == prepared.Runner);
        picker.Visibility = prepared.Runners.Count > 1 ? Visibility.Visible : Visibility.Collapsed;
        // The same line that is started, so what the person reads is what runs.
        command!.Text = AssistCommandLine.Line(prepared.Command);
        custom!.IsOpen = !prepared.Preset;
        custom.Visibility = prepared.Preset ? Visibility.Collapsed : Visibility.Visible;
        exactHeading!.Text = AssistWords.Exact(AssistWords.Size(Encoding.UTF8.GetByteCount(prepared.Prompt), CultureInfo.CurrentCulture));
        prompt!.Text = prepared.Prompt;
    }

    /// <summary>Closes the dialog as Escape does: a running harness is stopped and nothing is kept.</summary>
    public void Hide() => dialog.Hide();

    /// <summary>Whether the dialog is showing a report (or what failed in asking for one), which the launch check waits for.</summary>
    internal bool Settled => session.Phase == AssistPhase.Idle && (session.Prepared is not null || session.Error is not null);

    /// <summary>Whether the dialog is showing an answer, or what went wrong with it.</summary>
    internal bool Answered => session.Phase == AssistPhase.Idle && (session.Result is not null || session.Error is not null);
}
