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
/// Settings > Phone access, in the Mac's order and words (<c>RemoteAccessSettings</c> in <c>RemoteAccess.swift</c>): Remote access (the switch, its state word, the
/// first-time note and Go's failure or good news), Phone sign-in (the username and a new password) and Connect from your phone (the address and the Mac's four
/// steps). Go decides everything that is not layout (ADR 0014): <c>agent-remote status</c> says whether access is on and serving, the address, the certificate and
/// what Windows Firewall was found to be; the page shows the answer and sends <c>enable</c>, <c>disable</c> and <c>configure</c>. It finds no address, makes no
/// certificate and touches no firewall: turning access on is what makes Go ask Windows for administrator approval, once. The password goes to Go on standard input
/// and nowhere else. <see cref="PhoneSession"/> holds what the page may do next, so a poll during a change cannot snap the switch back. Once Go has recorded a
/// change the page tells the helper supervisor, as the Mac's store does, so the service starts or stops with it.
/// </summary>
internal sealed partial class PhonePage : UserControl
{
    private static readonly AppDestination Destination = AppDestination.All.First(d => d.Id == "phoneAccess");
    private static readonly TimeSpan PollEvery = TimeSpan.FromSeconds(5);

    private readonly IQueueBackend backend;
    private readonly IDesktop desktop;
    private readonly QueueMonitor monitor;
    private readonly Func<bool, Task> tellHelpers;
    private readonly PhoneSession session = new();
    private readonly DispatcherTimer poll = new() { Interval = PollEvery };
    private readonly Button refresh, saveButton, copyButton, openButton, revealButton;
    private readonly ScrollViewer scroller;
    private readonly Card access = new(PhoneWords.Access), signIn = new(PhoneWords.SignIn), connect = new(PhoneWords.Connect);
    private readonly ToggleSwitch toggle = new() { OnContent = "", OffContent = "", HorizontalAlignment = HorizontalAlignment.Right, VerticalAlignment = VerticalAlignment.Center, MinWidth = 0 };
    private readonly TextBlock allow = Ui.Text(PhoneWords.Allow, "BodyStrongTextBlockStyle"), word = new() { VerticalAlignment = VerticalAlignment.Center };
    private readonly TextBlock adminNote = Ui.Secondary(PhoneWords.AdministratorNote), setPassword = Ui.Secondary(PhoneWords.SetPassword);
    private readonly InfoBar failure = Bar(InfoBarSeverity.Error), firewall = Bar(InfoBarSeverity.Warning), good = Bar(InfoBarSeverity.Success), local = Bar(InfoBarSeverity.Error);
    private readonly TextBlock username = Ui.Text(""), address = Ui.Text(""), noAddress = Ui.Secondary(PhoneWords.NoAddress), copyLabel = new() { Text = PhoneWords.CopyAddress };
    private readonly PasswordBox password = new() { PlaceholderText = PhoneWords.Hint, MinWidth = 280, MaxWidth = 360, HorizontalAlignment = HorizontalAlignment.Left };
    private readonly StackPanel addressRow = Ui.Row(Ui.Space(2)), steps = Ui.Column(Ui.Space(3));
    private readonly StackPanel certificateRow = Ui.Row(Ui.Space(2));

    // The sentences already said to a screen reader: a redraw never says one again, and a new event says it once.
    private int announcedError, announcedNotice, announcedLocal;
    // What the desktop refused (a copy, an address, the certificate): not Go's, so the session does not hold it, and it has a line of its own.
    private string? localFailure;
    private int localEvents;
    private bool copied, updatingToggle, loaded;

    /// <summary>Whether the first read has an outcome: the launch check reports the page only once it has something to show.</summary>
    internal bool HasRead { get; private set; }

    /// <summary>Whether the page polls at all. A captured run sets it off, so no read comes between a proof's steps (the proof reads by hand).</summary>
    internal static bool PollEnabled { get; set; } = true;

    /// <summary>Whether the page polls now: the main window is on screen and this page is the one in it.</summary>
    internal bool IsListening => poll.IsEnabled;

