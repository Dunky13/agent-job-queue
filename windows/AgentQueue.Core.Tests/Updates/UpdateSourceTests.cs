using System.Net;
using System.Text;
using AgentQueue.Core.Updates;

namespace AgentQueue.Core.Tests.Updates;

/// <summary>The check and the download through NetSparkle's engine, against throwaway keys and an HTTPS server in memory.</summary>
public sealed class UpdateSourceTests
{
    private static async Task<UpdateCheck> Check(Scenario s) => await s.Source.CheckAsync(CancellationToken.None);

    private static void Refused(UpdateCheck check, string reason)
    {
        Assert.Equal(UpdateCheckKind.Failed, check.Kind);
        Assert.Contains(reason, check.Reason, StringComparison.Ordinal);
        Assert.Null(check.Offer);
    }

    [Fact]
    public async Task ASignedFeedOfANewerBuildIsOfferedWithItsFieldsAndNothingElseIsSent()
    {
        using var s = new Scenario();
        var check = await Check(s);
        Assert.Equal(UpdateCheckKind.Available, check.Kind);
        var offer = check.Offer!;
        Assert.Equal(("0.2.0", 7, Scenario.Release, Scenario.Download, (long)s.Installer.Length), (offer.Version, offer.Build, offer.ReleaseUrl, offer.DownloadUrl, offer.Length));
        Assert.Contains("What changed is on the release page", offer.Notes, StringComparison.Ordinal);
        // One GET of the feed and one of its detached signature, over HTTPS, with no cookie, credential or query.
        Assert.Equal([Scenario.FeedUrl, Scenario.FeedUrl + ".signature"], s.Server.Requests.Select(r => r.AbsoluteUri).Order().ToArray());
        Assert.All(s.Server.Headers, h => Assert.DoesNotContain("Cookie", h, StringComparison.OrdinalIgnoreCase));
        Assert.All(s.Server.Headers, h => Assert.DoesNotContain("Authorization", h, StringComparison.OrdinalIgnoreCase));
        Assert.All(s.Server.Headers, h => Assert.Contains("AgentQueueUpdate/6", h, StringComparison.Ordinal));
    }

    [Theory]
    [InlineData(6)]
    [InlineData(5)]
    [InlineData(1)]
    public async Task AFeedThatIsNotStrictlyNewerIsCurrentNeverADowngrade(int offered)
    {
        using var s = new Scenario(running: 6);
        s.PublishFeed(s.Feed(build: offered, release: $"https://github.com/Dunky13/agent-job-queue/releases/tag/build-{offered}-aaaaaaa"));
        Assert.Equal(UpdateCheckKind.Current, (await Check(s)).Kind);
    }

    [Fact]
    public async Task ATamperedFeedIsRefusedWhateverByteChanges()
    {
        using var s = new Scenario();
        var feed = s.Feed();
        foreach (var change in new[] { ("0.2.0", "0.9.9"), ("build-7-aaaaaaa/Agent", "build-7-bbbbbbb/Agent"), ("windows", "windowz"), (">7<", ">8<") })
        {
            Assert.Contains(change.Item1, feed, StringComparison.Ordinal);
            s.PublishFeed(feed.Replace(change.Item1, change.Item2, StringComparison.Ordinal), s.Keys.Sign(feed));
            Refused(await Check(s), "signature");
        }
    }

    [Fact]
    public async Task ATamperedMissingOrMisshapenSignatureIsRefused()
    {
        using var s = new Scenario();
        var feed = s.Feed();
        var good = s.Keys.Sign(feed);
        var flipped = (good[0] == 'A' ? "B" : "A") + good[1..];
        foreach (var signature in new[] { flipped, good[..^4] + "AAAA", Convert.ToBase64String(new byte[10]), "not base64!", "" })
        {
            s.PublishFeed(feed, signature);
            Assert.Equal(UpdateCheckKind.Failed, (await Check(s)).Kind);
        }
        s.PublishFeed(feed);
        s.Server.Routes.Remove(Scenario.FeedUrl + ".signature");
        Refused(await Check(s), "HTTP 404");
        // The legacy DSA signature NetSparkle falls back to is never asked for.
        Assert.DoesNotContain(s.Server.Requests, r => r.AbsoluteUri.EndsWith(".dsa", StringComparison.Ordinal));
    }

