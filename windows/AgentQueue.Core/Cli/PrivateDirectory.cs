using AgentQueue.Core.Shell;
using System.Runtime.Versioning;
using System.Security.AccessControl;
using System.Security.Cryptography;
using System.Security.Principal;

namespace AgentQueue.Core.Cli;

/// <summary>
/// A new, empty directory only the current user can open: it is created with an access list of its own that grants that user and nobody else and takes nothing
/// from its parent, and the list is read back before the directory is used. It is the harness's working directory and the place a harness's answer waits for Go
/// to decode it (the Mac's <c>privateDirectory</c>). <see cref="Dispose"/> removes it and whatever the harness left in it, without following a link in it to
/// where the link points.
/// </summary>
[SupportedOSPlatform("windows")]
public sealed class PrivateDirectory : IDisposable
{
    private PrivateDirectory(string path) => Path = path;

    public string Path { get; }

    /// <summary>Whether the last <see cref="Dispose"/> removed everything, which a test reads and a harness that holds a file open can leave false.</summary>
    public bool Removed { get; private set; }

    public static PrivateDirectory Create(string? parent = null)
    {
        var path = System.IO.Path.Combine(parent ?? System.IO.Path.GetTempPath(), "agent-assist." + Convert.ToHexStringLower(RandomNumberGenerator.GetBytes(16)));
        var user = WindowsIdentity.GetCurrent().User ?? throw new ClientException(AssistWords.NoPrivateDirectory);
        var security = new DirectorySecurity();
        // Not protected, the directory would take whatever its parent grants (the temporary directory of a shared machine may grant more than its owner).
        security.SetAccessRuleProtection(isProtected: true, preserveInheritance: false);
        security.AddAccessRule(new FileSystemAccessRule(user, FileSystemRights.FullControl, InheritanceFlags.ContainerInherit | InheritanceFlags.ObjectInherit, PropagationFlags.None, AccessControlType.Allow));
        // Never an existing one, which would keep whatever access list it has (and is not this code's to remove): the name is new and random.
        if (Directory.Exists(path) || File.Exists(path)) throw new ClientException(AssistWords.NoPrivateDirectory);
        try
        {
            new DirectoryInfo(path).Create(security);
            if (!OnlyTheUser(path, user)) throw new ClientException(AssistWords.NoPrivateDirectory);
        }
        catch (ClientException)
        {
            TryDelete(path);
            throw;
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or InvalidOperationException)
        {
            TryDelete(path);
            throw new ClientException(AssistWords.NoPrivateDirectory + " " + error.Message);
        }
        return new PrivateDirectory(path);
    }

    /// <summary>Whether the directory's access list is its own (inherits nothing) and holds exactly one entry, which allows <paramref name="user"/>.</summary>
    public static bool OnlyTheUser(string path, SecurityIdentifier user)
    {
        var security = new DirectoryInfo(path).GetAccessControl(AccessControlSections.Access);
        var rules = security.GetAccessRules(includeExplicit: true, includeInherited: true, typeof(SecurityIdentifier)).Cast<FileSystemAccessRule>().ToList();
        return security.AreAccessRulesProtected
            && rules is [{ AccessControlType: AccessControlType.Allow, IsInherited: false } only]
            && only.IdentityReference.Equals(user);
    }

    public void Dispose()
    {
        Removed = TryDelete(Path);
    }

    private static bool TryDelete(string path)
    {
        try
        {
            DeleteTree(path);
            return !Directory.Exists(path);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            // A harness may hold a file open or have changed its access: the run's result is not hidden by it, and the caller reads Removed.
            return false;
        }
    }

    /// <summary>
    /// Removes a directory and what is in it. A link in it (a symbolic link or a junction, which the harness may have made to anywhere) is removed itself, and the
    /// directory it points to is neither entered nor touched; read-only files are made writable first.
    /// </summary>
    public static void DeleteTree(string path)
    {
        var directory = new DirectoryInfo(path);
        if (!directory.Exists) return;
        if (directory.Attributes.HasFlag(FileAttributes.ReparsePoint))
        {
            directory.Delete();
            return;
        }
        foreach (var entry in directory.EnumerateFileSystemInfos())
        {
            if (entry.Attributes.HasFlag(FileAttributes.ReparsePoint)) entry.Delete();
            else if (entry is DirectoryInfo child) DeleteTree(child.FullName);
            else
            {
                entry.Attributes = FileAttributes.Normal;
                entry.Delete();
            }
        }
        directory.Delete();
    }
}
