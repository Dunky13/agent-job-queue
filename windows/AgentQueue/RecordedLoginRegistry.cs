#if TEST_HOOKS
using AgentQueue.Core.Shell;

namespace AgentQueue;

/// <summary>
/// A registry that lives in memory, for the captures and the launch check (<c>--login-fixture</c>): each recorded state is what the real
/// registry holds in it, so the page's words and its switch can be seen and proved on a runner whose own Run key must never be read or
/// written. A change the page makes is kept, so turning the switch off and on can be followed.
/// </summary>
internal sealed class RecordedLoginRegistry : ILoginRegistry
{
    private const string Other = @"C:\Other place\AgentQueue.exe";
    private string? run;
    private byte[]? approval;

    public RecordedLoginRegistry(string state, string executable)
    {
        var folder = executable[..executable.LastIndexOfAny(['\\', '/'])];
        var command = $"\"{executable}\" {LoginItem.Background}";
        Unreadable = state == "unreadable";
        InstalledAt = state == "notInstalled" ? null : folder;
        Current = this;
        run = state switch
        {
            "enabled" or "turnedOff" => command,
            "different" => $"\"{Other}\"",
            _ => null,
        };
        // The user's off switch in Startup apps: the first byte odd, then the time of the change.
        approval = state == "turnedOff" ? [3, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0] : null;
    }

    /// <summary>The registry of this run, for the launch check's proof to change what another tool would.</summary>
    public static RecordedLoginRegistry? Current { get; private set; }

    /// <summary>Whether the registry cannot be read, as when access to the key is denied.</summary>
    public bool Unreadable { get; set; }

    /// <summary>Where the installer says it put the app; null when this machine has no installation.</summary>
    public string? InstalledAt { get; set; }

    /// <summary>What a change wrote, for the launch check.</summary>
    public List<string> Writes { get; } = [];

    /// <summary>Whether the next write fails, as a registry that refuses it does.</summary>
    public bool FailNextWrite { get; set; }

    /// <summary>A read that has the answer from when it started but does not return it yet (one read), and a write that waits to be released: the launch check holds them to prove what the page does meanwhile. They block the thread the page runs them on, never the page.</summary>
    public TaskCompletionSource? HoldRead { get; set; }

    /// <summary>Completed when a read is held: the proof waits for it before it does anything else, so the read it meant to hold is the one that is.</summary>
    public TaskCompletionSource? ReadHeld { get; set; }

    public TaskCompletionSource? HoldWrite { get; set; }

    /// <summary>How many times the Run value was read.</summary>
    public int Reads { get; private set; }

    public string? ReadRun(string name)
    {
        Reads++;
        if (Unreadable) throw new LoginItemException("Access to the registry key is denied.");
        var answer = run;
        if (HoldRead is { } held)
        {
            HoldRead = null;
            ReadHeld?.TrySetResult();
            held.Task.Wait();
        }
        return answer;
    }

    public void WriteRun(string name, string command)
    {
        if (HoldWrite is { } held)
        {
            HoldWrite = null;
            held.Task.Wait();
        }
        if (FailNextWrite)
        {
            FailNextWrite = false;
            throw new LoginItemException("Access to the registry key is denied.");
        }
        Writes.Add("write " + command);
        run = command;
    }

    public void DeleteRun(string name)
    {
        if (FailNextWrite)
        {
            FailNextWrite = false;
            throw new LoginItemException("Access to the registry key is denied.");
        }
        Writes.Add("delete");
        run = null;
    }

    public byte[]? ReadApproval(string name) => approval;

    public string? InstallLocation() => InstalledAt;

    /// <summary>Another tool or Task Manager's Startup apps tab changing the entry while the app runs.</summary>
    public void ChangedElsewhere(string? command, byte[]? approved)
    {
        run = command;
        approval = approved;
    }
}
#endif
