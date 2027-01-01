using System.Globalization;

namespace AgentQueue.Core.Shell;

/// <summary>
/// <c>AgentQueue.exe --quit [--wait-seconds N]</c>: what the installer and the uninstaller run before they replace or remove the app's files
/// while the app is in the tray (ADR 0015, "Quitting the app for an install or an uninstall"). It is a launch that never becomes the app and
/// shows nothing: it asks the running app, over the pipe a second launch already uses, to quit as its own Quit does (the helpers stop, running
/// jobs go on), waits for that app's process to end, and says in its exit status what happened.
/// <para>
/// Who may ask: the pipe admits only this user (<c>CurrentUserOnly</c>), and the running app answers a quit only when the process on the
/// other end is the very program it runs from (<see cref="IsThisProgram"/>). Any program of this user can run that program with
/// <c>--quit</c>, so this adds no privilege (such a program could end the app as it is); the check keeps another <i>copy</i> of the app, a
/// development build for one, from quitting this one. Nothing is ended by name or by force.
/// </para>
/// </summary>
public static class QuitCommand
{
    public const string WaitFlag = "--wait-seconds";

    /// <summary>The installer's own default for how long it waits for the app (<c>/WaitSeconds</c>).</summary>
    public static readonly TimeSpan DefaultWait = TimeSpan.FromSeconds(60);

    /// <summary>The least time a request is given, so <c>/WaitSeconds=0</c> still asks: connecting, sending and reading the answer need a moment.</summary>
    public static readonly TimeSpan MinimumWait = TimeSpan.FromSeconds(5);

    /// <summary>The time the command really uses: the one the person gave, but not less than <see cref="MinimumWait"/>. It is one bound for the answer and the app's end together.</summary>
    public static TimeSpan Bounded(TimeSpan wait) => wait < MinimumWait ? MinimumWait : wait;

    /// <summary>The largest wait the installer accepts for <c>/WaitSeconds</c>, a day.</summary>
    public const int MaxWaitSeconds = 86400;

    /// <summary>
    /// The exit status: the app is gone because it was asked, the request was not answered or was refused, the app answered and was still running when the
    /// time was over, or the command line was not one. The failures are far from 1 and 2, which an ordinary launch of an older build ends with for its own
    /// reasons (a refused option, a second launch), so the installer can tell "asked and refused" from "this build cannot be asked".
    /// </summary>
    public const int Gone = 0, NotReached = 10, StillRunning = 11, Usage = 12;

    /// <summary>
    /// The app was not running, or was already quitting when asked (the person had just chosen Quit): the request did not make it go, so an installer that
    /// stops afterwards has no reason to start it again.
    /// </summary>
    public const int AlreadyGone = 13;

    /// <summary>Whether this launch is the quit command, so it is handled before it can become the app.</summary>
    public static bool IsCommand(IReadOnlyList<string> args) => args.Count > 0 && args[0] == LaunchRequest.QuitFlag;

    /// <summary>Reads <c>--quit</c> alone or with <c>--wait-seconds</c> and a whole number of seconds from 0 to a day; <paramref name="refusal"/> says why it is not.</summary>
    public static bool TryParse(IReadOnlyList<string> args, out TimeSpan wait, out string refusal)
    {
        wait = DefaultWait;
        refusal = "";
        if (!IsCommand(args))
        {
            refusal = $"{LaunchRequest.QuitFlag} comes first.";
            return false;
        }
        if (args.Count == 1) return true;
        if (args.Count != 3 || args[1] != WaitFlag)
        {
            refusal = $"{LaunchRequest.QuitFlag} takes only {WaitFlag} and a number of seconds.";
            return false;
        }
        if (!int.TryParse(args[2], NumberStyles.None, CultureInfo.InvariantCulture, out var seconds) || seconds > MaxWaitSeconds)
        {
            refusal = $"{WaitFlag} is a whole number of seconds from 0 to {MaxWaitSeconds}.";
            return false;
        }
        wait = TimeSpan.FromSeconds(seconds);
        return true;
    }

    /// <summary>
    /// Whether <paramref name="requester"/>, the image of the process that sent a quit, is <paramref name="own"/>, the program the app runs from: the same
    /// file, compared as Windows does (full path, ignoring case). An unknown requester is not.
    /// </summary>
    public static bool IsThisProgram(string? requester, string? own)
    {
        if (string.IsNullOrWhiteSpace(requester) || string.IsNullOrWhiteSpace(own)) return false;
        try
        {
            return string.Equals(Path.GetFullPath(requester), Path.GetFullPath(own), StringComparison.OrdinalIgnoreCase);
        }
        catch (Exception error) when (error is ArgumentException or NotSupportedException or PathTooLongException)
        {
            return false;
        }
    }
}
