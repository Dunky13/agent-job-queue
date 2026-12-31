using AgentQueue.Core.Shell;
using System.Runtime.InteropServices;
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
        // The owner is this user and not whatever the token's default owner is (an elevated one owns what it makes as Administrators): the owner may always change the list.
        security.SetOwner(user);
        // Not protected, the directory would take whatever its parent grants (the temporary directory of a shared machine may grant more than its owner).
        security.SetAccessRuleProtection(isProtected: true, preserveInheritance: false);
        security.AddAccessRule(new FileSystemAccessRule(user, FileSystemRights.FullControl, InheritanceFlags.ContainerInherit | InheritanceFlags.ObjectInherit, PropagationFlags.None, AccessControlType.Allow));
        // CreateDirectory with the list fails when the name is taken, which is one step: a directory that was already there keeps the list it has and is not this code's to remove.
        var descriptorBytes = security.GetSecurityDescriptorBinaryForm();
        var descriptor = Marshal.AllocHGlobal(descriptorBytes.Length);
        try
        {
            Marshal.Copy(descriptorBytes, 0, descriptor, descriptorBytes.Length);
            var attributes = new AssistNative.SecurityAttributes { Length = Marshal.SizeOf<AssistNative.SecurityAttributes>(), SecurityDescriptor = descriptor, InheritHandle = 0 };
            if (!AssistNative.CreateDirectory(path, ref attributes))
                throw new ClientException(AssistWords.NoPrivateDirectory + " " + new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error()).Message);
        }
        finally
        {
            Marshal.FreeHGlobal(descriptor);
        }
        try
        {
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

    /// <summary>Whether the directory is owned by <paramref name="user"/> and its access list is its own (inherits nothing) and holds exactly one entry, which allows that user.</summary>
    public static bool OnlyTheUser(string path, SecurityIdentifier user)
    {
        var security = new DirectoryInfo(path).GetAccessControl(AccessControlSections.Access | AccessControlSections.Owner);
        if (security.GetOwner(typeof(SecurityIdentifier)) is not SecurityIdentifier owner || !owner.Equals(user)) return false;
        var rules = security.GetAccessRules(includeExplicit: true, includeInherited: true, typeof(SecurityIdentifier)).Cast<FileSystemAccessRule>().ToList();
        return security.AreAccessRulesProtected
            && rules is [{ AccessControlType: AccessControlType.Allow, IsInherited: false } only]
            && only.IdentityReference.Equals(user);
    }

    // Deletes a file, or the name of a hard link to one, by a handle opened without following a link, with a disposition that ignores the read-only attribute: nothing about
    // the file's attributes is changed, so a harness's link to a file elsewhere cannot make this clear that file's flags. The path is the extended form, as .NET's own delete
    // would make it, so a path past 260 characters is not refused. A file system that does not take that disposition (some network shares) falls back to a plain delete, which
    // still follows no link and changes no attribute; a read-only file there stays, and is said in the leftover log.
    private static void DeleteFile(string path)
    {
        using (var handle = AssistNative.CreateFile(Extended(path), AssistNative.Delete, AssistNative.ShareAll, IntPtr.Zero, AssistNative.OpenExisting, AssistNative.OpenReparsePoint, IntPtr.Zero))
        {
            if (handle.IsInvalid) throw new IOException(new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error()).Message, Marshal.GetLastWin32Error());
            var flags = AssistNative.DispositionDelete | AssistNative.DispositionPosixSemantics | AssistNative.DispositionIgnoreReadOnly;
            if (AssistNative.SetFileInformationByHandle(handle, AssistNative.FileDispositionInfoEx, ref flags, sizeof(uint))) return;
            var error = Marshal.GetLastWin32Error();
            // Not supported here (1, 50) or not understood (87): any other refusal is the file's own.
            if (error is not (1 or 50 or 87)) throw new IOException(new System.ComponentModel.Win32Exception(error).Message, error);
        }
        File.Delete(path);
    }

    /// <summary>The path as Windows takes one of any length: <c>\\?\C:\...</c>, or <c>\\?\UNC\server\share\...</c> for a share.</summary>
    public static string Extended(string path)
    {
        if (path.StartsWith(@"\\?\", StringComparison.Ordinal)) return path;
        return path.StartsWith(@"\\", StringComparison.Ordinal) ? @"\\?\UNC\" + path[2..] : @"\\?\" + path;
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
    /// directory it points to is neither entered nor touched; read-only files are deleted by handle without changing their attributes.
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
                DeleteFile(entry.FullName);
            }
        }
        directory.Delete();
    }
}
