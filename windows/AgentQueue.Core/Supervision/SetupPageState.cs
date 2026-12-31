namespace AgentQueue.Core.Supervision;

/// <summary>
/// When the setup page is up, apart from how it is drawn. A page that came up by itself (a requirement, a wait that ran out, a check that could not answer) leaves by
/// itself once Go says there is nothing to do; a page a person asked for (<c>--setup</c>, or a press of Check again) is theirs, and stays, with the question and the
/// all-clear in words, until they press Done. Done keeps a requirement down until the answer changes or a person asks for the page again.
/// </summary>
public sealed class SetupPageState
{
    private SetupState? dismissed;
    private bool requested, pressed;

    /// <summary>Whether the page is up now.</summary>
    public bool Visible { get; private set; }

    /// <summary>Whether it has been up at any time: a start with a sound install never shows it.</summary>
    public bool EverShown { get; private set; }

    /// <summary>The page was asked for by name (<c>--setup</c>, a second launch's too): it is a person's, whatever the answer.</summary>
    public void Request()
    {
        requested = true;
        dismissed = null;
    }

    /// <summary>A press of Check again.</summary>
    public void Press() => pressed = true;

    /// <summary>Done: the page goes, and what it showed stays down until the answer changes.</summary>
    public void Dismiss(SetupState? shown)
    {
        dismissed = shown;
        requested = pressed = false;
        Visible = false;
    }

    /// <summary>
    /// Takes a state and says whether the page is up for it. A requirement put down with Done stays down through a crash of the helpers (that changes the startup line, not
    /// the page); it comes back when an attempt is refused for it, which publishes it as a new, blocking state.
    /// </summary>
    public bool Update(SetupState state)
    {
        // A question being asked is a new beginning: what was put down is no longer the answer.
        if (state.Kind == SetupKind.Checking) dismissed = null;
        if (ReferenceEquals(state, dismissed))
        {
            Visible = false;
            return false;
        }
        Visible = state.ShowsPage(requested || pressed, Visible);
        EverShown |= Visible;
        return Visible;
    }
}
