using AgentQueue.Core.Updates;

namespace AgentQueue.Core.Tests.Updates;

public sealed class UpdateInstallTests
{
    private sealed class Launcher : IInstallerLauncher
    {
        public List<(string Installer, string[] Arguments)> Started { get; } = [];
        public Action<string>? OnStart { get; set; }

        public void Start(string installer, IReadOnlyList<string> arguments)
        {
            OnStart?.Invoke(installer);
            Started.Add((installer, [.. arguments]));
        }
    }

    private sealed class Signer(string found) : IAuthenticode
    {
        public int Calls { get; private set; }

        public string Verify(string path)
        {
            Calls++;
            return found;
        }
    }

    private static async Task<(UpdateOffer Offer, string Path)> Downloaded(Scenario s)
    {
        var offer = (await s.Source.CheckAsync(CancellationToken.None)).Offer!;
        return (offer, await s.Source.DownloadAsync(offer, new Progress<UpdateProgress>(), CancellationToken.None));
    }

    [Fact]
    public async Task TheInstallerIsStartedSilentlyWithThisProcessIdForItToWaitFor()
    {
        using var s = new Scenario();
        var (offer, path) = await Downloaded(s);
        var launcher = new Launcher();
        new UpdateInstaller(s.Build, launcher, null, 4242).VerifyAndStart(offer, path);
        var started = Assert.Single(launcher.Started);
        Assert.Equal(path, started.Installer);
        Assert.Equal(["/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/WaitForPid=4242"], started.Arguments);
    }

    [Fact]
    public async Task AFileSwappedAfterTheCheckIsRefusedAndNothingStarts()
    {
        using var s = new Scenario();
        var (offer, path) = await Downloaded(s);
        var launcher = new Launcher();
        var installer = new UpdateInstaller(s.Build, launcher, null, 1);
        installer.Check(offer, path);
        // The same length, one byte different; and then shorter, longer and replaced by a file of another key's signature.
        var swapped = (byte[])s.Installer.Clone();
        swapped[^1] ^= 1;
        foreach (var bytes in new[] { swapped, s.Installer[..^1], [.. s.Installer, 0], []})
        {
            await File.WriteAllBytesAsync(path, bytes);
            Assert.Throws<UpdateRefusal>(() => installer.VerifyAndStart(offer, path));
        }
        File.Delete(path);
        Assert.Throws<UpdateRefusal>(() => installer.VerifyAndStart(offer, path));
        Assert.Empty(launcher.Started);
        // And the file as it was is accepted again.
        await File.WriteAllBytesAsync(path, s.Installer);
        installer.VerifyAndStart(offer, path);
        Assert.Single(launcher.Started);
    }

    [Fact]
    public async Task AFileThatChangesWhileTheInstallerIsBeingStartedCannotBeWrittenOnWindows()
    {
        // Windows denies a write or a delete while the checked handle is open, until the installer has started (FileShare.Read); other systems do not lock, so this holds only there.
        if (!OperatingSystem.IsWindows()) return;
        using var s = new Scenario();
        var (offer, path) = await Downloaded(s);
        var launcher = new Launcher();
        var refused = new List<Type>();
        launcher.OnStart = file =>
        {
            foreach (var attempt in new Action[] { () => File.WriteAllBytes(file, [1]), () => File.Delete(file), () => File.Move(file, file + ".moved") })
            {
                try
                {
                    attempt();
                }
                catch (IOException error)
                {
                    refused.Add(error.GetType());
                }
                catch (UnauthorizedAccessException error)
                {
                    refused.Add(error.GetType());
                }
            }
        };
        new UpdateInstaller(s.Build, launcher, null, 1).VerifyAndStart(offer, path);
        Assert.Equal(3, refused.Count);
        Assert.Equal(s.Installer, await File.ReadAllBytesAsync(path));
    }

