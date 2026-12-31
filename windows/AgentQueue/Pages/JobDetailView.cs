using System.Globalization;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;
using Microsoft.UI.Xaml.Media;
using Windows.System;

namespace AgentQueue.Pages;

/// <summary>
/// The selected job's detail, shown in a column beside the whole Queue page (the Mac's inspector): the job's name and
/// status, its facts and resources in the Mac's order and words, and the latest 64 KB of its output with Refresh, Open
/// log. Every word is Go's, one of the shared <see cref="DetailWords"/> or a value sentence of <see cref="JobDetailText"/>; the page only lays them out.
/// </summary>
internal sealed class JobDetailView : UserControl
{
    private readonly IQueueBackend backend;
    private readonly Action<string> openLearning;
    private readonly Func<string, Action<IDesktop>, bool> desktop;
    private readonly Action done;
    private readonly TextBlock title = Ui.Text("", "SubtitleTextBlockStyle"), status = Ui.Text("");
    private readonly StackPanel details = Ui.Column(Ui.Space(2));
    private readonly TextBlock output = new()
    {
        FontFamily = new FontFamily("Cascadia Mono, Consolas"),
        FontSize = 12,
        IsTextSelectionEnabled = true,
        TextWrapping = TextWrapping.NoWrap,
    };
    private readonly Button doneButton = new() { Content = DetailWords.Done, Style = Ui.Style("AccentButtonStyle") };
    private readonly Button refresh = Ui.IconButton("\uE72C", DetailWords.Refresh), openLog = Ui.IconButton("\uE8A7", DetailWords.OpenLog);
    private string detailsKey = "", statusKey = "";
    private int loads;
    private bool loading;

    public JobDetailView(IQueueBackend backend, Action<string> openLearning, Action done, Func<string, Action<IDesktop>, bool> desktop)
    {
        this.backend = backend;
        this.openLearning = openLearning;
        this.desktop = desktop;
        this.done = done;
        Job = null!;

        var header = new Grid { ColumnSpacing = Ui.Space(3) };
        header.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        header.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        title.IsTextSelectionEnabled = true;
        title.MaxLines = 3;
        title.TextTrimming = TextTrimming.CharacterEllipsis;
        var heading = Ui.Column(Ui.Space(1));
        heading.Children.Add(title);
        heading.Children.Add(status);
        header.Children.Add(heading);
        Grid.SetColumn(doneButton, 1);
        header.Children.Add(doneButton);
        doneButton.Click += (_, _) => done();
        AutomationProperties.SetName(doneButton, DetailWords.Done);

        var outputHeader = new Grid { ColumnSpacing = Ui.Space(2) };
        outputHeader.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        outputHeader.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        outputHeader.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var outputHeading = Ui.Text(DetailWords.Output, "BodyStrongTextBlockStyle");
        AutomationProperties.SetHeadingLevel(outputHeading, Microsoft.UI.Xaml.Automation.Peers.AutomationHeadingLevel.Level2);
        outputHeader.Children.Add(outputHeading);
        var latest = Ui.Secondary(DetailWords.Tail);
        latest.VerticalAlignment = VerticalAlignment.Bottom;
        Grid.SetColumn(latest, 1);
        outputHeader.Children.Add(latest);
        var buttons = Ui.Row(Ui.Space(2));
        buttons.Children.Add(refresh);
        buttons.Children.Add(openLog);
        Grid.SetColumn(buttons, 2);
        outputHeader.Children.Add(buttons);

        // Refresh stays enabled while it reads, so the keyboard never loses it; a press during a read is dropped, not queued.
        refresh.Click += (_, _) => PressRefresh();
        openLog.Click += (_, _) => desktop("open the log", d => d.Open(Job.LogPath));

        var outputBox = new ScrollViewer
        {
            Content = new Border { Child = output, Padding = new Thickness(Ui.Space(3)) },
            HorizontalScrollBarVisibility = ScrollBarVisibility.Auto,
            VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
            HorizontalScrollMode = ScrollMode.Auto,
            ZoomMode = ZoomMode.Disabled,
        };
        var outputCard = new Border
        {
            Child = outputBox,
            CornerRadius = Ui.Radius("S"),
            Style = Ui.Style("AqOutputCardStyle"),
        };

        var layout = new Grid { RowSpacing = Ui.Space(3), Padding = new Thickness(Ui.Space(4)) };
        foreach (var height in new[] { GridLength.Auto, GridLength.Auto, GridLength.Auto, new GridLength(1, GridUnitType.Star) })
            layout.RowDefinitions.Add(new RowDefinition { Height = height });
        layout.Children.Add(header);
        var detailScroll = new ScrollViewer { Content = details, MaxHeight = 240, VerticalScrollBarVisibility = ScrollBarVisibility.Auto };
        Grid.SetRow(detailScroll, 1);
        layout.Children.Add(detailScroll);
        Grid.SetRow(outputHeader, 2);
        layout.Children.Add(outputHeader);
        Grid.SetRow(outputCard, 3);
        layout.Children.Add(outputCard);
        Content = layout;
        IsTabStop = false;

        // Escape closes the inspector, as it does on the Mac. Enter stays with the focused control: a window-wide
        // default button would also fire when Refresh or Open log has the keyboard.
        Commands.Bind(this, AgentQueue.Core.Shell.AppCommands.Done, PressEscape);
    }

