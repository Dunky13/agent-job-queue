using AgentQueue.Core.Shell;
using Microsoft.Windows.AppNotifications;

namespace AgentQueue;

/// <summary>
/// What Windows says about this app's notifications: whether it can show an app notification at all, and the setting Windows keeps for it (turned off for the app, for
/// the account, or by an administrator's policy). It reads and raises nothing, so opening the Permissions page never shows a notification. A read that fails is
/// "unknown", which the page says as such: nothing is claimed that Windows did not say.
/// </summary>
internal static class WindowsNotifications
{
    public static NotificationAnswer Read()
    {
        try
        {
            if (!AppNotificationManager.IsSupported()) return NotificationAnswer.NotAvailable;
            return AppNotificationManager.Default.Setting switch
            {
                AppNotificationSetting.Enabled => NotificationAnswer.Available,
                AppNotificationSetting.DisabledForApplication => NotificationAnswer.OffForApp,
                AppNotificationSetting.DisabledForUser => NotificationAnswer.OffForUser,
                AppNotificationSetting.DisabledByGroupPolicy => NotificationAnswer.OffByPolicy,
                AppNotificationSetting.DisabledByManifest => NotificationAnswer.NotAvailable,
                _ => NotificationAnswer.Unknown,
            };
        }
        catch (Exception error) when (error is System.Runtime.InteropServices.COMException or InvalidOperationException or NotSupportedException or FileNotFoundException or System.ComponentModel.Win32Exception or TypeLoadException or UnauthorizedAccessException)
        {
            // An unpackaged app that has not registered for notifications may not be asked; Windows did not say, and neither does the page.
            return NotificationAnswer.Unknown;
        }
    }
}