    public PhonePage(QueueMonitor monitor, Func<bool, Task> tellHelpers)
    {
        this.monitor = monitor;
        this.tellHelpers = tellHelpers;
        backend = monitor.Backend;
        desktop = backend.Desktop;
        refresh = Ui.Refresh("Refresh");
        refresh.Click += (_, _) => Fault.Run(RefreshNowAsync);

        // Remote access: the switch with its state word beside it, what turning it on asks of Windows, the first-time note, then Go's failure and good news.
        word.Text = "";
        AutomationProperties.SetAccessibilityView(allow, AccessibilityView.Raw);
        AutomationProperties.SetAccessibilityView(word, AccessibilityView.Raw);
        var title = Ui.Row(Ui.Space(2));
        title.Children.Add(allow);
        title.Children.Add(word);
        var line = new Grid { ColumnSpacing = Ui.Space(3) };
        line.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        line.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        title.VerticalAlignment = VerticalAlignment.Center;
        line.Children.Add(title);
        Grid.SetColumn(toggle, 1);
        line.Children.Add(toggle);
        access.Subtitle.Visibility = Visibility.Collapsed;
        access.Body.Children.Add(line);
        access.Body.Children.Add(adminNote);
        access.Body.Children.Add(setPassword);
        access.Body.Children.Add(failure);
        access.Body.Children.Add(firewall);
        access.Body.Children.Add(good);
        toggle.Toggled += (_, _) =>
        {
            if (updatingToggle) return;
            var on = toggle.IsOn;
            Fault.Run(() => ChangeAsync(on));
        };

        // Phone sign-in: the username Go names, the new password, and the one button that saves it.
        signIn.Subtitle.Visibility = Visibility.Collapsed;
        username.IsTextSelectionEnabled = true;
        signIn.Body.Children.Add(FieldRow(PhoneWords.Username, username));
        AutomationProperties.SetName(password, PhoneWords.NewPassword);
        signIn.Body.Children.Add(FieldRow(PhoneWords.NewPassword, password));
        signIn.Body.Children.Add(Ui.Secondary(PhoneWords.NoSpecial));
        saveButton = new Button { Content = PhoneWords.SaveEnable, Style = Ui.Style("AccentButtonStyle"), HorizontalAlignment = HorizontalAlignment.Left, IsEnabled = false };
        saveButton.Click += (_, _) => Fault.Run(SaveAsync);
        signIn.Body.Children.Add(saveButton);
        password.PasswordChanged += (_, _) => Render();
        // Enter in the box is the button's press, as a form's is.
        password.KeyDown += (_, key) =>
        {
            if (key.Key != Windows.System.VirtualKey.Enter || !saveButton.IsEnabled) return;
            key.Handled = true;
            Fault.Run(SaveAsync);
        };

        // Connect from your phone: the address with copy and open, the Mac's four steps (the first with Show in Explorer), the VPN note.
        connect.Subtitle.Visibility = Visibility.Collapsed;
        address.FontFamily = new FontFamily("Cascadia Mono, Consolas");
        address.IsTextSelectionEnabled = true;
        address.TextWrapping = TextWrapping.Wrap;
        copyButton = Labeled("\uE8C8", copyLabel);
        copyButton.Click += (_, _) => CopyAddress();
        openButton = Ui.IconButton("\uE8A7", PhoneWords.Open);
        openButton.Click += (_, _) => OpenAddress();
        addressRow.Children.Add(copyButton);
        addressRow.Children.Add(openButton);
        connect.Body.Children.Add(address);
        connect.Body.Children.Add(addressRow);
        connect.Body.Children.Add(noAddress);
        revealButton = Ui.IconButton("\uE838", PhoneWords.ShowInExplorer);
        revealButton.Click += (_, _) => Reveal();
        certificateRow.Children.Add(revealButton);
        for (var i = 0; i < PhoneWords.MacSteps.Count; i++)
        {
            var (stepTitle, explanation) = PhoneWords.Step(i);
            steps.Children.Add(Step(i + 1, stepTitle, explanation, i == 0 ? certificateRow : null));
        }
        connect.Body.Children.Add(steps);
        connect.Body.Children.Add(Ui.Secondary(PhoneWords.Vpn));

        var body = Ui.Column(Ui.Space(3));
        body.Padding = new Thickness(Ui.Space(5));
        body.MaxWidth = (double)Ui.Resources["AqContentWidth"];
        body.HorizontalAlignment = HorizontalAlignment.Left;
        foreach (UIElement item in new UIElement[] { PageScaffold.Header(Destination, refresh), access.Root, signIn.Root, connect.Root, local }) body.Children.Add(item);
        Content = scroller = new ScrollViewer { Content = body, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };

        Render();
        // The window caches this page, so it reads again each time it comes back (Go looks at the firewall then, and on Refresh, not at every poll),
        // polls while it and the window are on screen, and, as the Mac's does, forgets a password typed and left.
        Loaded += (_, _) =>
        {
            loaded = true;
            monitor.VisibilityChanged += UpdatePolling;
            UpdatePolling();
            Fault.Run(() => ReadAsync(check: true));
        };
        Unloaded += (_, _) =>
        {
            loaded = false;
            monitor.VisibilityChanged -= UpdatePolling;
            UpdatePolling();
            password.Password = "";
            copied = false;
        };
        poll.Tick += (_, _) => Fault.Run(PollAsync);
    }

