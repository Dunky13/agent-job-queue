using System.Runtime.InteropServices;
using AgentQueue.Core.Shell;
using AgentQueue.Core.Updates;
using Microsoft.Windows.AppNotifications;
using Microsoft.Windows.AppNotifications.Builder;

namespace AgentQueue.Updates;

/// <summary>
/// The notification for a new build: one app notification (the Mac's one notification per build), whose tag lets the app take it back when the build is current or its
/// install began, and which is taken back when the app quits so no stale one is left to start the app with an argument it refuses. A click opens the About and updates
/// page. Windows may have notifications turned off for the app: then there is none, and the page and the menu still say so.
/// </summary>
internal sealed class WindowsUpdateNotifier : IUpdateNotifier
{
    private const string Tag = "agent-queue-update";
    private bool registered;

    /// <summary>What a click asks for; the app sets it, and it runs on a thread of Windows' choosing.</summary>
    public Action Open { get; set; } = () => { };

    public void Post(UpdateOffer offer)
    {
        try
        {
            if (!AppNotificationManager.IsSupported()) return;
            Register();
            var note = new AppNotificationBuilder()
                .AddText(Words.Fill(UpdateWords.Available, UpdateWords.OfferName(offer)))
                .AddText(UpdateWords.NotificationBody)
                .BuildNotification();
            note.Tag = Tag;
            AppNotificationManager.Default.Show(note);
        }
        catch (Exception error) when (error is COMException or InvalidOperationException or NotSupportedException or UnauthorizedAccessException)
        {
            // Windows would not show it; the page and the menu say the same, so nothing else is needed.
        }
    }

    public void Withdraw()
    {
        if (!registered) return;
        try
        {
            _ = AppNotificationManager.Default.RemoveByTagAsync(Tag);
        }
        catch (Exception error) when (error is COMException or InvalidOperationException or NotSupportedException)
        {
            // Nothing is left to take back that Windows still knows.
        }
    }

    private void Register()
    {
        if (registered) return;
        AppNotificationManager.Default.NotificationInvoked += (_, _) => Open();
        AppNotificationManager.Default.Register();
        registered = true;
    }

    public void Dispose()
    {
        if (!registered) return;
        Withdraw();
        try
        {
            AppNotificationManager.Default.Unregister();
        }
        catch (Exception error) when (error is COMException or InvalidOperationException or NotSupportedException)
        {
            // The registration goes with the process.
        }
        registered = false;
    }
}
