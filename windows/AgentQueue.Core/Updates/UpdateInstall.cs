using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Runtime.Versioning;
using System.Security.Cryptography.X509Certificates;
using NetSparkleUpdater.Enums;

namespace AgentQueue.Core.Updates;

/// <summary>Starts the installer. The seam lets the tests run without a Windows installer.</summary>
public interface IInstallerLauncher
{
    void Start(string installer, IReadOnlyList<string> arguments);
}

/// <summary>Windows' own verdict on a file's Authenticode signature. Returns the signer's simple name, or throws <see cref="UpdateRefusal"/>.</summary>
public interface IAuthenticode
{
    string Verify(string path);
}

/// <summary>What the session needs of the installer step: a look before the queue is asked to do anything, and the checked start.</summary>
public interface IUpdateInstaller
{
    void Check(UpdateOffer offer, string path);

    void VerifyAndStart(UpdateOffer offer, string path);
}

/// <summary>Starts the installer as a process of its own that outlives this one, with no window of ours and nothing inherited but the environment.</summary>
public sealed class ProcessInstallerLauncher : IInstallerLauncher
{
    public void Start(string installer, IReadOnlyList<string> arguments)
    {
        var start = new ProcessStartInfo(installer) { UseShellExecute = false, CreateNoWindow = true, WorkingDirectory = Path.GetDirectoryName(installer)! };
        foreach (var argument in arguments) start.ArgumentList.Add(argument);
        // Under the app's launch lock, so no pipe end another start makes reaches the installer (see ProcessLaunch).
        if (!Cli.ProcessLaunch.Gate.Wait(TimeSpan.FromSeconds(30))) throw new UpdateRefusal("Windows did not start the installer in time.");
        try
        {
            using var process = Process.Start(start) ?? throw new UpdateRefusal("Windows did not start the installer.");
        }
        catch (System.ComponentModel.Win32Exception error)
        {
            throw new UpdateRefusal("Windows did not start the installer: " + error.Message);
        }
        finally
        {
            Cli.ProcessLaunch.Gate.Release();
        }
    }
}

/// <summary>
/// The last steps before the installer runs. The downloaded file was checked when it arrived; here it is checked again, through a handle that no other process may
/// write to or delete while it is held, and the installer is started before that handle is let go, so what was checked is what the installer is started from; the installer's own loader may read the file again by its path, which only this account could use (its folder is private). The installer is told this
/// process's id and waits for it to exit before it changes a file (ADR 0015, <c>/WaitForPid</c>); a failure anywhere leaves the installed app as it was.
/// </summary>
public sealed class UpdateInstaller(UpdateBuild build, IInstallerLauncher launcher, IAuthenticode? authenticode, int processId) : IUpdateInstaller
{
    /// <summary>The installer's command line: silent, no restart, and wait for this app to be gone before touching a file.</summary>
    public static IReadOnlyList<string> Arguments(int processId) =>
        ["/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/WaitForPid=" + processId.ToString(System.Globalization.CultureInfo.InvariantCulture), "/WaitSeconds=" + WaitSeconds.ToString(System.Globalization.CultureInfo.InvariantCulture)];

    /// <summary>
    /// How long the installer waits for this app to exit before it gives up without changing anything, decided here and nowhere else. The installer starts before the app quits,
    /// and a quit is bounded by the app's quit budget (two minutes, <c>QuitBudget</c> in <c>App.xaml.cs</c>), so the wait is that and a minute more: a slow quit is never
    /// outlasted by an installer that has already gone, and a test holds the two numbers together.
    /// </summary>
    public const int WaitSeconds = 180;

    /// <summary>The first look, before the queue is asked to do anything: the same checks as <see cref="VerifyAndStart"/>, without starting.</summary>
    public void Check(UpdateOffer offer, string path)
    {
        using var file = Open(path);
        Verify(offer, path, file);
    }

    /// <summary>Verifies the file against what the signed feed stated and starts it. Anything wrong throws <see cref="UpdateRefusal"/> before anything starts.</summary>
    public void VerifyAndStart(UpdateOffer offer, string path)
    {
        using var file = Open(path);
        Verify(offer, path, file);
        launcher.Start(path, Arguments(processId));
    }

