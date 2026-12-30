using System.Text.Json.Serialization;

namespace AgentQueue.Core.Contract;

// What `agent-remote status|enable|disable|configure` prints on success (`statusDocument` in internal/remote, pinned by TestStatusContractGolden
// and TestStatusContractGoldenWindows) and on failure (`failureDocument`). Go decides all of it (ADR 0014): whether phone access is on and serving,
// the address and the certificate, and on Windows what Windows Firewall was found to be. The page shows the answer; it never finds an address,
// makes a certificate or touches the firewall. Read as strictly as the other statuses: a member the contract does not name is an error, a required
// member must be present, and an answer that cannot be true is refused.

/// <summary>The limits the service enforces on sign-in attempts. The page shows none of it; it is declared so that a member Go adds or renames is an error, not skipped.</summary>
public sealed class AuthAdmission
{
    [JsonPropertyName("max_concurrent")] public required int MaxConcurrent { get; init; }
    [JsonPropertyName("requests_per_second")] public required double RequestsPerSecond { get; init; }
    [JsonPropertyName("burst")] public required int Burst { get; init; }
    [JsonPropertyName("max_peers")] public required int MaxPeers { get; init; }
    [JsonPropertyName("peer_ttl_seconds")] public required int PeerTtlSeconds { get; init; }
}

/// <summary>A host firewall that will probably block the phone, and what its owner can run. Go says it on Linux only and never on Windows: it is declared for the shape, and an answer that has one is refused.</summary>
public sealed class FirewallAdvice
{
    public required string Message { get; init; }
    public required List<string> Commands { get; init; }
}

/// <summary>Whether Windows Firewall has the rule phone access needs: allowed, missing, changed (ours by name but not as made), blocked by something else in the firewall, or not readable.</summary>
public enum FirewallRuleState { Allowed, Missing, Changed, Blocked, Unreadable }

/// <summary>The rule as Go last looked at it for the port in use, with the sentence Go wrote for it.</summary>
public sealed class FirewallRuleStatus
{
    public required FirewallRuleState State { get; init; }
    public required string Message { get; init; }
}

/// <summary>Go's answer to <c>agent-remote status</c>, <c>enable</c>, <c>disable</c> and <c>configure</c>.</summary>
public sealed class RemoteStatus
{
    /// <summary>Said by the page when it cannot believe an answer, whatever the shape check found.</summary>
    public const string Unexpected = "Phone access returned an answer this app does not understand.";

    public required AuthAdmission AuthAdmission { get; init; }
    public required string CertificatePath { get; init; }
    public required bool Configured { get; init; }
    public required bool Enabled { get; init; }
    public required string? Error { get; init; }
    public required FirewallAdvice? Firewall { get; init; }

    /// <summary>Null until Go has looked at the rule for the port in use (enabling and <c>status --check-firewall</c> look).</summary>
    public required FirewallRuleStatus? FirewallRule { get; init; }
    public required int Port { get; init; }
    public required bool Running { get; init; }
    public required string Url { get; init; }
    public required string Username { get; init; }

    /// <summary>Whether the address is set up: Go gives none before a password is saved.</summary>
    public bool HasAddress => Url.Length > 0;

    public static RemoteStatus Parse(string raw)
    {
        var status = StrictJson.Parse<RemoteStatus>(raw, "phone access status");
        return status.Believable() ? status : throw new ContractException(Unexpected);
    }

    private static bool Plain(string? text, int limit) => !string.IsNullOrEmpty(text) && text.Length <= limit && !text.Any(char.IsControl);

    // An answer that cannot be true is a break of the contract: serving while off, on with no password, an address before there is any setup or one that
    // is not this service's, or text that is not text. The address must be the service's own: its port, the root path, and no account, query or
    // fragment that could lead somewhere else.
    private bool Believable()
    {
        var addressFits = Url.Length == 0
            ? !Configured
            : Configured && Plain(Url, 300) && !Url.Any(char.IsWhiteSpace) && Uri.TryCreate(Url, UriKind.Absolute, out var uri)
                && uri.Scheme == Uri.UriSchemeHttps && uri.Host.Length > 0 && !uri.IsDefaultPort && uri.Port == Port
                && uri.AbsolutePath == "/" && uri.UserInfo.Length == 0 && uri.Query.Length == 0 && uri.Fragment.Length == 0 && Url.EndsWith('/') && !Url.Contains('#') && !Url.Contains('?');
        return Port is >= 1024 and <= 65535
            && (!Running || Enabled)
            && (!Enabled || Configured)
            && addressFits
            && Plain(Username, 64)
            && (CertificatePath.Length == 0 || (Plain(CertificatePath, 4096) && DrivePath(CertificatePath)))
            && (Error is null || Plain(Error, 4000))
            // Go's Windows never sends Linux's advice, and has nothing to say about a rule before a password is saved.
            && Firewall is null
            && (FirewallRule is null || (Configured && Plain(FirewallRule.Message, 400)));
    }

    // A full path on a drive (what Go gives a Windows account: its Known Folder), never a relative one or another scheme.
    private static bool DrivePath(string path) => path.Length > 3 && char.IsAsciiLetter(path[0]) && path[1] == ':' && path[2] == '\\';
}
