using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Core.Supervision;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Media;

namespace AgentQueue.Pages;

/// <summary>
/// The setup page, in the Mac's order and words (<c>QueueBootstrapView</c>): the title and the line under it, the headline over the requirements, each requirement
/// with Go's reason, the file it concerns and the recoveries Go offers, then Quit and Check again. It shows what <c>setup next</c> answered and decides nothing:
/// Windows has two recoveries, both of which only open something (Go's "Download current release", which is to run the installer again, and "Show affected
/// file"), because the installer owns the files. It replaces the navigation view while it is up, so the keyboard and a screen reader find nothing behind it, and an
/// all-good answer is said in words and left until Done, so the person who asked for the page (<c>--setup</c>) sees the result.
/// </summary>
internal sealed partial class SetupView : UserControl
{
    private readonly IDesktop desktop;
    private readonly Func<Task> checkAgain;
    private readonly Action done, quit;
    private readonly TextBlock headline = Ui.Text("", "BodyStrongTextBlockStyle"), note = Ui.Secondary("", caption: false);
    // Segoe Fluent Icons through FontIcon's own symbol font; the glyph repeats what the tone says, so a contrast theme loses nothing.
    private readonly FontIcon statusIcon = new() { FontSize = 16, VerticalAlignment = VerticalAlignment.Center, Visibility = Visibility.Collapsed };
    private readonly ProgressRing ring = new() { IsActive = false, Width = 16, Height = 16, Visibility = Visibility.Collapsed };
    private readonly StackPanel issues = Ui.Column(Ui.Space(3));
    private readonly NoticeLine local = new();
    private readonly Button quitButton, againButton, doneButton;
    private readonly ScrollViewer scroller;
    private SetupState state = SetupState.Checking;
    private SetupState? announced;
    private Task? check;

    public SetupView(IDesktop desktop, Func<Task> checkAgain, Action done, Action quit)
    {
        this.desktop = desktop;
        this.checkAgain = checkAgain;
        this.done = done;
        this.quit = quit;
        quitButton = Ui.Named(new Button { Content = SetupWords.Quit }, SetupWords.Quit);
        againButton = Ui.Named(new Button { Content = SetupWords.CheckAgain }, SetupWords.CheckAgain);
        doneButton = Ui.Named(new Button { Content = SetupWords.Done, Visibility = Visibility.Collapsed }, SetupWords.Done);
        quitButton.Click += (_, _) => this.quit();
        againButton.Click += (_, _) => CheckAgain();
        doneButton.Click += (_, _) => this.done();

        var title = Ui.Text(SetupWords.Title, "TitleTextBlockStyle");
        AutomationProperties.SetHeadingLevel(title, AutomationHeadingLevel.Level1);
        AutomationProperties.SetAccessibilityView(ring, AccessibilityView.Raw);
        AutomationProperties.SetAccessibilityView(statusIcon, AccessibilityView.Raw);
        note.IsTextSelectionEnabled = true;
        var status = Ui.Row(Ui.Space(2));
        status.Children.Add(ring);
        status.Children.Add(statusIcon);
        status.Children.Add(headline);

        var buttons = new FlowPanel { Spacing = Ui.Space(2) };
        foreach (var button in new[] { quitButton, againButton, doneButton }) buttons.Children.Add(button);

        var body = Ui.Column(Ui.Space(3));
        body.Padding = new Thickness(Ui.Space(5));
        body.MaxWidth = (double)Ui.Resources["AqContentWidth"];
        body.HorizontalAlignment = HorizontalAlignment.Left;
        var titles = Ui.Column(Ui.Space(1));
        titles.Children.Add(title);
        titles.Children.Add(Ui.Secondary(SetupWords.Subtitle, caption: false));
        foreach (UIElement item in new UIElement[] { titles, status, note, issues, local, buttons }) body.Children.Add(item);
        Content = scroller = new ScrollViewer { Content = body, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };
        Render();
    }

    /// <summary>Shows an answer. A result (anything but the question being asked) is told to a screen reader once.</summary>
    public void Show(SetupState next)
    {
        state = next;
        Render();
        Seen(next);
        if (next.Kind != SetupKind.Checking && !ReferenceEquals(announced, next))
        {
            announced = next;
            Announce.Say(headline, SetupWords.Announcement(headline.Text, next.Issues.Count), refusal: next.Kind != SetupKind.Ready);
        }
    }

    // The launch check's proof waits for answers on the page; a release build has no such hook.
    partial void Seen(SetupState next);

    /// <summary>Puts the keyboard on the button the page expects next: Done once all is well, else Check again.</summary>
    public bool FocusPrimary() => (state.Kind == SetupKind.Ready ? doneButton : againButton).Focus(FocusState.Programmatic);

    private void CheckAgain()
    {
        // A press during a check is dropped, not queued; the button stays enabled so the keyboard is never taken from it.
        if (check is { IsCompleted: false }) return;
        local.Hide();
        var started = checkAgain();
        check = started;
        Fault.Run(() => started);
    }

