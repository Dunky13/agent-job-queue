using System.Net;
using AgentQueue.Core.Updates;
using NetSparkleUpdater.Enums;

namespace AgentQueue.Core.Tests.Updates;

/// <summary>
/// One test for each check of the update path that a review found could be removed without a test noticing: each one fails when its check is taken out, and asserts the reason,
/// not only that something was refused.
/// </summary>
public sealed class UpdateHardeningTests
{
    private static readonly Uri Feed = new(Scenario.FeedUrl);

    [Theory]
    [InlineData("https://user:pw@dunky13.github.io/agent-job-queue/x.exe")]
    [InlineData("https://dunky13.github.io/agent-job-queue/x.exe?x=1")]
    [InlineData("https://dunky13.github.io/agent-job-queue/x.exe#part")]
    [InlineData("http://dunky13.github.io/agent-job-queue/x.exe")]
    [InlineData("https://dunky13.github.io:8443/agent-job-queue/x.exe")]
    public void ALinkWithACredentialAQueryAFragmentOrTheWrongSchemeOrPortIsNeverAllowedOnTheFeedsOwnHost(string link)
    {
        Assert.True(StrictAppCastHelper.AllowedLink("https://dunky13.github.io/agent-job-queue/x.exe", Feed));
        Assert.False(StrictAppCastHelper.AllowedLink(link, Feed));
    }

    [Fact]
    public void TheRealHandlerFollowsNoRedirectKeepsNoCookieAndDecompressesNothing()
    {
        using var handler = UpdateHttp.CreateHandler();
        Assert.False(handler.AllowAutoRedirect);
        Assert.False(handler.UseCookies);
        Assert.Equal(DecompressionMethods.None, handler.AutomaticDecompression);
    }

    [Fact]
    public async Task ADownloadThatStallsEndsAtTheInstallerTimeLimitWithItsOwnSentence()
    {
        using var s = new Scenario { InstallerTime = TimeSpan.FromMilliseconds(100) };
        var offer = (await s.Source.CheckAsync(CancellationToken.None)).Offer!;
        s.Server.Routes[Scenario.Download] = () => new HttpResponseMessage(HttpStatusCode.OK) { Content = new StreamContent(new Stall()) { Headers = { ContentLength = s.Installer.Length } } };
        // A deadline for the test itself: without the limit the stalled body would never end.
        var refusal = await Assert.ThrowsAsync<UpdateRefusal>(() => s.Source.DownloadAsync(offer, new Progress<UpdateProgress>(), CancellationToken.None).WaitAsync(TimeSpan.FromSeconds(60)));
        Assert.Contains("did not answer in time", refusal.Message, StringComparison.Ordinal);
        Assert.Empty(Directory.GetFiles(s.Folder));
    }

    [Fact]
    public async Task TheFirstLookRefusesAWrongFileAloneAndAcceptsTheRightOne()
    {
        using var s = new Scenario();
        var offer = (await s.Source.CheckAsync(CancellationToken.None)).Offer!;
        var path = await s.Source.DownloadAsync(offer, new Progress<UpdateProgress>(), CancellationToken.None);
        var installer = new UpdateInstaller(s.Build, new NoLauncher(), null, 1);
        installer.Check(offer, path);
        var swapped = (byte[])s.Installer.Clone();
        swapped[0] ^= 1;
        await File.WriteAllBytesAsync(path, swapped);
        var refusal = Assert.Throws<UpdateRefusal>(() => installer.Check(offer, path));
        Assert.Contains("does not carry the signature", refusal.Message, StringComparison.Ordinal);
        await File.WriteAllBytesAsync(path, s.Installer[..^1]);
        Assert.Contains("not the size", Assert.Throws<UpdateRefusal>(() => installer.Check(offer, path)).Message, StringComparison.Ordinal);
    }

