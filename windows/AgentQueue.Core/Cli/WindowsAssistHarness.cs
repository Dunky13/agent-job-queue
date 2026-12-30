using AgentQueue.Core.Shell;
using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Runtime.Versioning;
using System.Text;
using Microsoft.Win32.SafeHandles;

namespace AgentQueue.Core.Cli;

/// <summary>
/// <see cref="IAssistHarness"/> on Windows, as ADR 0007 says and the Mac does it (<c>AssistHarness</c> in <c>native/Assist/Assist.swift</c>), with Windows' tools for the
/// parts the Mac gets from the kernel's process groups:
/// <list type="bullet">
/// <item>An absolute <c>.exe</c> started by <c>CreateProcess</c> with an argument list written by <see cref="AssistCommandLine"/>: never <c>cmd.exe</c>, PowerShell or a
/// shell, so shell syntax in an argument stays text, and a script is refused (Windows would start a command interpreter for it).</item>
/// <item>The prompt on standard input; the working directory an empty <see cref="PrivateDirectory"/>; the environment <see cref="AssistEnvironment"/> builds.</item>
/// <item>Only the three standard handles are inherited (<c>PROC_THREAD_ATTRIBUTE_HANDLE_LIST</c>), so nothing else this app holds open reaches the harness.</item>
/// <item>The process is created suspended and put in a Job Object with <c>JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE</c> before it runs a line (ADR 0017), so what it starts
/// is born in the job. Stop, the timeout, the output cap and the end of the run terminate the job, and so does this app ending for any reason, because the
/// kernel closes its handle: the whole tree, grandchildren included, ends and nothing is left running without its 5 minutes.</item>
/// <item>A 1 MiB cap enforced while reading; standard output and error are drained at once on their own threads, so neither can fill and block the harness.</item>
/// </list>
/// Nothing here blocks the caller's thread: starting is done on the thread pool, and the waits are on the process, the job and the pipes.
/// </summary>
[SupportedOSPlatform("windows")]
public sealed class WindowsAssistHarness(TimeSpan? timeout = null, int outputLimit = WindowsAssistHarness.OutputLimit, Func<string, string?>? environment = null) : IAssistHarness
{
    public const int OutputLimit = 1 << 20, ErrorLimit = 2_048;
    public static readonly TimeSpan DefaultTimeout = TimeSpan.FromMinutes(5);

    // A job that is not empty this long after it was terminated is a process this app cannot end (it belongs to another session, or is being debugged).
    private static readonly TimeSpan Grace = TimeSpan.FromSeconds(5);

    private readonly TimeSpan limit = timeout ?? DefaultTimeout;
    private readonly Func<string, string?> variables = environment ?? Environment.GetEnvironmentVariable;

    public async Task<string> RunAsync(AssistRun run, CancellationToken cancellation)
    {
        var executable = run.Command.Count > 0 ? run.Command[0] : "";
        if (!Path.IsPathFullyQualified(executable)) throw new ClientException(AssistWords.NotAbsolute);
        if (!string.Equals(Path.GetExtension(executable), ".exe", StringComparison.OrdinalIgnoreCase)) throw new ClientException(AssistWords.NotProgram);
        // A character that ends a command line early would move the rest of it into the next argument.
        if (run.Command.Any(argument => argument.Contains('\0'))) throw new ClientException(AssistWords.BadArgument);
        var line = AssistCommandLine.Line(run.Command);
        if (line.Length > 32_000) throw new ClientException(AssistWords.TooLong);
        var environmentBlock = AssistEnvironment.Build(variables, executable);
        cancellation.ThrowIfCancellationRequested();

        // Creating the directory and the process takes a moment of the disk and of virus scanners; it is not on the caller's thread.
        using var live = await Task.Run(() => Live.Start(executable, line, environmentBlock), CancellationToken.None).ConfigureAwait(false);
        return await live.RunAsync(Encoding.UTF8.GetBytes(run.Prompt), limit, outputLimit, cancellation).ConfigureAwait(false);
    }

    /// <summary>One started harness: the suspended process, its job, its pipes and its directory, which it ends and removes.</summary>
    private sealed class Live : IDisposable
    {
        private readonly object gate = new();
        private readonly PrivateDirectory directory;
        private readonly SafeFileHandle job, port;
        private readonly IntPtr process, thread;
        private readonly FileStream input, output, errors;
        private readonly MemoryStream answer = new(), errorTail = new();
        private bool overflowed;

        private Live(PrivateDirectory directory, SafeFileHandle job, SafeFileHandle port, AssistNative.ProcessInformation started, FileStream input, FileStream output, FileStream errors)
        {
            this.directory = directory;
            this.job = job;
            this.port = port;
            process = started.Process;
            thread = started.Thread;
            this.input = input;
            this.output = output;
            this.errors = errors;
        }

