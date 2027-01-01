using System.ComponentModel;
using System.Globalization;
using System.Text;
using System.Xml;
using System.Xml.Linq;
using NetSparkleUpdater;
using NetSparkleUpdater.AppCastHandlers;
using NetSparkleUpdater.Configurations;
using NetSparkleUpdater.Enums;
using NetSparkleUpdater.Events;
using NetSparkleUpdater.Interfaces;
using NetSparkleUpdater.SignatureVerifiers;

namespace AgentQueue.Core.Updates;

/// <summary>Where updates come from: the check, and the download of what the check offered. The only implementation is NetSparkle's, in strict mode.</summary>
public interface IUpdateSource
{
    Task<UpdateCheck> CheckAsync(CancellationToken cancellation);

    /// <summary>Downloads the offered installer into the private update folder and returns its path, once the size and the Ed25519 signature checked out.</summary>
    Task<string> DownloadAsync(UpdateOffer offer, IProgress<UpdateProgress> progress, CancellationToken cancellation);

    /// <summary>Removes what an earlier download left in the private folder.</summary>
    void Forget();
}

/// <summary>
/// NetSparkle's update engine in strict security mode (ADR 0015): its Ed25519 verifier checks the feed's detached signature before the feed is parsed and the
/// installer's signature before the file is used, and its own appcast reader and version comparison find the update. Everything NetSparkle leaves open is closed
/// here: the transport (HTTPS only, bounded, no redirect left unlooked at), the shape of the feed (exactly one item, canonical fields), where the file goes and what it is
/// called, and the rule that a build that is not strictly newer is never offered.
/// </summary>
public sealed class NetSparkleSource(UpdateBuild build, string folder, Func<HttpMessageHandler>? handler = null, TimeSpan? feedTime = null, TimeSpan? installerTime = null) : IUpdateSource
{
    private UpdateHttp Http() => new(build.Build, handler?.Invoke()) { FeedTime = feedTime ?? UpdateHttp.DefaultFeedTime, InstallerTime = installerTime ?? UpdateHttp.DefaultInstallerTime };

    public async Task<UpdateCheck> CheckAsync(CancellationToken cancellation)
    {
        if (Verifier(build) is not { } verifier) return UpdateCheck.Failed(UpdateWords.NoKey);
        if (!Uri.TryCreate(build.FeedUrl, UriKind.Absolute, out var feedUrl) || feedUrl.Scheme != Uri.UriSchemeHttps) return UpdateCheck.Failed(UpdateWords.NotHttps);
        using var http = Http();
        var feed = new FeedDownloader(http, cancellation);
        var helper = new StrictAppCastHelper(build.Build, feedUrl);
        using var updater = new AgentUpdater(build, verifier, feed, helper);
        UpdateInfo info;
        try
        {
            info = await updater.CheckForUpdatesQuietly().WaitAsync(cancellation).ConfigureAwait(false);
        }
        catch (OperationCanceledException) when (cancellation.IsCancellationRequested)
        {
            throw;
        }
        return info.Status switch
        {
            UpdateStatus.UpdateNotAvailable => UpdateCheck.Current,
            UpdateStatus.UpdateAvailable when info.Updates is [{ } item] => UpdateCheck.Newer(StrictAppCastHelper.Offer(item)),
            UpdateStatus.CouldNotDetermine => UpdateCheck.Failed(feed.Refusal ?? updater.Generator.Refusal ?? helper.Refusal ?? "The update feed's signature does not verify against the key this build trusts."),
            _ => UpdateCheck.Failed(UpdateWords.Unexpected),
        };
    }

