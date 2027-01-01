using System.Net;
using System.Security.Cryptography;
using System.Text;
using AgentQueue.Core.Updates;
using Chaos.NaCl;

namespace AgentQueue.Core.Tests.Updates;

/// <summary>A throwaway Ed25519 key made in the test. No real key is committed or read.</summary>
internal sealed class KeyKit
{
    private readonly byte[] expanded;

    private KeyKit(byte[] publicKey, byte[] expanded)
    {
        PublicBase64 = Convert.ToBase64String(publicKey);
        this.expanded = expanded;
    }

    public string PublicBase64 { get; }

    public static KeyKit Create()
    {
        Ed25519.KeyPairFromSeed(out var publicKey, out var expanded, RandomNumberGenerator.GetBytes(32));
        return new KeyKit(publicKey, expanded);
    }

    public string Sign(byte[] data) => Convert.ToBase64String(Ed25519.Sign(data, expanded));

    public string Sign(string text) => Sign(Encoding.UTF8.GetBytes(text));
}

/// <summary>An HTTPS server in memory: what each address answers, and every address that was asked.</summary>
internal sealed class FakeServer : HttpMessageHandler
{
    public Dictionary<string, Func<HttpResponseMessage>> Routes { get; } = [];
    public List<Uri> Requests { get; } = [];
    public List<string> Headers { get; } = [];

    public void Serve(string url, string body) => Routes[url] = () => new HttpResponseMessage(HttpStatusCode.OK) { Content = new StringContent(body, new UTF8Encoding(false)) };

    public void Serve(string url, byte[] body) => Routes[url] = () => new HttpResponseMessage(HttpStatusCode.OK) { Content = new ByteArrayContent(body) };

    public void Redirect(string url, string to, HttpStatusCode code = HttpStatusCode.Found) =>
        Routes[url] = () => new HttpResponseMessage(code) { Headers = { Location = new Uri(to, UriKind.RelativeOrAbsolute) } };

    protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken cancellationToken)
    {
        Requests.Add(request.RequestUri!);
        Headers.Add(request.Headers.ToString() + request.Content?.Headers);
        var url = request.RequestUri!.AbsoluteUri;
        return Task.FromResult(Routes.TryGetValue(url, out var make) ? make() : new HttpResponseMessage(HttpStatusCode.NotFound));
    }
}

/// <summary>One running build, one published newer build, and a feed signed with the build's own throwaway key.</summary>
internal sealed class Scenario : IDisposable
{
    public const string FeedUrl = "https://dunky13.github.io/agent-job-queue/appcast-windows.xml";
    public const string Release = "https://github.com/Dunky13/agent-job-queue/releases/tag/build-7-aaaaaaa";
    public const string Download = "https://github.com/Dunky13/agent-job-queue/releases/download/build-7-aaaaaaa/Agent-Queue-Setup-0.2.0-x64.exe";

    public Scenario(int running = 6, string? signer = null, int installerSize = 0)
    {
        Keys = KeyKit.Create();
        Installer = installerSize > 0 ? RandomNumberGenerator.GetBytes(installerSize) : Encoding.UTF8.GetBytes("the installer of build 7, as bytes " + Guid.NewGuid());
        Folder = Path.Combine(Path.GetTempPath(), "agent-queue-update-test-" + Guid.NewGuid().ToString("N"));
        Build = new UpdateBuild("0.1.0", running, Published: true, Keys.PublicBase64, FeedUrl, signer);
        Server = new FakeServer();
        PublishFeed();
        Server.Serve(Download, Installer);
    }

    public KeyKit Keys { get; }
    public UpdateBuild Build { get; set; }
    public byte[] Installer { get; }
    public string Folder { get; }
    public FakeServer Server { get; }
    public TimeSpan? FeedTime { get; set; }
    public TimeSpan? InstallerTime { get; set; }

    public NetSparkleSource Source => new(Build, Folder, () => Server, FeedTime, InstallerTime);

    public string Installed(int build) => Path.Combine(Folder, UpdateFolder.InstallerName(build));

    /// <summary>The feed of the newer build, as the Go tool writes it, with each field open to change.</summary>
    public string Feed(int build = 7, string version = "0.2.0", string? download = null, string? release = null, string os = "windows", string? signature = null, long? length = null,
        string description = "Agent Queue 0.2.0 (build 7). What changed is on the release page.", string versionText = "", string extraItem = "", string doctype = "") =>
        $"""
        <?xml version="1.0" encoding="utf-8"?>
        {doctype}<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle">
          <channel>
            <title>Agent Queue</title>
            <link>https://github.com/Dunky13/agent-job-queue/releases</link>
            <description>Agent Queue updates for Windows</description>
            <language>en</language>
            <item>
              <title>Version {version} ({build})</title>
              <link>{release ?? Release}</link>
              <sparkle:version>{(versionText.Length > 0 ? versionText : build.ToString(System.Globalization.CultureInfo.InvariantCulture))}</sparkle:version>
              <sparkle:shortVersionString>{version}</sparkle:shortVersionString>
              <sparkle:releaseNotesLink>{release ?? Release}</sparkle:releaseNotesLink>
              <description>{description}</description>
              <enclosure url="{download ?? Download}" length="{length ?? Installer.Length}" type="application/octet-stream" sparkle:os="{os}" sparkle:edSignature="{signature ?? Keys.Sign(Installer)}"/>
            </item>{extraItem}
          </channel>
        </rss>

        """;

    /// <summary>Serves a feed and its detached signature, signed with the build's key unless told otherwise.</summary>
    public void PublishFeed(string? feed = null, string? signature = null, KeyKit? signer = null)
    {
        feed ??= Feed();
        Server.Serve(FeedUrl, feed);
        Server.Serve(FeedUrl + ".signature", signature ?? (signer ?? Keys).Sign(feed));
    }

    public void Dispose()
    {
        if (Directory.Exists(Folder)) Directory.Delete(Folder, recursive: true);
    }
}