        public static Live Start(string executable, string line, SortedDictionary<string, string> environment)
        {
            var directory = PrivateDirectory.Create();
            SafeFileHandle? job = null, port = null, inRead = null, inWrite = null, outRead = null, outWrite = null, errRead = null, errWrite = null;
            IntPtr attributes = IntPtr.Zero, handles = IntPtr.Zero, block = IntPtr.Zero;
            var attributesReady = false;
            var started = default(AssistNative.ProcessInformation);
            try
            {
                (job, port) = CreateJob();
                // The harness's end first, then this app's.
                Pipe(out inRead, out inWrite, childReads: true);
                Pipe(out outWrite, out outRead, childReads: false);
                Pipe(out errWrite, out errRead, childReads: false);

                // The harness inherits these three and no other handle of this process.
                var size = IntPtr.Zero;
                _ = AssistNative.InitializeProcThreadAttributeList(IntPtr.Zero, 1, 0, ref size); // fails by design, and says how much room the list needs
                attributes = Marshal.AllocHGlobal(size);
                if (!AssistNative.InitializeProcThreadAttributeList(attributes, 1, 0, ref size)) throw Failure();
                attributesReady = true;
                handles = Marshal.AllocHGlobal(3 * IntPtr.Size);
                Marshal.WriteIntPtr(handles, 0, inRead.DangerousGetHandle());
                Marshal.WriteIntPtr(handles, IntPtr.Size, outWrite.DangerousGetHandle());
                Marshal.WriteIntPtr(handles, 2 * IntPtr.Size, errWrite.DangerousGetHandle());
                if (!AssistNative.UpdateProcThreadAttribute(attributes, 0, AssistNative.HandleList, handles, 3 * IntPtr.Size, IntPtr.Zero, IntPtr.Zero)) throw Failure();

                var text = new StringBuilder();
                foreach (var (name, value) in environment) text.Append(name).Append('=').Append(value).Append('\0');
                block = Marshal.StringToHGlobalUni(text.Append('\0').ToString());

                var startup = new AssistNative.StartupInfoEx
                {
                    StartupInfo = new AssistNative.StartupInfo
                    {
                        Size = Marshal.SizeOf<AssistNative.StartupInfoEx>(),
                        Flags = (int)AssistNative.StartfUseStdHandles,
                        StdInput = inRead.DangerousGetHandle(),
                        StdOutput = outWrite.DangerousGetHandle(),
                        StdError = errWrite.DangerousGetHandle(),
                    },
                    AttributeList = attributes,
                };
                var flags = AssistNative.CreateSuspended | AssistNative.CreateUnicodeEnvironment | AssistNative.ExtendedStartupInfoPresent | AssistNative.CreateNoWindow;
                // The application name is the absolute path itself: no search of the current directory or the PATH finds another program.
                if (!AssistNative.CreateProcess(executable, (line + '\0').ToCharArray(), IntPtr.Zero, IntPtr.Zero, true, flags, block, directory.Path, ref startup, out started))
                    throw new ClientException(AssistWords.NotStarted(Failure().Message));
                if (!AssistNative.AssignProcessToJobObject(job, started.Process)) throw new ClientException(AssistWords.NotStarted(Failure().Message));

                // This app's copies of the child's ends go, so the child's own are the only ones: its exit then reads as the end of the answer.
                inRead.Dispose();
                outWrite.Dispose();
                errWrite.Dispose();
                return new Live(directory, job, port, started,
                    new FileStream(inWrite, FileAccess.Write, 0, false), new FileStream(outRead, FileAccess.Read, 0, false), new FileStream(errRead, FileAccess.Read, 0, false));
            }
            catch
            {
                // Nothing the failed start made may outlive it: a process not yet in its job is ended by hand, and the job's close ends the rest.
                if (started.Process != IntPtr.Zero)
                {
                    _ = AssistNative.TerminateProcess(started.Process, 1);
                    _ = AssistNative.CloseHandle(started.Process);
                    _ = AssistNative.CloseHandle(started.Thread);
                }
                foreach (var handle in new[] { inRead, inWrite, outRead, outWrite, errRead, errWrite, port, job }) handle?.Dispose();
                directory.Dispose();
                throw;
            }
            finally
            {
                if (attributesReady) AssistNative.DeleteProcThreadAttributeList(attributes);
                if (attributes != IntPtr.Zero) Marshal.FreeHGlobal(attributes);
                if (handles != IntPtr.Zero) Marshal.FreeHGlobal(handles);
                if (block != IntPtr.Zero) Marshal.FreeHGlobal(block);
            }
        }