    public async Task<string> DownloadAsync(UpdateOffer offer, IProgress<UpdateProgress> progress, CancellationToken cancellation)
    {
        if (Verifier(build) is not { } verifier) throw new UpdateRefusal(UpdateWords.NoKey);
        // A feed that moved to another host between the check and now is not followed: the offer was checked against this host.
        var feedUrl = new Uri(build.FeedUrl);
        if (!StrictAppCastHelper.AllowedLink(offer.DownloadUrl, feedUrl)) throw new UpdateRefusal("The installer's address is not one this build trusts.");
        var directory = UpdateFolder.Prepare(folder);
        var path = Path.Combine(directory, UpdateFolder.InstallerName(offer.Build));
        UpdateFolder.Remove(path);
        using var http = Http();
        using var downloader = new FileDownloader(http, offer.Length, progress);
        using var updater = new AgentUpdater(build, verifier, null, null) { UpdateDownloader = downloader, InstallerPath = path, UserInteractionMode = UserInteractionMode.DownloadNoInstall };
        var done = new TaskCompletionSource<string>(TaskCreationOptions.RunContinuationsAsynchronously);
        updater.DownloadFinished += (_, finished) => done.TrySetResult(finished);
        updater.DownloadedFileIsCorrupt += (_, _) => done.TrySetException(new UpdateRefusal("The download does not carry the signature the update feed states for it."));
        updater.DownloadHadError += (_, _, error) => done.TrySetException(error as UpdateRefusal ?? new UpdateRefusal(error.Message));
        updater.DownloadCanceled += (_, _) => done.TrySetCanceled(cancellation);
        await using var cancelling = cancellation.Register(downloader.CancelDownload);
        try
        {
            await updater.InitAndBeginDownload(new AppCastItem
            {
                Version = offer.Build.ToString(CultureInfo.InvariantCulture),
                ShortVersion = offer.Version,
                DownloadLink = offer.DownloadUrl,
                DownloadSignature = offer.Signature,
                UpdateSize = offer.Length,
                OperatingSystem = "windows",
            }).ConfigureAwait(false);
            var finished = await done.Task.WaitAsync(cancellation).ConfigureAwait(false);
            if (!string.Equals(finished, path, StringComparison.Ordinal) || new FileInfo(path).Length != offer.Length) throw new UpdateRefusal("The downloaded file is not the size the update feed states.");
            return path;
        }
        catch
        {
            // The download is ended and let go of its temporary file before the file is removed (Windows refuses to delete one that is open).
            downloader.CancelDownload();
            try
            {
                await downloader.Finished.WaitAsync(TimeSpan.FromSeconds(30), CancellationToken.None).ConfigureAwait(false);
            }
            catch (TimeoutException)
            {
                // A download that is slow to let go is left for the next one to clear; it does not end the app, and a cancel stays a cancel.
            }
            try
            {
                UpdateFolder.Remove(path);
            }
            catch (UpdateRefusal) when (cancellation.IsCancellationRequested)
            {
                // What could not be removed is removed by the next download.
            }
            throw;
        }
    }

    public void Forget() => UpdateFolder.RemoveAll(folder);

    /// <summary>NetSparkle's verifier in strict mode with the key built into this build and no file lookup: its default would read a public key from a file named in the working directory.</summary>
    internal static Ed25519Checker? Verifier(UpdateBuild build)
    {
        if (build.KeyBytes is null) return null;
        var checker = new Ed25519Checker(SecurityMode.Strict, build.PublicKey!.Trim(), publicKeyFile: null);
        return checker.HasValidKeyInformation() ? checker : null;
    }
}

/// <summary>The SparkleUpdater of one operation, with its configuration in memory (its Windows default is the registry) and the file's name and place ours.</summary>
internal sealed class AgentUpdater : SparkleUpdater
{
    public AgentUpdater(UpdateBuild build, ISignatureVerifier verifier, IAppCastDataDownloader? feed, AppCastHelper? helper) : base(build.FeedUrl, verifier)
    {
        LogWriter = null;
        UIFactory = null;
        RelaunchAfterUpdate = false;
        CheckServerFileName = false;
        Configuration = new BuildConfiguration(new BuildAccessor(build));
        AppCastGenerator = Generator;
        if (feed is not null) AppCastDataDownloader = feed;
        if (helper is not null) AppCastHelper = helper;
    }

    public string? InstallerPath { get; init; }

