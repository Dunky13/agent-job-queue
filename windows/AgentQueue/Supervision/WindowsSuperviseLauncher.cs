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
                RedirectStandardError = true,
                WorkingDirectory = Path.GetDirectoryName(executable) ?? "",
            };
            start.ArgumentList.Add("supervise");
            start.Environment["AGENT_QUEUE_LIFELINE"] = read.ToInt64().ToString(System.Globalization.CultureInfo.InvariantCulture);
            process = Process.Start(start) ?? throw new InvalidOperationException("supervise did not start.");
            Native.AssignToJob(job, process);
            Native.Close(read); // the child has its own copy; the write end stays here
            process.ErrorDataReceived += (_, _) => { /* supervise logs to its own files; nothing on stderr is the app's to show */ };
            process.BeginErrorReadLine();
            return new Session(process, job, write);
        }
        catch
        {
            process?.Kill(entireProcessTree: true);
            Native.Close(read);
            Native.Close(write);
            Native.Close(job);
            throw;
        }
    }

    private sealed class Session : ISuperviseSession
    {
        private readonly Process process;
        private readonly IntPtr job, lifeline;
        private bool closed;

        public Session(Process process, IntPtr job, IntPtr lifeline)
        {
            this.process = process;
            this.job = job;
            this.lifeline = lifeline;
            process.StandardInput.AutoFlush = true;
            Exited = process.WaitForExitAsync().ContinueWith(_ => process.ExitCode, TaskScheduler.Default);
        }

        public TextReader Output => process.StandardOutput;

        public int ProcessId => process.Id;

        public Task<int> Exited { get; }

        public async Task SendAsync(string line)
        {
            try
            {
                await process.StandardInput.WriteAsync(line).ConfigureAwait(false);
            }
            catch (IOException)
            {
                // supervise is ending and its input is gone; the status channel reports the rest.
            }
        }

        public void Kill()
        {
            try { process.Kill(entireProcessTree: true); }
            catch (InvalidOperationException) { /* already gone */ }
        }

        public ValueTask DisposeAsync()
        {
            if (closed) return ValueTask.CompletedTask;
            closed = true;
            // Closing the write end is supervise's graceful stop; closing the job kills whatever is left.
            Native.Close(lifeline);
            Native.Close(job);
            process.Dispose();
            return ValueTask.CompletedTask;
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
            // Supervise joins its own kill-on-close job as well (internal/winproc), so a failure here leaves the lifeline
            // and that job as the guards; it is reported, not fatal.
            if (!AssignProcessToJobObject(job, process.Handle)) Debug.WriteLine("supervise could not join the app's job: " + Marshal.GetLastWin32Error());
        }

        public static void CreateLifeline(out IntPtr read, out IntPtr write)
        {
            var attributes = new SecurityAttributes { Length = Marshal.SizeOf<SecurityAttributes>(), Inherit = 1 };
            if (!CreatePipe(out read, out write, ref attributes, 0)) throw new Win32Exception(Marshal.GetLastWin32Error());
            // Only the read end is handed down; a child holding the write end would keep the lifeline open.
            if (!SetHandleInformation(write, HandleFlagInherit, 0)) throw new Win32Exception(Marshal.GetLastWin32Error());
        }
    }
}
