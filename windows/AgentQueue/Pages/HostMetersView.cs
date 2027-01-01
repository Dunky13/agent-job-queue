using System.Globalization;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Pages;

/// <summary>
/// Memory and CPU use of this computer on the Queue page, with the pressure as the memory's color and, while it is not normal, a word, and the
/// app using the most while the computer is short (the Mac's <c>HostMeters</c>). Every number is spelled by <see cref="SystemWords"/> from Go's
/// measurements and the word and tone of the pressure are Go's. To UI Automation it is one group named with the same summary the Mac reads.
/// </summary>
internal sealed class HostMetersView : AccessibleGroup
{
    private const double BarWidth = 96;
    private readonly CapacityMeterView memoryBar = new(6) { Width = BarWidth }, cpuBar = new(6) { Width = BarWidth };
    // The separator before the pressure word belongs to the text before it ("1.2 GiB free ·"), so when the line wraps it ends the line, and never starts the next.
    private readonly TextBlock memoryFree = Ui.Secondary(""), memorySeparator = Ui.Secondary(""), memoryPressure = Ui.Secondary(""), cpuLoad = Ui.Secondary(""), topApp = Ui.Secondary("");
    private readonly TextBlock memoryLabel = Ui.Secondary(SystemWords.Memory), cpuLabel = Ui.Secondary(SystemWords.Cpu);
    private Tone? pressureTone;
    private bool pressureToneShown;

    public HostMetersView()
    {
        Spacing = Ui.Space(1);
        // The two meters share a line where they fit and wrap under each other where they do not, so nothing is cut off.
        var line = new FlowPanel { Spacing = Ui.Space(3) };
        var free = new StackPanel { Orientation = Orientation.Horizontal };
        free.Children.Add(memoryFree);
        free.Children.Add(memorySeparator);
        line.Children.Add(Group(memoryLabel, memoryBar, free, memoryPressure));
        line.Children.Add(Group(cpuLabel, cpuBar, cpuLoad));
        Children.Add(line);
        Children.Add(topApp);
        foreach (var text in new[] { memoryLabel, cpuLabel, memoryFree, memorySeparator, memoryPressure, cpuLoad, topApp }) AutomationProperties.SetAccessibilityView(text, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Raw);
        AutomationProperties.SetAccessibilityView(memoryBar, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Raw);
        AutomationProperties.SetAccessibilityView(cpuBar, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Raw);
        Visibility = Visibility.Collapsed;
    }

    private static StackPanel Group(params UIElement[] parts)
    {
        var group = Ui.Row(Ui.Space(2));
        foreach (var part in parts) group.Children.Add(part);
        return group;
    }

    /// <summary>The meters' text, for the launch check: what each shows.</summary>
    public (string Memory, string Pressure, string Cpu, string TopApp, string Name) Shown => (memoryFree.Text, memorySeparator.Text.Length > 0 ? memorySeparator.Text + " " + memoryPressure.Text : "", cpuLoad.Text, topApp.Text, AutomationProperties.GetName(this));

    /// <summary>The fill of the memory and CPU bars, as shares of the bar.</summary>
    public (double Memory, double Cpu) Fills => (memoryBar.Used, cpuBar.Used);

    /// <summary>Draws the host's measurements (the last ones received, as the Mac does after a failed read); with none the meters are not shown.</summary>
    public void Show(Scheduler? scheduler, CultureInfo culture)
    {
        if (scheduler?.Host is not { } host)
        {
            Visibility = Visibility.Collapsed;
            return;
        }
        Visibility = Visibility.Visible;
        var pressure = scheduler.Pressure;
        // The memory bar is in the pressure's tone; with no pressure from Go it is neutral and says so.
        var tone = pressure?.Tone ?? Tone.Neutral;
        memoryBar.Show(SystemMeters.MemoryUsed(host), 0, null, tone, SystemWords.Memory);
        cpuBar.Show(SystemMeters.CpuBusy(host), 0, null, null, SystemWords.Cpu);
        memoryFree.Text = Words.Fill(SystemWords.HostFree, Words.Gibibytes(host.AvailableMemoryBytes, culture));
        // Normal pressure needs no word; anything else, or none from Go, is named in the tone's color.
        var word = pressure is { Tone: Tone.Positive } ? null : pressure?.Word ?? SystemWords.HostUnknown;
        // The shared word is " · {}": what comes before the pressure word goes with the free memory, the word stays apart.
        var pressureWords = word is null ? "" : Words.Fill(SystemWords.HostPressure, word.ToLowerInvariant());
        var cut = SystemWords.HostPressure.IndexOf("{}", StringComparison.Ordinal);
        memorySeparator.Text = word is null ? "" : pressureWords[..cut].TrimEnd();
        memoryPressure.Text = word is null ? "" : pressureWords[cut..];
        memoryPressure.Visibility = word is null ? Visibility.Collapsed : Visibility.Visible;
        if (!pressureToneShown || pressureTone != tone)
        {
            memoryPressure.Style = Ui.ToneStyle(tone);
            (pressureTone, pressureToneShown) = (tone, true);
        }
        cpuLoad.Text = Words.CpuLoad(host.CpuBusyCores, host.CpuCores, culture);
        var hog = scheduler.Hogs?.FirstOrDefault();
        topApp.Text = hog is null ? "" : SystemWords.TopAppText(hog, culture);
        topApp.Visibility = hog is null ? Visibility.Collapsed : Visibility.Visible;
        // The Mac reads the pressure, the free memory and the load, the app using the most, and the controller's own word on this moment.
        var name = string.Join(". ", new[] { SystemWords.HostText(host, pressure?.Word, culture), hog is null ? null : SystemWords.TopAppText(hog, culture), scheduler.Reason }
            .Where(part => !string.IsNullOrEmpty(part)));
        AutomationProperties.SetName(this, name);
    }
}