    private static InfoBar Bar(InfoBarSeverity severity) => new() { Severity = severity, IsClosable = false, IsOpen = false, Visibility = Visibility.Collapsed };

    private static void SetOpen(InfoBar bar, bool open)
    {
        bar.IsOpen = open;
        bar.Visibility = open ? Visibility.Visible : Visibility.Collapsed;
    }

    private static Grid FieldRow(string label, UIElement value)
    {
        var grid = new Grid { ColumnSpacing = Ui.Space(3) };
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(120) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        var name = Ui.Secondary(label, caption: false);
        name.VerticalAlignment = VerticalAlignment.Center;
        AutomationProperties.SetAccessibilityView(name, AccessibilityView.Raw);
        grid.Children.Add(name);
        Grid.SetColumn((FrameworkElement)value, 1);
        grid.Children.Add(value);
        return grid;
    }

    // A button with an icon and a label that can change ("Copy address" to "Copied"); the label is also its accessible name.
    private static Button Labeled(string glyph, TextBlock label)
    {
        var content = Ui.Row(Ui.Space(1));
        content.Children.Add(new FontIcon { Glyph = glyph, FontSize = 14 });
        content.Children.Add(label);
        return Ui.Named(new Button { Content = content }, label.Text);
    }

    private static Grid Step(int number, string title, string explanation, UIElement? extra)
    {
        var grid = new Grid { ColumnSpacing = Ui.Space(2) };
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(16) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        var index = Ui.Secondary(number.ToString(System.Globalization.CultureInfo.InvariantCulture));
        index.VerticalAlignment = VerticalAlignment.Top;
        grid.Children.Add(index);
        var text = Ui.Column(Ui.Space(1));
        text.Children.Add(Ui.Text(title, "BodyStrongTextBlockStyle"));
        text.Children.Add(Ui.Secondary(explanation));
        if (extra is not null) text.Children.Add(extra);
        Grid.SetColumn(text, 1);
        grid.Children.Add(text);
        return grid;
    }

    // Polls while the page and the window are on screen, as the Mac's store does while a surface is visible.
    private void UpdatePolling()
    {
        var wanted = loaded && monitor.WindowVisible && PollEnabled;
        if (wanted && !poll.IsEnabled) poll.Start();
        else if (!wanted && poll.IsEnabled) poll.Stop();
    }

    // A tick reads the status and nothing more: Go looks at the firewall when the page opens and on Refresh.
    internal Task PollAsync() => ReadAsync(check: false);

    // Refresh reads again, with the firewall looked at, and takes back the lines the desktop's refusals left.
    internal async Task RefreshNowAsync()
    {
        ClearLocalFailure();
        await ReadAsync(check: true);
    }

    private void ClearLocalFailure()
    {
        if (localFailure is null) return;
        localFailure = null;
        Render();
    }

    private async Task ReadAsync(bool check)
    {
        if (!session.BeginRead()) return;
        Render();
        RemoteStatus? read = null;
        string? problem = null;
        try
        {
            read = await backend.RunRemoteAsync(check ? QueueCommand.RemoteStatusChecked : QueueCommand.RemoteStatus, CancellationToken.None);
        }
        catch (Exception error) when (error is ClientException or ContractException or IOException or UnauthorizedAccessException)
        {
            problem = PhoneWords.Failure(error);
        }
        if (read is not null) session.Read(read);
        else session.ReadFailed(problem!);
        HasRead = true;
        Render();
#if TEST_HOOKS
        firstRead.TrySetResult();
#endif
    }

