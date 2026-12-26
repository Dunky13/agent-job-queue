using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;
using Microsoft.UI.Xaml.Media;

namespace AgentQueue.Pages;

/// <summary>
/// Settings > Agents, in the Mac's order and words (<c>AgentIntegrationSettings</c> in <c>AgentIntegration.swift</c>): a switch for each coding agent that adds
/// the queue's marked section to that agent's instructions or removes it, then the instructions to copy into a harness this app does not manage. Go decides
/// everything that is not layout (ADR 0014): which agents there are, where each one's file is, whether the section is in it, what a change did and every
/// reason and error. The page asks <c>agent-heavy agents status|install|remove</c> through the controller and shows the answer; it never finds an agent and
/// never edits a file. <see cref="AgentsSession"/> holds what the page may do next, so a Refresh during a change cannot snap a switch back.
/// </summary>
internal sealed partial class AgentsPage : UserControl
{
    private static readonly AppDestination Destination = AppDestination.All.First(d => d.Id == "agents");

    private readonly IQueueBackend backend;
    private readonly IDesktop desktop;
    private readonly AgentsSession session = new();
    private readonly Button refresh;
    private readonly ScrollViewer scroller;
    private readonly Card agents = new(AgentsWords.Title), other = new(AgentsWords.OtherTitle);
    private readonly StackPanel rows = Ui.Column(Ui.Space(3));
    private readonly List<AgentRow> rowViews = [];
    private readonly StackPanel checking, updating;
    private readonly TextBlock updatingText, caption;
    private readonly TextBlock otherText = Ui.Secondary("", caption: false), instruction = Ui.Text("");
    private readonly Expander disclosure = new() { Header = AgentsWords.Disclosure, HorizontalAlignment = HorizontalAlignment.Stretch, HorizontalContentAlignment = HorizontalAlignment.Stretch };
    private readonly Button copy = Ui.IconButton("\uE8C8", "Copy");
    private readonly NoticeLine error = new(), notice = new(), copyNotice = new();

    // The sentences already said to a screen reader: a redraw never says one again, and a new event says it once.
    private int announcedError, announcedNotice, announcedCopy;
    // A copy the clipboard refused; it is not Go's, so the session does not hold it, and it has its own line so it is never hidden behind Go's. Each refusal is its own event.
    private string? copyFailure;
    private int copyEvents;
    private bool updatingRows;

    /// <summary>Whether the first read has an outcome: the launch check reports the page only once it has something to show.</summary>
    internal bool HasRead { get; private set; }

    public AgentsPage(IQueueBackend backend)
    {
        this.backend = backend;
        desktop = backend.Desktop;
        refresh = Ui.Refresh("Refresh");
        refresh.Click += (_, _) => Fault.Run(RefreshNowAsync);

        agents.Subtitle.Text = AgentsWords.Account();
        agents.Body.Children.Add(rows);
        checking = Progress(AgentsWords.Checking, out _);
        updating = Progress(AgentsWords.Updating, out updatingText);
        checking.Visibility = updating.Visibility = Visibility.Collapsed;
        agents.Body.Children.Add(checking);
        agents.Body.Children.Add(updating);
        caption = Ui.Secondary(AgentsWords.Caption);
        agents.Body.Children.Add(caption);

        other.Subtitle.Visibility = Visibility.Collapsed;
        other.Root.Visibility = Visibility.Collapsed;
        other.Body.Children.Add(otherText);
        instruction.FontFamily = new FontFamily("Cascadia Mono, Consolas");
        instruction.IsTextSelectionEnabled = true;
        instruction.TextWrapping = TextWrapping.Wrap;
        copy.HorizontalAlignment = HorizontalAlignment.Left;
        AutomationProperties.SetName(copy, AgentsWords.CopyInstructions);
        copy.Click += (_, _) => CopyInstructions();
        var inside = Ui.Column(Ui.Space(3));
        inside.Children.Add(new Border { Child = instruction, Padding = new Thickness(Ui.Space(3)), CornerRadius = Ui.Radius("S"), Style = Ui.Style("AqCodeStyle") });
        inside.Children.Add(copy);
        disclosure.Content = inside;
        other.Body.Children.Add(disclosure);

        var body = Ui.Column(Ui.Space(3));
        body.Padding = new Thickness(Ui.Space(5));
        body.MaxWidth = (double)Ui.Resources["AqContentWidth"];
        body.HorizontalAlignment = HorizontalAlignment.Left;
        foreach (UIElement item in new UIElement[] { PageScaffold.Header(Destination, refresh), agents.Root, error, notice, other.Root, copyNotice }) body.Children.Add(item);
        Content = scroller = new ScrollViewer { Content = body, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };

        Render();
        // The window caches this page, so it reads the files each time it comes back, as the Mac's page does when it opens.
        Loaded += (_, _) => Fault.Run(ReadAsync);
    }