    public Job Job { get; private set; }

    /// <summary>What Refresh does: reads the output again, unless a read is still running (that press is dropped, not queued).</summary>
    internal void PressRefresh()
    {
        if (!loading) StartLoad(keepOutput: true);
    }

    /// <summary>What Escape does: closes the detail. The launch check presses it through here.</summary>
    internal bool PressEscape()
    {
        done();
        Commands.Record(AgentQueue.Core.Shell.AppCommands.Done);
        return true;
    }

    /// <summary>The output text, which the launch check reads.</summary>
    public string OutputText => output.Text;

    public int DetailRowCount => details.Children.OfType<Grid>().Sum(g => g.RowDefinitions.Count);

    // The link sits in the Learning row's own stack beside its reason, not directly in the grid.
    public bool HasLearningLink => details.Children.OfType<Grid>().Any(g => g.Children.OfType<StackPanel>().Any(p => p.Children.OfType<HyperlinkButton>().Any()));

    /// <summary>How many times the output was read, so a test can tell Refresh read it again.</summary>
    public int OutputLoads => started;

    public bool LoadingOutput => loading;

    // The buttons the launch check presses through UI Automation, as an operator or a screen reader would.
    internal Button OpenLogButton => openLog;
    internal Button RefreshButton => refresh;
    internal Button DoneButton => doneButton;

    /// <summary>Shows a job: the same job again updates its facts in place and keeps the output the operator is reading.</summary>
    public void Show(Job job, bool reloadOutput)
    {
        var changed = Job is null || Job.Id != job.Id;
        Job = job;
        title.Text = job.Title;
        var line = DetailWords.Heading(job.Id, job.StatusWord);
        var key = line + "/" + job.Tone;
        if (key != statusKey)
        {
            status.Text = line;
            status.Style = Ui.ToneCaptionStyle(job.Tone);
            statusKey = key;
        }
        ShowDetails(job);
        openLog.IsEnabled = job.LogPath.Length > 0;
        if (changed || reloadOutput) StartLoad(keepOutput: false);
    }

    /// <summary>The read of the output that was started last; the launch check waits for it instead of timing the read.</summary>
    public Task OutputLoaded { get; private set; } = Task.CompletedTask;

    private readonly List<(int Count, TaskCompletionSource Done)> loadWaiters = [];
    private int started;

