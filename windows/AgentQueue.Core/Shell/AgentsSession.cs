using AgentQueue.Core.Contract;

namespace AgentQueue.Core.Shell;

public enum AgentsBusy { No, Reading, Changing }

/// <summary>What the page does with a switch that was turned.</summary>
public enum AgentsAsk
{
    /// <summary>Send the change to Go: it is one at a time, the switch shows the person's position until Go answers.</summary>
    Send,

    /// <summary>Nothing new: the switch already shows what the page holds, so this is the same position said again.</summary>
    Ignore,

    /// <summary>Go is working on another change or a read: say so, and put the switch back.</summary>
    Refuse,

    /// <summary>The agent cannot be changed (Go gave a reason, or it is not in the list): put the switch back to what is installed.</summary>
    Revert,
}

/// <summary>
/// What Settings > Agents holds between Go's answers, as the Mac's <c>AgentIntegrationStore</c> does: the last status, whether a read or a change is
/// on its way, the change the person asked for (which the switch shows until Go answers), and the failure and good-news lines. It decides nothing
/// about the agents themselves (Go does, ADR 0014); it decides what the page may do next, so a Refresh during a change cannot snap a switch back and
/// a repeated notification cannot send a second change. The counters tell the page when a sentence is new, so it is announced once per event and a
/// redraw never says it again.
/// </summary>
public sealed class AgentsSession
{
    public AgentIntegration? Status { get; private set; }
    public AgentsBusy Busy { get; private set; }
    public string? Error { get; private set; }

    /// <summary>The agent a failed change was for, so its switch is marked.</summary>
    public string? ErrorAbout { get; private set; }

    public int ErrorEvent { get; private set; }
    public string? Notice { get; private set; }
    public int NoticeEvent { get; private set; }

    /// <summary>The change on its way, as the person asked for it (the Mac's <c>selected</c>).</summary>
    public (string Id, bool On)? Pending { get; private set; }

    /// <summary>What an agent's switch shows: the person's request while Go works on it, else what Go says is installed.</summary>
    public bool Shown(string id) =>
        Pending is { } pending && pending.Id == id ? pending.On : Status?.Runners.FirstOrDefault(r => r.Id == id)?.Configured ?? false;

    /// <summary>Starts a read, unless Go is already working: a read that comes while a change is on its way is dropped, as on the Mac.</summary>
    public bool BeginRead()
    {
        if (Busy != AgentsBusy.No) return false;
        Busy = AgentsBusy.Reading;
        return true;
    }

    public void Read(AgentIntegration status)
    {
        Status = status;
        Error = ErrorAbout = null;
        Busy = AgentsBusy.No;
    }

    /// <summary>A read that failed keeps the status the page already has, and says why.</summary>
    public void ReadFailed(string why)
    {
        Fail(why, about: null);
        Busy = AgentsBusy.No;
    }

    /// <summary>The person turned a switch: what the page does with it.</summary>
    public AgentsAsk Ask(string id, bool on)
    {
        if (Shown(id) == on) return AgentsAsk.Ignore;
        if (Busy != AgentsBusy.No) return AgentsAsk.Refuse;
        if (Status?.Runners.Any(r => r.Id == id && r.Error is null) != true) return AgentsAsk.Revert;
        Busy = AgentsBusy.Changing;
        Pending = (id, on);
        Notice = null;
        Error = ErrorAbout = null;
        return AgentsAsk.Send;
    }

    /// <summary>Go's answer to a change replaces what the page shows, and the sentence is told once.</summary>
    public void Changed(AgentIntegration status)
    {
        Status = status;
        Notice = AgentsWords.Saved;
        NoticeEvent++;
        Pending = null;
        Busy = AgentsBusy.No;
    }

    /// <summary>
    /// A change failed: Go's words with the Mac's hint. An earlier change may have been made in part, so the page reads the files again and passes what it
    /// found; the switches then show what is installed, not what failed to save.
    /// </summary>
    public void ChangeFailed(string why, AgentIntegration? latest)
    {
        if (latest is not null) Status = latest;
        Fail(AgentsWords.RetryAfter(why), Pending?.Id);
        Pending = null;
        Busy = AgentsBusy.No;
    }

    private void Fail(string sentence, string? about)
    {
        Error = sentence;
        ErrorAbout = about;
        ErrorEvent++;
    }
}
