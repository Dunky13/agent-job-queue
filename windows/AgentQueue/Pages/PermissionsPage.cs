using AgentQueue.Core.Cli;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Status;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Pages;

/// <summary>
/// Settings > Permissions. The Mac's card title is the Mac's (<c>PermissionsSettings</c>); what follows it is what is true on Windows: Windows Firewall's rule for
/// phone access, from Go (<c>agent-remote status --check-firewall</c>, which looks at the rule and never asks for administrator rights), and whether Windows lets this
/// app show notifications, from Windows itself. Each row has a word for its state, a sentence, and the Settings page where Windows keeps it. Nothing is claimed before
/// it is known: a row says "Checking…" until its answer is in, and says "Unknown" when it could not be read.
/// </summary>
internal sealed partial class PermissionsPage : UserControl
{
    private static readonly AppDestination Destination = AppDestination.All.First(d => d.Id == "permissions");

    private readonly IQueueBackend backend;
    private readonly IDesktop desktop;
    private readonly Button refresh, openSecurity, openNotifications;
    private readonly ScrollViewer scroller;
    private readonly Card card = new(PermissionsWords.Title);
    private readonly Row firewallRow = new(PermissionsWords.FirewallName), notificationsRow = new(PermissionsWords.NotificationsName);
    private readonly InfoBar local = new() { Severity = InfoBarSeverity.Error, IsClosable = false, IsOpen = false, Visibility = Visibility.Collapsed };

    private RemoteStatus? status;
    private string? statusFailure;
    private NotificationAnswer? notifications;
    private bool reading, hasStatus;
    private string? localFailure;
    private int localEvents, announcedLocal;

    /// <summary>Whether both rows have an outcome: the launch check reports the page only once it has something to show.</summary>
    internal bool HasRead => hasStatus && notifications is not null;

    public PermissionsPage(IQueueBackend backend)
    {
        this.backend = backend;
        desktop = backend.Desktop;
        refresh = Ui.Refresh("Refresh");
        refresh.Click += (_, _) => Fault.Run(RefreshNowAsync);

        card.Subtitle.Visibility = Visibility.Collapsed;
        card.Body.Children.Add(Ui.Secondary(PermissionsWords.Intro, caption: false));
        card.Body.Children.Add(firewallRow);
        openSecurity = Ui.IconButton("\uE8A7", PermissionsWords.OpenSecurity);
        openSecurity.HorizontalAlignment = HorizontalAlignment.Left;
        openSecurity.Click += (_, _) => Open(SettingsLink.WindowsSecurity);
        card.Body.Children.Add(openSecurity);
        card.Body.Children.Add(new Border { Style = Ui.Style("AqDividerStyle") });
        card.Body.Children.Add(notificationsRow);
        openNotifications = Ui.IconButton("\uE8A7", PermissionsWords.OpenNotifications);
        openNotifications.HorizontalAlignment = HorizontalAlignment.Left;
        openNotifications.Click += (_, _) => Open(SettingsLink.Notifications);
        card.Body.Children.Add(openNotifications);

        var body = Ui.Column(Ui.Space(3));
        body.Padding = new Thickness(Ui.Space(5));
        body.MaxWidth = (double)Ui.Resources["AqContentWidth"];
        body.HorizontalAlignment = HorizontalAlignment.Left;
        foreach (UIElement item in new UIElement[] { PageScaffold.Header(Destination, refresh), card.Root, local }) body.Children.Add(item);
        Content = scroller = new ScrollViewer { Content = body, HorizontalScrollBarVisibility = ScrollBarVisibility.Disabled };

        Render();
        // The window caches this page, so it asks again each time it comes back: the person may have changed either setting meanwhile.
        Loaded += (_, _) => Fault.Run(ReadAsync);
    }

    internal async Task RefreshNowAsync()
    {
        if (localFailure is not null)
        {
            localFailure = null;
            Render();
        }
        await ReadAsync();
    }

    private async Task ReadAsync()
    {
        if (reading) return;
        reading = true;
        // Both rows say Checking… until their answers are in, as they did when the page opened.
        notifications = null;
        Render();
        // Windows' own answer is read off the window's thread; Go's is the status with the firewall looked at again.
        var asked = Task.Run(backend.ReadNotifications);
        RemoteStatus? read = null;
        string? problem = null;
        try
        {
            read = await backend.RunRemoteAsync(QueueCommand.RemoteStatusChecked, CancellationToken.None);
        }
        catch (Exception error) when (error is ClientException or ContractException or IOException or UnauthorizedAccessException)
        {
            problem = PhoneWords.Failure(error);
        }
        notifications = await asked;
        // A read that fails says why and shows no state at all: a rule as it was last seen is not what Windows says now.
        status = read;
        statusFailure = problem;
        hasStatus = true;
        reading = false;
        Render();
#if TEST_HOOKS
        firstRead.TrySetResult();
#endif
    }

    private void Open(SettingsLink link)
    {
        try
        {
            desktop.OpenSettings(link);
            localFailure = null;
        }
        catch (Exception error) when (error is System.ComponentModel.Win32Exception or IOException or InvalidOperationException or UnauthorizedAccessException or System.Runtime.InteropServices.COMException)
        {
            localFailure = Words.Fill(PermissionsWords.OpenFailed, error.Message);
            localEvents++;
        }
        Render();
    }

    private void Render()
    {
        firewallRow.Show(PermissionsWords.Firewall(status, reading, statusFailure));
        notificationsRow.Show(PermissionsWords.Notifications(notifications));
        if (localFailure is null)
        {
            local.IsOpen = false;
            local.Visibility = Visibility.Collapsed;
            return;
        }
        local.Message = localFailure;
        local.IsOpen = true;
        local.Visibility = Visibility.Visible;
        if (localEvents == announcedLocal) return;
        announcedLocal = localEvents;
        Announce.Say(local, localFailure, refusal: true);
    }

    /// <summary>One thing Windows controls: its name with the state word, and the sentence under them. A screen reader reads the three as one group.</summary>
    private sealed class Row : AccessibleGroup
    {
        private readonly string title;
        private readonly TextBlock name, word = new() { VerticalAlignment = VerticalAlignment.Center }, text = Ui.Secondary("", caption: false);

        public Row(string title)
        {
            this.title = title;
            Spacing = Ui.Space(1);
            name = Ui.Text(title, "BodyStrongTextBlockStyle");
            var line = Ui.Row(Ui.Space(2));
            line.Children.Add(name);
            line.Children.Add(word);
            Children.Add(line);
            Children.Add(text);
            text.IsTextSelectionEnabled = true;
            foreach (UIElement part in new UIElement[] { name, word, text }) AutomationProperties.SetAccessibilityView(part, AccessibilityView.Raw);
        }

        public string Title => title;
        public string WordText => word.Text;
        public string SentenceText => text.Visibility == Visibility.Visible ? text.Text : "";
        public TextBlock WordBlock => word;
        public TextBlock SentenceBlock => text;

        public void Show(PermissionsWords.Row row)
        {
            word.Text = row.Word;
            word.Style = Ui.ToneStyle(row.Tone, strong: true);
            text.Text = row.Text;
            text.Visibility = row.Text.Length == 0 ? Visibility.Collapsed : Visibility.Visible;
            AutomationProperties.SetName(this, row.Text.Length == 0 ? $"{title}. {row.Word}" : $"{title}. {row.Word}. {row.Text}");
        }
    }
}
