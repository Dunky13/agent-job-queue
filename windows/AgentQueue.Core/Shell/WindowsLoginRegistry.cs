using System.Runtime.Versioning;
using System.Security;
using Microsoft.Win32;

namespace AgentQueue.Core.Shell;

/// <summary>
/// The real per-user registry behind <see cref="ILoginRegistry"/>: <c>HKCU\Software\Microsoft\Windows\CurrentVersion\Run</c> for the entry,
/// <c>HKCU\Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run</c> for the user's Startup apps choice (read only), and the
/// installer's uninstall key for where the app was installed. The three paths can be given so a test works in a temporary subkey of HKCU
/// and never touches the real Run key.
/// </summary>
[SupportedOSPlatform("windows")]
public sealed class WindowsLoginRegistry(
    string runPath = LoginItem.RunKeyPath,
    string approvedPath = LoginItem.ApprovedKeyPath,
    string uninstallPath = LoginItem.UninstallKeyPath) : ILoginRegistry
{
    public string? ReadRun(string name) => Guard(() =>
    {
        using var key = Registry.CurrentUser.OpenSubKey(runPath);
        var value = key?.GetValue(name);
        // A value that is not text is somebody else's entry of this name: present, and not ours.
        return value is null ? null : value as string ?? "";
    });

    public void WriteRun(string name, string command) => Guard<object?>(() =>
    {
        using var key = Registry.CurrentUser.CreateSubKey(runPath);
        key.SetValue(name, command, RegistryValueKind.String);
        return null;
    });

    public void DeleteRun(string name) => Guard<object?>(() =>
    {
        using var key = Registry.CurrentUser.OpenSubKey(runPath, writable: true);
        key?.DeleteValue(name, throwOnMissingValue: false);
        return null;
    });

    public byte[]? ReadApproval(string name) => Guard(() =>
    {
        using var key = Registry.CurrentUser.OpenSubKey(approvedPath);
        return key?.GetValue(name) as byte[];
    });

    public string? InstallLocation() => Guard(() =>
    {
        using var key = Registry.CurrentUser.OpenSubKey(uninstallPath);
        return key?.GetValue("InstallLocation") as string;
    });

    private static T Guard<T>(Func<T> action)
    {
        try
        {
            return action();
        }
        catch (Exception error) when (error is UnauthorizedAccessException or SecurityException or IOException)
        {
            throw new LoginItemException(error.Message, error);
        }
    }
}
