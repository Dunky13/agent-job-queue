namespace AgentQueue.Core.Shell;

/// <summary>
/// The per-user registry the sign-in item lives in, behind a seam so the tests never touch the real Run key. Each member names
/// the Run value; a registry that cannot be read or written throws <see cref="LoginItemException"/> with the reason.
/// </summary>
public interface ILoginRegistry
{
    /// <summary>The command in the Run value, or null when there is none.</summary>
    string? ReadRun(string name);

    void WriteRun(string name, string command);

    /// <summary>Removes the Run value; nothing is wrong when it is already gone.</summary>
    void DeleteRun(string name);

    /// <summary>The user's choice in Startup apps for that value (the bytes of <c>StartupApproved\Run</c>), or null when none is recorded.</summary>
    byte[]? ReadApproval(string name);

    /// <summary>Where the installer put the app (Inno Setup's <c>InstallLocation</c>), or null when this machine has no installation.</summary>
    string? InstallLocation();
}

public sealed class LoginItemException(string message, Exception? inner = null) : Exception(message, inner);

public enum LoginKind
{
    /// <summary>The Run value starts this copy, tray-only, and Startup apps lets it.</summary>
    Enabled,

    /// <summary>No Run value.</summary>
    NotRegistered,

    /// <summary>The user turned the entry off in Startup apps (or Task Manager's Startup apps tab); Windows records that apart from the Run value.</summary>
    TurnedOffInStartupApps,

    /// <summary>A Run value of this name starts something else: another copy, another program, or this one without <c>--background</c>.</summary>
    Different,

    /// <summary>This copy is not the installed one, so it is not the one to start at sign-in.</summary>
    NotInstalled,
}

/// <param name="Kind">What the registry says.</param>
/// <param name="CanChange">Whether the switch may be used: turning it on needs the installed copy, turning it off only needs an entry of this copy to remove.</param>
/// <param name="Command">The Run value as found, for the words that name it.</param>
public sealed record LoginState(LoginKind Kind, bool CanChange, string? Command);

/// <summary>
/// Start at sign-in. The app owns its Run value (ADR 0015); Go does not, because a login entry is the operating system's registration of the GUI
/// executable, not policy for Go to decide (ADR 0014). The truth is the registry, read each time, never a remembered choice: another tool or
/// Task Manager's Startup apps tab may change it, and Windows keeps the user's switch in <c>StartupApproved\Run</c>, which this reads and never
/// writes, so a user's "off" there is shown as it is and explained, not rewritten. The entry is written only by the installed copy: the
/// installer (Inno Setup) records where it put the app, and this copy must be that one.
/// </summary>
public sealed class LoginItem(ILoginRegistry registry, string executablePath)
{
    /// <summary>The name of the Run value; the installer's uninstaller removes the same one.</summary>
    public const string ValueName = "AgentQueue";

    /// <summary>The argument a sign-in launch carries: no window, only the notification-area icon.</summary>
    public const string Background = "--background";

    /// <summary>Inno Setup's <c>AppId</c> for the per-user installer; its uninstall key and <c>InstallLocation</c> hang from it. A test keeps it equal to the installer script's.</summary>
    public const string InstallerAppId = "{F055AFBC-531D-4541-9AB7-5F2808CFAD59}";

    /// <summary>The per-user keys: the entry, the user's Startup apps choice beside it, and where the installer says it put the app (Inno names its uninstall key after the AppId and <c>_is1</c>).</summary>
    public const string RunKeyPath = @"Software\Microsoft\Windows\CurrentVersion\Run";
    public const string ApprovedKeyPath = @"Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run";
    public const string UninstallKeyPath = @"Software\Microsoft\Windows\CurrentVersion\Uninstall\" + InstallerAppId + "_is1";

    /// <summary>The command the Run value holds: the installed executable, quoted (the path may hold spaces), then the background flag.</summary>
    public string Command => $"\"{executablePath}\" {Background}";

    public LoginState Read()
    {
        var command = registry.ReadRun(ValueName);
        var installed = IsInstalled();
        if (command is null) return new LoginState(installed ? LoginKind.NotRegistered : LoginKind.NotInstalled, installed, null);
        if (IsTurnedOff(registry.ReadApproval(ValueName))) return new LoginState(LoginKind.TurnedOffInStartupApps, false, command);
        if (string.Equals(command, Command, StringComparison.OrdinalIgnoreCase)) return new LoginState(LoginKind.Enabled, true, command);
        // Another command is not ours to remove from a copy that is not the installed one.
        return new LoginState(installed ? LoginKind.Different : LoginKind.NotInstalled, installed, command);
    }

    /// <summary>Writes the entry over any other. Only the installed copy does.</summary>
    public void Enable()
    {
        if (!IsInstalled()) throw new LoginItemException(LoginWords.SignIn(LoginWords.NotFound));
        registry.WriteRun(ValueName, Command);
    }

    public void Disable() => registry.DeleteRun(ValueName);

    private bool IsInstalled() =>
        registry.InstallLocation() is { Length: > 0 } location && string.Equals(Normalize(location), Normalize(DirectoryOf(executablePath)), StringComparison.OrdinalIgnoreCase);

    /// <summary>
    /// Windows records the user's choice in a 12-byte value: the first byte is even (02, 06) while the entry is allowed and odd (03) after the user
    /// turned it off, followed by the time of the change. Community-documented, not Microsoft-documented, so only the lowest bit is read.
    /// </summary>
    internal static bool IsTurnedOff(byte[]? approval) => approval is { Length: > 0 } && (approval[0] & 1) == 1;

    private static string DirectoryOf(string path)
    {
        var cut = path.LastIndexOfAny(['\\', '/']);
        return cut < 0 ? "" : path[..cut];
    }

    private static string Normalize(string path) => path.Replace('/', '\\').TrimEnd('\\');
}