        public async Task<string> RunAsync(byte[] prompt, TimeSpan timeout, int outputLimit, CancellationToken cancellation)
        {
            using var timeoutSource = new CancellationTokenSource(timeout);
            using var ended = CancellationTokenSource.CreateLinkedTokenSource(cancellation, timeoutSource.Token);
            var exited = Exited(process, out var registration);
            // Stop and the timeout end the whole job from whichever thread they come on: the job exists and holds the process before any of them is listened to.
            var killOnEnd = ended.Token.Register(Terminate);
            Task writing, reading, reportedErrors;
            try
            {
                if (AssistNative.ResumeThread(thread) != 1 && !ended.IsCancellationRequested) throw new ClientException(AssistWords.NotStarted("the process could not be resumed."));
                writing = Task.Factory.StartNew(() => Write(prompt), CancellationToken.None, TaskCreationOptions.LongRunning, TaskScheduler.Default);
                reading = Task.Factory.StartNew(() => Read(output, (buffer, count) => Accept(buffer, count, outputLimit)), CancellationToken.None, TaskCreationOptions.LongRunning, TaskScheduler.Default);
                reportedErrors = Task.Factory.StartNew(() => Read(errors, Keep), CancellationToken.None, TaskCreationOptions.LongRunning, TaskScheduler.Default);
            }
            catch
            {
                killOnEnd.Dispose();
                registration.Dispose();
                Terminate();
                throw;
            }

            var emptied = false;
            try
            {
                try
                {
                    // One deadline for the process and its pipes: a harness can close its output and keep running, or leave a child that holds the pipe.
                    await Task.WhenAll(exited, reading, reportedErrors).WaitAsync(ended.Token).ConfigureAwait(false);
                }
                catch (OperationCanceledException)
                {
                    // Stopped or out of time: the registration above has ended the job; below waits for it.
                }
                // The job ends here whatever happened: a harness that finished may have left something running, and it ends with its run.
                Terminate();
                emptied = await Task.Run(() => WaitEmpty(Grace), CancellationToken.None).ConfigureAwait(false);
                try
                {
                    // shortcut: a program that left the job cannot be found by it, and can hold a pipe open; stop waiting for the pipes after a few seconds.
                    await Task.WhenAll(writing, reading, reportedErrors).WaitAsync(Grace, CancellationToken.None).ConfigureAwait(false);
                }
                catch (TimeoutException)
                {
                    // The pump threads end when that program does, and they close their own pipes.
                }
            }
            finally
            {
                // Before the job's handle can close: a callback must not run on a closed handle.
                killOnEnd.Dispose();
                registration.Dispose();
            }

            if (!emptied) throw new ClientException(AssistWords.NotStopped);
            cancellation.ThrowIfCancellationRequested();
            if (timeoutSource.IsCancellationRequested) throw new ClientException(AssistWords.TimedOut(timeout));
            lock (gate)
            {
                if (overflowed) throw new ClientException(AssistWords.Overflow);
                _ = AssistNative.GetExitCodeProcess(process, out var status);
                if (status != 0) throw new ClientException(AssistWords.Failed(unchecked((int)status), Encoding.UTF8.GetString(errorTail.ToArray()).Trim()));
                return Encoding.UTF8.GetString(answer.ToArray());
            }
        }

        public void Dispose()
        {
            // The job's handle closing ends anything still in it (KILL_ON_JOB_CLOSE), then the directory the harness worked in goes.
            Terminate();
            _ = AssistNative.CloseHandle(process);
            _ = AssistNative.CloseHandle(thread);
            port.Dispose();
            job.Dispose();
            directory.Dispose();
        }

        private void Terminate()
        {
            try
            {
                _ = AssistNative.TerminateJobObject(job, 1);
            }
            catch (ObjectDisposedException)
            {
                // The run is over and its job closed: there is nothing left to end.
            }
        }

        private bool WaitEmpty(TimeSpan wait)
        {
            // The job reports its last process ending to its completion port, so this waits on that and not on a clock; another message ends no wait.
            var deadline = DateTime.UtcNow + wait;
            while (true)
            {
                var left = (deadline - DateTime.UtcNow).TotalMilliseconds;
                if (left <= 0) return false;
                if (AssistNative.GetQueuedCompletionStatus(port, out var message, out _, out _, (uint)left))
                {
                    if (message == AssistNative.JobMessageActiveProcessZero) return true;
                }
                else if ((uint)Marshal.GetLastWin32Error() == AssistNative.WaitTimeout)
                {
                    return false;
                }
                else
                {
                    throw Failure();
                }
            }
        }

        private void Write(byte[] prompt)
        {
            try
            {
                input.Write(prompt, 0, prompt.Length);
                input.Flush();
            }
            catch (Exception error) when (error is IOException or ObjectDisposedException)
            {
                // A harness that answers without reading all of its input has closed the pipe: its answer, or its failure, is what is shown.
            }
            finally
            {
                input.Dispose();
            }
        }