    /// <summary>The strict reader of the verified feed, which remembers why it refused one.</summary>
    public StrictAppCastGenerator Generator { get; } = new();

    public override Task<string?> GetDownloadPathForAppCastItem(AppCastItem item) => Task.FromResult(InstallerPath);
}

internal sealed class BuildAccessor(UpdateBuild build) : IAssemblyAccessor
{
    public string AssemblyCompany => "Agent Queue";
    public string AssemblyCopyright => "";
    public string AssemblyDescription => "Agent Queue";
    public string AssemblyTitle => "Agent Queue";
    public string AssemblyProduct => "Agent Queue";
    // The build number is what the feed's sparkle:version compares with.
    public string AssemblyVersion => build.Build.ToString(CultureInfo.InvariantCulture);
}

internal sealed class BuildConfiguration(IAssemblyAccessor accessor) : Configuration(accessor)
{
    public override void Reload() { }
}

/// <summary>Reads the feed and its signature through <see cref="UpdateHttp"/>, as plain UTF-8 text, and remembers why it refused.</summary>
internal sealed class FeedDownloader(UpdateHttp http, CancellationToken cancellation) : IAppCastDataDownloader
{
    private static readonly UTF8Encoding Utf8 = new(encoderShouldEmitUTF8Identifier: false, throwOnInvalidBytes: true);

    /// <summary>The first reason a request was refused; a later request (NetSparkle also asks for a legacy signature) never replaces it.</summary>
    public string? Refusal { get; private set; }

    public Encoding GetAppCastEncoding() => Utf8;

    public string DownloadAndGetAppCastData(string url) => DownloadAndGetAppCastDataAsync(url).GetAwaiter().GetResult();

    public async Task<string> DownloadAndGetAppCastDataAsync(string url)
    {
        // NetSparkle falls back to a legacy DSA signature when the Ed25519 one is missing; this build accepts none.
        if (url.EndsWith(".dsa", StringComparison.OrdinalIgnoreCase)) throw new UpdateRefusal("A legacy signature is not accepted.");
        try
        {
            var signature = url.EndsWith(".signature", StringComparison.Ordinal);
            var bytes = await http.GetBytesAsync(new Uri(url), signature ? UpdateHttp.SignatureLimit : UpdateHttp.FeedLimit, http.FeedTime, cancellation).ConfigureAwait(false);
            string text;
            try
            {
                text = Utf8.GetString(bytes);
            }
            catch (DecoderFallbackException)
            {
                throw new UpdateRefusal("The update feed is not plain UTF-8 text.");
            }
            if (text.Length > 0 && (text[0] == '\uFEFF' || text.Contains('\0', StringComparison.Ordinal))) throw new UpdateRefusal("The update feed is not plain UTF-8 text.");
            if (signature && !UpdateFormats.IsSignature(text.TrimEnd('\n'))) throw new UpdateRefusal("The update feed's signature is not in the expected form.");
            if (!signature && (text.Contains("<!DOCTYPE", StringComparison.OrdinalIgnoreCase) || text.Contains("<!ENTITY", StringComparison.OrdinalIgnoreCase))) throw new UpdateRefusal("The update feed declares a document type, which is refused.");
            return text;
        }
        catch (UpdateRefusal refusal)
        {
            Refusal ??= refusal.Message;
            throw;
        }
    }
}

/// <summary>NetSparkle's appcast reader behind a strict look at the verified text: the Sparkle feed has one channel and exactly one item, and no document type.</summary>
internal sealed class StrictAppCastGenerator : IAppCastGenerator
{
    private readonly XMLAppCastGenerator inner = new();

    public string? Refusal { get; private set; }

    public AppCast DeserializeAppCast(string appCastString)
    {
        try
        {
            return Read(appCastString);
        }
        catch (UpdateRefusal refusal)
        {
            Refusal ??= refusal.Message;
            throw;
        }
    }

