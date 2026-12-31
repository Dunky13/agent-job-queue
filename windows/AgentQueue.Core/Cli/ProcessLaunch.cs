namespace AgentQueue.Core.Cli;

/// <summary>
/// One gate for every place this app starts a process that inherits handles (<c>Process.Start</c> with <c>UseShellExecute</c> off creates the child with inheritance on).
/// While Ask agent makes the pipes of a harness, their ends for the harness are inheritable; a launch from another thread in that moment would hand them on to a child that
/// has nothing to do with it, and the harness's answer would not end until that child did. The .NET runtime guards the same race with a lock of its own that no other
/// code can take, so the launches of this app take this one.
/// <list type="bullet">
/// <item>It is held only from the making of the inheritable handles to the closing of this app's copies of the child's ends.</item>
/// <item>A caller that may be on the window's thread never waits for it there: <c>ProcessRunner</c> waits for it asynchronously under its own deadline and starts on the thread pool.</item>
/// <item>The supervisor waits for it before it takes its own lock and never inside it, bounded, and ended by a stop, so the window's thread (which takes that lock for the supervisor's properties, Retry and Quit) never waits for another launch; a harness's start waits under Stop.</item>
/// <item>Explorer's "show in folder" starts through the shell, which never inherits a handle, and takes no part in it.</item>
/// </list>
/// </summary>
public static class ProcessLaunch
{
    public static SemaphoreSlim Gate { get; } = new(1, 1);
}