    private static FileStream Open(string path)
    {
        try
        {
            // No writer and no deleter while this is open: the bytes read are the bytes that start.
            return new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.Read);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            throw new UpdateRefusal("The downloaded installer could not be opened. " + error.Message);
        }
    }

    private void Verify(UpdateOffer offer, string path, FileStream file)
    {
        var checker = NetSparkleSource.Verifier(build) ?? throw new UpdateRefusal(UpdateWords.NoKey);
        if (file.Length != offer.Length || offer.Length > UpdateHttp.InstallerLimit) throw new UpdateRefusal("The downloaded installer is not the size the update feed states.");
        var bytes = new byte[file.Length];
        file.ReadExactly(bytes);
        bool valid;
        try
        {
            valid = checker.VerifySignature(offer.Signature, bytes) == ValidationResult.Valid;
        }
        catch (FormatException)
        {
            valid = false;
        }
        if (!valid) throw new UpdateRefusal("The downloaded installer does not carry the signature the update feed states for it.");
        if (build.Signer is { Length: > 0 } signer)
        {
            var found = (authenticode ?? throw new UpdateRefusal("This computer cannot check an installer's Authenticode signature.")).Verify(path);
            if (!string.Equals(found, signer, StringComparison.Ordinal)) throw new UpdateRefusal($"The installer is signed by \"{found}\", not by \"{signer}\".");
        }
    }
}

/// <summary>WinVerifyTrust with the generic Authenticode policy, then the signer's full subject (the distinguished name) from the signed file.</summary>
[SupportedOSPlatform("windows")]
public sealed class WindowsAuthenticode : IAuthenticode
{
    private const uint UiNone = 2, ChoiceFile = 1, VerifyAction = 1, CloseAction = 2, RevokeNone = 0, RevocationChainExcludingRoot = 0x80; // WTD_REVOCATION_CHECK_CHAIN_EXCLUDE_ROOT, a provider flag
    private static Guid genericVerify = new("00AAC56B-CD44-11d0-8CC2-00C04FC295EE");

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    private struct FileInfo
    {
        public uint Size;
        public string Path;
        public IntPtr File, KnownSubject;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct TrustData
    {
        public uint Size;
        public IntPtr PolicyCallbackData, SipClientData;
        public uint UiChoice, RevocationChecks, UnionChoice;
        public IntPtr File;
        public uint StateAction;
        public IntPtr StateData, UrlReference;
        public uint ProviderFlags, UiContext;
        public IntPtr SignatureSettings;
    }

    [DllImport("wintrust.dll", ExactSpelling = true)]
    private static extern int WinVerifyTrust(IntPtr window, ref Guid action, ref TrustData data);

    public string Verify(string path)
    {
        var info = new FileInfo { Size = (uint)Marshal.SizeOf<FileInfo>(), Path = path };
        var infoPointer = Marshal.AllocHGlobal(Marshal.SizeOf<FileInfo>());
        try
        {
            Marshal.StructureToPtr(info, infoPointer, false);
            var data = new TrustData
            {
                Size = (uint)Marshal.SizeOf<TrustData>(), UiChoice = UiNone, RevocationChecks = RevokeNone, UnionChoice = ChoiceFile, File = infoPointer,
                StateAction = VerifyAction, ProviderFlags = RevocationChainExcludingRoot,
            };
            var result = WinVerifyTrust(new IntPtr(-1), ref genericVerify, ref data);
            data.StateAction = CloseAction;
            _ = WinVerifyTrust(new IntPtr(-1), ref genericVerify, ref data);
            if (result != 0) throw new UpdateRefusal($"Windows does not trust the installer's signature (0x{result:X8}).");
        }
        finally
        {
            Marshal.DestroyStructure<FileInfo>(infoPointer);
            Marshal.FreeHGlobal(infoPointer);
        }
        // Windows has just vouched for this file's signature; this only reads the signer's name out of it. The loader that replaced this call reads certificate files, not signed programs.
#pragma warning disable SYSLIB0057
        using var certificate = new X509Certificate2(X509Certificate.CreateFromSignedFile(path));
#pragma warning restore SYSLIB0057
        // The whole subject, not its display name: another organisation's certificate with the same name is not this signer.
        return certificate.Subject;
    }
}