    [Fact]
    public async Task AFeedSignedWithAnotherKeyIsRefused()
    {
        using var s = new Scenario();
        s.PublishFeed(signer: KeyKit.Create());
        Refused(await Check(s), "signature");
        // The installer's own signature is checked against the same key: a feed that names an installer signed by another key is refused at download.
        using var t = new Scenario();
        t.PublishFeed(t.Feed(signature: KeyKit.Create().Sign(t.Installer)));
        var offer = (await Check(t)).Offer!;
        var refusal = await Assert.ThrowsAsync<UpdateRefusal>(() => t.Source.DownloadAsync(offer, new Progress<UpdateProgress>(), CancellationToken.None));
        Assert.Contains("signature", refusal.Message, StringComparison.Ordinal);
        Assert.False(File.Exists(t.Installed(7)));
    }

    [Fact]
    public async Task AFeedWithoutAKeyInTheBuildOrWithAnInsecureAddressContactsNothing()
    {
        using var s = new Scenario();
        s.Build = s.Build with { PublicKey = null };
        Refused(await Check(s), UpdateWords.NoKey);
        s.Build = s.Build with { PublicKey = Convert.ToBase64String(new byte[31]) };
        Refused(await Check(s), UpdateWords.NoKey);
        s.Build = s.Build with { PublicKey = s.Keys.PublicBase64, FeedUrl = "http://dunky13.github.io/agent-job-queue/appcast-windows.xml" };
        Refused(await Check(s), "HTTPS");
        Assert.Empty(s.Server.Requests);
    }

    [Fact]
    public async Task ARedirectAwayFromHttpsOrToAnotherHostIsRefusedAndASameHostOneIsFollowed()
    {
        using var s = new Scenario();
        s.Server.Redirect(Scenario.FeedUrl, "http://dunky13.github.io/agent-job-queue/appcast-windows.xml");
        Refused(await Check(s), "away from HTTPS");
        s.Server.Redirect(Scenario.FeedUrl, "https://evil.example/appcast-windows.xml");
        Refused(await Check(s), "another host");
        s.PublishFeed();
        s.Server.Redirect(Scenario.FeedUrl, "https://dunky13.github.io/moved/appcast-windows.xml");
        s.Server.Serve("https://dunky13.github.io/moved/appcast-windows.xml", s.Feed());
        // The signature is asked for beside the feed's original address, which has its own answer.
        Assert.Equal(UpdateCheckKind.Available, (await Check(s)).Kind);
        s.Server.Redirect(Scenario.FeedUrl, Scenario.FeedUrl + "?again");
        s.Server.Redirect(Scenario.FeedUrl + "?again", Scenario.FeedUrl + "?again2");
        s.Server.Redirect(Scenario.FeedUrl + "?again2", Scenario.FeedUrl + "?again3");
        s.Server.Redirect(Scenario.FeedUrl + "?again3", Scenario.FeedUrl + "?again4");
        Refused(await Check(s), "too many");
    }

    [Fact]
    public async Task AnOversizeOrNotPlainFeedIsRefused()
    {
        using var s = new Scenario();
        s.PublishFeed(s.Feed(description: new string('x', UpdateHttp.FeedLimit)));
        Refused(await Check(s), "larger than its limit");
        s.Server.Routes[Scenario.FeedUrl] = () => new HttpResponseMessage(HttpStatusCode.OK) { Content = new ByteArrayContent([0xFF, 0xFE, 0x3C]) };
        Refused(await Check(s), "plain UTF-8");
        s.Server.Routes[Scenario.FeedUrl] = () => new HttpResponseMessage(HttpStatusCode.OK) { Content = new ByteArrayContent([0xEF, 0xBB, 0xBF, 0x3C]) };
        Refused(await Check(s), "plain UTF-8");
        s.PublishFeed();
        s.Server.Routes[Scenario.FeedUrl + ".signature"] = () => new HttpResponseMessage(HttpStatusCode.OK) { Content = new ByteArrayContent(new byte[UpdateHttp.SignatureLimit + 1]) };
        Refused(await Check(s), "larger than its limit");
    }

    [Fact]
    public async Task AServerThatDoesNotAnswerInTimeIsRefusedWithoutHanging()
    {
        using var s = new Scenario();
        s.FeedTime = TimeSpan.FromMilliseconds(50);
        s.Server.Routes.Clear();
        var handler = new Stalling();
        var source = new NetSparkleSource(s.Build, s.Folder, () => handler, s.FeedTime);
        Refused(await source.CheckAsync(CancellationToken.None), "did not answer in time");
    }