    [Fact]
    public async Task TheDownloadMakesItsOwnPrivateFolderAndRefusesOneThatIsOpenToOthers()
    {
        using var s = new Scenario();
        var offer = (await s.Source.CheckAsync(CancellationToken.None)).Offer!;
        _ = await s.Source.DownloadAsync(offer, new Progress<UpdateProgress>(), CancellationToken.None);
        if (OperatingSystem.IsWindows())
        {
            AFolderOpenToOthersOnWindows(s, offer);
            return;
        }
        Assert.Equal(UnixFileMode.UserRead | UnixFileMode.UserWrite | UnixFileMode.UserExecute, File.GetUnixFileMode(s.Folder));
        File.SetUnixFileMode(s.Folder, UnixFileMode.UserRead | UnixFileMode.UserWrite | UnixFileMode.UserExecute | UnixFileMode.OtherRead);
        var refusal = await Assert.ThrowsAsync<UpdateRefusal>(() => s.Source.DownloadAsync(offer, new Progress<UpdateProgress>(), CancellationToken.None));
        Assert.Contains("not private to this account", refusal.Message, StringComparison.Ordinal);
    }

    [System.Runtime.Versioning.SupportedOSPlatform("windows")]
    private static void AFolderOpenToOthersOnWindows(Scenario s, UpdateOffer offer)
    {
        // The folder the download made has this account as owner, no inherited entry, and exactly this account and SYSTEM with full control.
        var user = System.Security.Principal.WindowsIdentity.GetCurrent().User!;
        var system = new System.Security.Principal.SecurityIdentifier(System.Security.Principal.WellKnownSidType.LocalSystemSid, null);
        var security = new DirectoryInfo(s.Folder).GetAccessControl();
        Assert.Equal(user, security.GetOwner(typeof(System.Security.Principal.SecurityIdentifier)));
        Assert.True(security.AreAccessRulesProtected);
        var rules = security.GetAccessRules(includeExplicit: true, includeInherited: true, typeof(System.Security.Principal.SecurityIdentifier)).Cast<System.Security.AccessControl.FileSystemAccessRule>().ToList();
        Assert.Equal(new[] { user, system }.Select(x => x.Value).Order(), rules.Select(r => r.IdentityReference.Value).Distinct().Order());
        Assert.All(rules, r => Assert.Equal(System.Security.AccessControl.FileSystemRights.FullControl, r.FileSystemRights));
        Assert.DoesNotContain(rules, r => r.IsInherited);
        // An entry for Users is refused, at the folder and through a download, and removing it makes the folder acceptable again; inherited entries are refused too.
        var users = new System.Security.Principal.SecurityIdentifier(System.Security.Principal.WellKnownSidType.BuiltinUsersSid, null);
        var added = new DirectoryInfo(s.Folder).GetAccessControl();
        var rule = new System.Security.AccessControl.FileSystemAccessRule(users, System.Security.AccessControl.FileSystemRights.ReadAndExecute, System.Security.AccessControl.AccessControlType.Allow);
        added.AddAccessRule(rule);
        new DirectoryInfo(s.Folder).SetAccessControl(added);
        Assert.Throws<UpdateRefusal>(() => UpdateFolder.Prepare(s.Folder));
        Assert.Throws<UpdateRefusal>(() => s.Source.DownloadAsync(offer, new Progress<UpdateProgress>(), CancellationToken.None).GetAwaiter().GetResult());
        added.RemoveAccessRule(rule);
        new DirectoryInfo(s.Folder).SetAccessControl(added);
        Assert.Equal(s.Folder, UpdateFolder.Prepare(s.Folder));
        var inherited = new DirectoryInfo(s.Folder).GetAccessControl();
        inherited.SetAccessRuleProtection(isProtected: false, preserveInheritance: true);
        new DirectoryInfo(s.Folder).SetAccessControl(inherited);
        Assert.Throws<UpdateRefusal>(() => UpdateFolder.Prepare(s.Folder));
    }

