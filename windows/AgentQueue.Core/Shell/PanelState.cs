namespace AgentQueue.Core.Shell;

/// <summary>How the panel was asked for: with the pointer (a click on the icon) or with the keyboard (Enter or Space on the focused icon).</summary>
public enum PanelInput { Mouse, Keyboard }

/// <summary>Why the panel closed.</summary>
public enum PanelClosed { Escape, LostActivation, Icon, MainWindow, Menu, Action }

/// <summary>What the shell does for an icon selection.</summary>
public enum PanelStep { Open, Close, Ignore }

/// <summary>
/// Whether the quick panel is open, and what each way of closing it leaves behind (the Mac's <c>QueueMenuBarController.togglePanel</c> and
/// <c>closePanel</c>). One rule is Windows' own: a click on the icon first takes the activation from the open panel, which closes it, and then arrives as
/// a selection; without a note of that press the selection would open the panel again, so a press that closed it on the icon swallows the selection
/// that follows. Nothing here reads the clock.
/// </summary>
public sealed class PanelState
{
    private bool swallowSelection;

    public bool IsOpen { get; private set; }

    /// <summary>How the open panel was asked for, which decides how its first focus looks (a ring for the keyboard, none for the pointer).</summary>
    public PanelInput? OpenedBy { get; private set; }

    public PanelClosed? LastClosed { get; private set; }

    /// <summary>A left click or Enter or Space on the icon: opens a closed panel, closes an open one, and ignores the selection that finished the press which closed it.</summary>
    public PanelStep Select(PanelInput by)
    {
        if (IsOpen)
        {
            Close(PanelClosed.Icon);
            return PanelStep.Close;
        }
        if (swallowSelection)
        {
            swallowSelection = false;
            return PanelStep.Ignore;
        }
        IsOpen = true;
        OpenedBy = by;
        LastClosed = null;
        return PanelStep.Open;
    }

    /// <summary>Closes the panel; false when it was not open. A close of any kind forgets a press that was waiting to be swallowed, except the loss of activation.</summary>
    public bool Close(PanelClosed reason)
    {
        swallowSelection = false;
        if (!IsOpen) return false;
        IsOpen = false;
        OpenedBy = null;
        LastClosed = reason;
        return true;
    }

    /// <summary>The panel lost the activation, the way any flyout closes. <paramref name="pressedOnIcon"/> says the press that took it is on the icon.</summary>
    public bool LostActivation(bool pressedOnIcon)
    {
        var closed = Close(PanelClosed.LostActivation);
        swallowSelection = closed && pressedOnIcon;
        return closed;
    }

    /// <summary>Another icon event (the context menu, a release elsewhere) says the press that closed the panel did not become a selection.</summary>
    public void PressEnded() => swallowSelection = false;

    /// <summary>
    /// Whether the keyboard goes back to where it was before the panel opened. After Escape or a second click on the icon it does; after losing the activation the
    /// person has chosen another window, and after opening the main window, the menu or an action that window or menu is where the keyboard should be.
    /// </summary>
    public static bool ReturnsFocus(PanelClosed reason) => reason is PanelClosed.Escape or PanelClosed.Icon;
}
