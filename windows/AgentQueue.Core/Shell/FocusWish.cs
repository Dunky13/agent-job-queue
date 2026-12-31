namespace AgentQueue.Core.Shell;

/// <summary>Who has the keyboard when the wish is tried: nobody or the window's title bar (where focus starts), a control of the page, or something else the person moved it to.</summary>
public enum FocusHolder { Default, Page, Other }

/// <summary>
/// A page's wish for the keyboard when it arrives, held until it can be granted. Asked once at arrival it can lose: the window may not be active yet (Windows does not always bring
/// a new window to the front, and the framework then puts focus on the title bar when it does activate), or the page may not be laid out. So the wish is tried at every event
/// that can change that (the page loaded, the window activated, the window shown), is given exactly once, and is dropped, never granted, once the keyboard is anywhere the person put it.
/// </summary>
public sealed class FocusWish
{
    private TaskCompletionSource settled = new(TaskCreationOptions.RunContinuationsAsynchronously);

    /// <summary>The page wants the keyboard and has not had it yet.</summary>
    public bool Pending { get; private set; }

    /// <summary>Why a wish is still pending, or how it ended: what a report can say about the keyboard.</summary>
    public string State { get; private set; } = "none";

    public bool WindowActive { get; set; }

    public bool PageReady { get; set; }

    /// <summary>Completes when the wish ends, given or dropped.</summary>
    public Task Settled => settled.Task;

    /// <summary>
    /// Who has the keyboard, from what is known of the element that has it: whether there is one, whether it is in the page or in the title bar, and whether it sits inside
    /// something that is no longer shown (the navigation view, the startup bar or the hint, which the page hides as it arrives). The framework may still name an element in a
    /// part that was just hidden; that is not somewhere the person put the keyboard, it is where it was, so it counts as where it starts.
    /// </summary>
    public static FocusHolder Classify(bool anyElement, bool inPage, bool inTitleBar, bool hiddenAncestor) =>
        inPage ? FocusHolder.Page : !anyElement || inTitleBar || hiddenAncestor ? FocusHolder.Default : FocusHolder.Other;

    /// <summary>The page arrived and wants the keyboard.</summary>
    public void Wish()
    {
        if (!Pending) settled = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        Pending = true;
        State = "pending: not tried yet";
    }

    /// <summary>
    /// Tries the wish. <paramref name="give"/> puts the keyboard on the page and says whether it took. It is called only when the window is active and the page is ready, and only
    /// while the keyboard is still where it starts; once it took, or the keyboard is on the page or has been moved elsewhere, the wish is over.
    /// </summary>
    public void Try(FocusHolder holder, Func<bool> give)
    {
        if (!Pending) return;
        switch (holder)
        {
            case FocusHolder.Other:
                End("dropped: the keyboard was moved elsewhere");
                return;
            case FocusHolder.Page:
                End("given");
                return;
        }
        if (!WindowActive)
        {
            State = "pending: the window is not active";
            return;
        }
        if (!PageReady)
        {
            State = "pending: the page is not laid out";
            return;
        }
        if (give()) End("given");
        else State = "pending: the control could not take it";
    }

    private void End(string state)
    {
        Pending = false;
        State = state;
        settled.TrySetResult();
    }
}
