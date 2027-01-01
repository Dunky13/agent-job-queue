namespace AgentQueue.Core.Shell;

/// <summary>
/// What a launch asks of the app, as the Mac's <c>--open-window</c> and <c>--setup</c> do and the Linux port's
/// <c>Request</c>: nothing (<c>--background</c>, the sign-in entry), the window, one page, or the setup window. It is the only thing a
/// second launch sends to the running app. Every other option of the command line (fixtures, captures, proofs) configures the process
/// that starts the app, so <see cref="TryParse"/> has no case for them and refuses them: the running app parses what it is sent with
/// this same method, which is why a forwarded request can never make it read a fixture or write a file.
/// </summary>
public sealed record LaunchRequest(string? Page, bool Setup, bool OpenWindow, bool Background, bool Quit = false)
{
    // Page is the destination's id; a person types its title ("Phone access"), exactly as on the Linux port (same words, same case-sensitive match).
    public const string BackgroundFlag = LoginItem.Background, PageFlag = "--page", SetupFlag = "--setup", OpenWindowFlag = "--open-window";

    /// <summary>
    /// Asks the running app to quit as its own Quit does, which the installer and the uninstaller need before they replace or remove its files
    /// (<see cref="QuitCommand"/>). Alone: it takes no page and no window. The running app answers it only for the copy installed beside it.
    /// </summary>
    public const string QuitFlag = "--quit";

    /// <summary>The most a request takes on the wire; a longer one is not a request.</summary>
    public const int MaxWireBytes = 512;

    /// <summary>
    /// Whether a window is asked for. A sign-in launch (<c>--background</c> alone) asks for none, and a launch that names a page, the setup
    /// window or <c>--open-window</c> does, with or without <c>--background</c>.
    /// </summary>
    public bool WantsWindow => !Quit && (!Background || OpenWindow || Setup || Page is not null);

    /// <summary>Reads the request in a command line; <paramref name="refusal"/> says why it is not one, in a sentence for the person who typed it.</summary>
    public static bool TryParse(IReadOnlyList<string> args, out LaunchRequest request, out string refusal)
    {
        string? page = null;
        bool setup = false, open = false, background = false, quit = false;
        request = new LaunchRequest(null, false, false, false);
        refusal = "";
        for (var i = 0; i < args.Count; i++)
        {
            switch (args[i])
            {
                case BackgroundFlag: background = true; break;
                case OpenWindowFlag: open = true; break;
                case SetupFlag: setup = true; break;
                case QuitFlag: quit = true; break;
                case PageFlag:
                    if (page is not null) { refusal = "--page is given twice."; return false; }
                    if (++i >= args.Count) { refusal = "--page needs a value."; return false; }
                    if (!TryPageId(args[i], out var id)) { refusal = $"{PageFlag} {args[i]} is not a page: {string.Join(", ", AppDestination.All.Select(d => d.Title))}."; return false; }
                    page = id;
                    break;
                default:
                    refusal = $"{args[i]} is not an option Agent Queue takes here ({PageFlag}, {SetupFlag}, {OpenWindowFlag}, {BackgroundFlag} and {QuitFlag}).";
                    return false;
            }
        }
        if (setup && page is not null)
        {
            refusal = $"{SetupFlag} and {PageFlag} ask for different windows.";
            return false;
        }
        if (quit && (setup || open || background || page is not null))
        {
            refusal = $"{QuitFlag} is asked alone.";
            return false;
        }
        request = new LaunchRequest(page, setup, open, background, quit);
        return true;
    }

    /// <summary>The argument Windows gives an unpackaged app that a notification starts (Windows App SDK: <c>----AppNotificationActivated:</c>, with nothing of the app's after it).</summary>
    public const string NotificationActivation = "----AppNotificationActivated:";

    /// <summary>
    /// A launch that a notification of this app started, which is only ever about updates, is the request for the About and updates page, whether the app is running (the launch
    /// forwards it) or is not (it opens on the page). Only that one argument alone is taken for it: mixed with any other, it is left as it is and refused as an option this app does
    /// not take, and nothing else is ever translated.
    /// </summary>
    public static IReadOnlyList<string> FromActivation(IReadOnlyList<string> args) =>
        args is [{ } only] && only.StartsWith(NotificationActivation, StringComparison.Ordinal) && only.Length <= NotificationActivation.Length + 64 && only.All(c => c is > ' ' and < '\u007f')
            ? [PageFlag, UpdatesPageTitle]
            : args;

    public const string UpdatesPageTitle = "About and updates";

    /// <summary>The id of the page with this title, as a person types it.</summary>
    public static bool TryPageId(string title, out string id)
    {
        id = AppDestination.All.FirstOrDefault(d => d.Title == title)?.Id ?? "";
        return id.Length > 0;
    }

    /// <summary>The first line of a request on the wire. A plain launch has no arguments, and a pipe cannot carry an empty message.</summary>
    public const string WireVersion = "v1";

    /// <summary>The request as the arguments it came from, one per line after the version, which <see cref="TryFromWire"/> reads back.</summary>
    public string ToWire()
    {
        var lines = new List<string> { WireVersion };
        if (Quit) lines.Add(QuitFlag);
        if (Background) lines.Add(BackgroundFlag);
        if (OpenWindow) lines.Add(OpenWindowFlag);
        if (Setup) lines.Add(SetupFlag);
        if (Page is not null) lines.AddRange([PageFlag, AppDestination.All.First(d => d.Id == Page).Title]);
        return string.Join('\n', lines);
    }

    public static bool TryFromWire(string wire, out LaunchRequest request, out string refusal)
    {
        var lines = wire.Split('\n');
        if (lines[0] != WireVersion)
        {
            request = new LaunchRequest(null, false, false, false);
            refusal = "this is not a request an Agent Queue sends.";
            return false;
        }
        return TryParse(lines[1..], out request, out refusal);
    }
}

/// <summary>What the running app answers a forwarded request, so the second launch can say it in words and end with the right status.</summary>
public sealed record LaunchReply(LaunchReply.Kind Outcome, string Text)
{
    public enum Kind { Served, Refused, Quitting }

    public static LaunchReply Served { get; } = new(Kind.Served, "");

    /// <summary>The app is stopping its helpers: it cannot show a window again, and a launch now would start a second app beside it.</summary>
    public static LaunchReply Quitting { get; } = new(Kind.Quitting, "Agent Queue is quitting. Start it again once it has stopped.");

    public static LaunchReply Refused(string why) => new(Kind.Refused, why);

    /// <summary>How the running app words a refusal: the Linux port's sentence ("the running app refused this launch: ..."), capitalized for a message box.</summary>
    public const string RefusedBy = "The running app refused this launch: ";

    public string ToWire() => $"{Outcome}\n{Text}";

    public static LaunchReply? FromWire(string wire)
    {
        var split = wire.IndexOf('\n');
        if (split < 0) return null;
        // Only the three names, not the numbers an enumeration parser would take.
        var outcome = wire[..split] switch { nameof(Kind.Served) => Kind.Served, nameof(Kind.Refused) => Kind.Refused, nameof(Kind.Quitting) => Kind.Quitting, _ => (Kind?)null };
        return outcome is { } kind ? new LaunchReply(kind, wire[(split + 1)..]) : null;
    }
}
