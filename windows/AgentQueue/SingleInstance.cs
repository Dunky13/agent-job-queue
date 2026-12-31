using System.IO.Pipes;
using System.Runtime.InteropServices;
using System.Security.Principal;
using System.Text;
using AgentQueue.Core.Shell;
using AgentQueue.Tray;

namespace AgentQueue;

/// <summary>
/// Keeps one app per user, across sessions, and carries a second launch's request to the running one (ADR 0015, "Single instance and reopen").
/// <list type="bullet">
/// <item><b>The lock</b> is an exclusively opened file in the user's own profile (<c>%LOCALAPPDATA%</c>), which no other user can create, hold or
/// squat, and which the system releases if the app dies. It is taken before the XAML runtime starts, so a second launch never loads it.</item>
/// <item><b>The request</b> goes over a named pipe that only this user can open (<see cref="PipeOptions.CurrentUserOnly"/>, named for the user's
/// SID). The running app creates the first pipe instance in the same breath as it takes the lock (and fails to start, visibly, if another program
/// already owns the name), always keeps one more instance waiting, answers once it has served the request, and says so in
/// words when it refuses one or is quitting, so the second launch ends with what happened and a message the person can read. What travels
/// is a <see cref="LaunchRequest"/> and nothing else: the running app parses it with the same method as a command line, which has no
/// fixture or capture option.</item>
/// <item><b>The foreground</b>: the second launch grants the running app the right to take it (<c>AllowSetForegroundWindow</c>), which only a
/// process that has it can give; Windows hands it to a launch the person started.</item>
/// </list>
/// A launch from another session of the same account cannot show a window there, so it says so and ends.
/// </summary>
internal static class SingleInstance
{
    private static ReadOnlySpan<byte> Terminator => "\n\n"u8;
    // With no buffer a write waits for a reader: a request longer than the server reads, and the refusal it is owed, would then wait for each other.
    private const int PipeBufferBytes = 4096;
    private const int SharingViolation = 0x20; // the low word of the HRESULT for ERROR_SHARING_VIOLATION
    private static readonly TimeSpan ConnectTimeout = TimeSpan.FromSeconds(10), ReplyTimeout = TimeSpan.FromSeconds(30), ReadTimeout = TimeSpan.FromSeconds(5);
    private static FileStream? held;
    private static readonly System.Collections.Concurrent.ConcurrentDictionary<NamedPipeServerStream, byte> Live = new(); // every instance made and not yet closed: waiting, or being served
    private static readonly CancellationTokenSource Stop = new();
    private static readonly TaskCompletionSource<Func<LaunchRequest, Task<LaunchReply>>> Ready = new(TaskCreationOptions.RunContinuationsAsynchronously);
    private static volatile bool quitting;

