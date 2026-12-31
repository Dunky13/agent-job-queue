using AgentQueue.Core.Shell;
using System.ComponentModel;
using System.Diagnostics;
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
public sealed class WindowsAssistHarness(TimeSpan? timeout = null, int outputLimit = WindowsAssistHarness.OutputLimit, Func<string, string?>? environment = null, TimeProvider? clock = null) : IAssistHarness
{
    public const int OutputLimit = 1 << 20, ErrorLimit = 2_048;
    public static readonly TimeSpan DefaultTimeout = TimeSpan.FromMinutes(5);

    // A job that is not empty this long after it was terminated is a process this app cannot end (it belongs to another session, or is being debugged).
    private static readonly TimeSpan Grace = TimeSpan.FromSeconds(5);

    private readonly TimeSpan limit = timeout ?? DefaultTimeout;
    private readonly Func<string, string?> variables = environment ?? Environment.GetEnvironmentVariable;

    /// <summary>
    /// A test's negative control, never set by the app: starts the harness the way a plain <c>CreateProcess</c> with inheritance would, handing it every inheritable
    /// handle of this process and not only the three it is meant to have. The test that proves the harness cannot read a handle planted for it also proves it can here.
    /// </summary>
    internal bool InheritEveryHandle { get; init; }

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
        using var live = await Task.Run(() => Live.Start(executable, line, environmentBlock, !InheritEveryHandle, cancellation), CancellationToken.None).ConfigureAwait(false);
        return await live.RunAsync(Encoding.UTF8.GetBytes(run.Prompt), limit, outputLimit, clock ?? TimeProvider.System, cancellation).ConfigureAwait(false);
    }

    /// <summary>One started harness: the suspended process, its job, its pipes and its directory, which it ends and removes.</summary>
    private sealed class Live : IDisposable
    {
        // How often the job is looked at while its completion port says nothing: the port is a wake-up, and its messages are not guaranteed to arrive.
        private static readonly TimeSpan Slice = TimeSpan.FromMilliseconds(250);

        private readonly object gate = new();
        private readonly PrivateDirectory directory;
        private readonly SafeFileHandle job, port;
        private readonly SafeWaitHandle process, thread;
        private readonly FileStream input, output, errors;
        private readonly MemoryStream answer = new(), errorTail = new();
        private bool overflowed;

        private Live(PrivateDirectory directory, SafeFileHandle job, SafeFileHandle port, SafeWaitHandle process, SafeWaitHandle thread, FileStream input, FileStream output, FileStream errors)
        {
            this.directory = directory;
            this.job = job;
            this.port = port;
            this.process = process;
            this.thread = thread;
            this.input = input;
            this.output = output;
            this.errors = errors;
        }

        // The directory and the job are made first, away from the launch gate. The gate is held only from the making of the pipes (inheritable at their harness ends) to the closing of
        // this app's copies of those ends, so a launch of the app's own cannot inherit them, and nothing else waits on a scanner looking at a directory.
        public static Live Start(string executable, string line, SortedDictionary<string, string> environment, bool onlyTheStandardHandles, CancellationToken cancellation)
        {
            var directory = PrivateDirectory.Create();
            SafeFileHandle? job = null, port = null, inRead = null, inWrite = null, outRead = null, outWrite = null, errRead = null, errWrite = null;
            SafeWaitHandle? process = null, thread = null;
            IntPtr attributes = IntPtr.Zero, handles = IntPtr.Zero, block = IntPtr.Zero;
            var attributesReady = false;
            var held = false;
            try
            {
                (job, port) = CreateJob();
                ProcessLaunch.Gate.Wait(cancellation);
                held = true;
                // The harness's end first, then this app's.
                Pipe(out inRead, out inWrite, childReads: true);
                Pipe(out outWrite, out outRead, childReads: false);
                Pipe(out errWrite, out errRead, childReads: false);

                var flags = AssistNative.CreateSuspended | AssistNative.CreateUnicodeEnvironment | AssistNative.CreateNoWindow;
                if (onlyTheStandardHandles)
                {
                    // The harness inherits these three and no other handle of this process.
                    var size = IntPtr.Zero;
                    _ = AssistNative.InitializeProcThreadAttributeList(IntPtr.Zero, 1, 0, ref size); // fails by design, and says how much room the list needs
                    attributes = Marshal.AllocHGlobal(size);
                    if (!AssistNative.InitializeProcThreadAttributeList(attributes, 1, 0, ref size)) throw new ClientException(AssistWords.NotStarted(Failure().Message));
                    attributesReady = true;
                    handles = Marshal.AllocHGlobal(3 * IntPtr.Size);
                    Marshal.WriteIntPtr(handles, 0, inRead.DangerousGetHandle());
                    Marshal.WriteIntPtr(handles, IntPtr.Size, outWrite.DangerousGetHandle());
                    Marshal.WriteIntPtr(handles, 2 * IntPtr.Size, errWrite.DangerousGetHandle());
                    if (!AssistNative.UpdateProcThreadAttribute(attributes, 0, AssistNative.HandleList, handles, 3 * IntPtr.Size, IntPtr.Zero, IntPtr.Zero)) throw new ClientException(AssistWords.NotStarted(Failure().Message));
                    flags |= AssistNative.ExtendedStartupInfoPresent;
                }

                var text = new StringBuilder();
                foreach (var (name, value) in environment) text.Append(name).Append('=').Append(value).Append('\0');
                block = Marshal.StringToHGlobalUni(text.Append('\0').ToString());

                var startup = new AssistNative.StartupInfoEx
                {
                    StartupInfo = new AssistNative.StartupInfo
                    {
                        Size = onlyTheStandardHandles ? Marshal.SizeOf<AssistNative.StartupInfoEx>() : Marshal.SizeOf<AssistNative.StartupInfo>(),
                        Flags = (int)AssistNative.StartfUseStdHandles,
                        StdInput = inRead.DangerousGetHandle(),
                        StdOutput = outWrite.DangerousGetHandle(),
                        StdError = errWrite.DangerousGetHandle(),
                    },
                    AttributeList = attributes,
                };
                // The application name is the absolute path itself: no search of the current directory or the PATH finds another program.
                if (!AssistNative.CreateProcess(executable, (line + '\0').ToCharArray(), IntPtr.Zero, IntPtr.Zero, true, flags, block, directory.Path, ref startup, out var started))
                    throw new ClientException(AssistWords.NotStarted(Failure().Message));
                // From here each handle has one owner: these two, which close what CreateProcess made on every path out of this method.
                process = new SafeWaitHandle(started.Process, ownsHandle: true);
                thread = new SafeWaitHandle(started.Thread, ownsHandle: true);
                if (!AssistNative.AssignProcessToJobObject(job, process.DangerousGetHandle())) throw new ClientException(AssistWords.NotStarted(Failure().Message));

                // This app's copies of the child's ends go, so the child's own are the only ones: its exit then reads as the end of the answer.
                inRead.Dispose();
                outWrite.Dispose();
                errWrite.Dispose();
                held = false;
                ProcessLaunch.Gate.Release();
                var inputStream = new FileStream(inWrite, FileAccess.Write, 0, false);
                inWrite = null;
                var outputStream = new FileStream(outRead, FileAccess.Read, 0, false);
                outRead = null;
                var errorStream = new FileStream(errRead, FileAccess.Read, 0, false);
                errRead = null;
                var live = new Live(directory, job, port, process, thread, inputStream, outputStream, errorStream);
                (job, port, process, thread) = (null, null, null, null);
                return live;
            }
            catch
            {
                // Nothing the failed start made may outlive it: a process not yet in its job is ended by hand, and the job's close ends the rest.
                if (process is not null) _ = AssistNative.TerminateProcess(process.DangerousGetHandle(), 1);
                foreach (var handle in new SafeHandle?[] { process, thread, inRead, inWrite, outRead, outWrite, errRead, errWrite, port, job }) handle?.Dispose();
                directory.Dispose();
                throw;
            }
            finally
            {
                if (held) ProcessLaunch.Gate.Release();
                if (attributesReady) AssistNative.DeleteProcThreadAttributeList(attributes);
                if (attributes != IntPtr.Zero) Marshal.FreeHGlobal(attributes);
                if (handles != IntPtr.Zero) Marshal.FreeHGlobal(handles);
                if (block != IntPtr.Zero) Marshal.FreeHGlobal(block);
            }
        }

        public async Task<string> RunAsync(byte[] prompt, TimeSpan timeout, int outputLimit, TimeProvider clock, CancellationToken cancellation)
        {
            using var timeoutSource = new CancellationTokenSource(timeout, clock);
            using var ended = CancellationTokenSource.CreateLinkedTokenSource(cancellation, timeoutSource.Token);
            var exited = Exited(process, out var registration);
            // Stop and the timeout end the whole job from whichever thread they come on: the job exists and holds the process before any of them is listened to.
            var killOnEnd = ended.Token.Register(Terminate);
            Task writing, reading, reportedErrors;
            try
            {
                if (AssistNative.ResumeThread(thread.DangerousGetHandle()) != 1 && !ended.IsCancellationRequested) throw new ClientException(AssistWords.NotStarted("the process could not be resumed."));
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
                _ = AssistNative.GetExitCodeProcess(process.DangerousGetHandle(), out var status);
                if (status != 0) throw new ClientException(AssistWords.Failed(unchecked((int)status), Encoding.UTF8.GetString(errorTail.ToArray()).Trim()));
                return Encoding.UTF8.GetString(answer.ToArray());
            }
        }

        public void Dispose()
        {
            // The job's handle closing ends anything still in it (KILL_ON_JOB_CLOSE).
            Terminate();
            // The directory goes only when nothing is left to be using it: a process this app could not end may still hold it, and deleting under it would race. A process that
            // was just ended (a failed resume, an early failure) takes a moment to be gone, which is waited for here, for a bounded time.
            var idle = false;
            try
            {
                idle = WaitEmpty(Grace);
            }
            catch (ClientException)
            {
                // The job cannot be read: nothing proves it empty.
            }
            process.Dispose();
            thread.Dispose();
            port.Dispose();
            job.Dispose();
            if (idle) directory.Dispose();
            if (!idle || !directory.Removed) Leftover.Note(directory.Path, idle ? "its files could not be removed" : "a process it started did not end");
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

        /// <summary>How many processes the job still holds: the one thing that says it is empty (the completion port's message says it too, but is not guaranteed to arrive).</summary>
        private int ActiveProcesses()
        {
            if (!AssistNative.QueryInformationJobObject(job, AssistNative.JobObjectBasicAccounting, out var accounting, (uint)Marshal.SizeOf<AssistNative.BasicAccounting>(), IntPtr.Zero))
                throw new ClientException(AssistWords.NotStopped);
            return (int)accounting.ActiveProcesses;
        }

        private bool WaitEmpty(TimeSpan wait) => JobEmpty.Wait(ActiveProcesses, Wake, wait, Slice);

        // True when the job said something, false when it said nothing in the time; either way the caller looks at the job.
        private bool Wake(TimeSpan wait)
        {
            if (AssistNative.GetQueuedCompletionStatus(port, out _, out _, out _, (uint)Math.Max(1, wait.TotalMilliseconds))) return true;
            if ((uint)Marshal.GetLastWin32Error() == AssistNative.WaitTimeout) return false;
            // The port failed, which says nothing about the job: its count does.
            if (ActiveProcesses() == 0) return true;
            throw new ClientException(AssistWords.NotStopped);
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

        // The wait holds its own reference to the process handle (the event shares it), and the registration is let go of only once the thread pool has finished with it, so the
        // handle is never closed under a wait.
        private static Task Exited(SafeWaitHandle process, out IDisposable registration)
        {
            var done = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
            var shared = new SafeWaitHandle(process.DangerousGetHandle(), ownsHandle: false);
            var handle = new ManualResetEvent(false) { SafeWaitHandle = shared };
            var wait = ThreadPool.RegisterWaitForSingleObject(handle, (_, _) => done.TrySetResult(), null, Timeout.Infinite, executeOnlyOnce: true);
            registration = new Registration(wait, handle, process);
            return done.Task;
        }

        private sealed class Registration : IDisposable
        {
            private readonly RegisteredWaitHandle wait;
            private readonly ManualResetEvent handle;
            private readonly SafeWaitHandle process;
            private bool referenced;

            public Registration(RegisteredWaitHandle wait, ManualResetEvent handle, SafeWaitHandle process)
            {
                this.wait = wait;
                this.handle = handle;
                this.process = process;
                process.DangerousAddRef(ref referenced);
            }

            public void Dispose()
            {
                // Unregistering with an event waits for the pool thread to be done with the handle; a wait that already fired has nothing to wait for.
                using (var released = new ManualResetEvent(false))
                {
                    if (wait.Unregister(released)) released.WaitOne();
                }
                handle.Dispose();
                if (referenced)
                {
                    process.DangerousRelease();
                    referenced = false;
                }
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
