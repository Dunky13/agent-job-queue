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
        if (WindowPlacement.Restore(saved, work) is not { } frame) return false;
        // Moved first: on a monitor with another scale Windows resizes the window as it arrives there.
        AppWindow.Move(new Windows.Graphics.PointInt32(frame.Left, frame.Top));
        AppWindow.Resize(new Windows.Graphics.SizeInt32(frame.Width, frame.Height));
        return true;
    }

    // Kept when the window closes and when the app quits. A minimized or maximized window keeps the place it had before.
    private void SavePlacement()
    {
        if (PlacementFile is not { } file || !AppWindow.IsVisible || AppWindow.Presenter is not OverlappedPresenter { State: OverlappedPresenterState.Restored }) return;
        try
        {
            Directory.CreateDirectory(Path.GetDirectoryName(Path.GetFullPath(file))!);
            File.WriteAllText(file, Frame);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            Fault.Note("The window's place could not be kept: " + error.Message);
        }
    }

    internal string Frame => WindowPlacement.Write(new ScreenRect(AppWindow.Position.X, AppWindow.Position.Y, AppWindow.Position.X + AppWindow.Size.Width, AppWindow.Position.Y + AppWindow.Size.Height));
}
