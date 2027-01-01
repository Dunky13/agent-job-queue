using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Core.Updates;
using AgentQueue.Updates;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Pages;

/// <summary>
/// Settings > About and updates: the Mac's page (<c>QueueUpdatesSettings</c>) with what Sparkle shows in its own dialogs drawn here, since the updater's engine is
/// NetSparkle's core and the screens are ours (ADR 0015). The version is shown as the Mac shows it; Updates says what is known (checking, up to date, available with its notes,
/// downloading, waiting for starting jobs, failed with why, or why this build cannot update), and offers Check for Updates…, Install, Cancel and the choice to check
/// automatically. Opening the page reads no network. <see cref="UpdateView"/> words every state; this draws it and decides nothing.
/// </summary>
internal sealed partial class UpdatesPage : UserControl
{
    private static readonly AppDestination Destination = AppDestination.All.First(d => d.Id == "updates");

    private readonly UpdateService service;
    private readonly IDesktop desktop;
    private readonly Card about = new(UpdateWords.About), updates = new(UpdateWords.Updates);
    private readonly TextBlock versionValue = new() { TextWrapping = TextWrapping.Wrap, IsTextSelectionEnabled = true };
    private readonly TextBlock versionNote = Ui.Secondary("");
    private readonly TextBlock intro = Ui.Secondary(UpdateWords.Intro);
    private readonly TextBlock line = Ui.Text("");
    private readonly TextBlock notes = Ui.Secondary("", caption: false);
    private readonly ProgressBar bar = Ui.Named(new ProgressBar { Visibility = Visibility.Collapsed, HorizontalAlignment = HorizontalAlignment.Stretch }, UpdateWords.Checking);
    private readonly Button check = Ui.Named(new Button { Content = UpdateWords.Check }, UpdateWords.Check);
    private readonly Button install = new() { HorizontalContentAlignment = HorizontalAlignment.Left };
    private readonly Button cancel = Ui.Named(new Button { Content = UpdateWords.Cancel }, UpdateWords.Cancel);
    private readonly TextBlock installLabel = new() { TextWrapping = TextWrapping.Wrap };
    private readonly Button releases = Ui.IconButton(Open, UpdateWords.Releases), releaseNotes = Ui.IconButton(Open, UpdateWords.ReleaseNotes);
    private readonly ToggleSwitch automatic = Ui.Named(new ToggleSwitch { OnContent = "", OffContent = "", HorizontalAlignment = HorizontalAlignment.Right, MinWidth = 0 }, UpdateWords.Automatic);
    private readonly TextBlock automaticNote = Ui.Secondary(UpdateWords.AutomaticNote);
    private readonly NoticeLine failure = new(), lastInstall = new();
    private readonly ScrollViewer scroller;
#if TEST_HOOKS
    /// <summary>A frame cannot settle around a bar that keeps moving, so a run that is captured draws it still.</summary>
    internal static bool StillBar { get; set; }
#endif
    private string? offerLink;
    private bool updating;
    // What has been said to a screen reader: the last answer, and the last failure the person asked for. An answer is said once, and a percentage never.
    private string? saidLine, saidFailure;

    // Segoe MDL2 Assets and Segoe Fluent Icons: OpenInNewWindow, Download.
    private const string Open = "\uE8A7", Download = "\uE896";

