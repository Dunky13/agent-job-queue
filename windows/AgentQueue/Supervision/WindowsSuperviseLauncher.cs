using System.ComponentModel;
using System.Diagnostics;
using System.Runtime.InteropServices;
using AgentQueue.Core.Supervision;

namespace AgentQueue.Supervision;

/// <summary>
/// Starts <c>agent-heavy supervise</c> the way ADR 0014 decision 8 asks: under a lifeline and in a kill-on-close Job
/// Object. The lifeline is an anonymous pipe whose read end the child inherits (its handle value in
/// <c>AGENT_QUEUE_LIFELINE</c>) and whose write end only this process holds, so the child reads end-of-file when the
/// app ends for any reason. The job is the second guard: its last handle closes when the app dies, and every process in
/// it is killed. The job allows breakaway, so the daemon's workers, which leave it, outlive the app (queue jobs keep
/// running).
/// </summary>
internal sealed class WindowsSuperviseLauncher : ISuperviseLauncher
{
    public ISuperviseSession Launch(string executable)
    {
        var job = Native.CreateJob();
        Native.CreateLifeline(out var read, out var write);
        Process? process = null;
        try
        {
            var start = new ProcessStartInfo(executable)
            {
                UseShellExecute = false,
                CreateNoWindow = true,
                RedirectStandardInput = true,
                RedirectStandardOutput = true,
                WorkingDirectory = Path.GetDirectoryName(executable) ?? "",
            };
            start.ArgumentList.Add("supervise");
            start.Environment["AGENT_QUEUE_LIFELINE"] = read.ToInt64().ToString(System.Globalization.CultureInfo.InvariantCulture);
            process = StartLocked(start) ?? throw new InvalidOperationException("supervise did not start.");
            // Without the job the lifeline would be the only guard: that is a failure to start, shown, not a debug line.
            Native.AssignToJob(job, process);
            Native.Close(read); // the child has its own copy; the write end stays here
            read = IntPtr.Zero;
            // Standard error is not redirected (supervise logs to its own files): a redirected stream that something else
            // holds open would also hold up the wait for the process to exit, which must depend on the process alone.
            return new Session(process, job, write);
        }
        catch
        {
            // Only the process just started: it has no children yet, and a tree kill must never reach a queue job.
            if (process is { HasExited: false }) process.Kill(entireProcessTree: false);
            process?.Dispose();
            if (read != IntPtr.Zero) Native.Close(read);
            Native.Close(write);
            Native.Close(job);
            throw;
        }
    }

    // Under the app's launch lock, so no pipe a harness is being given is inherited by this child.
    private static Process? StartLocked(ProcessStartInfo start)
    {
        // Off the window's thread (the supervisor launches after its first await), and bounded: a launch that does not finish is refused, and the supervisor tries again.
        if (!AgentQueue.Core.Cli.ProcessLaunch.Gate.Wait(TimeSpan.FromSeconds(10))) throw new InvalidOperationException("Another launch has not finished.");
        try
        {
            return Process.Start(start);
        }
        finally
        {
            AgentQueue.Core.Cli.ProcessLaunch.Gate.Release();
        }
    }

    private sealed class Session : ISuperviseSession
    {
        private readonly Process process;
        private readonly IntPtr job, lifeline;
        private readonly SemaphoreSlim sending = new(1, 1);
        private readonly Task<int> exited;
        private int closed;

        public Session(Process process, IntPtr job, IntPtr lifeline)
        {
            this.process = process;
            this.job = job;
            this.lifeline = lifeline;
            process.StandardInput.AutoFlush = true;
            ProcessId = process.Id;
            Confined = Native.InJob(job, process);
            // The exit code is read as soon as the process ends, before anything can dispose it.
            exited = process.WaitForExitAsync().ContinueWith(_ => process.ExitCode, TaskScheduler.Default);
        }

        public TextReader Output => process.StandardOutput;

        public int ProcessId { get; }

        public bool Confined { get; }

        public Task<int> Exited => exited;

        public async Task SendAsync(string line)
        {
            // One writer at a time: a double Retry or Quit must not interleave or write to a closed stream.
            await sending.WaitAsync().ConfigureAwait(false);
            try
            {
                await process.StandardInput.WriteAsync(line).ConfigureAwait(false);
            }
            catch (Exception error) when (error is IOException or ObjectDisposedException or InvalidOperationException)
            {
                // supervise is ending and its input is gone; the status channel reports the rest.
            }
            finally
            {
                sending.Release();
            }
        }