    // The switch was turned. Go decides what it did, so the page sends the one command and shows Go's answer; a change that cannot be made is put back.
    private async Task ChangeAsync(bool on)
    {
        ClearLocalFailure();
        switch (session.Ask(on))
        {
            case PhoneAsk.Ignore:
                return;
            case PhoneAsk.Refuse:
                // Go is working: said from the state word (the change's own, or the read's), and the switch goes back to what the page holds.
                Announce.Say(word, session.Busy == PhoneBusy.Changing ? PhoneWords.Applying : PhoneWords.Loading, refusal: false);
                Render();
                return;
            case PhoneAsk.Revert:
                Render();
                return;
        }
        Render();
        RemoteStatus? answer = null;
        string? why = null;
        try
        {
            answer = await backend.RunRemoteAsync(QueueCommand.RemoteEnabled(on), CancellationToken.None);
        }
        catch (Exception error) when (error is ClientException or ContractException or IOException or UnauthorizedAccessException)
        {
            why = PhoneWords.Failure(error);
        }
        if (answer is not null)
        {
            session.Changed(answer, on ? PhoneWords.Enabled : PhoneWords.Disabled);
            await TellHelpersAsync(on);
        }
        else
        {
            session.ChangeFailed(why!, aboutPassword: false);
        }
        Render();
#if TEST_HOOKS
        Finished(on ? "enable" : "disable");
#endif
    }

    // The Mac's save: the password goes to Go on its private standard input, access is turned on when it was off, and the box is emptied once Go has it.
    private async Task SaveAsync()
    {
        var submitted = password.Password;
        if (submitted.Length == 0 || !session.BeginConfigure()) return;
        ClearLocalFailure();
        var enable = session.Status?.Enabled != true;
        Render();
        try
        {
            var saved = await backend.RunRemoteAsync(QueueCommand.RemoteConfigure(submitted), CancellationToken.None);
            session.Configured(saved);
            var final = enable ? await backend.RunRemoteAsync(QueueCommand.RemoteEnabled(true), CancellationToken.None) : saved;
            session.Changed(final, enable ? PhoneWords.SavedEnabled : PhoneWords.Updated);
            password.Password = "";
            if (enable) await TellHelpersAsync(true);
        }
        catch (Exception error) when (error is ClientException or ContractException or IOException or UnauthorizedAccessException)
        {
            // Only Go's own refusal of the password marks the field; a lock, a declined prompt or a deadline are about the page.
            session.ChangeFailed(PhoneWords.Failure(error), error is ClientException { AboutPassword: true });
        }
        Render();
#if TEST_HOOKS
        Finished("configure");
#endif
    }

    // The service is the app's helper: once Go has recorded the choice, the supervisor starts or stops it. A supervisor that has ended says nothing here,
    // since the app restarts it and it reads the same settings.
    private async Task TellHelpersAsync(bool on)
    {
#if TEST_HOOKS
        helperRequests.Add(on);
        TestJournal.Write("helpers phone-access " + (on ? "true" : "false"));
#endif
        try
        {
            await tellHelpers(on);
        }
        catch (Exception error) when (error is IOException or ObjectDisposedException or InvalidOperationException)
        {
            // Nothing to do: see above.
        }
    }

    private void CopyAddress()
    {
        if (session.Status is not { HasAddress: true } status) return;
        try
        {
            desktop.Copy(status.Url);
            copied = true;
            localFailure = null;
        }
        catch (Exception error) when (error is System.ComponentModel.Win32Exception or IOException or InvalidOperationException or System.Runtime.InteropServices.COMException)
        {
            localFailure = Words.Fill(PhoneWords.CopyFailed, error.Message);
            localEvents++;
        }
        Render();
    }

    private void OpenAddress()
    {
        if (session.Status is not { HasAddress: true, Running: true } status) return;
        AskDesktop(() => desktop.OpenAddress(status.Url), PhoneWords.OpenFailed);
    }

    private void Reveal()
    {
        if (session.Status is not { CertificatePath.Length: > 0 } status) return;
        AskDesktop(() => desktop.Reveal(status.CertificatePath), PhoneWords.RevealFailed);
    }