    private void Render()
    {
        var kind = state.Kind;
        ring.IsActive = kind == SetupKind.Checking;
        ring.Visibility = kind == SetupKind.Checking ? Visibility.Visible : Visibility.Collapsed;
        (headline.Text, var detail) = kind switch
        {
            SetupKind.Checking => (SetupWords.Checking, ""),
            SetupKind.Ready => (SetupWords.Ready, SetupWords.ReadyDetail),
            SetupKind.Stalled => (SetupWords.Stalled, state.Message),
            SetupKind.Unavailable => (SetupWords.Unavailable, state.Message),
            // A requirement with no issues to list (Go gave only its reason) is still said.
            _ => (SetupWords.Review, state.Issues.Count == 0 ? state.Message : ""),
        };
        var good = kind == SetupKind.Ready;
        headline.Style = kind == SetupKind.Checking ? Ui.Style("BodyStrongTextBlockStyle") : Ui.ToneStyle(good ? Tone.Positive : Tone.Caution, strong: true);
        statusIcon.Visibility = kind == SetupKind.Checking ? Visibility.Collapsed : Visibility.Visible;
        statusIcon.Glyph = good ? NoticeLine.Done : NoticeLine.Warning;
        statusIcon.Foreground = headline.Foreground;
        note.Text = detail;
        note.Visibility = detail.Length == 0 ? Visibility.Collapsed : Visibility.Visible;
        issues.Children.Clear();
        if (kind == SetupKind.Attention)
        {
            foreach (var issue in state.Issues) issues.Children.Add(IssueCard(issue));
        }
        doneButton.Visibility = kind == SetupKind.Ready ? Visibility.Visible : Visibility.Collapsed;
        againButton.Style = kind == SetupKind.Ready ? null : Ui.Style("AccentButtonStyle");
        doneButton.Style = Ui.Style("AccentButtonStyle");
    }

    private Border IssueCard(SetupIssue issue)
    {
        var column = new AccessibleGroup { Spacing = Ui.Space(2) };
        var title = Ui.Text(issue.Title, "BodyStrongTextBlockStyle");
        AutomationProperties.SetHeadingLevel(title, AutomationHeadingLevel.Level2);
        var detail = Ui.Text(issue.Detail);
        detail.IsTextSelectionEnabled = true;
        column.Children.Add(title);
        column.Children.Add(detail);
        if (!string.IsNullOrEmpty(issue.Path))
        {
            var path = Ui.Secondary(issue.Path);
            path.FontFamily = new FontFamily("Cascadia Mono, Consolas");
            path.IsTextSelectionEnabled = true;
            column.Children.Add(path);
        }
        foreach (var job in issue.Jobs ?? [])
        {
            var line = Ui.Column(0);
            line.Children.Add(Ui.Text($"Job {job.Id}: {job.Label}"));
            line.Children.Add(Ui.Secondary(job.Status));
            column.Children.Add(line);
        }
        // A screen reader reads the card as one group named for its title and sentence; the buttons stay reachable inside it.
        foreach (var text in column.Children.OfType<UIElement>().Where(c => c is not Button)) AutomationProperties.SetAccessibilityView(text, AccessibilityView.Raw);
        AutomationProperties.SetName(column, SetupWords.IssueName(issue.Title, issue.Detail));

        var actions = new FlowPanel { Spacing = Ui.Space(2) };
        foreach (var action in issue.Actions)
        {
            var button = ActionButton(action, issue);
            if (button is not null) actions.Children.Add(button);
        }
        if (actions.Children.Count > 0) column.Children.Add(actions);
        return new Border { Child = column, Padding = new Thickness(Ui.Space(4)), CornerRadius = Ui.Radius("M"), Style = Ui.Style("AqRowCardStyle") };
    }

    // Only the recoveries Windows has. An id this app does not know gets no button: it cannot be run, and nothing guesses at it.
    private Button? ActionButton(SetupRecovery action, SetupIssue issue)
    {
        Action? run = action.Id switch
        {
            "download-release" => () => desktop.OpenAddress(SetupWords.ReleasesUrl),
            "reveal" when !string.IsNullOrEmpty(issue.Path) => () => desktop.RevealProgram(issue.Path),
            _ => null,
        };
        if (run is null) return null;
        var button = Ui.Named(new Button { Content = action.Title }, action.Title);
        button.Click += (_, _) => Open(run);
        return button;
    }

    private void Open(Action run)
    {
        try
        {
            run();
            local.Hide();
        }
        catch (Exception error) when (error is System.ComponentModel.Win32Exception or IOException or InvalidOperationException or UnauthorizedAccessException or System.Runtime.InteropServices.COMException)
        {
            local.Show(Words.Fill(SetupWords.OpenFailed, error.Message));
            local.Say(refusal: true);
        }
    }
}
