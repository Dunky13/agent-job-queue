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
    private static NamedPipeServerStream? listening; // the instance that waits for the next launch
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
            first = NewInstance(first: true);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            held.Dispose();
            held = null;
            throw new IOException("another program already made the pipe a second launch would use (" + error.Message + "). Agent Queue does not start without it, because a second launch could not reach this one. Close that program, or sign out and in again, and start Agent Queue again.", error);
        }
        _ = Task.Run(() => AcceptAsync(first, Stop.Token));
        return true;
    }

    // Unlimited instances: a hand-held client or a slow start cannot take the only one. Only this user can open them (CurrentUserOnly), so a flood is this
    // user's own: shortcut: no cap on connections, a same-user client can hold instances for the 5 s read bound each; cap them if that ever matters.
    private static NamedPipeServerStream NewInstance(bool first) => new(
        PipeName, PipeDirection.InOut, NamedPipeServerStream.MaxAllowedServerInstances, PipeTransmissionMode.Byte,
        PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly | (first ? PipeOptions.FirstPipeInstance : PipeOptions.None), PipeBufferBytes, PipeBufferBytes);

    /// <summary>The app is up: requests that came in while it started are served now, by <paramref name="serve"/> (on the thread it chooses).</summary>
    public static void AcceptRequests(Func<LaunchRequest, Task<LaunchReply>> serve) => Ready.TrySetResult(serve);

    /// <summary>From here on a request is answered "quitting": the helpers are stopping and no window will be shown again.</summary>
    public static void BeginQuitting() => quitting = true;

    public static void Release()
    {
        Stop.Cancel();
        listening?.Dispose(); // before the lock, so a launch that finds no lock never finds this pipe
        held?.Dispose();
    }

    private static async Task AcceptAsync(NamedPipeServerStream first, CancellationToken token)
    {
        try { await ListenAsync(first, token); }
        catch (Exception) when (token.IsCancellationRequested) { /* the app is stopping */ }
        catch (Exception error) { Fault.Report(error); } // nothing here may end the listening unseen
    }

    // One instance always waits. When a launch connects, the next instance is made before the connected one is served, so there is no moment
    // without one for a launch to find missing, and a slow request never holds the others back.
    private static async Task ListenAsync(NamedPipeServerStream current, CancellationToken token)
    {
        while (true)
        {
            listening = current;
            var connected = true;
            try { await current.WaitForConnectionAsync(token); }
            catch (IOException) { connected = false; } // a launch that went away as it came
            token.ThrowIfCancellationRequested(); // the app is stopping: no new instance
            NamedPipeServerStream next;
            try
            {
                next = NewInstance(first: false);
            }
            catch (Exception error) when (error is IOException or UnauthorizedAccessException)
            {
                // Stopping the app for this would end the queue's window and helpers over a pipe: the app keeps running, says so, and a restart restores it.
                if (connected) _ = ServeAsync(current, token); else await current.DisposeAsync();
                _ = NativeMessage.Show("Agent Queue", "Agent Queue can no longer be reached by a second launch (" + error.Message + "). It keeps running. Quit it from the notification area and start it again to restore that.", NativeMessage.Warning);
                return;
            }
            if (connected) _ = ServeAsync(current, token); else await current.DisposeAsync();
            current = next;
        }
    }

    private static async Task ServeAsync(NamedPipeServerStream pipe, CancellationToken token)
    {
        try { await ReplyAsync(pipe, token); }
        catch (Exception error) when (error is OperationCanceledException or IOException or ObjectDisposedException or TimeoutException)
        {
            // A launch that went away, one that never finished its request or never read its answer, or the app stopping.
        }
        catch (Exception error) { Fault.Report(error); }
        finally { await pipe.DisposeAsync(); }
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
        else reply = await (await Ready.Task.WaitAsync(token))(request);
        await pipe.WriteAsync(Encoding.UTF8.GetBytes(reply.ToWire()), token);
        await pipe.FlushAsync(token);
        // The client reads the answer to its end, and the end is this pipe closing, so the answer is waited for to the last byte first: bounded, because
        // a client that never reads would hold this thread (and so its handle) for as long as it lives.
        await Task.Run(pipe.WaitForPipeDrain, CancellationToken.None).WaitAsync(ReadTimeout, token);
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
            // CurrentUserOnly admits the token's owner, which is the Administrators group for an elevated app: the two launches are not the same user to it.
            outcome = (1, "Agent Queue is already running, but with different rights from this launch (one of them was started as administrator). Start both the same way, or quit the other first.", NativeMessage.Error);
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
