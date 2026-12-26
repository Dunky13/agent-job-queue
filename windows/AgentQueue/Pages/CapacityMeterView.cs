using AgentQueue.Core.Contract;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Automation.Provider;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Shapes;

namespace AgentQueue.Pages;

/// <summary>
/// One resource as a bar: the queue's share (the accent, or a tone), then other apps' share, then the free rest, with an optional mark where the
/// headroom starts (the Mac's <c>CapacityMeter</c>). The shares are star columns, so the bar follows the width it is given. To UI Automation it
/// is one progress bar with a name and a read-only value from 0 to 1 (the used share); the words around it are the page's, hidden from the
/// control view so nothing is read twice.
/// </summary>
internal sealed class CapacityMeterView : Grid
{
    /// <summary>The gap between the queue's share and other apps' share, in pixels.</summary>
    public const double Gap = 2;

    private readonly double thickness;
    private readonly Border track, queue = new(), other = new();
    private readonly Grid segments = new();
    private readonly Grid markLayer = new();
    private readonly Rectangle mark = new() { Width = 4, HorizontalAlignment = HorizontalAlignment.Right, VerticalAlignment = VerticalAlignment.Center, Margin = new Thickness(0, 0, -2, 0) };
    private Tone? fill;
    private bool fillShown;

    /// <param name="thickness">The bar's height; the mark is taller than it.</param>
    public CapacityMeterView(double thickness)
    {
        this.thickness = thickness;
        Height = thickness + 6;
        track = new Border { Height = thickness, CornerRadius = new CornerRadius(thickness / 2), VerticalAlignment = VerticalAlignment.Center, Style = Ui.Style("AqMeterTrackStyle") };
        foreach (var width in new[] { 0.0, 0.0, 1.0 }) segments.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(width, GridUnitType.Star) });
        segments.Height = thickness;
        segments.VerticalAlignment = VerticalAlignment.Center;
        Grid.SetColumn(other, 1);
        other.Style = Ui.Style("AqMeterOtherStyle");
        segments.Children.Add(queue);
        segments.Children.Add(other);
        markLayer.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        markLayer.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(0, GridUnitType.Star) });
        mark.Height = thickness + 6;
        mark.Style = Ui.Style("AqMeterMarkStyle");
        markLayer.Children.Add(mark);
        foreach (var layer in new UIElement[] { track, segments, markLayer })
        {
            Children.Add(layer);
            // The bar is one element to a screen reader; its parts are drawing.
            AutomationProperties.SetAccessibilityView(layer, AccessibilityView.Raw);
        }
    }

    /// <summary>The share of the resource in use (the queue's and other apps' together), which is the value UI Automation reads.</summary>
    public double Used { get; private set; }

    /// <summary>The bar's width in the share it gives each part, for the launch check: the queue's, other apps' and the free share.</summary>
    public (double Queue, double Other, double Free) Shares => (segments.ColumnDefinitions[0].Width.Value, segments.ColumnDefinitions[1].Width.Value, segments.ColumnDefinitions[2].Width.Value);

#if TEST_HOOKS
    /// <summary>The track, the two shares and the mark, for the launch check's contrast proof.</summary>
    public (Border Track, Border Queue, Border Other, Rectangle Mark) Parts => (track, queue, other, mark);
#endif

    /// <summary>Whether the headroom mark is drawn.</summary>
    public bool MarkShown => markLayer.Visibility == Visibility.Visible;

    /// <summary>Draws the shares (each clamped to the bar, the queue's first) and the mark; <paramref name="tone"/> colors the queue's part (null is the accent).</summary>
    public void Show(double queueShare, double otherShare, double? headroomShare, Tone? tone, string name)
    {
        var first = Math.Clamp(double.IsFinite(queueShare) ? queueShare : 0, 0, 1);
        var second = Math.Min(Math.Clamp(double.IsFinite(otherShare) ? otherShare : 0, 0, 1), 1 - first);
        segments.ColumnDefinitions[0].Width = new GridLength(first, GridUnitType.Star);
        segments.ColumnDefinitions[1].Width = new GridLength(second, GridUnitType.Star);
        segments.ColumnDefinitions[2].Width = new GridLength(1 - first - second, GridUnitType.Star);
        Used = first + second;
        // The ends of the filled part are round where they touch the track's ends: the first part's left, and the last part's right when it reaches the end.
        var round = thickness / 2;
        var full = Used >= 0.995;
        var tail = second > 0 ? 0 : (full ? round : 0);
        queue.CornerRadius = new CornerRadius(round, tail, tail, round);
        var otherLeft = first > 0 ? 0 : round;
        var otherRight = full ? round : 0;
        other.CornerRadius = new CornerRadius(otherLeft, otherRight, otherRight, otherLeft);
        // Where the queue's share meets other apps' share there is a gap: the two can be the same lightness (a user's accent, a theme), so the
        // boundary is not left to color.
        other.Margin = new Thickness(first > 0 ? Gap : 0, 0, 0, 0);
        queue.Visibility = first > 0 ? Visibility.Visible : Visibility.Collapsed;
        other.Visibility = second > 0 ? Visibility.Visible : Visibility.Collapsed;
        if (!fillShown || fill != tone)
        {
            queue.Style = Ui.Style("AqMeterFill" + (tone?.ToString() ?? "Accent") + "Style");
            (fill, fillShown) = (tone, true);
        }
        markLayer.Visibility = headroomShare is null ? Visibility.Collapsed : Visibility.Visible;
        if (headroomShare is { } kept)
        {
            var freeSide = Math.Clamp(kept, 0, 1);
            markLayer.ColumnDefinitions[0].Width = new GridLength(1 - freeSide, GridUnitType.Star);
            markLayer.ColumnDefinitions[1].Width = new GridLength(freeSide, GridUnitType.Star);
        }
        // The name carries the numbers in words; the value is read from the peer when asked.
        if (AutomationProperties.GetName(this) != name) AutomationProperties.SetName(this, name);
    }

    protected override AutomationPeer OnCreateAutomationPeer() => new CapacityMeterPeer(this);
}

internal sealed class CapacityMeterPeer(CapacityMeterView owner) : FrameworkElementAutomationPeer(owner), IRangeValueProvider
{
    protected override AutomationControlType GetAutomationControlTypeCore() => AutomationControlType.ProgressBar;

    protected override string GetClassNameCore() => nameof(CapacityMeterView);

    protected override object GetPatternCore(PatternInterface pattern) => pattern == PatternInterface.RangeValue ? this : base.GetPatternCore(pattern);

    public bool IsReadOnly => true;

    public double LargeChange => 0;

    public double Maximum => 1;

    public double Minimum => 0;

    public double SmallChange => 0;

    public double Value => owner.Used;

    public void SetValue(double value) => throw new InvalidOperationException("A meter shows a measurement; it cannot be set.");
}
