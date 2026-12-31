namespace AgentQueue.Core.Shell;

/// <summary>
/// The Queue page's notices, Windows only: the Mac shows the last change's sentence in its footer and clears it after five seconds
/// (<c>QueueFooter</c> in <c>native/Queue/QueueSection.swift</c>), where Windows shows a closable bar.
/// </summary>
public static class NoticeWords
{
    /// <summary>How long a change's sentence stays, as on the Mac.</summary>
    public static readonly TimeSpan Lifetime = TimeSpan.FromSeconds(5);

    /// <summary>
    /// A close button named for what it dismisses: the window's own close button is "Close" to a screen reader, and two buttons must not share it.
    /// </summary>
    public const string DismissNotice = "Dismiss message", DismissOverflowHint = "Dismiss the notification area hint";
}