    public UpdatesPage(UpdateService service, IDesktop desktop)
    {
        this.service = service;
        this.desktop = desktop;

        // The version row wraps at the window's smallest width and at large text, instead of being cut off.
        var version = new Grid { ColumnSpacing = Ui.Space(3) };
        version.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        version.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        var versionLabel = Ui.Text(UpdateWords.Version, "BodyStrongTextBlockStyle");
        Grid.SetColumn(versionValue, 1);
        version.Children.Add(versionLabel);
        version.Children.Add(versionValue);
        about.Subtitle.Visibility = Visibility.Collapsed;
        about.Body.Children.Add(version);
        about.Body.Children.Add(versionNote);
        releases.HorizontalAlignment = HorizontalAlignment.Left;
        releases.Click += (_, _) => Link(UpdateBuild.ReleasesPage);
        about.Body.Children.Add(releases);

        updates.Subtitle.Visibility = Visibility.Collapsed;
        line.IsTextSelectionEnabled = true;
        notes.IsTextSelectionEnabled = true;
        var installContent = new Grid { ColumnSpacing = Ui.Space(1) };
        installContent.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        installContent.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        var downloadIcon = new FontIcon { Glyph = Download, FontSize = 14, VerticalAlignment = VerticalAlignment.Top, Margin = new Thickness(0, 2, 0, 0) };
        Grid.SetColumn(installLabel, 1);
        installContent.Children.Add(downloadIcon);
        installContent.Children.Add(installLabel);
        install.Content = installContent;
        install.Style = Ui.Style("AccentButtonStyle");
        releaseNotes.HorizontalAlignment = HorizontalAlignment.Left;
        releaseNotes.Click += (_, _) => { if (offerLink is not null) Link(offerLink); };
        var buttons = new FlowPanel { Spacing = Ui.Space(2) };
        foreach (UIElement button in new UIElement[] { check, install, cancel }) buttons.Children.Add(button);
        check.Click += (_, _) => Fault.Run(() => service.Session.CheckAsync(manual: true, CancellationToken.None));
        install.Click += (_, _) => Fault.Run(service.Session.InstallAsync);
        cancel.Click += (_, _) => service.Session.Cancel();

        var switchRow = new Grid { ColumnSpacing = Ui.Space(3) };
        switchRow.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        switchRow.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        var switchLabel = Ui.Text(UpdateWords.Automatic);
        switchLabel.VerticalAlignment = VerticalAlignment.Center;
        // The switch carries the name; the label beside it is not read a second time.
        AutomationProperties.SetAccessibilityView(switchLabel, AccessibilityView.Raw);
        switchRow.Children.Add(switchLabel);
        Grid.SetColumn(automatic, 1);
        switchRow.Children.Add(automatic);
        automatic.Toggled += (_, _) =>
        {
            if (updating) return;
            service.Session.SetAutomatic(automatic.IsOn);
            Render();
        };

        foreach (UIElement item in new UIElement[] { intro, line, bar, notes, releaseNotes, buttons, failure, lastInstall, new Border { Style = Ui.Style("AqDividerStyle") }, switchRow, automaticNote })
            updates.Body.Children.Add(item);

        // The cards take the width the window gives them, up to the page's width, so nothing is cut off at the smallest window.
        var body = Ui.Column(Ui.Space(3));
        body.Padding = new Thickness(Ui.Space(5));
        body.MaxWidth = (double)Ui.Resources["AqContentWidth"];
        body.HorizontalAlignment = HorizontalAlignment.Stretch;
        foreach (UIElement item in new UIElement[] { PageScaffold.Header(Destination), about.Root, updates.Root }) body.Children.Add(item);
        Content = scroller = new ScrollViewer { Content = body, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };

        service.Changed += Render;
        Unloaded += (_, _) => service.Changed -= Render;
        Loaded += (_, _) =>
        {
            // The window caches this page and the service may have moved on meanwhile; a page that comes back shows it as it stands, and reads no network.
            service.Changed -= Render;
            service.Changed += Render;
            Render();
        };
        Render();
    }

    private void Link(string address)
    {
        try
        {
            desktop.OpenAddress(address);
        }
        catch (Exception error) when (error is System.ComponentModel.Win32Exception or InvalidOperationException or IOException)
        {
            failure.Show(Words.Fill(UpdateWords.OpenFailed, error.Message));
            failure.Say(refusal: true);
        }
    }