    // A spinner and a line, for "Checking instruction files…" and "Updating…"; the line is what a screen reader is told.
    private static StackPanel Progress(string text, out TextBlock line)
    {
        var ring = new ProgressRing { IsActive = true, Width = 16, Height = 16 };
#if TEST_HOOKS
        // A frame cannot settle around a ring that turns: a captured run draws it still.
        if (StillSpinner)
        {
            ring.IsIndeterminate = false;
            ring.Value = 25;
        }
#endif
        AutomationProperties.SetAccessibilityView(ring, AccessibilityView.Raw);
        line = Ui.Secondary(text);
        var row = Ui.Row(Ui.Space(2));
        row.Children.Add(ring);
        row.Children.Add(line);
        return row;
    }

    // Refresh reads the files again, and takes back the failure line; a press while Go works is dropped, not queued.
    internal async Task RefreshNowAsync()
    {
        ClearCopyFailure();
        await ReadAsync();
    }

    // The clipboard's refusal goes when the person does something else; the page is drawn at once, so the line is never left on screen after the state dropped it.
    private void ClearCopyFailure()
    {
        if (copyFailure is null) return;
        copyFailure = null;
        Render();
    }

    private async Task ReadAsync()
    {
        if (!session.BeginRead()) return;
        Render();
        AgentIntegration? read = null;
        string? problem = null;
        try
        {
            read = await backend.ReadAgentsAsync(CancellationToken.None);
        }
        catch (Exception failure) when (failure is ClientException or ContractException or IOException or UnauthorizedAccessException)
        {
            problem = failure.Message;
        }
        if (read is not null) session.Read(read);
        else session.ReadFailed(problem!);
        HasRead = true;
        Render();
#if TEST_HOOKS
        firstRead.TrySetResult();
#endif
    }

    // A switch was turned. Go decides what it did, so the page sends the one command and shows Go's answer; a change that cannot be made is put back.
    private async Task ChangeAsync(string id, bool on)
    {
        ClearCopyFailure();
        switch (session.Ask(id, on))
        {
            case AgentsAsk.Ignore:
                return;
            case AgentsAsk.Refuse:
                // Go is working on something: said politely from the line that shows it, and the switch goes back to what the page holds.
                Announce.Say(updatingText, AgentsWords.Updating, refusal: false);
                Render();
                return;
            case AgentsAsk.Revert:
                Render();
                return;
        }
        Render();
        AgentIntegration? answer = null;
        string? why = null;
        try
        {
            answer = await backend.ChangeAgentAsync(on ? "install" : "remove", id, CancellationToken.None);
        }
        catch (Exception failure) when (failure is ClientException or ContractException or IOException or UnauthorizedAccessException)
        {
            why = failure.Message;
        }
        if (answer is not null)
        {
            session.Changed(answer);
        }
        else
        {
            // An earlier change may have been made in part: the files are read again before a retry is offered, and the switches show what is installed.
            AgentIntegration? latest = null;
            try
            {
                latest = await backend.ReadAgentsAsync(CancellationToken.None);
            }
            catch (Exception failure) when (failure is ClientException or ContractException or IOException or UnauthorizedAccessException)
            {
                // The failure the person is told is the change's; the status the page had stays.
            }
            session.ChangeFailed(why!, latest);
        }
        Render();
#if TEST_HOOKS
        Finished(on ? "install" : "remove", id);
#endif
    }

