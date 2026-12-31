using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;
using Windows.Foundation;

namespace AgentQueue.Pages;

/// <summary>
/// Children left to right, wrapping to the next line when one is full, so no chip is dropped (the Mac's <c>FlowLayout</c>
/// for tags). A chip's own label stays on one line and shortens when it is wider than the row.
/// </summary>
internal sealed class FlowPanel : Panel
{
    public double Spacing { get; set; }

    protected override Size MeasureOverride(Size available)
    {
        double x = 0, y = 0, lineHeight = 0, widest = 0;
        foreach (var child in Children)
        {
            child.Measure(new Size(available.Width, double.PositiveInfinity));
            var size = child.DesiredSize;
            if (x > 0 && x + size.Width > available.Width)
            {
                y += lineHeight + Spacing;
                (x, lineHeight) = (0, 0);
            }
            x += size.Width + Spacing;
            lineHeight = Math.Max(lineHeight, size.Height);
            widest = Math.Max(widest, x - Spacing);
        }
        return new Size(double.IsInfinity(available.Width) ? widest : Math.Min(widest, available.Width), y + lineHeight);
    }

    protected override Size ArrangeOverride(Size final)
    {
        double x = 0, y = 0, lineHeight = 0;
        foreach (var child in Children)
        {
            var size = child.DesiredSize;
            if (x > 0 && x + size.Width > final.Width)
            {
                y += lineHeight + Spacing;
                (x, lineHeight) = (0, 0);
            }
            child.Arrange(new Rect(x, y, Math.Min(size.Width, final.Width), size.Height));
            x += size.Width + Spacing;
            lineHeight = Math.Max(lineHeight, size.Height);
        }
        return final;
    }
}
