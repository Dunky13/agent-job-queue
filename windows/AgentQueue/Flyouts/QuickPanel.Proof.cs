#if TEST_HOOKS
using Microsoft.UI.Windowing;

namespace AgentQueue.Flyouts;

internal sealed partial class QuickPanel
{
    internal int Opens { get; private set; }

    internal bool Listening => listening;

    /// <summary>Completes when the wish for the keyboard has ended, given or dropped, and what is said of it.</summary>
    internal Task FocusSettled => focus.Settled;

    internal string FocusWishState => focus.State;

    internal bool ElapsedRunning => elapsed.IsEnabled;

    internal PanelView? View => view;

    internal AppWindow? AppFrame => window?.AppWindow;

    internal IntPtr Handle => handle;

    /// <summary>The window that had the keyboard when the panel opened, which Escape gives it back to.</summary>
    internal IntPtr Previous => previous;

    /// <summary>How many times the panel drew a status over its life: a hidden panel draws none.</summary>
    internal int Renders => view?.Renders ?? 0;

    internal int Ticks => view?.Ticks ?? 0;
}
#endif
