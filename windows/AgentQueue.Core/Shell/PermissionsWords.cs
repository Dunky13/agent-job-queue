using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>What Windows says about Agent Queue's notifications, as the app read it: whether it can show a toast and the setting Windows keeps for it.</summary>
public enum NotificationAnswer { Available, OffForApp, OffForUser, OffByPolicy, NotAvailable, Unknown }

/// <summary>The Windows Settings pages the app opens, which are fixed addresses: nothing from the queue or a status picks one.</summary>
public enum SettingsLink { Notifications, WindowsSecurity }

/// <summary>
/// The words of Settings > Permissions. The Mac's card title ("Agent Queue asks for no permissions itself", <c>permissionsPage</c> in
/// <c>ui-copy.json</c>) is shared; its body is about macOS asking before a command opens a protected folder, which nothing on Windows does, so what follows the title
/// is Windows only and pending owner review: the two things this app uses on Windows that Windows controls (Windows Firewall, for phone access, and
/// notifications), each with what Windows says about it. Nothing is claimed before it is known ("Checking…"), and Go's sentence about the firewall is shown as written.
/// </summary>
public static class PermissionsWords
{
    public const string Title = "Agent Queue asks for no permissions itself";

    // Windows only.
    public const string Intro = "Your queued commands run as Agent Queue's child processes with your own Windows rights. Windows has two settings of its own that Agent Queue depends on, and this is what each says now.";
    public const string FirewallName = "Windows Firewall", NotificationsName = "Notifications";
    public const string Checking = "Checking…", Unknown = "Unknown";
    public const string OpenNotifications = "Open Notification Settings", OpenSecurity = "Open Windows Security";
    public const string OpenFailed = "Cannot open Windows Settings: {}";

    public static string Uri(SettingsLink link) => link switch
    {
        SettingsLink.Notifications => "ms-settings:notifications",
        SettingsLink.WindowsSecurity => "ms-settings:windowsdefender",
        _ => throw new ArgumentOutOfRangeException(nameof(link)),
    };

    public sealed record Row(string Word, Tone Tone, string Text);

    /// <summary>The firewall row from Go's status: its word for the rule and Go's sentence. <paramref name="failure"/> is why the status could not be read, if it could not.</summary>
    public static Row Firewall(RemoteStatus? status, bool reading, string? failure)
    {
        // Nothing is claimed while a read is on its way, whatever the page knew before it.
        if (reading) return new(Checking, Tone.Neutral, "");
        if (status is null) return failure is null ? new(Checking, Tone.Neutral, "") : new(Unknown, Tone.Caution, failure);
        if (status.FirewallRule is not { } rule)
        {
            return !status.Configured
                ? new("Not needed", Tone.Neutral, "Phone access is not set up, so Windows Firewall needs no rule.")
                : new("Not checked", Tone.Neutral, "Windows Firewall has not been looked at yet. Refresh to look.");
        }
        return (rule.State, status.Enabled) switch
        {
            (FirewallRuleState.Allowed, true) => new("Allowed", Tone.Positive, rule.Message),
            (FirewallRuleState.Allowed, false) => new("Rule remains", Tone.Caution, rule.Message),
            (FirewallRuleState.Missing, true) => new("Not allowed", Tone.Caution, rule.Message),
            (FirewallRuleState.Missing, false) => new("Not needed", Tone.Neutral, rule.Message),
            (FirewallRuleState.Changed, _) => new("Changed", Tone.Caution, rule.Message),
            (FirewallRuleState.Blocked, _) => new("Blocked", Tone.Caution, rule.Message),
            _ => new(Unknown, Tone.Caution, rule.Message),
        };
    }

    /// <summary>The notifications row from what Windows said; null is before it said anything.</summary>
    public static Row Notifications(NotificationAnswer? answer) => answer switch
    {
        null => new(Checking, Tone.Neutral, ""),
        NotificationAnswer.Available => new("Available", Tone.Positive, "Windows lets Agent Queue show notifications. Do Not Disturb and Focus can still hold them back."),
        NotificationAnswer.OffForApp => new("Turned off", Tone.Caution, "Notifications are turned off for Agent Queue in Windows Settings."),
        NotificationAnswer.OffForUser => new("Turned off", Tone.Caution, "Notifications are turned off for this Windows account in Windows Settings."),
        NotificationAnswer.OffByPolicy => new("Turned off by policy", Tone.Caution, "An administrator's policy turns notifications off for this account."),
        NotificationAnswer.NotAvailable => new("Not available", Tone.Caution, "This version of Windows cannot show notifications for Agent Queue."),
        _ => new(Unknown, Tone.Neutral, "Windows did not say whether Agent Queue can show notifications."),
    };
}