    private sealed class Stalling : HttpMessageHandler
    {
        protected override async Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken cancellationToken)
        {
            await Task.Delay(Timeout.Infinite, cancellationToken);
            return new HttpResponseMessage(HttpStatusCode.OK);
        }
    }

    [Fact]
    public async Task TheFeedIsReadStrictly()
    {
        using var s = new Scenario();
        const string notWindows = "not for Windows", oneItem = "exactly one item", version = "names a version this app does not understand", address = "installer address this build does not trust";
        var cases = new (string What, string Feed, string Reason)[]
        {
            ("an item for the Mac", s.Feed(os: "macos"), notWindows),
            ("no system named", s.Feed().Replace(" sparkle:os=\"windows\"", "", StringComparison.Ordinal), notWindows),
            ("a second item", s.Feed(extraItem: "<item><title>x</title></item>"), oneItem),
            ("a document type", s.Feed(doctype: "<!DOCTYPE rss>"), "document type"),
            ("a build with a leading zero", s.Feed(versionText: "07"), version),
            ("a build that is text", s.Feed(versionText: "seven"), version),
            ("a build of zero", s.Feed(versionText: "0"), version),
            ("a release page of another build", s.Feed(release: "https://github.com/Dunky13/agent-job-queue/releases/tag/build-9-aaaaaaa"), "release page is not the release's own"),
            ("a release page of another repository", s.Feed(release: "https://github.com/someone/else/releases/tag/build-7-aaaaaaa"), "release page is not the release's own"),
            ("a release page in capitals of another build", s.Feed(release: "HTTPS://GITHUB.COM/Dunky13/agent-job-queue/releases/tag/build-9-aaaaaaa"), "release page is not the release's own"),
            ("an installer over HTTP", s.Feed(download: Scenario.Download.Replace("https://", "http://", StringComparison.Ordinal)), address),
            ("an installer on another host", s.Feed(download: "https://evil.example/Agent-Queue-Setup-0.2.0-x64.exe"), address),
            ("an installer address with a query", s.Feed(download: Scenario.Download + "?x=1"), address),
            ("an installer address with a name and password", s.Feed(download: "https://user:pw@github.com/Dunky13/agent-job-queue/releases/download/build-7-aaaaaaa/Agent-Queue-Setup-0.2.0-x64.exe"), address),
            ("an installer that is not a program", s.Feed(download: Scenario.Download.Replace(".exe", ".zip", StringComparison.Ordinal)), address),
            ("a signature of the wrong shape", s.Feed(signature: "AAAA"), "signature is not in the expected form"),
            ("a size of zero", s.Feed(length: 0), "installer size this build does not accept"),
            ("a size beyond the limit", s.Feed(length: UpdateHttp.InstallerLimit + 1), "installer size this build does not accept"),
            ("a version that is not one", s.Feed(version: "0.2.0 <script>"), "not well-formed"),
        };
        foreach (var (what, feed, reason) in cases)
        {
            s.PublishFeed(feed);
            var check = await Check(s);
            Assert.True(check.Kind == UpdateCheckKind.Failed, $"{what} was not refused: {check.Kind}");
            Assert.True(check.Reason!.Contains(reason, StringComparison.Ordinal), $"{what} was refused for the wrong reason: {check.Reason}");
        }
        // A well-formed feed whose item is the one the build runs is current, and the same feed with a newer build is offered: the cases above fail for their own field.
        s.PublishFeed();
        Assert.Equal(UpdateCheckKind.Available, (await Check(s)).Kind);
    }

    [Fact]
    public async Task ADownloadIsWrittenToThePrivateFolderUnderAFixedNameWhateverTheServerSays()
    {
        using var s = new Scenario();
        s.Server.Routes[Scenario.Download] = () => new HttpResponseMessage(HttpStatusCode.OK)
        {
            Content = new ByteArrayContent(s.Installer) { Headers = { ContentDisposition = new System.Net.Http.Headers.ContentDispositionHeaderValue("attachment") { FileName = "..\\..\\evil.exe" } } },
        };
        var offer = (await Check(s)).Offer!;
        var seen = new List<UpdateProgress>();
        var path = await s.Source.DownloadAsync(offer, new Progress<UpdateProgress>(seen.Add), CancellationToken.None);
        Assert.Equal(s.Installed(7), path);
        Assert.Equal(s.Installer, await File.ReadAllBytesAsync(path));
        Assert.Equal([UpdateFolder.InstallerName(7)], Directory.GetFiles(s.Folder).Select(f => Path.GetFileName(f)!).ToArray());
        Assert.False(File.Exists(path + ".part"));
        Assert.True(seen.Count > 0 && seen[^1].Received == s.Installer.Length && seen[^1].Total == s.Installer.Length);
    }

    [Fact]
    public async Task ATruncatedOversizeOrTamperedDownloadIsRefusedAndLeavesNoFile()
    {
        using var s = new Scenario();
        var offer = (await Check(s)).Offer!;
        var body = s.Installer;
        var cases = new Dictionary<string, byte[]>
        {
            ["truncated"] = body[..^3],
            ["oversize"] = [.. body, .. "extra"u8.ToArray()],
            ["tampered at the same size"] = [.. body[..^1], (byte)(body[^1] ^ 1)],
            ["empty"] = [],
        };
        foreach (var (what, bytes) in cases)
        {
            s.Server.Serve(Scenario.Download, bytes);
            await Assert.ThrowsAsync<UpdateRefusal>(() => s.Source.DownloadAsync(offer, new Progress<UpdateProgress>(), CancellationToken.None));
            Assert.True(!Directory.Exists(s.Folder) || Directory.GetFiles(s.Folder).Length == 0, $"{what} left a file");
        }
        // A body that ends early under a Content-Length that says more is the same truncation.
        s.Server.Routes[Scenario.Download] = () => new HttpResponseMessage(HttpStatusCode.OK) { Content = new StreamContent(new MemoryStream(body[..^3])) { Headers = { ContentLength = body.Length } } };
        await Assert.ThrowsAsync<UpdateRefusal>(() => s.Source.DownloadAsync(offer, new Progress<UpdateProgress>(), CancellationToken.None));
        Assert.Empty(Directory.GetFiles(s.Folder));
    }

    [Fact]
    public async Task AnInstallerAddressThatIsNotHttpsOrRedirectsAwayFromItIsRefusedBeforeAnythingIsWritten()
    {
        using var s = new Scenario();
        var offer = (await Check(s)).Offer!;
        s.Server.Requests.Clear();
        await Assert.ThrowsAsync<UpdateRefusal>(() => s.Source.DownloadAsync(offer with { DownloadUrl = Scenario.Download.Replace("https://", "http://", StringComparison.Ordinal) }, new Progress<UpdateProgress>(), CancellationToken.None));
        Assert.Empty(s.Server.Requests);
        s.Server.Redirect(Scenario.Download, "http://example.com/installer.exe");
        var refusal = await Assert.ThrowsAsync<UpdateRefusal>(() => s.Source.DownloadAsync(offer, new Progress<UpdateProgress>(), CancellationToken.None));
        Assert.Contains("away from HTTPS", refusal.Message, StringComparison.Ordinal);
        // A release asset is served from another HTTPS host, which is followed.
        s.Server.Redirect(Scenario.Download, "https://objects.githubusercontent.com/asset");
        s.Server.Serve("https://objects.githubusercontent.com/asset", s.Installer);
        Assert.Equal(s.Installed(7), await s.Source.DownloadAsync(offer, new Progress<UpdateProgress>(), CancellationToken.None));
    }

    [Fact]
    public async Task CancellingADownloadStopsItAndLeavesNoFile()
    {
        using var s = new Scenario();
        var offer = (await Check(s)).Offer!;
        using var cancel = new CancellationTokenSource();
        var started = new TaskCompletionSource();
        s.Server.Routes[Scenario.Download] = () => new HttpResponseMessage(HttpStatusCode.OK)
        {
            Content = new StreamContent(new Gate(started, cancel)) { Headers = { ContentLength = s.Installer.Length } },
        };
        await Assert.ThrowsAnyAsync<OperationCanceledException>(() => s.Source.DownloadAsync(offer, new Progress<UpdateProgress>(), cancel.Token));
        Assert.Empty(Directory.GetFiles(s.Folder));
    }

    /// <summary>A body that gives one byte, then cancels the download and waits for it to be ended.</summary>
    private sealed class Gate(TaskCompletionSource started, CancellationTokenSource cancel) : Stream
    {
        private bool first = true;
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
            if (first)
            {
                first = false;
                buffer.Span[0] = 1;
                started.TrySetResult();
                await cancel.CancelAsync();
                return 1;
            }
            await Task.Delay(Timeout.Infinite, cancellationToken);
            return 0;
        }
    }

    [Fact]
    public void TheVerifierNeverReadsAKeyFromTheWorkingDirectory()
    {
        // NetSparkle's default would load a file named NetSparkle_Ed25519.pub from the working directory when the build carries no key.
        var directory = Path.Combine(Path.GetTempPath(), "agent-queue-key-" + Guid.NewGuid().ToString("N"));
        Directory.CreateDirectory(directory);
        var previous = Environment.CurrentDirectory;
        try
        {
            File.WriteAllText(Path.Combine(directory, "NetSparkle_Ed25519.pub"), KeyKit.Create().PublicBase64);
            Environment.CurrentDirectory = directory;
            Assert.Null(NetSparkleSource.Verifier(new UpdateBuild("0.1.0", 6, true, null, Scenario.FeedUrl, null)));
        }
        finally
        {
            Environment.CurrentDirectory = previous;
            Directory.Delete(directory, recursive: true);
        }
    }

    [Fact]
    public void ALinkMayBeTheReleasesOrTheFeedsOwnHostAndPortAndNothingElse()
    {
        var local = new Uri("https://localhost:55618/appcast-windows.xml");
        Assert.True(StrictAppCastHelper.AllowedLink("https://localhost:55618/releases/download/build-12-0000000/Agent-Queue-Setup-7.0.0-x64.exe", local));
        Assert.False(StrictAppCastHelper.AllowedLink("https://localhost:55619/x.exe", local));
        Assert.False(StrictAppCastHelper.AllowedLink("https://localhost/x.exe", local));
        var production = new Uri(UpdateBuild.ProductionFeed);
        Assert.True(StrictAppCastHelper.AllowedLink(Scenario.Download, production));
        Assert.False(StrictAppCastHelper.AllowedLink(Scenario.Download.Replace("github.com", "github.com:8443", StringComparison.Ordinal), production));
        Assert.False(StrictAppCastHelper.AllowedLink(null, production));
    }

    [Fact]
    public async Task AProgressReportIsMadeForEachWholePercentAndNotForEachRead()
    {
        using var s = new Scenario(installerSize: 20_000_000);
        var offer = (await Check(s)).Offer!;
        var seen = new List<UpdateProgress>();
        await s.Source.DownloadAsync(offer, new Progress<UpdateProgress>(seen.Add), CancellationToken.None);
        // Twenty megabytes are some two hundred and fifty reads; the reports are one for each whole percent at most (and the end), never one for each read.
        Assert.InRange(seen.Count, 1, 102);
    }

    [Fact]
    public async Task ADiskThatCannotBeWrittenIsSaidOnItsOwnNotAsAnInterruptedDownload()
    {
        using var http = new UpdateHttp(6, new FakeServer { Routes = { ["https://github.com/x"] = () => new HttpResponseMessage(HttpStatusCode.OK) { Content = new ByteArrayContent(new byte[10]) } } });
        var refusal = await Assert.ThrowsAsync<UpdateRefusal>(() => http.DownloadAsync(new Uri("https://github.com/x"), 10, new FullDisk(), null, CancellationToken.None));
        Assert.StartsWith("The installer could not be saved in this account's update folder.", refusal.Message, StringComparison.Ordinal);
        Assert.Contains("There is not enough space", refusal.Message, StringComparison.Ordinal);
    }

    private sealed class FullDisk : MemoryStream
    {
        public override void Write(ReadOnlySpan<byte> buffer) => throw new IOException("There is not enough space on the disk.");
    }

    [Fact]
    public void WhatAnEarlierUpdateLeftInThePrivateFolderIsClearedAndNothingElse()
    {
        using var s = new Scenario();
        Directory.CreateDirectory(s.Folder);
        var keep = Path.Combine(s.Folder, "notes.txt");
        foreach (var name in new[] { "Agent-Queue-Setup-7.exe", "Agent-Queue-Setup-8.exe.part" }) File.WriteAllText(Path.Combine(s.Folder, name), "x");
        File.WriteAllText(keep, "y");
        s.Source.Forget();
        Assert.Equal([keep], Directory.GetFiles(s.Folder));
        UpdateFolder.RemoveAll(Path.Combine(s.Folder, "missing"));
    }

    [Theory]
    [InlineData("//")]
    [InlineData("//:99999")]
    [InlineData("//a b")]
    [InlineData("https://")]
    public async Task AMalformedRedirectIsRefusedAndNeverLeavesTheDownloadHanging(string location)
    {
        using var s = new Scenario();
        var offer = (await Check(s)).Offer!;
        s.Server.Routes[Scenario.Download] = () => new HttpResponseMessage(HttpStatusCode.Found) { Headers = { Location = new Uri(location, UriKind.RelativeOrAbsolute) } };
        var refusal = await Assert.ThrowsAsync<UpdateRefusal>(() => s.Source.DownloadAsync(offer, new Progress<UpdateProgress>(), CancellationToken.None).WaitAsync(TimeSpan.FromSeconds(60)));
        Assert.NotEmpty(refusal.Message);
        Assert.Empty(Directory.GetFiles(s.Folder));
        // And the source still works afterwards: nothing is left busy.
        s.Server.Serve(Scenario.Download, s.Installer);
        Assert.Equal(s.Installed(7), await s.Source.DownloadAsync(offer, new Progress<UpdateProgress>(), CancellationToken.None));
    }
}
