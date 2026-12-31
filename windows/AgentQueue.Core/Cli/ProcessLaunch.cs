namespace AgentQueue.Core.Cli;

/// <summary>
/// One lock for every place this app starts a process that inherits handles (<c>Process.Start</c> with <c>UseShellExecute</c> off creates the child with inheritance
/// on). While Ask agent makes the pipes of a harness, their ends for the harness are inheritable; a launch from another thread in that moment would hand them on to a
/// child that has nothing to do with it, and the harness's answer would not end until that child did. The .NET runtime guards the same race with a lock of its own that
/// no other code can take, so the launches of this app take this one: Ask agent holds it from making the pipes to closing its copies of the child's ends.
/// </summary>
public static class ProcessLaunch
{
    public static object Gate { get; } = new();
}