    [Fact]
    public async Task AnAddressThatIsHttpsButNotTheBuildsTrustedOneIsRefusedWithItsOwnReasonBeforeAnyRequest()
    {
        using var s = new Scenario();
        var offer = (await s.Source.CheckAsync(CancellationToken.None)).Offer!;
        s.Server.Requests.Clear();
        foreach (var address in new[] { "https://evil.example/Agent-Queue-Setup-0.2.0-x64.exe", Scenario.Download + "?x=1", "https://user:pw@github.com/Dunky13/agent-job-queue/releases/download/b/x.exe" })
        {
            var refusal = await Assert.ThrowsAsync<UpdateRefusal>(() => s.Source.DownloadAsync(offer with { DownloadUrl = address }, new Progress<UpdateProgress>(), CancellationToken.None));
            Assert.Contains("not one this build trusts", refusal.Message, StringComparison.Ordinal);
        }
        Assert.Empty(s.Server.Requests);
    }

    [Fact]
    public void TheVerifierIsStrictSoAMissingOrEmptySignatureIsNeverTakenForUnchecked()
    {
        using var s = new Scenario();
        var verifier = NetSparkleSource.Verifier(s.Build)!;
        Assert.Equal(SecurityMode.Strict, verifier.SecurityMode);
        Assert.Equal(ValidationResult.Invalid, verifier.VerifySignature("", s.Installer));
        Assert.Equal(ValidationResult.Valid, verifier.VerifySignature(s.Keys.Sign(s.Installer), s.Installer));
    }

    [Fact]
    public void TheReaderAndTheFilterEachRefuseWhatTheCheckBeforeThemWouldAlsoRefuse()
    {
        using var s = new Scenario();
        // A document type is refused by the reader itself, not only by the text look before it.
        var generator = new StrictAppCastGenerator();
        Assert.Throws<UpdateRefusal>(() => generator.DeserializeAppCast(s.Feed(doctype: "<!DOCTYPE rss [<!ENTITY x \"y\">]>")));
        Assert.Contains("not well-formed", generator.Refusal, StringComparison.Ordinal);
        // And an item of another system is refused by the filter even when the reader was not the one to see it.
        var helper = new StrictAppCastHelper(6, Feed);
        var item = new NetSparkleUpdater.AppCastItem
        {
            Version = "7", ShortVersion = "0.2.0", OperatingSystem = "windows", DownloadLink = Scenario.Download, DownloadSignature = s.Keys.Sign(s.Installer), UpdateSize = s.Installer.Length,
            ReleaseNotesLink = Scenario.Release,
        };
        Assert.Equal([item], helper.FilterUpdates([item]));
        item.OperatingSystem = "macos";
        Assert.Throws<UpdateRefusal>(() => helper.FilterUpdates([item]));
        Assert.Contains("not for Windows", helper.Refusal, StringComparison.Ordinal);
    }

    private sealed class NoLauncher : IInstallerLauncher
    {
        public void Start(string installer, IReadOnlyList<string> arguments) { }
    }

    /// <summary>A body that gives nothing and waits until it is cancelled.</summary>
    private sealed class Stall : Stream
    {
        public override bool CanRead => true;
        public override bool CanSeek => false;
        public override bool CanWrite => false;
        public override long Length => throw new NotSupportedException();
        public override long Position { get => throw new NotSupportedException(); set => throw new NotSupportedException(); }
        public override void Flush() { }
        public override int Read(byte[] buffer, int offset, int count) => throw new NotSupportedException();
        public override long Seek(long offset, SeekOrigin origin) => throw new NotSupportedException();
        public override void SetLength(long value) => throw new NotSupportedException();
        public override void Write(byte[] buffer, int offset, int count) => throw new NotSupportedException();

        public override async ValueTask<int> ReadAsync(Memory<byte> buffer, CancellationToken cancellationToken = default)
        {
            await Task.Delay(Timeout.Infinite, cancellationToken);
            return 0;
        }
    }
}
