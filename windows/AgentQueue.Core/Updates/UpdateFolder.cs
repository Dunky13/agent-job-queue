using System.Runtime.Versioning;
using System.Security.AccessControl;
using System.Security.Principal;

namespace AgentQueue.Core.Updates;

/// <summary>
/// The private folder of this user where an installer is downloaded and checked: no other account can add to it, replace what is in it or read it, so the
/// file that was checked is the file that is started. On Windows it is made with an access list of its own (this user and SYSTEM, nothing inherited) and an
/// existing one is accepted only if it still has exactly that; elsewhere it is a directory of mode 0700.
/// </summary>
public static class UpdateFolder
{
    public static string InstallerName(int build) => $"Agent-Queue-Setup-{build}.exe";

    /// <summary>Creates the folder if it is missing, and refuses one that is not private to this user.</summary>
    public static string Prepare(string path)
    {
        try
        {
            if (OperatingSystem.IsWindows()) PrepareWindows(path);
            else PrepareUnix(path);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or InvalidOperationException)
        {
            throw new UpdateRefusal("The private update folder could not be made or is not private to this account. " + error.Message);
        }
        return path;
    }

    /// <summary>Removes a downloaded installer and the temporary file beside it, if they are there.</summary>
    public static void Remove(string installer)
    {
        foreach (var file in new[] { installer, installer + ".part" })
        {
            try
            {
                File.Delete(file);
            }
            catch (Exception error) when (error is IOException or UnauthorizedAccessException)
            {
                throw new UpdateRefusal("A file of an earlier update could not be removed from the private update folder. " + error.Message);
            }
        }
    }

    /// <summary>Removes every installer and temporary file of an earlier update from the folder, if there is one. Only files of the installer's own name are touched.</summary>
    public static void RemoveAll(string folder)
    {
        if (!Directory.Exists(folder)) return;
        foreach (var file in Directory.EnumerateFiles(folder, "Agent-Queue-Setup-*.exe*"))
        {
            try
            {
                File.Delete(file);
            }
            catch (Exception error) when (error is IOException or UnauthorizedAccessException)
            {
                // Still in use (an installer that is running): the next start tries again.
            }
        }
    }

    [UnsupportedOSPlatform("windows")]
    private static void PrepareUnix(string path)
    {
        if (!Directory.Exists(path)) Directory.CreateDirectory(path, UnixFileMode.UserRead | UnixFileMode.UserWrite | UnixFileMode.UserExecute);
        if ((File.GetUnixFileMode(path) & (UnixFileMode.GroupRead | UnixFileMode.GroupWrite | UnixFileMode.GroupExecute | UnixFileMode.OtherRead | UnixFileMode.OtherWrite | UnixFileMode.OtherExecute)) != 0)
            throw new UnauthorizedAccessException("The folder is open to other accounts.");
    }

    [SupportedOSPlatform("windows")]
    private static void PrepareWindows(string path)
    {
        var user = WindowsIdentity.GetCurrent().User ?? throw new InvalidOperationException("Windows did not say which account this is.");
        var system = new SecurityIdentifier(WellKnownSidType.LocalSystemSid, null);
        var info = new DirectoryInfo(path);
        if (!info.Exists)
        {
            var security = new DirectorySecurity();
            security.SetOwner(user);
            security.SetAccessRuleProtection(isProtected: true, preserveInheritance: false);
            foreach (var principal in new[] { user, system })
                security.AddAccessRule(new FileSystemAccessRule(principal, FileSystemRights.FullControl, InheritanceFlags.ContainerInherit | InheritanceFlags.ObjectInherit, PropagationFlags.None, AccessControlType.Allow));
            Directory.CreateDirectory(Path.GetDirectoryName(path)!);
            info.Create(security);
        }
        var found = info.GetAccessControl();
        var rules = found.GetAccessRules(includeExplicit: true, includeInherited: true, typeof(SecurityIdentifier)).Cast<FileSystemAccessRule>().ToList();
        if (found.GetOwner(typeof(SecurityIdentifier)) != user || !found.AreAccessRulesProtected || rules.Any(r => r.IdentityReference != user && r.IdentityReference != system))
            throw new UnauthorizedAccessException("The folder is not owned by this account alone.");
    }
}