    private void CopyInstructions()
    {
        if (session.Status is not { } status) return;
        try
        {
            desktop.Copy(status.Instruction);
            copyFailure = null;
        }
        catch (Exception failure) when (failure is System.ComponentModel.Win32Exception or IOException or InvalidOperationException or System.Runtime.InteropServices.COMException)
        {
            // The clipboard can be busy: the page says so and carries on, as the Queue page does for the same request.
            copyFailure = Words.Fill(AgentsWords.CopyFailed, failure.Message);
            copyEvents++;
        }
        Render();
    }

    // Draws what the session holds. Every sentence is told to a screen reader once, when it is new, and a redraw (a Refresh, the same answer again) is silent.
    private void Render()
    {
        var focused = XamlRoot is null ? null : FocusManager.GetFocusedElement(XamlRoot);
        var focusedIndex = rowViews.FindIndex(r => ReferenceEquals(r.Toggle, focused));
        var focusedId = focusedIndex < 0 ? null : rowViews[focusedIndex].Id;
        // The keyboard comes back as the keyboard and a click as a click, so a pointer user never gets a focus rectangle.
        var focusedHow = focusedIndex < 0 || rowViews[focusedIndex].Toggle.FocusState is FocusState.Pointer or FocusState.Unfocused ? FocusState.Programmatic : rowViews[focusedIndex].Toggle.FocusState;
        var status = session.Status;
        var busy = session.Busy != AgentsBusy.No;
        if (!rowViews.Select(r => r.Id).SequenceEqual(status?.Runners.Select(r => r.Id) ?? []))
        {
            rows.Children.Clear();
            rowViews.Clear();
            foreach (var runner in status?.Runners ?? [])
            {
                if (rowViews.Count > 0) rows.Children.Add(new Border { Style = Ui.Style("AqDividerStyle") });
                var view = new AgentRow(runner.Id);
                view.Toggle.Toggled += (_, _) =>
                {
                    if (updatingRows) return;
                    var on = view.Toggle.IsOn;
                    Fault.Run(() => ChangeAsync(view.Id, on));
                };
                rowViews.Add(view);
                rows.Children.Add(view);
            }
        }
        updatingRows = true;
        try
        {
            foreach (var (runner, view) in (status?.Runners ?? []).Zip(rowViews))
            {
                var failed = session.ErrorAbout == runner.Id ? session.Error : null;
                view.Show(runner, session.Shown(runner.Id), failed);
            }
        }
        finally
        {
            updatingRows = false;
        }

        // The card is always there with its caption; a first read that failed is told under it, as on the Mac.
        checking.Visibility = status is null && busy ? Visibility.Visible : Visibility.Collapsed;
        updating.Visibility = busy ? Visibility.Visible : Visibility.Collapsed;
        other.Root.Visibility = status is null ? Visibility.Collapsed : Visibility.Visible;
        if (status is not null)
        {
            otherText.Text = AgentsWords.OtherText(status.Registry);
            instruction.Text = status.Instruction;
        }
        if (session.Error is null) error.Hide();
        else error.Show(session.Error);
        if (session.Notice is null) notice.Hide();
        else notice.Show(session.Notice, Tone.Positive, NoticeLine.Done);
        if (copyFailure is null) copyNotice.Hide();
        else copyNotice.Show(copyFailure);
        // A failure interrupts what is being read; good news waits its turn. Each is said once per event.
        if (session.Error is not null && session.ErrorEvent != announcedError)
        {
            announcedError = session.ErrorEvent;
            error.Say(refusal: true);
            // The window can be short: a failure below the fold is brought into view.
            error.StartBringIntoView(new BringIntoViewOptions { AnimationDesired = false });
        }
        if (copyFailure is not null && copyEvents != announcedCopy)
        {
            announcedCopy = copyEvents;
            copyNotice.Say(refusal: true);
            copyNotice.StartBringIntoView(new BringIntoViewOptions { AnimationDesired = false });
        }
        if (session.Notice is not null && session.NoticeEvent != announcedNotice)
        {
            announcedNotice = session.NoticeEvent;
            notice.Say(refusal: false);
        }

        // The keyboard stays with the agent it was on across a redraw. If that row is gone (the list changed) it goes to the row now in its place, and if that
        // switch cannot be used, or none is left, to Refresh: WinUI's own fallback would drop it to the top of the window.
        if (focusedId is not null)
        {
            var row = rowViews.FirstOrDefault(r => r.Id == focusedId) ?? rowViews.ElementAtOrDefault(Math.Min(focusedIndex, rowViews.Count - 1));
            Control next = row is { Toggle.IsEnabled: true } ? row.Toggle : refresh;
            if (!ReferenceEquals(next, focused))
            {
                UpdateLayout();
                _ = next.Focus(focusedHow);
            }
        }
    }

