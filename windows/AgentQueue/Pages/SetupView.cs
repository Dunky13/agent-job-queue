using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Core.Supervision;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Input;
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
    private readonly Action pressed;
    private SetupState state = SetupState.Checking;
    // The last answer, which the page keeps showing while it asks again (the question is not an answer), and the one the cards were drawn for.
    private SetupState? answer, drawn;
    private SetupState? announced;
    private bool dismissable, pressedSince;
    private Task? check;

    public SetupView(IDesktop desktop, Func<Task> checkAgain, Action done, Action quit, Action pressed)
    {
        this.desktop = desktop;
        this.checkAgain = checkAgain;
        this.done = done;
        this.quit = quit;
        this.pressed = pressed;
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

    /// <summary>
    /// Shows a state. The same state shown again changes nothing (a supervisor's helper line is no reason to rebuild the cards under the keyboard). A result is told to a
    /// screen reader once, when it is not the one told before; a person who pressed Check again is told the result even when it is the same. canDismiss is whether Done
    /// may take the page down: the helpers are running, so a requirement is not stopping anything.
    /// </summary>
    public void Show(SetupState next, bool canDismiss)
    {
        if (ReferenceEquals(next, state) && canDismiss == dismissable) return;
        state = next;
        dismissable = canDismiss;
        if (next.Kind != SetupKind.Checking) answer = next;
        Render();
        Seen(next);
        if (next.Kind != SetupKind.Checking && (!ReferenceEquals(announced, next) || pressedSince))
        {
            announced = next;
            pressedSince = false;
            Announce.Say(headline, SetupWords.Announcement(headline.Text, next.Issues.Count), refusal: next.Kind != SetupKind.Ready);
        }
    }

    // The launch check's proof waits for answers on the page; a release build has no such hook.
    partial void Seen(SetupState next);

    /// <summary>Puts the keyboard on the button the page expects next: Done once all is well, else Check again. False when the page is not loaded; the caller may try again when the window is shown.</summary>
    public bool FocusPrimary() => (answer?.Kind == SetupKind.Ready ? doneButton : againButton).Focus(FocusState.Programmatic);

    /// <summary>FocusPrimary, unless the keyboard is already on the page (where the person put it).</summary>
    public bool FocusPrimaryIfLost()
    {
        if (XamlRoot is null) return false; // not in a window yet (a sign-in start has none to show)
        for (DependencyObject? at = FocusManager.GetFocusedElement(XamlRoot) as DependencyObject; at is not null; at = VisualTreeHelper.GetParent(at))
        {
            if (ReferenceEquals(at, this)) return true;
        }
        return FocusPrimary();
    }

    private void CheckAgain()
    {
        // A press during a check is dropped, not queued; the button stays enabled so the keyboard is never taken from it.
        if (check is { IsCompleted: false }) return;
        local.Hide();
        pressedSince = true;
        pressed();
        var started = checkAgain();
        check = started;
        Fault.Run(() => started);
    }

    private void Render()
    {
        var kind = state.Kind;
        var asking = kind == SetupKind.Checking;
        // While it asks again the page keeps the last answer's requirements, so nothing under the keyboard is rebuilt or goes away for the question.
        var shown = asking ? answer : state;
        ring.IsActive = asking;
        ring.Visibility = asking ? Visibility.Visible : Visibility.Collapsed;
        (headline.Text, var detail) = kind switch
        {
            SetupKind.Checking => (SetupWords.Checking, state.Message == SetupWords.Checking ? "" : state.Message),
            SetupKind.Ready => (SetupWords.Ready, SetupWords.ReadyDetail),
            SetupKind.Stalled => (SetupWords.Stalled, state.Message),
            SetupKind.Unavailable => (SetupWords.Unavailable, state.Message),
            SetupKind.Mismatch => (SetupWords.Mismatch, state.Message),
            SetupKind.NotStarted => (SetupWords.NotStarted, ""),
            // A requirement with no issues to list (Go gave only its reason) is still said.
            _ => (SetupWords.Review, state.Issues.Count == 0 ? state.Message : ""),
        };
        var good = kind == SetupKind.Ready;
        headline.Style = asking ? Ui.Style("BodyStrongTextBlockStyle") : Ui.ToneStyle(good ? Tone.Positive : Tone.Caution, strong: true);
        statusIcon.Visibility = asking ? Visibility.Collapsed : Visibility.Visible;
        statusIcon.Glyph = good ? NoticeLine.Done : NoticeLine.Warning;
        statusIcon.Foreground = headline.Foreground;
        note.Text = detail;
        note.Visibility = detail.Length == 0 ? Visibility.Collapsed : Visibility.Visible;
        if (!ReferenceEquals(drawn, shown))
        {
            drawn = shown;
            issues.Children.Clear();
            if (shown?.Kind == SetupKind.Attention)
            {
                foreach (var issue in shown.Issues) issues.Children.Add(IssueCard(issue));
            }
            else if (shown?.Kind == SetupKind.Unavailable)
            {
                // The installation may be what is wrong (the program that answers is gone): running the installer again is the recovery.
                var recoveries = new FlowPanel { Spacing = Ui.Space(2) };
                if (ActionButton(new SetupRecovery { Id = "download-release", Title = SetupWords.DownloadRelease, Destructive = false }, null) is { } download) recoveries.Children.Add(download);
                issues.Children.Add(recoveries);
            }
        }
        var allGood = (asking ? answer : state)?.Kind == SetupKind.Ready;
        doneButton.Visibility = allGood || dismissable ? Visibility.Visible : Visibility.Collapsed;
        againButton.Style = allGood ? null : Ui.Style("AccentButtonStyle");
        doneButton.Style = allGood ? Ui.Style("AccentButtonStyle") : null;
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
            var button = ActionButton(action, issue.Path);
            if (button is not null) actions.Children.Add(button);
        }
        if (actions.Children.Count > 0) column.Children.Add(actions);
        return new Border { Child = column, Padding = new Thickness(Ui.Space(4)), CornerRadius = Ui.Radius("M"), Style = Ui.Style("AqRowCardStyle") };
    }

    // Only the recoveries Windows has. An id this app does not know gets no button: it cannot be run, and nothing guesses at it.
    private Button? ActionButton(SetupRecovery action, string? path)
    {
        Action? run = action.Id switch
        {
            "download-release" => () => desktop.OpenAddress(SetupWords.ReleasesUrl),
            "reveal" when !string.IsNullOrEmpty(path) => () => desktop.RevealProgram(path),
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