    [Fact]
    public async Task AWrongSizeOrAWrongSignatureIsRefusedBeforeAnythingStarts()
    {
        using var s = new Scenario();
        var (offer, path) = await Downloaded(s);
        var launcher = new Launcher();
        var installer = new UpdateInstaller(s.Build, launcher, null, 1);
        Assert.Throws<UpdateRefusal>(() => installer.VerifyAndStart(offer with { Length = offer.Length + 1 }, path));
        Assert.Throws<UpdateRefusal>(() => installer.VerifyAndStart(offer with { Signature = KeyKit.Create().Sign(s.Installer) }, path));
        Assert.Throws<UpdateRefusal>(() => installer.VerifyAndStart(offer with { Signature = "not base64" }, path));
        Assert.Throws<UpdateRefusal>(() => new UpdateInstaller(s.Build with { PublicKey = null }, launcher, null, 1).VerifyAndStart(offer, path));
        Assert.Empty(launcher.Started);
    }

    [Fact]
    public async Task AuthenticodeIsRequiredOnlyWhenACertificateIsConfiguredAndMustNameThatSigner()
    {
        using var s = new Scenario(signer: "Agent Queue Publisher");
        var (offer, path) = await Downloaded(s);
        var launcher = new Launcher();
        // No way to check on this computer.
        Assert.Throws<UpdateRefusal>(() => new UpdateInstaller(s.Build, launcher, null, 1).VerifyAndStart(offer, path));
        var other = new Signer("Someone Else");
        var refusal = Assert.Throws<UpdateRefusal>(() => new UpdateInstaller(s.Build, launcher, other, 1).VerifyAndStart(offer, path));
        Assert.Contains("Someone Else", refusal.Message, StringComparison.Ordinal);
        Assert.Empty(launcher.Started);
        var right = new Signer("Agent Queue Publisher");
        new UpdateInstaller(s.Build, launcher, right, 1).VerifyAndStart(offer, path);
        Assert.Single(launcher.Started);
        Assert.Equal(1, right.Calls);
        // With no certificate configured the signature is not asked for at all.
        using var none = new Scenario();
        var (offer2, path2) = await Downloaded(none);
        var unasked = new Signer("Anyone");
        new UpdateInstaller(none.Build, new Launcher(), unasked, 1).VerifyAndStart(offer2, path2);
        Assert.Equal(0, unasked.Calls);
    }

    [Fact]
    public void TheFolderIsPrivateToThisAccountAndAnOpenOneIsRefused()
    {
        var folder = Path.Combine(Path.GetTempPath(), "agent-queue-folder-" + Guid.NewGuid().ToString("N"));
        try
        {
            Assert.Equal(folder, UpdateFolder.Prepare(folder));
            Assert.Equal(folder, UpdateFolder.Prepare(folder));
            if (OperatingSystem.IsWindows()) return;
            Assert.Equal(UnixFileMode.UserRead | UnixFileMode.UserWrite | UnixFileMode.UserExecute, File.GetUnixFileMode(folder));
            File.SetUnixFileMode(folder, UnixFileMode.UserRead | UnixFileMode.UserWrite | UnixFileMode.UserExecute | UnixFileMode.GroupWrite);
            Assert.Throws<UpdateRefusal>(() => UpdateFolder.Prepare(folder));
        }
        finally
        {
            if (Directory.Exists(folder)) Directory.Delete(folder, recursive: true);
        }
    }

    [Fact]
    public void WindowsOwnCheckAcceptsASignedProgramNamesItsSignerAndRefusesAnUnsignedOne()
    {
        // The one place that needs a Windows machine: the test host is Microsoft's signed dotnet.exe there.
        if (OperatingSystem.IsWindows()) AnAuthenticodeSignatureOnWindows();
    }

    [System.Runtime.Versioning.SupportedOSPlatform("windows")]
    private static void AnAuthenticodeSignatureOnWindows()
    {
        var authenticode = new WindowsAuthenticode();
        Assert.Equal("Microsoft Corporation", authenticode.Verify(Environment.ProcessPath!));
        var unsigned = Path.Combine(Path.GetTempPath(), "agent-queue-unsigned-" + Guid.NewGuid().ToString("N") + ".exe");
        try
        {
            File.WriteAllBytes(unsigned, [0x4D, 0x5A, 1, 2, 3]);
            Assert.Throws<UpdateRefusal>(() => authenticode.Verify(unsigned));
        }
        finally
        {
            File.Delete(unsigned);
        }
    }
}