    private void AskDesktop(Action request, string failed)
    {
        try
        {
            request();
            localFailure = null;
        }
        catch (Exception error) when (error is System.ComponentModel.Win32Exception or IOException or InvalidOperationException or UnauthorizedAccessException or System.Runtime.InteropServices.COMException)
        {
            localFailure = Words.Fill(failed, error.Message);
            localEvents++;
        }
        Render();
    }

    // Draws what the session holds. Every sentence is told to a screen reader once, when it is new, and a redraw (a poll, the same answer again) is silent.
    private void Render()
    {
        var status = session.Status;
        var (stateWord, tone) = PhoneWords.StateWord(session);
        word.Text = stateWord;
        word.Style = Ui.ToneStyle(tone, strong: true);
        updatingToggle = true;
        try
        {
            toggle.IsOn = session.ShownEnabled;
        }
        finally
        {
            updatingToggle = false;
        }
        // The switch stays usable while Go works so the keyboard is not dropped; what it may do is the session's (a change is refused in words).
        toggle.IsEnabled = session.CanSwitch;
        AutomationProperties.SetName(toggle, PhoneWords.Allow);
        AutomationProperties.SetHelpText(toggle, stateWord);
        AutomationProperties.SetIsDataValidForForm(toggle, session.EffectiveError is null);
        AutomationProperties.SetItemStatus(toggle, session.EffectiveError ?? "");

        adminNote.Visibility = session.ShownEnabled ? Visibility.Collapsed : Visibility.Visible;
        setPassword.Visibility = status?.Configured == true ? Visibility.Collapsed : Visibility.Visible;
        if (session.EffectiveError is { } error)
        {
            failure.Message = error;
            SetOpen(failure, true);
        }
        else
        {
            SetOpen(failure, false);
        }
        if (PhoneWords.FirewallNeedsAttention(status))
        {
            firewall.Title = PhoneWords.FirewallTitle;
            firewall.Message = status!.FirewallRule!.Message;
            SetOpen(firewall, true);
        }
        else
        {
            SetOpen(firewall, false);
        }
        if (session.ShownNotice is { } notice)
        {
            good.Message = notice;
            SetOpen(good, true);
        }
        else
        {
            SetOpen(good, false);
        }
        if (localFailure is null)
        {
            SetOpen(local, false);
        }
        else
        {
            local.Message = localFailure;
            SetOpen(local, true);
        }

        username.Text = status?.Username ?? "agent";
        saveButton.Content = status?.Enabled == true ? PhoneWords.Update : PhoneWords.SaveEnable;
        saveButton.IsEnabled = password.Password.Length > 0 && session.Busy != PhoneBusy.Changing;
        // Only Go's own refusal of the password marks its field: invalid, with Go's sentence as its status.
        AutomationProperties.SetIsDataValidForForm(password, !session.PasswordMarked);
        AutomationProperties.SetItemStatus(password, session.PasswordMarked ? session.EffectiveError ?? "" : "");

        var hasAddress = status?.HasAddress == true;
        address.Text = hasAddress ? status!.Url : "";
        address.Visibility = addressRow.Visibility = hasAddress ? Visibility.Visible : Visibility.Collapsed;
        noAddress.Visibility = hasAddress ? Visibility.Collapsed : Visibility.Visible;
        copyLabel.Text = copied ? PhoneWords.Copied : PhoneWords.CopyAddress;
        AutomationProperties.SetName(copyButton, copyLabel.Text);
        openButton.IsEnabled = status?.Running == true;
        certificateRow.Visibility = status is { CertificatePath.Length: > 0 } ? Visibility.Visible : Visibility.Collapsed;

        // A failure interrupts what is being read; good news waits its turn. Each is said once per event.
        if (session.EffectiveError is not null && session.ErrorEvent != announcedError)
        {
            announcedError = session.ErrorEvent;
            Announce.Say(failure, failure.Message, refusal: true);
            failure.StartBringIntoView(new BringIntoViewOptions { AnimationDesired = false });
        }
        if (localFailure is not null && localEvents != announcedLocal)
        {
            announcedLocal = localEvents;
            Announce.Say(local, local.Message, refusal: true);
            local.StartBringIntoView(new BringIntoViewOptions { AnimationDesired = false });
        }
        if (session.ShownNotice is not null && session.NoticeEvent != announcedNotice)
        {
            announcedNotice = session.NoticeEvent;
            Announce.Say(good, good.Message, refusal: false);
        }
    }
}
