using System.Net;
using System.Net.Http.Headers;

namespace AgentQueue.Core.Updates;

/// <summary>A refusal the person can be told in words: the update did not proceed, and nothing it touched was changed. The message is the sentence.</summary>
#pragma warning disable CA1710 // A refusal is a sentence for the person, and "Refusal" is what the code reads.
public sealed class UpdateRefusal(string message) : Exception(message);
#pragma warning restore CA1710

/// <summary>
/// The updater's one way onto the network: HTTPS only, every redirect looked at (none is followed by the handler), a bound on the time and on the bytes, and no
/// cookie, credential or identifier sent. The handler is replaced only by tests.
/// </summary>
public sealed class UpdateHttp : IDisposable
{
    public const int FeedLimit = 65_536, SignatureLimit = 512;
    public const long InstallerLimit = 300L * 1024 * 1024;
    public static readonly TimeSpan DefaultFeedTime = TimeSpan.FromSeconds(20), DefaultInstallerTime = TimeSpan.FromMinutes(30);
    private const int Hops = 3;

    private readonly HttpClient client;

    /// <summary>How long the feed, or the whole download, may take; a test shortens them.</summary>
    public TimeSpan FeedTime { get; init; } = DefaultFeedTime;
    public TimeSpan InstallerTime { get; init; } = DefaultInstallerTime;

    public UpdateHttp(int build, HttpMessageHandler? handler = null)
    {
        client = new HttpClient(handler ?? CreateHandler(), disposeHandler: true)
        {
            Timeout = Timeout.InfiniteTimeSpan,
        };
        client.DefaultRequestHeaders.UserAgent.Add(new ProductInfoHeaderValue("AgentQueueUpdate", build.ToString(System.Globalization.CultureInfo.InvariantCulture)));
    }

    /// <summary>The real handler: no redirect is followed by it (each is looked at here), no cookie is kept, nothing is decompressed for it.</summary>
    internal static SocketsHttpHandler CreateHandler() => new() { AllowAutoRedirect = false, UseCookies = false, UseProxy = true, AutomaticDecompression = DecompressionMethods.None };

    public void Dispose() => client.Dispose();

    /// <summary>Reads a small file whole. A redirect stays on the host it started on, as the feed's must.</summary>
    public async Task<byte[]> GetBytesAsync(Uri url, int limit, TimeSpan time, CancellationToken cancellation)
    {
        using var stream = new MemoryStream();
        await FetchAsync(url, limit, expected: null, sameHostOnly: true, time, (chunk) => stream.Write(chunk.Span), cancellation).ConfigureAwait(false);
        return stream.ToArray();
    }

    /// <summary>
    /// Streams a file of the length the signed feed stated into <paramref name="destination"/>: a body that is shorter or longer is refused. A redirect may
    /// leave the host (a release asset is served from another one) but never HTTPS.
    /// </summary>
    public Task DownloadAsync(Uri url, long expected, Stream destination, IProgress<UpdateProgress>? progress, CancellationToken cancellation)
    {
        long received = 0;
        return FetchAsync(url, expected, expected, sameHostOnly: false, InstallerTime, chunk =>
        {
            try
            {
                destination.Write(chunk.Span);
            }
            catch (IOException error)
            {
                // A full or failing disk is not the network's fault, and is said on its own.
                throw new UpdateRefusal(Shell.Words.Fill(UpdateWords.DiskWrite, error.Message));
            }
            received += chunk.Length;
            progress?.Report(new UpdateProgress(received, expected));
        }, cancellation);
    }

    private async Task FetchAsync(Uri url, long limit, long? expected, bool sameHostOnly, TimeSpan time, Action<ReadOnlyMemory<byte>> take, CancellationToken cancellation)
    {
        RequireHttps(url);
        using var bounded = CancellationTokenSource.CreateLinkedTokenSource(cancellation);
        bounded.CancelAfter(time);
        try
        {
            var first = url;
            for (var hop = 0; ; hop++)
            {
                using var request = new HttpRequestMessage(HttpMethod.Get, url);
                using var response = await client.SendAsync(request, HttpCompletionOption.ResponseHeadersRead, bounded.Token).ConfigureAwait(false);
                if (response.StatusCode is HttpStatusCode.MovedPermanently or HttpStatusCode.Found or HttpStatusCode.SeeOther or HttpStatusCode.TemporaryRedirect or HttpStatusCode.PermanentRedirect)
                {
                    if (hop >= Hops) throw new UpdateRefusal("The update server redirected too many times.");
                    // A malformed Location ("//", "//a b") is a refusal, not an exception nobody reports.
                    if (response.Headers.Location is not { } location || !Uri.TryCreate(url, location, out var target)) throw new UpdateRefusal("The update server redirected to nowhere.");
                    if (target.Scheme != Uri.UriSchemeHttps) throw new UpdateRefusal("The update server redirected away from HTTPS, which is refused.");
                    if (sameHostOnly && !(string.Equals(target.Host, first.Host, StringComparison.OrdinalIgnoreCase) && target.Port == first.Port))
                        throw new UpdateRefusal("The update server redirected to another host, which is refused.");
                    url = target;
                    continue;
                }
                if (response.StatusCode != HttpStatusCode.OK) throw new UpdateRefusal($"The update server answered HTTP {(int)response.StatusCode}.");
                var declared = response.Content.Headers.ContentLength;
                if (declared is { } length && (length > limit || (expected is { } want && length != want))) throw new UpdateRefusal(expected is null ? "The update feed is larger than its limit." : "The download is not the size the update feed states.");
                await using var body = await response.Content.ReadAsStreamAsync(bounded.Token).ConfigureAwait(false);
                var buffer = new byte[81_920];
                long total = 0;
                int read;
                while ((read = await body.ReadAsync(buffer, bounded.Token).ConfigureAwait(false)) > 0)
                {
                    total += read;
                    if (total > limit) throw new UpdateRefusal(expected is null ? "The update feed is larger than its limit." : "The download is larger than the update feed states.");
                    take(buffer.AsMemory(0, read));
                }
                if (expected is { } exact && total != exact) throw new UpdateRefusal("The download ended before the size the update feed states.");
                return;
            }
        }
        catch (OperationCanceledException) when (!cancellation.IsCancellationRequested)
        {
            throw new UpdateRefusal("The update server did not answer in time.");
        }
        catch (HttpRequestException)
        {
            throw new UpdateRefusal("The update server could not be reached.");
        }
        catch (IOException)
        {
            throw new UpdateRefusal("The download was interrupted.");
        }
    }

    public static void RequireHttps(Uri url)
    {
        if (url.Scheme != Uri.UriSchemeHttps || !string.IsNullOrEmpty(url.UserInfo)) throw new UpdateRefusal("The update address is not an HTTPS address, which is refused.");
    }
}
