using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

/// <summary>
/// The words of Settings > Phone access, as the Mac writes them (<c>RemoteAccessSettings</c> in <c>RemoteAccess.swift</c>). <c>native/tests/fixtures/ui-copy.json</c>
/// (<c>phonePage</c>) is the shared record, and the tests compare these against it. Go decides whether phone access is on and serving, the address, the
/// certificate, what Windows Firewall was found to be and every refusal (ADR 0014); the page shows what Go says. A constant here is the Mac's sentence unless
/// it sits under "Windows only", which are pending owner review (the handoff lists them).
/// </summary>
public static class PhoneWords
{
    public const string Access = "Remote access", Allow = "Allow phone access";
    public const string Applying = "Applying settings…", Loading = "Loading status…", Unavailable = "Status unavailable";
    public const string Attention = "Needs attention", Running = "Available over HTTPS on your home LAN", Waiting = "Enabled, waiting for the HTTPS service", Off = "Off";
    public const string SetPassword = "Set a password below to enable access. Remote access starts turned off.";
    public const string Enabled = "Remote access enabled.", Disabled = "Remote access disabled. Local jobs continue running.";
    public const string SavedEnabled = "Password saved and remote access enabled.", Updated = "Remote access password updated.";
    public const string SignIn = "Phone sign-in", Username = "Username", NewPassword = "New password", Hint = "At least 4 characters", NoSpecial = "No special characters required.";
    public const string Update = "Update password", SaveEnable = "Save password and enable";
    public const string Connect = "Connect from your phone", NoAddress = "The phone address appears after setup.";
    public const string CopyAddress = "Copy address", Copied = "Copied", Open = "Open";
    public const string Vpn = "Your existing VPN must route to the home LAN. Use the same address while connected to that VPN.";

    /// <summary>The Mac's four steps: the title and what it explains. The first is the Mac's in Windows' words (<see cref="FirstStep"/>).</summary>
    public static readonly IReadOnlyList<(string Title, string Explanation)> MacSteps =
    [
        ("Transfer the certificate to your phone", "Send public root.crt to Android over USB or your preferred file transfer, or to iPhone with AirDrop or Files. Use Share certificate or Show in Finder below."),
        ("On Android, install it as a CA certificate", "Go to Settings > Security & privacy > More security settings > Encryption & credentials > Install a certificate > CA certificate. Select root.crt and confirm your PIN. Labels vary by device; search Settings for CA certificate. Choose CA certificate for HTTPS."),
        ("On iPhone, install and trust the profile", "Open root.crt from AirDrop or Files. Install the downloaded profile under Settings > General > VPN & Device Management, then turn on full trust for it under Settings > General > About > Certificate Trust Settings."),
        ("Open the address and sign in", "Open the address above in Chrome, Safari or your browser. Sign in as agent with your saved password."),
    ];

    // Windows only. The Mac sends the certificate with a share sheet, shows it in Finder and has AirDrop; Windows shows it in File Explorer, and a
    // PC cannot AirDrop. A Windows phone-access switch also has a thing the Mac's does not: Windows Firewall needs one approval.
    public const string ShowInExplorer = "Show in Explorer";
    public const string FirstStep = "Send the public root.crt to your phone over USB or your preferred file transfer. Use Show in Explorer below to find it.";
    public const string FirewallTitle = "Windows Firewall";
    public const string AdministratorNote = "Turning this on asks Windows for administrator approval once, so phones on your private network can reach it.";
    public const string Unexpected = RemoteStatus.Unexpected;
    public const string CopyFailed = "Cannot copy the address: {}", RevealFailed = "Cannot show the certificate: {}", OpenFailed = "Cannot open the address: {}";

    public static (string Title, string Explanation) Step(int index) => index == 0 ? (MacSteps[0].Title, FirstStep) : MacSteps[index];

    /// <summary>What the page says of a failure: Go's and the system's words as they are, and for an answer this app does not understand its own sentence.</summary>
    public static string Failure(Exception failure) => failure is ContractException ? Unexpected : failure.Message;

    /// <summary>The word beside the switch and its tone: the Mac's <c>statusLabel</c> and <c>statusColor</c>.</summary>
    public static (string Word, Tone Tone) StateWord(PhoneSession session)
    {
        var status = session.Status;
        var word = session.EffectiveError is not null ? Attention
            : session.Busy == PhoneBusy.Changing ? Applying
            : status is null ? (session.Busy == PhoneBusy.Reading ? Loading : Unavailable)
            : status.Running ? Running
            : status.Enabled ? Waiting
            : Off;
        var tone = session.EffectiveError is not null ? Tone.Caution : status is { Running: true } ? Tone.Positive : status is { Enabled: true } ? Tone.Caution : Tone.Neutral;
        return (word, tone);
    }

    /// <summary>Whether the page shows Go's firewall sentence as a warning: access is on and the rule is not known to be right. Off, or unlooked at, it is only said on Permissions.</summary>
    public static bool FirewallNeedsAttention(RemoteStatus? status) => status is { Enabled: true, FirewallRule: { State: not FirewallRuleState.Allowed } };
}
