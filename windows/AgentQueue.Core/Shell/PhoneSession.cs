using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

public enum PhoneBusy { No, Reading, Changing }

/// <summary>What the page does with the switch that was turned.</summary>
public enum PhoneAsk
{
    /// <summary>Send the change to Go: it is one at a time, the switch shows the person's position until Go answers.</summary>
    Send,

    /// <summary>Nothing new: the switch already shows what the page holds.</summary>
    Ignore,

    /// <summary>Go is working on a read or another change: say so, and put the switch back.</summary>
    Refuse,

    /// <summary>It cannot be turned on yet (no status, or no password saved): put the switch back to what Go says.</summary>
    Revert,
}

/// <summary>
/// What Settings > Phone access holds between Go's answers, as the Mac's <c>RemoteAccessStore</c> does: the last status, whether a read or a change is on
/// its way, the position the person gave the switch (which it shows until Go answers) and the failure and good-news lines. It decides nothing about phone
/// access itself (Go does, ADR 0014): it decides what the page may do next, so a poll during a change cannot snap the switch back. The counters tell the
/// page when a sentence is new, so it is announced once per event and a redraw never says it again.
/// </summary>
public sealed class PhoneSession
{
    private string? toldError, toldNotice;

    public RemoteStatus? Status { get; private set; }
    public PhoneBusy Busy { get; private set; }

    /// <summary>A failure of the controller itself; the status carries its own (<see cref="RemoteStatus.Error"/>) and wins, as on the Mac.</summary>
    public string? Error { get; private set; }

    /// <summary>The failure is Go's refusal of the password (its kind says so), so the field is marked and a screen reader hears why.</summary>
    public bool ErrorAboutPassword { get; private set; }

    public string? Notice { get; private set; }

    /// <summary>The position the person gave the switch while Go works on it.</summary>
    public bool? Pending { get; private set; }

    public int ErrorEvent { get; private set; }
    public int NoticeEvent { get; private set; }

    public string? EffectiveError => Status?.Error ?? Error;

    /// <summary>The Mac shows good news only while nothing needs attention.</summary>
    public string? ShownNotice => EffectiveError is null ? Notice : null;

    /// <summary>Only a failure of the controller is about the password: the status' own error is the service's.</summary>
    public bool PasswordMarked => ErrorAboutPassword && Status?.Error is null;

    public bool ShownEnabled => Pending ?? Status?.Enabled ?? false;

    /// <summary>The switch can be used once a password is saved, or to turn off what is on (the Mac's rule).</summary>
    public bool CanSwitch => Status is { } status && (status.Configured || status.Enabled);

    /// <summary>Starts a read, unless Go is already working: a poll that comes while a change is on its way is dropped, as on the Mac.</summary>
    public bool BeginRead()
    {
        if (Busy != PhoneBusy.No) return false;
        Busy = PhoneBusy.Reading;
        return true;
    }

    public void Read(RemoteStatus status)
    {
        Status = status;
        Error = null;
        ErrorAboutPassword = false;
        Busy = PhoneBusy.No;
        Settle();
    }

    /// <summary>A read that failed keeps the status the page already has, and says why.</summary>
    public void ReadFailed(string why)
    {
        Error = why;
        ErrorAboutPassword = false;
        Busy = PhoneBusy.No;
        Settle();
    }

    public PhoneAsk Ask(bool on)
    {
        if (Status is null) return PhoneAsk.Revert;
        if (ShownEnabled == on) return PhoneAsk.Ignore;
        if (Busy != PhoneBusy.No) return PhoneAsk.Refuse;
        if (on && !Status.Configured) return PhoneAsk.Revert;
        Busy = PhoneBusy.Changing;
        Pending = on;
        Notice = null;
        Settle();
        return PhoneAsk.Send;
    }

    /// <summary>The Mac's save: one at a time, and it clears the failure and the good news first.</summary>
    public bool BeginConfigure()
    {
        if (Busy != PhoneBusy.No) return false;
        Busy = PhoneBusy.Changing;
        Error = null;
        ErrorAboutPassword = false;
        Notice = null;
        Settle();
        return true;
    }

    /// <summary>The password is saved and access is not turned on yet: Go's answer replaces the status while the change goes on.</summary>
    public void Configured(RemoteStatus status)
    {
        Status = status;
        Settle();
    }

    /// <summary>Go's answer to a change replaces what the page shows, and the sentence is told once.</summary>
    public void Changed(RemoteStatus status, string notice)
    {
        Status = status;
        Error = null;
        ErrorAboutPassword = false;
        Notice = notice;
        Pending = null;
        Busy = PhoneBusy.No;
        Settle();
    }

    /// <summary>A change failed: Go's sentence (or the system's), and the status the page had stays.</summary>
    public void ChangeFailed(string why, bool aboutPassword)
    {
        Error = why;
        ErrorAboutPassword = aboutPassword;
        Pending = null;
        Busy = PhoneBusy.No;
        Settle();
    }

    // A sentence is told once per event, so a failure that comes back after it was cleared is heard again: the counters move whenever what is
    // shown differs from what was last shown.
    private void Settle()
    {
        if (EffectiveError != toldError)
        {
            ErrorEvent++;
            toldError = EffectiveError;
        }
        if (ShownNotice != toldNotice)
        {
            NoticeEvent++;
            toldNotice = ShownNotice;
        }
    }
}