    private AppCast Read(string appCastString)
    {
        try
        {
            using var reader = XmlReader.Create(new StringReader(appCastString), new XmlReaderSettings { DtdProcessing = DtdProcessing.Prohibit, XmlResolver = null, MaxCharactersInDocument = UpdateHttp.FeedLimit });
            var document = XDocument.Load(reader);
            var root = document.Root;
            if (root is not { Name.LocalName: "rss", Name.NamespaceName: "" } || root.Elements("channel").Count() != 1 || root.Element("channel")!.Elements("item").Count() != 1 || document.Descendants("item").Count() != 1)
                throw new UpdateRefusal("The update feed must contain exactly one item.");
            // NetSparkle reads an item with no system named as a Windows one; this feed says so in words or is refused.
            XNamespace sparkle = "http://www.andymatuschak.org/xml-namespaces/sparkle";
            if (root.Element("channel")!.Element("item")!.Element("enclosure")?.Attribute(sparkle + "os")?.Value != "windows") throw new UpdateRefusal("The update feed's item is not for Windows.");
        }
        catch (XmlException)
        {
            throw new UpdateRefusal("The update feed is not well-formed.");
        }
        return inner.DeserializeAppCast(appCastString);
    }

    public Task<AppCast> DeserializeAppCastAsync(string appCastString) => Task.FromResult(DeserializeAppCast(appCastString));
    public AppCast DeserializeAppCastFromFile(string appCastPath) => throw new NotSupportedException();
    public Task<AppCast> DeserializeAppCastFromFileAsync(string appCastPath) => throw new NotSupportedException();
    public string SerializeAppCast(AppCast appCast) => throw new NotSupportedException();
    public Task<string> SerializeAppCastAsync(AppCast appCast) => throw new NotSupportedException();
    public void SerializeAppCastToFile(AppCast appCast, string outputPath) => throw new NotSupportedException();
    public Task SerializeAppCastToFileAsync(AppCast appCast, string outputPath) => throw new NotSupportedException();
}

/// <summary>NetSparkle's filter replaced by ours: every field of the one item is checked, and only a strictly newer build for Windows is an update.</summary>
internal sealed class StrictAppCastHelper(int installed, Uri feed) : AppCastHelper
{
    private const string Releases = "https://github.com/Dunky13/agent-job-queue/releases/";

    /// <summary>Why the feed was refused, when it was.</summary>
    public string? Refusal { get; private set; }

    /// <summary>A link the feed may carry: HTTPS, no credentials, no query, and this repository's releases (on the usual port) or the feed's own host and port.</summary>
    public static bool AllowedLink(string? link, Uri feed) =>
        Uri.TryCreate(link, UriKind.Absolute, out var uri) && uri.Scheme == Uri.UriSchemeHttps && string.IsNullOrEmpty(uri.UserInfo) && uri.Fragment.Length == 0 && uri.Query.Length == 0
        && ((uri.IsDefaultPort && uri.AbsoluteUri.StartsWith(Releases, StringComparison.Ordinal)) || (string.Equals(uri.Host, feed.Host, StringComparison.OrdinalIgnoreCase) && uri.Port == feed.Port));

    private UpdateRefusal Refuse(string reason)
    {
        Refusal = reason;
        return new UpdateRefusal(reason);
    }

    public override List<AppCastItem> FilterUpdates(List<AppCastItem> items)
    {
        if (items.Count != 1) throw Refuse("The update feed must contain exactly one item.");
        var item = items[0];
        if (!UpdateFormats.TryBuild(item.Version, out var build) || !UpdateFormats.IsVersion(item.ShortVersion)) throw Refuse("The update feed names a version this app does not understand.");
        if (!string.Equals(item.OperatingSystem, "windows", StringComparison.Ordinal)) throw Refuse("The update feed's item is not for Windows.");
        if (!AllowedLink(item.DownloadLink, feed) || !item.DownloadLink!.EndsWith(".exe", StringComparison.OrdinalIgnoreCase)) throw Refuse("The update feed names an installer address this build does not trust.");
        if (!UpdateFormats.IsSignature(item.DownloadSignature)) throw Refuse("The update feed's installer signature is not in the expected form.");
        if (item.UpdateSize < 1 || item.UpdateSize > UpdateHttp.InstallerLimit) throw Refuse("The update feed states an installer size this build does not accept.");
        var notes = item.ReleaseNotesLink;
        if (!AllowedLink(notes, feed) || (new Uri(notes!).AbsoluteUri.StartsWith(Releases, StringComparison.Ordinal) && UpdateFormats.ReleaseBuild(notes) != build)) throw Refuse("The update feed's release page is not the release's own.");
        // No downgrade, and no sideways move: a build that is not strictly newer than the one running is not an update, however the feed came to carry it.
        return build > installed ? [item] : [];
    }