    /// <summary>Completes once this many reads of the output have been started, so a check waits for Refresh to act and does not time it.</summary>
    public Task WhenStartedAsync(int count)
    {
        if (started >= count) return Task.CompletedTask;
        var done = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        loadWaiters.Add((count, done));
        return done.Task;
    }

    private void StartLoad(bool keepOutput)
    {
        started++;
        foreach (var waiter in loadWaiters.Where(w => started >= w.Count).ToList())
        {
            waiter.Done.TrySetResult();
            loadWaiters.Remove(waiter);
        }
        var load = LoadAsync(keepOutput);
        OutputLoaded = load;
        Fault.Run(() => load);
    }

    public bool FocusDone() => doneButton.Focus(FocusState.Programmatic);

    private void ShowDetails(Job job)
    {
        var rows = JobDetailText.Rows(job, CultureInfo.CurrentCulture);
        var learning = job.Resources?.Learning;
        var key = string.Join("\u001f", rows.Select(r => r.Label + "=" + r.Value)) + "\u001e" + learning?.Id + learning?.Label + learning?.Reason;
        if (key == detailsKey) return;
        detailsKey = key;
        details.Children.Clear();
        var grid = new Grid { ColumnSpacing = Ui.Space(3), RowSpacing = Ui.Space(2) };
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto, MinWidth = Ui.Space(5) * 4 });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        void AddRow(string label, UIElement value)
        {
            grid.RowDefinitions.Add(new RowDefinition { Height = GridLength.Auto });
            var name = Ui.Secondary(label);
            name.VerticalAlignment = VerticalAlignment.Top;
            Grid.SetRow(name, grid.RowDefinitions.Count - 1);
            Grid.SetRow((FrameworkElement)value, grid.RowDefinitions.Count - 1);
            Grid.SetColumn((FrameworkElement)value, 1);
            grid.Children.Add(name);
            grid.Children.Add(value);
        }
        foreach (var row in rows)
        {
            var value = Ui.Text(JobDetailText.Shown(row), "CaptionTextBlockStyle");
            value.IsTextSelectionEnabled = true;
            if (row.Label == DetailWords.Command)
            {
                value.TextWrapping = TextWrapping.Wrap; // The whole command shows, and a word wider than the column breaks.
            }
            else
            {
                value.MaxLines = 3;
                value.TextTrimming = TextTrimming.CharacterEllipsis;
            }
            AddRow(row.Label, value);
        }
        if (learning is not null)
        {
            var learned = Ui.Column(Ui.Space(1));
            var link = new HyperlinkButton { Content = learning.Label, Padding = new Thickness(0) };
            link.Click += (_, _) => openLearning(learning.Id);
            learned.Children.Add(link);
            var reason = Ui.Secondary(learning.Reason);
            reason.IsTextSelectionEnabled = true;
            learned.Children.Add(reason);
            AddRow(DetailWords.Learning, learned);
        }
        details.Children.Add(grid);
    }

    // Reading the output is asynchronous and the operator may open another job meanwhile: only the latest read lands, and
    // whichever way a read ends (no log, a failure, being replaced) it leaves the state ready for the next.
    private async Task LoadAsync(bool keepOutput)
    {
        var job = Job;
        var token = ++loads;
        loading = true;
        try
        {
            if (job.LogPath.Length == 0)
            {
                output.Text = JobDetailText.NoOutputLog;
                return;
            }
            // A refresh keeps what the operator is reading until the new output lands (the Mac does); a job just opened has nothing to keep.
            if (!keepOutput) output.Text = JobDetailText.LoadingOutput;
            string text;
            try
            {
                text = await backend.ReadLogAsync(job.LogPath, CancellationToken.None);
            }
            catch (Exception error) when (error is IOException or UnauthorizedAccessException or ArgumentException or NotSupportedException)
            {
                text = DetailWords.CannotRead(error.Message);
            }
            if (token == loads) output.Text = text;
        }
        finally
        {
            if (token == loads) loading = false;
        }
    }
}
