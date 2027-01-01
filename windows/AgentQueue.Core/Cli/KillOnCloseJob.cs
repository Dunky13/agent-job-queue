using System.Diagnostics;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;

namespace AgentQueue.Core.Cli;

/// <summary>
/// A Job Object that ends everything in it when its last handle closes, which is when this process ends however it ends (a quit, a kill, a crash, a sign-out). What the app
/// starts and must not outlive it (Windows only: made only where the caller checked) (the update gate, whose drain would otherwise stay closed) goes in one, as <c>supervise</c>'s helpers do.
/// </summary>
public sealed class KillOnCloseJob : IDisposable
{
    private readonly SafeFileHandle job;

    public KillOnCloseJob()
    {
        job = AssistNative.CreateJobObject(IntPtr.Zero, null);
        if (job.IsInvalid) throw new InvalidOperationException("Windows did not make a Job Object: " + new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error()).Message);
        var limits = new AssistNative.ExtendedLimit { Basic = new AssistNative.BasicLimit { LimitFlags = AssistNative.KillOnJobClose } };
        var memory = Marshal.AllocHGlobal(Marshal.SizeOf<AssistNative.ExtendedLimit>());
        try
        {
            Marshal.StructureToPtr(limits, memory, false);
            if (!AssistNative.SetInformationJobObject(job, AssistNative.JobObjectExtendedLimit, memory, (uint)Marshal.SizeOf<AssistNative.ExtendedLimit>()))
            {
                var error = new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error());
                job.Dispose();
                throw new InvalidOperationException("Windows did not set the Job Object's limit: " + error.Message);
            }
        }
        finally
        {
            Marshal.FreeHGlobal(memory);
        }
    }

    /// <summary>Puts a started process in the job. A process that already ended is not an error: there is nothing left to end.</summary>
    public void Add(Process process)
    {
        try
        {
            if (!AssistNative.AssignProcessToJobObject(job, process.Handle) && !process.HasExited)
                throw new InvalidOperationException("Windows did not put the process in the Job Object: " + new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error()).Message);
        }
        catch (InvalidOperationException) when (process.HasExited)
        {
            // Gone before it was put in.
        }
    }

    /// <summary>Closes the job, which ends what is in it.</summary>
    public void Dispose() => job.Dispose();
}