        private static void Read(FileStream stream, Func<byte[], int, bool> accept)
        {
            try
            {
                var buffer = new byte[65_536];
                int count;
                while ((count = stream.Read(buffer, 0, buffer.Length)) > 0)
                {
                    if (!accept(buffer, count)) break;
                }
            }
            catch (Exception error) when (error is IOException or ObjectDisposedException)
            {
                // The harness's end closed under a read: that is the end of what it said.
            }
            finally
            {
                stream.Dispose();
            }
        }

        // The cap is enforced as the answer arrives, so a harness cannot make this app hold more than it before it is ended.
        private bool Accept(byte[] buffer, int count, int limit)
        {
            lock (gate)
            {
                if (answer.Length + count > limit)
                {
                    overflowed = true;
                    Terminate();
                    return false;
                }
                answer.Write(buffer, 0, count);
                return true;
            }
        }

        // The last 2 KiB of what it said on standard error, for the failure's sentence.
        private bool Keep(byte[] buffer, int count)
        {
            lock (gate)
            {
                errorTail.Write(buffer, 0, count);
                if (errorTail.Length > ErrorLimit)
                {
                    var tail = errorTail.ToArray()[^ErrorLimit..];
                    errorTail.SetLength(0);
                    errorTail.Write(tail, 0, tail.Length);
                }
                return true;
            }
        }

        private static Task Exited(IntPtr process, out IDisposable registration)
        {
            var done = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
            var handle = new ManualResetEvent(false) { SafeWaitHandle = new SafeWaitHandle(process, ownsHandle: false) };
            var wait = ThreadPool.RegisterWaitForSingleObject(handle, (_, _) => done.TrySetResult(), null, Timeout.Infinite, executeOnlyOnce: true);
            registration = new Registration(wait, handle);
            return done.Task;
        }

        private sealed class Registration(RegisteredWaitHandle wait, ManualResetEvent handle) : IDisposable
        {
            public void Dispose()
            {
                _ = wait.Unregister(null);
                handle.Dispose();
            }
        }

        private static (SafeFileHandle Job, SafeFileHandle Port) CreateJob()
        {
            var job = AssistNative.CreateJobObject(IntPtr.Zero, null);
            if (job.IsInvalid) throw new ClientException(AssistWords.NotStarted(Failure().Message));
            var port = AssistNative.CreateIoCompletionPort(new IntPtr(-1), IntPtr.Zero, UIntPtr.Zero, 1);
            if (port.IsInvalid)
            {
                var error = Failure();
                job.Dispose();
                throw new ClientException(AssistWords.NotStarted(error.Message));
            }
            try
            {
                // Closing the last handle to the job ends everything in it, and no member may leave it.
                var limits = new AssistNative.ExtendedLimit { Basic = new AssistNative.BasicLimit { LimitFlags = AssistNative.KillOnJobClose } };
                Set(job, AssistNative.JobObjectExtendedLimit, limits);
                Set(job, AssistNative.JobObjectAssociateCompletionPort, new AssistNative.CompletionPort { Key = job.DangerousGetHandle(), Port = port.DangerousGetHandle() });
            }
            catch
            {
                port.Dispose();
                job.Dispose();
                throw;
            }
            return (job, port);
        }

        private static void Set<T>(SafeFileHandle job, int information, T value) where T : struct
        {
            var memory = Marshal.AllocHGlobal(Marshal.SizeOf<T>());
            try
            {
                Marshal.StructureToPtr(value, memory, false);
                if (!AssistNative.SetInformationJobObject(job, information, memory, (uint)Marshal.SizeOf<T>())) throw new ClientException(AssistWords.NotStarted(Failure().Message));
            }
            finally
            {
                Marshal.FreeHGlobal(memory);
            }
        }

        // A pipe whose end for the harness is inheritable and whose end for this app is not.
        private static void Pipe(out SafeFileHandle child, out SafeFileHandle parent, bool childReads)
        {
            var attributes = new AssistNative.SecurityAttributes { Length = Marshal.SizeOf<AssistNative.SecurityAttributes>(), InheritHandle = 1 };
            if (!AssistNative.CreatePipe(out var read, out var write, ref attributes, 0)) throw new ClientException(AssistWords.NotStarted(Failure().Message));
            (child, parent) = childReads ? (read, write) : (write, read);
            if (!AssistNative.SetHandleInformation(parent, AssistNative.HandleFlagInherit, 0))
            {
                var error = Failure();
                child.Dispose();
                parent.Dispose();
                throw new ClientException(AssistWords.NotStarted(error.Message));
            }
        }

        private static Win32Exception Failure() => new(Marshal.GetLastWin32Error());
    }
}
