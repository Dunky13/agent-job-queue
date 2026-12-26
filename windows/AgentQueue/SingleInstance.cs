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
/// SID). The running app starts listening in the same breath as it takes the lock, answers once it has served the request, and says so in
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
    private static NamedPipeServerStream? listening;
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

    /// <summary>True for the first app of this user, which then listens; false when another is running. Only a sharing violation means "held".</summary>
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
        _ = Task.Run(() => AcceptAsync(Stop.Token));
        return true;
    }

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

    private static async Task AcceptAsync(CancellationToken token)
    {
        try { await ListenAsync(token); }
        catch (Exception error) { Fault.Report(error); } // nothing here may end the listening unseen
    }

    private static async Task ListenAsync(CancellationToken token)
    {
        while (!token.IsCancellationRequested)
        {
            NamedPipeServerStream pipe;
            // A pipe this user cannot create ends the app visibly: without it a second launch could not reach it, and would wait for nothing.
            pipe = listening = new NamedPipeServerStream(PipeName, PipeDirection.InOut, 1, PipeTransmissionMode.Byte, PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly, PipeBufferBytes, PipeBufferBytes);
            try
            {
                await pipe.WaitForConnectionAsync(token);
                await ServeAsync(pipe, token);
            }
            catch (Exception error) when (error is OperationCanceledException or IOException or ObjectDisposedException)
            {
                // A launch that went away, or the app stopping.
            }
            finally
            {
                await pipe.DisposeAsync();
            }
        }
    }

    private static async Task ServeAsync(NamedPipeServerStream pipe, CancellationToken token)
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
        if (end < 0) reply = LaunchReply.Refused("The running Agent Queue refused this launch: the request is longer than a request can be.");
        else if (quitting) reply = LaunchReply.Quitting;
        else if (!LaunchRequest.TryFromWire(Encoding.UTF8.GetString(buffer, 0, end), out var request, out var refusal)) reply = LaunchReply.Refused("The running Agent Queue refused this launch: " + refusal);
        else reply = await (await Ready.Task.WaitAsync(token))(request);
        await pipe.WriteAsync(Encoding.UTF8.GetBytes(reply.ToWire()), token);
        await pipe.FlushAsync(token);
        pipe.WaitForPipeDrain();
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
        try
        {
            return ForwardAsync(request).GetAwaiter().GetResult();
        }
        catch (TimeoutException)
        {
            return null;
        }
        catch (OperationCanceledException)
        {
            _ = NativeMessage.Show("Agent Queue", $"Agent Queue is already running but did not answer within {ReplyTimeout.TotalSeconds:0} seconds. Quit it from the notification area and start it again.");
            return 1;
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            _ = NativeMessage.Show("Agent Queue", "Agent Queue is already running, but this launch could not reach it to show its window: " + error.Message);
            return 1;
        }
    }

    private static async Task<int> ForwardAsync(LaunchRequest request)
    {
        using var pipe = new NamedPipeClientStream(".", PipeName, PipeDirection.InOut, PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly);
        using var connecting = new CancellationTokenSource(ConnectTimeout);
        try { await pipe.ConnectAsync(connecting.Token); }
        catch (OperationCanceledException) { throw new TimeoutException(); }
        if (!GetNamedPipeServerProcessId(pipe.SafePipeHandle, out var runningId) || !ProcessIdToSessionId(runningId, out var session))
            throw new IOException("Windows did not say which process answers.");
        if (session != System.Diagnostics.Process.GetCurrentProcess().SessionId)
        {
            _ = NativeMessage.Show("Agent Queue", "Agent Queue is already running for this Windows account in another sign-in session. Use it there, or sign out of that session to start it here.");
            return 1;
        }
        _ = NativeMethods.AllowSetForegroundWindow(runningId); // only the running app, not every process
        using var waiting = new CancellationTokenSource(ReplyTimeout);
        await pipe.WriteAsync(Encoding.UTF8.GetBytes(request.ToWire() + "\n\n"), waiting.Token);
        // The app ends its answer by closing the pipe.
        using var answer = new MemoryStream();
        await pipe.CopyToAsync(answer, waiting.Token);
        var reply = answer.Length == 0 ? null : LaunchReply.FromWire(Encoding.UTF8.GetString(answer.GetBuffer(), 0, (int)answer.Length));
        if (reply is null)
        {
            _ = NativeMessage.Show("Agent Queue", "Agent Queue ended before it answered this launch. Start it again.");
            return 1;
        }
        if (reply.Outcome == LaunchReply.Kind.Served) return 0;
        _ = NativeMessage.Show("Agent Queue", reply.Text);
        return reply.Outcome == LaunchReply.Kind.Refused ? 2 : 1;
    }
}