    private void Render()
    {
        var view = UpdateView.From(service.Session);
        // Where the keyboard goes when what holds it goes is decided before anything changes (afterwards WinUI has already picked the next stop); the button it goes to is shown first.
        var held = FocusHandoff.Held(XamlRoot);
        if (view.CanInstall) install.Visibility = Visibility.Visible;
        if (view.CancelShown) cancel.Visibility = Visibility.Visible;
        var checkOn = view.CanCheck;
        var installOn = view.CanInstall;
        // Cancel stays on (and keeps the keyboard) while the gate is let go of: a second press does nothing, and the keyboard then goes to Install when it returns.
        var cancelOn = view.CancelShown;
        if (checkOn) check.IsEnabled = true;
        if (cancelOn) cancel.IsEnabled = true;
        _ = FocusHandoff.Hand(held, install, installOn, () => cancelOn ? cancel : checkOn ? check : releases);
        _ = FocusHandoff.Hand(held, cancel, cancelOn, () => installOn ? install : checkOn ? check : releases);
        _ = FocusHandoff.Hand(held, check, checkOn, () => installOn ? install : cancelOn ? cancel : releases);

        versionValue.Text = view.Version;
        versionNote.Text = view.Note ?? "";
        versionNote.Visibility = view.Note is null ? Visibility.Collapsed : Visibility.Visible;
        intro.Text = view.Intro ?? "";
        intro.Visibility = view.Intro is null ? Visibility.Collapsed : Visibility.Visible;
        line.Text = view.Line;
        line.Style = Ui.ToneStyle(view.Tone);
        line.Visibility = view.Line.Length == 0 ? Visibility.Collapsed : Visibility.Visible;
        bar.Visibility = view.Progress is not null || view.Indeterminate ? Visibility.Visible : Visibility.Collapsed;
        bar.IsIndeterminate = view.Indeterminate;
#if TEST_HOOKS
        bar.ShowPaused = StillBar;
#endif
        bar.Value = (view.Progress ?? 0) * 100;
        // The bar is named for the state, never for its percentage, which a screen reader would read out at every step.
        if (view.BarName.Length > 0) AutomationProperties.SetName(bar, view.BarName);
        notes.Text = view.Notes ?? "";
        notes.Visibility = view.Notes is null ? Visibility.Collapsed : Visibility.Visible;
        offerLink = view.NotesLink;
        releaseNotes.Visibility = view.NotesLink is null ? Visibility.Collapsed : Visibility.Visible;
        check.IsEnabled = checkOn;
        installLabel.Text = view.InstallLabel ?? "";
        AutomationProperties.SetName(install, view.InstallLabel ?? UpdateWords.InstallName);
        cancel.IsEnabled = view.CancelShown;
        if (!installOn) install.Visibility = Visibility.Collapsed;
        if (!view.CancelShown) cancel.Visibility = Visibility.Collapsed;
        updating = true;
        automatic.IsOn = view.Automatic;
        automatic.IsEnabled = view.AutomaticUsable;
        updating = false;
        automaticNote.Visibility = view.AutomaticUsable ? Visibility.Visible : Visibility.Collapsed;
        if (view.Failure is null) failure.Hide();
        else failure.Show(view.Failure);
        if (view.LastInstall is null) lastInstall.Hide();
        else lastInstall.Show(view.LastInstall);
        Announcements(view);
    }

    // What a screen reader is told: a failure the person asked for, once (an offline laptop's scheduled check is not read out), and each answer (up to date, available, waiting for
    // Go, starting the installer) politely, once. Nothing while a download moves, and nothing before the page is on screen.
    private void Announcements(UpdateView view)
    {
        var failed = view.FailureAsked ? view.Failure : null;
        var answer = service.Session.State is UpdateState.Current or UpdateState.Available or UpdateState.Waiting or UpdateState.Starting && view.Line.Length > 0 ? view.Line : null;
        if (XamlRoot is null)
        {
            (saidFailure, saidLine) = (failed, answer);
            return;
        }
        if (failed is not null && failed != saidFailure) Announce.Say(failure.Label, failed, refusal: true);
        saidFailure = failed;
        if (answer is not null && answer != saidLine) Announce.Say(line, answer, refusal: false);
        saidLine = answer;
    }
}