        // Ends supervise and the helpers still in the job, and nothing else. Process.Kill(entireProcessTree) walks the parent
        // process ids and would reach the daemon's workers and their commands, which left the job on purpose.
        public void Kill() => Native.Terminate(job);

        public async ValueTask DisposeAsync()
        {
            if (Interlocked.Exchange(ref closed, 1) == 1) return;
            // Closing the write end is supervise's graceful stop; closing the job kills whatever is left in it.
            Native.Close(lifeline);
            Native.Close(job);
            try { await exited.WaitAsync(TimeSpan.FromSeconds(5)).ConfigureAwait(false); }
            catch (TimeoutException) { /* the process is not ending; the handles are closed regardless */ }
            // The streams go before the process: nothing may read or write them once the handles are closed.
            process.StandardInput.Dispose();
            process.StandardOutput.Dispose();
            process.Dispose();
            sending.Dispose();
        }
    }

    private static class Native
    {
        private const uint JobObjectLimitKillOnJobClose = 0x2000, JobObjectLimitBreakawayOk = 0x800, HandleFlagInherit = 1;
        private const int JobObjectExtendedLimitInformation = 9;

        [StructLayout(LayoutKind.Sequential)]
        private struct SecurityAttributes { public int Length; public IntPtr Descriptor; public int Inherit; }

        [StructLayout(LayoutKind.Sequential)]
        private struct BasicLimits
        {
            public long PerProcessUserTimeLimit, PerJobUserTimeLimit;
            public uint LimitFlags;
            public UIntPtr MinimumWorkingSetSize, MaximumWorkingSetSize;
            public uint ActiveProcessLimit;
            public UIntPtr Affinity;
            public uint PriorityClass, SchedulingClass;
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct IoCounters { public ulong Read, Write, Other, ReadBytes, WriteBytes, OtherBytes; }

        [StructLayout(LayoutKind.Sequential)]
        private struct ExtendedLimits
        {
            public BasicLimits Basic;
            public IoCounters Io;
            public UIntPtr ProcessMemoryLimit, JobMemoryLimit, PeakProcessMemoryUsed, PeakJobMemoryUsed;
        }

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool CreatePipe(out IntPtr read, out IntPtr write, ref SecurityAttributes attributes, uint size);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool SetHandleInformation(IntPtr handle, uint mask, uint flags);

        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        private static extern IntPtr CreateJobObjectW(IntPtr attributes, string? name);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool SetInformationJobObject(IntPtr job, int infoClass, ref ExtendedLimits info, uint size);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool AssignProcessToJobObject(IntPtr job, IntPtr process);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool TerminateJobObject(IntPtr job, uint exitCode);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern bool IsProcessInJob(IntPtr process, IntPtr job, out bool result);

        [DllImport("kernel32.dll")]
        private static extern bool CloseHandle(IntPtr handle);

        public static void Close(IntPtr handle) => _ = CloseHandle(handle);

        public static IntPtr CreateJob()
        {
            var job = CreateJobObjectW(IntPtr.Zero, null);
            if (job == IntPtr.Zero) throw new Win32Exception(Marshal.GetLastWin32Error());
            var limits = new ExtendedLimits { Basic = { LimitFlags = JobObjectLimitKillOnJobClose | JobObjectLimitBreakawayOk } };
            if (!SetInformationJobObject(job, JobObjectExtendedLimitInformation, ref limits, (uint)Marshal.SizeOf<ExtendedLimits>()))
            {
                var error = Marshal.GetLastWin32Error();
                CloseHandle(job);
                throw new Win32Exception(error);
            }
            return job;
        }

        public static void AssignToJob(IntPtr job, Process process)
        {
            if (!AssignProcessToJobObject(job, process.Handle)) throw new Win32Exception(Marshal.GetLastWin32Error(), "supervise could not join the app's job");
        }

        public static bool InJob(IntPtr job, Process process) => IsProcessInJob(process.Handle, job, out var inside) && inside;

        public static void Terminate(IntPtr job) => _ = TerminateJobObject(job, 1);

        public static void CreateLifeline(out IntPtr read, out IntPtr write)
        {
            // Neither end is inheritable when the pipe is made; then only the read end is marked, so the write end is never
            // inheritable even for an instant (another thread's process start could otherwise carry it away).
            var attributes = new SecurityAttributes { Length = Marshal.SizeOf<SecurityAttributes>(), Inherit = 0 };
            if (!CreatePipe(out read, out write, ref attributes, 0)) throw new Win32Exception(Marshal.GetLastWin32Error());
            if (!SetHandleInformation(read, HandleFlagInherit, HandleFlagInherit)) throw new Win32Exception(Marshal.GetLastWin32Error());
        }
    }
}
