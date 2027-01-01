using AgentQueue.Core.Shell;
using Microsoft.UI.Windowing;

namespace AgentQueue;

public sealed partial class MainWindow
{
    // The app's own state file; a recorded run (captures, proofs) keeps none unless it names one.
    private string? PlacementFile => options.WindowState ?? (options.StatusFixture is null ? UiState.Marker("window") : null);

    /// <summary>Puts the window where it was, when a monitor is still there; false leaves the default size, centred.</summary>
    private bool RestorePlacement()
    {
        if (PlacementFile is not { } file || options.WindowWidth is not null) return false;
        string? saved;
        try
        {
            saved = File.Exists(file) ? File.ReadAllText(file) : null;
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            Fault.Note("The window's place could not be read: " + error.Message);
            return false;
        }
        // Read by index: enumerating this WinRT list with foreach fails.
        var displays = DisplayArea.FindAll();
        var work = new List<ScreenRect>();
        for (var i = 0; i < displays.Count; i++)
        {
            var area = displays[i].WorkArea;
            work.Add(new ScreenRect(area.X, area.Y, area.X + area.Width, area.Y + area.Height));
        }
        if (WindowPlacement.Restore(saved, work) is not { } place) return false;
        var frame = place.Frame;
        (normal, maximized, maximizeWhenShown) = (frame, place.Maximized, place.Maximized);
        // Moved first: on a monitor with another scale Windows resizes the window as it arrives there.
        AppWindow.Move(new Windows.Graphics.PointInt32(frame.Left, frame.Top));
        AppWindow.Resize(new Windows.Graphics.SizeInt32(frame.Width, frame.Height));
        return true;
    }

    // The size and place while neither maximized nor minimized, whether the window was maximized, and whether it has been shown at all: a start that
    // showed no window has nothing new to keep.
    private ScreenRect? normal;
    private bool maximized, maximizeWhenShown, shownOnce;

    // At every move, size and show. A minimized window keeps what it had.
    private void TrackPlacement()
    {
        if (!AppWindow.IsVisible || AppWindow.Presenter is not OverlappedPresenter presenter || presenter.State == OverlappedPresenterState.Minimized) return;
        maximized = presenter.State == OverlappedPresenterState.Maximized;
        if (!maximized) normal = new ScreenRect(AppWindow.Position.X, AppWindow.Position.Y, AppWindow.Position.X + AppWindow.Size.Width, AppWindow.Position.Y + AppWindow.Size.Height);
    }

    // Called when the window is shown: one that was maximized is maximized now, not before, which would show it.
    private void PlacementShown()
    {
        shownOnce = true;
        if (maximizeWhenShown && AppWindow.Presenter is OverlappedPresenter presenter) presenter.Maximize();
        maximizeWhenShown = false;
        TrackPlacement();
    }

    // Kept when the window closes and when the app quits.
    private void SavePlacement()
    {
        if (PlacementFile is not { } file || !shownOnce || normal is not { } frame) return;
        try
        {
            Directory.CreateDirectory(Path.GetDirectoryName(Path.GetFullPath(file))!);
            File.WriteAllText(file, WindowPlacement.Write(frame, maximized));
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            Fault.Note("The window's place could not be kept: " + error.Message);
        }
    }

    internal string Frame => WindowPlacement.Write(new ScreenRect(AppWindow.Position.X, AppWindow.Position.Y, AppWindow.Position.X + AppWindow.Size.Width, AppWindow.Position.Y + AppWindow.Size.Height));

#if TEST_HOOKS
    internal bool IsMaximized => AppWindow.Presenter is OverlappedPresenter { State: OverlappedPresenterState.Maximized };
#endif
}
