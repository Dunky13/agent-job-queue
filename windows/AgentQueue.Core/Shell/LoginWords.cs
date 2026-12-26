namespace AgentQueue.Core.Shell;

/// <summary>
/// The words of Settings > General's sign-in item. The Mac's sentences (<c>GeneralSettings</c> in <c>QueueSettings.swift</c>, the shared
/// <c>loginPage</c> in <c>native/tests/fixtures/ui-copy.json</c>) are the constants; Windows says "sign in" where the Mac says "log in"
/// (spec section 1), which <see cref="SignIn"/> does for every one of them. The states the Mac has no sentence for (Startup apps turning the
/// entry off, another command in the entry) are Windows-only sentences, kept out of the shared file because the Mac's source has no such
/// words.
/// </summary>
public static class LoginWords
{
    public const string Title = "Login", Switch = "Open Agent Queue at login", Enabled = "Agent Queue opens when you log in.";
    public const string NotRegistered = "Agent Queue does not open at login. Setup and updates leave it off.";
    public const string NotFound = "This copy of Agent Queue cannot be a login item. Open the installed app to change it.";
    public const string Reading = "Reading the login item…";
    public const string Caption = "Agent Queue starts its queue, resource scheduler and phone access while it runs, so jobs wait until it opens.";
    public const string ChangeFailed = "Could not change the login item. {}";

    // Windows only. Startup apps is the page in Settings (Apps > Startup) and the tab in Task Manager where the user turns an entry off.
    public const string TurnedOff = "Agent Queue is turned off in Startup apps, so it does not open when you sign in. Turn it on there; this switch does not undo that choice.";
    public const string OpenStartupApps = "Open Startup apps";
    public const string Different = "The sign-in entry for Agent Queue starts another program or another copy, not this one in the background. Turning the switch on writes it again.";
    public const string Unreadable = "Could not read the sign-in item. {}";

    /// <summary>The settings page the Startup apps button opens.</summary>
    public const string StartupAppsUri = "ms-settings:startupapps";

    private static readonly (string Mac, string Windows)[] Pairs = [("log in", "sign in"), ("Login", "Sign-in"), ("login", "sign-in")];

    /// <summary>The Mac's copy in Windows' words: "log in" is "sign in", and the noun "login" is "sign-in".</summary>
    public static string SignIn(string text) => Pairs.Aggregate(text, (current, pair) => current.Replace(pair.Mac, pair.Windows, StringComparison.Ordinal));

    /// <summary>The sentence under the switch for what the registry says, or for the read still on its way.</summary>
    public static string For(LoginState? state) => state?.Kind switch
    {
        null => SignIn(Reading),
        LoginKind.Enabled => SignIn(Enabled),
        LoginKind.NotRegistered => SignIn(NotRegistered),
        LoginKind.TurnedOffInStartupApps => TurnedOff,
        LoginKind.Different => Different,
        LoginKind.NotInstalled => SignIn(NotFound),
        _ => throw new ArgumentOutOfRangeException(nameof(state)),
    };

    public static string ChangeFailure(string reason) => Words.Fill(SignIn(ChangeFailed), reason);

    public static string UnreadableBecause(string reason) => Words.Fill(Unreadable, reason);
}
