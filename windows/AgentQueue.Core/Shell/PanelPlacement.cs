namespace AgentQueue.Core.Shell;

/// <summary>A rectangle in physical screen pixels, as Windows reports them: left and top are inside, right and bottom are the first pixels outside.</summary>
public readonly record struct ScreenRect(int Left, int Top, int Right, int Bottom)
{
    public int Width => Right - Left;
    public int Height => Bottom - Top;
    public int CenterX => Left + (Width / 2);
    public int CenterY => Top + (Height / 2);
}

/// <summary>The edge of the screen the notification area is on, which is the side the panel opens away from.</summary>
public enum PanelEdge { Bottom, Top, Left, Right }

/// <summary>Where the quick panel goes, in physical pixels: its rectangle, the edge it opens from and whether its content is taller than the screen allows.</summary>
public readonly record struct PanelFrame(int X, int Y, int Width, int Height, PanelEdge Edge, bool Scrolls);

/// <summary>
/// Where the quick panel stands: at the notification-area icon's corner of the screen, whichever edge the taskbar is on, on whichever monitor the icon
/// is on and at whatever scale that monitor has (the Mac's panel hangs under its status item, <c>positionPanel</c>). Pure arithmetic over the rectangles Windows
/// reports, so the shell only asks Windows for them and applies the answer.
/// </summary>
public static class PanelPlacement
{
    /// <summary>The panel's width in device-independent pixels (<c>panelWidth</c> in <c>design/tokens.json</c>, the Mac's panel width).</summary>
    public const int WidthDip = 360;

    /// <summary>The space between the panel and the screen's edge, and between the panel and the icon, in device-independent pixels (the Mac's 8 and 4).</summary>
    public const int MarginDip = 8, GapDip = 4;

    /// <summary>
    /// Which edge the icon's taskbar is on. A docked taskbar takes its strip out of the work area, so the edge is the one the work area has left; with
    /// the taskbar hidden (or none docked) it is the monitor's edge nearest the icon. When the icon is in the overflow flyout, which stands inside the work area
    /// above the taskbar, the docked edge still decides, so the panel opens the way the flyout does.
    /// </summary>
    public static PanelEdge EdgeOf(ScreenRect monitor, ScreenRect work, ScreenRect icon)
    {
        List<(PanelEdge Edge, int Distance)> docked = [];
        if (work.Bottom < monitor.Bottom) docked.Add((PanelEdge.Bottom, monitor.Bottom - icon.CenterY));
        if (work.Top > monitor.Top) docked.Add((PanelEdge.Top, icon.CenterY - monitor.Top));
        if (work.Left > monitor.Left) docked.Add((PanelEdge.Left, icon.CenterX - monitor.Left));
        if (work.Right < monitor.Right) docked.Add((PanelEdge.Right, monitor.Right - icon.CenterX));
        if (docked.Count == 0)
        {
            docked.Add((PanelEdge.Bottom, monitor.Bottom - icon.CenterY));
            docked.Add((PanelEdge.Top, icon.CenterY - monitor.Top));
            docked.Add((PanelEdge.Left, icon.CenterX - monitor.Left));
            docked.Add((PanelEdge.Right, monitor.Right - icon.CenterX));
        }
        // The nearest wins; a tie keeps the order above (bottom first, the usual taskbar).
        return docked.MinBy(d => d.Distance).Edge;
    }

    /// <summary>
    /// A point where the icon would be when the shell has not placed it yet or does not say: the end of the taskbar, the corner of the work area on the docked edge
    /// (bottom right where nothing is docked).
    /// </summary>
    public static ScreenRect IconWhenUnknown(ScreenRect monitor, ScreenRect work)
    {
        if (work.Top > monitor.Top) return new ScreenRect(work.Right - 1, work.Top - 1, work.Right, work.Top);
        if (work.Left > monitor.Left) return new ScreenRect(work.Left - 1, work.Bottom - 1, work.Left, work.Bottom);
        if (work.Right < monitor.Right) return new ScreenRect(work.Right, work.Bottom - 1, work.Right + 1, work.Bottom);
        return new ScreenRect(work.Right - 1, work.Bottom, work.Right, work.Bottom + 1);
    }

    /// <summary>
    /// The panel's frame. <paramref name="scale"/> is the monitor's scale (1.0 at 100 %, 2.0 at 200 %) and <paramref name="contentHeightDip"/> what the content
    /// needs; a content taller than the work area gives the whole work area (less the margins) and <see cref="PanelFrame.Scrolls"/>, so the list scrolls.
    /// The panel is centered on the icon along the edge, then kept inside the work area, so it never covers the taskbar or leaves the monitor.
    /// </summary>
    public static PanelFrame Place(ScreenRect icon, ScreenRect monitor, ScreenRect work, double scale, int contentHeightDip, int widthDip = WidthDip)
    {
        if (scale <= 0 || double.IsNaN(scale)) throw new ArgumentOutOfRangeException(nameof(scale), scale, "A monitor's scale is positive.");
        var margin = (int)Math.Round(MarginDip * scale);
        var gap = (int)Math.Round(GapDip * scale);
        var width = Math.Min((int)Math.Round(widthDip * scale), Math.Max(1, work.Width - (2 * margin)));
        var wanted = (int)Math.Round(Math.Max(0, contentHeightDip) * scale);
        var room = Math.Max(1, work.Height - (2 * margin));
        var height = Math.Min(wanted, room);
        var edge = EdgeOf(monitor, work, icon);
        var (x, y) = edge switch
        {
            PanelEdge.Bottom => (icon.CenterX - (width / 2), icon.Top - gap - height),
            PanelEdge.Top => (icon.CenterX - (width / 2), icon.Bottom + gap),
            PanelEdge.Left => (icon.Right + gap, icon.CenterY - (height / 2)),
            _ => (icon.Left - gap - width, icon.CenterY - (height / 2)),
        };
        return new PanelFrame(Fit(x, work.Left + margin, work.Right - margin - width), Fit(y, work.Top + margin, work.Bottom - margin - height), width, height, edge, wanted > room);
    }

    // A screen too small for the margins gives the low end, never an exception from the window's own arithmetic.
    private static int Fit(int value, int low, int high) => Math.Max(low, Math.Min(value, high));
}
