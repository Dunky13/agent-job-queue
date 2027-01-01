namespace AgentQueue.Core.Shell;

/// <summary>How the panel was asked for: with the mouse (a click on the icon) or with the keyboard (Enter or Space on the focused icon).</summary>
public enum PanelInput { Mouse, Keyboard }

/// <summary>Why the panel closed.</summary>
public enum PanelClosed { Escape, LostActivation, Icon, MainWindow, Menu, Quit, Failed }

/// <summary>What the shell does for an icon gesture.</summary>
public enum PanelStep { Open, Close, Ignore, OpenWindow }

/// <summary>
/// Whether the quick panel is open, and what the icon's gestures do to it (the Mac's <c>QueueMenuBarController.togglePanel</c>, <c>closePanel</c> and
/// <c>activate</c>). Nothing here reads the clock or the mouse button; it is decided from the order of the events and from what each says.
/// <list type="bullet">
/// <item>A click on the icon first takes the activation from an open panel, which closes it, and then arrives as a press and a selection. A press that began with the panel
/// open (or that took it away: <see cref="LostActivation"/> says the activation went to the taskbar under the pointer, which a press on the icon does) must not
/// open it again with its selection. The note a loss leaves is only for the press that follows it: any other icon event clears it, and the next press decides afresh, so the icon
/// never stays dead, and a click is eaten only in the rare case of a loss that looked like a press on the icon and was not (the pointer resting on the icon while Alt+Tab went
/// to the taskbar), once.</item>
/// <item>Enter or Space on the focused icon may be reported twice for the one key press, and the panel that opened takes the keyboard from the icon, so a key selection that
/// finds the panel open is that repeat and is ignored. The keyboard closes the panel with Escape.</item>
/// <item>A double click on the icon opens the window, as on the Mac, whatever the first click did.</item>
/// </list>
/// </summary>
public sealed class PanelState
{
    // The activation was taken from the panel by a press on the icon that has not been reported yet.
    private bool lossPending;
    // For the press in progress: the panel was open when it began. Null when no press has been reported (the selection then reads the loss note instead).
    private bool? pressOpen;

    public bool IsOpen { get; private set; }

    /// <summary>The left button went down on the icon.</summary>
    public void ButtonDown()
    {
        pressOpen = IsOpen || lossPending;
        lossPending = false;
    }

    /// <summary>Another event of the icon (the pointer moving over it, a tip): the press that closed the panel, if there was one, is not the next thing that happens.</summary>
    public void Other() => lossPending = false;

    /// <summary>A left click or Enter or Space on the icon: opens a closed panel, closes an open one after a click, and ignores what a press that began with the panel open ends with.</summary>
    public PanelStep Select(PanelInput by)
    {
        var began = pressOpen ?? lossPending;
        (pressOpen, lossPending) = (null, false);
        if (by == PanelInput.Keyboard) return IsOpen ? PanelStep.Ignore : Open();
        if (IsOpen)
        {
            Close();
            return PanelStep.Close;
        }
        return began ? PanelStep.Ignore : Open();
    }

    /// <summary>A double click on the icon: the window, and nothing left for the release that ends it to do.</summary>
    public PanelStep DoubleClick()
    {
        Close();
        (pressOpen, lossPending) = (true, false);
        return PanelStep.OpenWindow;
    }

    /// <summary>Closes the panel; false when it was not open.</summary>
    public bool Close()
    {
        var was = IsOpen;
        IsOpen = false;
        return was;
    }

    /// <summary>The panel lost the activation, the way any flyout closes. <paramref name="toTheIcon"/> says it went to the taskbar while the pointer is over the icon.</summary>
    public bool LostActivation(bool toTheIcon)
    {
        var closed = Close();
        lossPending = closed && toTheIcon && pressOpen is null;
        return closed;
    }

    /// <summary>
    /// Whether the keyboard goes back to where it was before the panel opened. After Escape or a second click on the icon it does; after losing the activation the
    /// person has chosen another window, and after opening the main window, the menu or an action that window or menu is where the keyboard should be.
    /// </summary>
    public static bool ReturnsFocus(PanelClosed reason) => reason is PanelClosed.Escape or PanelClosed.Icon;

    private PanelStep Open()
    {
        IsOpen = true;
        return PanelStep.Open;
    }
}
