using System.Globalization;
using System.Text.RegularExpressions;

namespace AgentQueue.Core.Updates;

/// <summary>What this app was built as: the version and build it reports, whether it was published, and what it trusts to update itself.</summary>
/// <param name="Version">The release version ("0.1.0"), or null for a build that does not know it.</param>
/// <param name="Build">The build number; 0 is an untracked build.</param>
/// <param name="Published">True only for a build the distribution workflow numbered as a release; a local or pull-request build is not.</param>
/// <param name="PublicKey">The base64 Ed25519 key the update feed and installers must verify against; null or empty means none is built in.</param>
/// <param name="FeedUrl">The HTTPS address of <c>appcast-windows.xml</c>.</param>
/// <param name="Signer">The Authenticode subject the installer must be signed by; null means no certificate is configured and the signature is not required.</param>
public sealed record UpdateBuild(string? Version, int Build, bool Published, string? PublicKey, string FeedUrl, string? Signer)
{
    public const string ProductionFeed = "https://dunky13.github.io/agent-job-queue/appcast-windows.xml";
    public const string ReleasesPage = "https://github.com/Dunky13/agent-job-queue/releases";

    /// <summary>The Ed25519 public key as bytes, or null if none is built in or it is not a 32-byte key.</summary>
    public byte[]? KeyBytes
    {
        get
        {
            if (string.IsNullOrWhiteSpace(PublicKey)) return null;
            try
            {
                var bytes = Convert.FromBase64String(PublicKey.Trim());
                return bytes.Length == 32 ? bytes : null;
            }
            catch (FormatException)
            {
                return null;
            }
        }
    }
}

/// <summary>Decides when the updater may act, apart from the updater (the Mac's <c>QueueUpdatePolicy</c>).</summary>
public static class UpdatePolicy
{
    /// <summary>
    /// Null means this running app may check for and install updates. Only a published build with a signing key built in updates: a local, pull-request or
    /// test-hook build never does, and a published build without its key says so instead of contacting a feed it could not verify.
    /// </summary>
    public static string? UnavailableReason(UpdateBuild build, bool testHooks)
    {
        if (testHooks) return UpdateWords.TestBuild;
        if (build.Build < 1 || !build.Published) return UpdateWords.UntrackedReason;
        if (build.KeyBytes is null) return UpdateWords.NoKey;
        if (!build.FeedUrl.StartsWith("https://", StringComparison.Ordinal) || !Uri.TryCreate(build.FeedUrl, UriKind.Absolute, out _)) return UpdateWords.NotHttps;
        return null;
    }
}

/// <summary>A newer build the verified feed names.</summary>
/// <param name="Version">The short version string.</param>
/// <param name="Build">The build number, strictly larger than the running build.</param>
/// <param name="Notes">The feed's description, as text: never rendered as markup.</param>
/// <param name="ReleaseUrl">The release page of that build, on this repository's releases.</param>
/// <param name="DownloadUrl">The HTTPS address of the installer.</param>
/// <param name="Length">The installer's size in bytes, which the download must match exactly.</param>
/// <param name="Signature">The installer's Ed25519 signature, base64.</param>
public sealed record UpdateOffer(string Version, int Build, string Notes, string ReleaseUrl, string DownloadUrl, long Length, string Signature);

/// <summary>What a check found. <see cref="Reason"/> is the sentence for a failure; nothing is guessed from a feed that could not be believed.</summary>
public sealed record UpdateCheck(UpdateCheckKind Kind, UpdateOffer? Offer = null, string? Reason = null)
{
    public static UpdateCheck Current => new(UpdateCheckKind.Current);
    public static UpdateCheck Newer(UpdateOffer offer) => new(UpdateCheckKind.Available, offer);
    public static UpdateCheck Failed(string reason) => new(UpdateCheckKind.Failed, null, reason);
}

public enum UpdateCheckKind { Current, Available, Failed }

/// <summary>How far a download is. A length is always known: the feed states it and the download must match it.</summary>
public readonly record struct UpdateProgress(long Received, long Total)
{
    public double Share => Total <= 0 ? 0 : Math.Min(1, (double)Received / Total);
}

/// <summary>The one parser of the strings the updater takes from its own metadata and the feed.</summary>
public static partial class UpdateFormats
{
    [GeneratedRegex("^[0-9A-Za-z][0-9A-Za-z.+-]{0,63}$")]
    private static partial Regex VersionPattern();

    [GeneratedRegex("^https://github\\.com/Dunky13/agent-job-queue/releases/tag/build-([1-9][0-9]{0,8})-[0-9a-f]{7}$")]
    private static partial Regex ReleasePage();

    [GeneratedRegex("^[A-Za-z0-9+/]{86}==$")]
    private static partial Regex SignaturePattern();

    public static bool IsVersion(string? text) => text is not null && VersionPattern().IsMatch(text);

    /// <summary>The build number a release page names, or 0 if the address is not one of this repository's release pages.</summary>
    public static int ReleaseBuild(string? url) =>
        url is not null && ReleasePage().Match(url) is { Success: true } match && int.TryParse(match.Groups[1].Value, NumberStyles.None, CultureInfo.InvariantCulture, out var build) ? build : 0;

    public static bool IsSignature(string? text) => text is not null && SignaturePattern().IsMatch(text);

    /// <summary>A canonical positive build number ("7", never "07" or "+7").</summary>
    public static bool TryBuild(string? text, out int build) =>
        int.TryParse(text, NumberStyles.None, CultureInfo.InvariantCulture, out build) && build >= 1 && build <= 999_999_999 && build.ToString(CultureInfo.InvariantCulture) == text;
}