    /// <summary>One agent: its name with the Installed or Not installed word, the file Go reads, Go's reason when it cannot be changed, and the switch.</summary>
    private sealed class AgentRow : Grid
    {
        private readonly TextBlock name = Ui.Text("", "BodyStrongTextBlockStyle"), word = new() { VerticalAlignment = VerticalAlignment.Center };
        private readonly TextBlock path = Ui.Secondary("");
        private readonly NoticeLine reason = new();

        public AgentRow(string id)
        {
            Id = id;
            ColumnSpacing = Ui.Space(3);
            ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
            ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
            Toggle = new ToggleSwitch { OnContent = "", OffContent = "", HorizontalAlignment = HorizontalAlignment.Right, VerticalAlignment = VerticalAlignment.Top, MinWidth = 0 };
            path.FontFamily = new FontFamily("Cascadia Mono, Consolas");
            path.IsTextSelectionEnabled = true;
            path.TextWrapping = TextWrapping.Wrap;
            var title = Ui.Row(Ui.Space(2));
            title.Children.Add(name);
            title.Children.Add(word);
            var left = Ui.Column(Ui.Space(1));
            left.Children.Add(title);
            left.Children.Add(path);
            left.Children.Add(reason);
            Children.Add(left);
            SetColumn(Toggle, 1);
            Children.Add(Toggle);
            // The switch is the control to a screen reader, named for the agent, helped by its state and file, with Go's reason as its status; what is drawn beside it is not read a second time.
            foreach (UIElement part in new UIElement[] { name, word, path, reason.Label }) AutomationProperties.SetAccessibilityView(part, AccessibilityView.Raw);
        }

        public string Id { get; }
        public ToggleSwitch Toggle { get; }
        public string NameText => name.Text;
        public string WordText => word.Text;
        public string PathText => path.Text;
        public string ReasonText => reason.Visibility == Visibility.Visible ? reason.Text : "";
        public TextBlock WordBlock => word;
        public TextBlock ReasonBlock => reason.Label;

        public void Show(AgentRunner runner, bool shown, string? failed)
        {
            name.Text = runner.Name;
            word.Text = AgentsWords.StateWord(runner);
            word.Style = Ui.ToneStyle(runner.Configured ? Tone.Positive : Tone.Neutral, strong: true);
            path.Text = AgentsWords.PathLine(runner);
            if (runner.Error is { } why) reason.Show(why);
            else reason.Hide();
            // The Mac turns a switch off while its agent has a problem; this one shows the position that was asked for until Go answers.
            Toggle.IsOn = shown;
            Toggle.IsEnabled = runner.Error is null;
            AutomationProperties.SetName(Toggle, runner.Name);
            AutomationProperties.SetHelpText(Toggle, AgentsWords.Help(runner));
            // UI Automation's own words: a failed change makes the switch's data not valid, and its status says why; Go's reason is the status of an agent it refuses.
            AutomationProperties.SetIsDataValidForForm(Toggle, failed is null);
            AutomationProperties.SetItemStatus(Toggle, failed ?? runner.Error ?? "");
        }
    }
}