    public static UpdateOffer Offer(AppCastItem item)
    {
        var notes = item.Description ?? "";
        return new UpdateOffer(item.ShortVersion!, int.Parse(item.Version!, NumberStyles.None, CultureInfo.InvariantCulture), notes.Length > 2000 ? notes[..2000] : notes,
            item.ReleaseNotesLink!, item.DownloadLink!, item.UpdateSize, item.DownloadSignature!);
    }
}

/// <summary>Downloads to a temporary name next to the file and names it only once the body is whole and exactly the stated size, so a truncated file never has the installer's name.</summary>
internal sealed class FileDownloader(UpdateHttp http, long expected, IProgress<UpdateProgress> progress) : IUpdateDownloader, IDisposable
{
    private CancellationTokenSource? cancelling;
    private readonly TaskCompletionSource finished = new(TaskCreationOptions.RunContinuationsAsynchronously);

    /// <summary>Completes when a download has ended, with its temporary file closed; completes at once for one that never started.</summary>
    public Task Finished => cancelling is null ? Task.CompletedTask : finished.Task;

    public bool IsDownloading { get; private set; }
    public event DownloadFromPathToPathEvent? DownloadStarted;
    public event DownloadProgressEvent? DownloadProgressChanged;
    public event AsyncCompletedEventHandler? DownloadFileCompleted;

    public Task<string?> RetrieveDestinationFileNameAsync(AppCastItem item) => Task.FromResult<string?>(null);

    public void CancelDownload() => cancelling?.Cancel();

    public void Dispose() => cancelling?.Dispose();

    public async Task DownloadFile(Uri? uri, string downloadFilePath)
    {
        var url = uri ?? throw new ArgumentNullException(nameof(uri));
        cancelling = new CancellationTokenSource();
        IsDownloading = true;
        var part = downloadFilePath + ".part";
        Exception? failure = null;
        try
        {
            DownloadStarted?.Invoke(this, url.ToString(), downloadFilePath);
            await using (var file = new FileStream(part, FileMode.CreateNew, FileAccess.Write, FileShare.None))
            {
                var last = -1;
                await http.DownloadAsync(url, expected, file, new Progress<UpdateProgress>(p =>
                {
                    // One report for each whole percent (and the end): a page is drawn for each, and a download is thousands of reads.
                    var percent = (int)(p.Share * 100);
                    if (percent == last && p.Received != p.Total) return;
                    last = percent;
                    progress.Report(p);
                    DownloadProgressChanged?.Invoke(this, new ItemDownloadProgressEventArgs(percent, null, p.Received, p.Total));
                }), cancelling.Token).ConfigureAwait(false);
            }
            File.Move(part, downloadFilePath, overwrite: false);
        }
        catch (Exception error)
        {
            // Whatever it was, the download ends with a report: a download that never completes would hold the updater busy for good.
            failure = error is UpdateRefusal or OperationCanceledException ? error : new UpdateRefusal("The download failed. " + error.Message);
        }
        finally
        {
            IsDownloading = false;
        }
        if (failure is not null) TryDelete(part);
        finished.TrySetResult();
        var cancelled = failure is OperationCanceledException;
        DownloadFileCompleted?.Invoke(this, new AsyncCompletedEventArgs(cancelled ? null : failure, cancelled, null));
    }

    private static void TryDelete(string path)
    {
        try
        {
            File.Delete(path);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            // The private folder's next download removes what is left.
        }
    }
}