    private static string StateDirectory => Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "AgentQueue", "app");
    private static string LockPath => Path.Combine(StateDirectory, "instance.lock");
    private static string PipeName => "AgentQueue.Launch." + (WindowsIdentity.GetCurrent().User?.Value ?? throw new InvalidOperationException("Windows did not say who this user is."));

    [DllImport("kernel32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool GetNamedPipeServerProcessId(Microsoft.Win32.SafeHandles.SafePipeHandle pipe, out int processId);

    [DllImport("kernel32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool ProcessIdToSessionId(int processId, out int sessionId);

    [DllImport("kernel32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool GetNamedPipeClientProcessId(Microsoft.Win32.SafeHandles.SafePipeHandle pipe, out int processId);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern Microsoft.Win32.SafeHandles.SafeProcessHandle OpenProcess(uint access, [MarshalAs(UnmanagedType.Bool)] bool inheritHandle, int processId);

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool QueryFullProcessImageNameW(Microsoft.Win32.SafeHandles.SafeProcessHandle process, uint flags, char[] name, ref int size);

    private const uint ProcessQueryLimitedInformation = 0x1000;
    private static volatile Func<bool>? quitApp;

    /// <summary>
    /// True for the first app of this user, which then listens; false when another is running. Only a sharing violation means "held". The first pipe
    /// instance is made here, before XAML: it is the first of the name (<see cref="PipeOptions.FirstPipeInstance"/>), so a program that made the name
    /// before this app stops this app from starting, in words, and cannot sit between the app and a second launch.
    /// </summary>
    public static bool TryClaim()
    {
        Directory.CreateDirectory(StateDirectory);
        try
        {
            held = new FileStream(LockPath, FileMode.OpenOrCreate, FileAccess.ReadWrite, FileShare.None);
        }
        catch (IOException error) when ((error.HResult & 0xFFFF) == SharingViolation)
        {
            return false;
        }
        NamedPipeServerStream first;
        try
        {
            first = Track(NewInstance(first: true));
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            held.Dispose();
            held = null;
            throw new IOException("the pipe a second launch would use is already taken, by another program or by an Agent Queue that is still closing (" + error.Message + "). Agent Queue does not start without it, because a second launch could not reach this one. Wait a moment, or close that program, or sign out and in again, and start Agent Queue again.", error);
        }
        _ = Task.Run(() => AcceptAsync(first, Stop.Token));
        return true;
    }

    // Unlimited instances: a hand-held client or a slow start cannot take the only one. Only this user can open them (CurrentUserOnly), so a flood is this
    // user's own: shortcut: no cap on connections, a same-user client can hold instances for the 5 s read bound each; cap them if that ever matters.
    private static NamedPipeServerStream NewInstance(bool first) => new(
        PipeName, PipeDirection.InOut, NamedPipeServerStream.MaxAllowedServerInstances, PipeTransmissionMode.Byte,
        PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly | (first ? PipeOptions.FirstPipeInstance : PipeOptions.None), PipeBufferBytes, PipeBufferBytes);

    // An instance that is made after the app began to stop is closed at once, so none outlives the lock (Release closes the rest).
    private static NamedPipeServerStream Track(NamedPipeServerStream pipe)
    {
        Live[pipe] = 0;
        if (Stop.IsCancellationRequested)
        {
            Live.TryRemove(pipe, out _);
            pipe.Dispose();
            throw new OperationCanceledException();
        }
        return pipe;
    }

    /// <summary>The app is up: requests that came in while it started are served now, by <paramref name="serve"/> (on the thread it chooses).</summary>
    public static void AcceptRequests(Func<LaunchRequest, Task<LaunchReply>> serve) => Ready.TrySetResult(serve);

    /// <summary>From here on a request is answered "quitting": the helpers are stopping and no window will be shown again.</summary>
    public static void BeginQuitting() => quitting = true;

    /// <summary>What the app does when the installer or the uninstaller asks it to quit (<see cref="QuitCommand"/>): it returns whether the quit was started.</summary>
    public static void AcceptQuit(Func<bool> quit) => quitApp = quit;

    public static void Release()
    {
        Stop.Cancel();
        // Every instance, waiting or being served, is closed before the lock is let go: a launch that takes the lock then finds the name free, and
        // one that comes between sees the lock held. (A launch in the last instant before the process ends can still meet a name that is closing.)
        foreach (var pipe in Live.Keys) pipe.Dispose();
        held?.Dispose();
    }

    private static async Task AcceptAsync(NamedPipeServerStream first, CancellationToken token)
    {
        try { await ListenAsync(first, token); }
        catch (Exception) when (token.IsCancellationRequested) { /* the app is stopping */ }
        catch (Exception error) { Fault.Report(error); } // nothing here may end the listening unseen
    }

    // An instance waits at all times except the instant between a launch connecting and the next instance being made, in which a launch finds the
    // pipe busy and .NET's client waits for it. The next instance is made before the connected one is served, so a slow request holds no one back.
    private static async Task ListenAsync(NamedPipeServerStream current, CancellationToken token)
    {
        while (true)
        {
            var connected = true;
            try { await current.WaitForConnectionAsync(token); }
            catch (IOException) { connected = false; } // a launch that went away as it came
            token.ThrowIfCancellationRequested(); // the app is stopping: no new instance (Release has closed this one)
            NamedPipeServerStream next;
            try
            {
                next = Track(NewInstance(first: false));
            }
            catch (Exception error) when (error is IOException or UnauthorizedAccessException)
            {
                // Stopping the app for this would end the queue's window and helpers over a pipe: the app keeps running, says so, and a restart restores it.
                if (connected) _ = ServeAsync(current, token); else await Discard(current);
                _ = NativeMessage.Show("Agent Queue", "Agent Queue can no longer be reached by a second launch (" + error.Message + "). It keeps running. Quit it from the notification area and start it again to restore that.", NativeMessage.Warning);
                return;
            }
            if (connected) _ = ServeAsync(current, token); else await Discard(current);
            current = next;
        }
    }

    private static async Task Discard(NamedPipeServerStream pipe)
    {
        Live.TryRemove(pipe, out _);
        await pipe.DisposeAsync();
    }

    private static async Task ServeAsync(NamedPipeServerStream pipe, CancellationToken token)
    {
        try { await ReplyAsync(pipe, token); }
        catch (Exception error) when (error is OperationCanceledException or IOException or ObjectDisposedException)
        {
            // A launch that went away, or one that never finished its request, or the app stopping.
        }
        catch (Exception error) { Fault.Report(error); }
        finally { await Discard(pipe); }
    }

    private static async Task ReplyAsync(NamedPipeServerStream pipe, CancellationToken token)
    {
        using var reading = CancellationTokenSource.CreateLinkedTokenSource(token);
        reading.CancelAfter(ReadTimeout); // a client that never finishes its message
        // The request ends at a blank line (an argument has no newline), and is at most MaxWireBytes before it.
        var buffer = new byte[LaunchRequest.MaxWireBytes + Terminator.Length];
        var used = 0;
        int end;
        while ((end = buffer.AsSpan(0, used).IndexOf(Terminator)) < 0 && used < buffer.Length)
        {
            var read = await pipe.ReadAsync(buffer.AsMemory(used), reading.Token);
            if (read == 0) return; // a launch that only looked (another session's) or went away sends no request
            used += read;
        }
        LaunchReply reply;
        if (end < 0) reply = LaunchReply.Refused(LaunchReply.RefusedBy + "the request is longer than a request can be.");
        else if (quitting) reply = LaunchReply.Quitting;
        else if (!LaunchRequest.TryFromWire(Encoding.UTF8.GetString(buffer, 0, end), out var request, out var refusal)) reply = LaunchReply.Refused(LaunchReply.RefusedBy + refusal);
        else if (request.Quit) reply = await QuitOnRequestAsync(pipe, token);
        else reply = await (await Ready.Task.WaitAsync(token))(request);
        await pipe.WriteAsync(Encoding.UTF8.GetBytes(reply.ToWire()), token);
        // No wait for the client to read: closing this end leaves what was written readable (only DisconnectNamedPipe would drop it), and the client ends
        // its read at the close. Waiting would hold a thread and the handle for a client that never reads.
    }

    // A quit is for the program this app runs from and for no other copy of it. Any program of this user can run that program with --quit, so the
    // check adds no privilege (such a program could end the app as it is); it keeps a development build, say, from quitting the installed app.
    private static async Task<LaunchReply> QuitOnRequestAsync(NamedPipeServerStream pipe, CancellationToken token)
    {
        // Both images come from the same call, so a path reached through a junction or a drive made with subst reads the same on both sides.
        if (!GetNamedPipeClientProcessId(pipe.SafePipeHandle, out var clientId) || !QuitCommand.IsThisProgram(ImageOf(clientId), ImageOf(Environment.ProcessId)))
            return LaunchReply.Refused(LaunchReply.RefusedBy + "only the Agent Queue installed beside this one may ask it to quit.");
        await Ready.Task.WaitAsync(token); // the app is up: a quit asked of one that is still starting waits for it
        return quitApp is { } quit && quit() ? LaunchReply.Served : LaunchReply.Quitting;
    }

    // The program file of a process, as the system names it; null when Windows will not say.
    private static string? ImageOf(int id)
    {
        using var process = OpenProcess(ProcessQueryLimitedInformation, false, id);
        if (process.IsInvalid) return null;
        var name = new char[1024];
        var size = name.Length;
        return QueryFullProcessImageNameW(process, 0, name, ref size) ? new string(name, 0, size) : null;
    }

    /// <summary>Whether an app holds the lock now. Only a sharing violation means held, as in <see cref="TryClaim"/>; no lock file, or one that opens, is no app.</summary>
    public static bool IsRunning()
    {
        try
        {
            using var probe = new FileStream(LockPath, FileMode.Open, FileAccess.ReadWrite, FileShare.None);
            return false;
        }
        catch (Exception error) when (error is FileNotFoundException or DirectoryNotFoundException)
        {
            return false;
        }
        catch (Exception error) when (error is UnauthorizedAccessException || (error is IOException io && (io.HResult & 0xFFFF) == SharingViolation))
        {
            return true; // held, or a lock this user may not open: either way something else is there
        }
    }

    /// <summary>
    /// <c>AgentQueue.exe --quit</c> (<see cref="QuitCommand"/>): asks the running app to quit and waits, in <paramref name="wait"/> altogether, for its
    /// answer and for its process to end. Silent, whatever happens: the status is the answer.
    /// </summary>
    public static int RequestQuit(TimeSpan wait)
    {
        try
        {
            if (!IsRunning()) return QuitCommand.AlreadyGone;
            return RequestQuitAsync(wait).GetAwaiter().GetResult();
        }
        catch (Exception error) when (error is TimeoutException or OperationCanceledException or IOException or UnauthorizedAccessException or ArgumentException or InvalidOperationException or System.ComponentModel.Win32Exception)
        {
            // Held but not answering (the pipe is missing, another user's or elevated differently): not reached. An app that went away meanwhile is gone.
            return IsRunning() ? QuitCommand.NotReached : QuitCommand.AlreadyGone;
        }
    }

    // One bound for all of it: connecting, the answer and the app's process ending.
    private static async Task<int> RequestQuitAsync(TimeSpan wait)
    {
        var clock = System.Diagnostics.Stopwatch.StartNew();
        using var pipe = new NamedPipeClientStream(".", PipeName, PipeDirection.InOut, PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly);
        using var answering = new CancellationTokenSource(wait);
        try { await pipe.ConnectAsync(answering.Token); }
        catch (OperationCanceledException) { throw new TimeoutException(); }
        if (!GetNamedPipeServerProcessId(pipe.SafePipeHandle, out var runningId)) throw new IOException("Windows did not say which process answers.");
        // The process is opened before the request, so its end is seen even when the id is reused a moment later.
        using var running = System.Diagnostics.Process.GetProcessById(runningId);
        _ = running.SafeHandle;
        await pipe.WriteAsync(Encoding.UTF8.GetBytes(new LaunchRequest(null, false, false, false, Quit: true).ToWire() + "\n\n"), answering.Token);
        using var answer = new MemoryStream();
        await pipe.CopyToAsync(answer, answering.Token);
        var reply = answer.Length == 0 ? null : LaunchReply.FromWire(Encoding.UTF8.GetString(answer.GetBuffer(), 0, (int)answer.Length));
        // No reply at all is a quit that closed the pipe before it was answered (nothing to stop); what counts is that the process ends.
        if (reply is { Outcome: LaunchReply.Kind.Refused }) return QuitCommand.NotReached;
        var left = wait - clock.Elapsed;
        if (left <= TimeSpan.Zero || !running.WaitForExit(left)) return QuitCommand.StillRunning;
        // An app that was already quitting is gone, but not because of this request.
        return reply is { Outcome: LaunchReply.Kind.Quitting } ? QuitCommand.AlreadyGone : QuitCommand.Gone;
    }

    /// <summary>
    /// What a launch that finds the lock held does: sends its request to the running app and ends with the answer. Returns null when the running
    /// app went away meanwhile and this launch should try to become the app.
    /// </summary>
    public static int? Forward(IReadOnlyList<string> args)
    {
        if (!LaunchRequest.TryParse(args, out var request, out var refusal))
        {
            _ = NativeMessage.Show("Agent Queue", "Agent Queue is already running. " + refusal);
            return 2;
        }
        // A sign-in launch finding the app running has nothing to show or to wake: the person did not ask for the window.
        if (!request.WantsWindow) return 0;
        (int Status, string? Message, uint Icon) outcome;
        try
        {
            outcome = ForwardAsync(request).GetAwaiter().GetResult();
        }
        catch (TimeoutException)
        {
            return null;
        }
        catch (OperationCanceledException)
        {
            outcome = (1, $"Agent Queue is already running but did not answer within {ReplyTimeout.TotalSeconds:0} seconds. Quit it from the notification area and start it again.", NativeMessage.Error);
        }
        catch (UnauthorizedAccessException)
        {
            // CurrentUserOnly admits the token's owner, which is the Administrators group for an elevated app, so an elevated and a normal launch are not the same
            // user to it; a pipe that belongs to another program is refused the same way. Which one it is cannot be told from here.
            outcome = (1, "Agent Queue is already running, but this launch is not allowed to reach it. Either one of them was started as administrator and the other was not (start both the same way, or quit the other first), or the pipe belongs to another program.", NativeMessage.Error);
        }
        catch (IOException error)
        {
            outcome = (1, "Agent Queue is already running, but this launch could not reach it to show its window: " + error.Message, NativeMessage.Error);
        }
        // The pipe is closed before the person is told: a message box can stay up for as long as they like.
        if (outcome.Message is not null) _ = NativeMessage.Show("Agent Queue", outcome.Message, outcome.Icon);
        return outcome.Status;
    }

    private static async Task<(int Status, string? Message, uint Icon)> ForwardAsync(LaunchRequest request)
    {
        using var pipe = new NamedPipeClientStream(".", PipeName, PipeDirection.InOut, PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly);
        using var connecting = new CancellationTokenSource(ConnectTimeout);
        try { await pipe.ConnectAsync(connecting.Token); }
        catch (OperationCanceledException) { throw new TimeoutException(); }
        if (!GetNamedPipeServerProcessId(pipe.SafePipeHandle, out var runningId) || !ProcessIdToSessionId(runningId, out var session))
            throw new IOException("Windows did not say which process answers.");
        if (session != System.Diagnostics.Process.GetCurrentProcess().SessionId)
            return (1, "Agent Queue is already running for this Windows account in another sign-in session. Use it there, or sign out of that session to start it here.", NativeMessage.Information);
        _ = NativeMethods.AllowSetForegroundWindow(runningId); // only the running app, not every process
        using var waiting = new CancellationTokenSource(ReplyTimeout);
        await pipe.WriteAsync(Encoding.UTF8.GetBytes(request.ToWire() + "\n\n"), waiting.Token);
        // The app ends its answer by closing the pipe.
        using var answer = new MemoryStream();
        await pipe.CopyToAsync(answer, waiting.Token);
        var reply = answer.Length == 0 ? null : LaunchReply.FromWire(Encoding.UTF8.GetString(answer.GetBuffer(), 0, (int)answer.Length));
        return reply switch
        {
            null => (1, "Agent Queue ended before it answered this launch. Start it again.", NativeMessage.Error),
            { Outcome: LaunchReply.Kind.Served } => (0, null, 0),
            { Outcome: LaunchReply.Kind.Quitting } => (1, reply.Text, NativeMessage.Information),
            _ => (2, reply.Text, NativeMessage.Error),
        };
    }
}
