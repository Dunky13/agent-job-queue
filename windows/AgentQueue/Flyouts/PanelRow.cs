using System.Globalization;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using AgentQueue.Pages;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Flyouts;

/// <summary>
/// One running job in the quick panel: its state glyph, name, the line that matters for it (elapsed time and memory against the estimate) and its labels, which
/// is what the Mac's panel row (<c>JobRowContent</c>) says. It has no buttons: a click opens the job in the window. Created once and updated in place as statuses
/// arrive, so the keyboard keeps its row; the words and the tone are Go's.
/// </summary>
internal sealed class PanelRow : ListViewItem
{
    private readonly TextBlock glyph = new() { FontFamily = Ui.Symbols, VerticalAlignment = VerticalAlignment.Top };
    private readonly TextBlock title = Ui.Text("", "BodyStrongTextBlockStyle");
    private readonly FlowPanel detail = new() { Spacing = Ui.Space(1) };
    private readonly FlowPanel tags = new() { Spacing = Ui.Space(1) };
    private string detailKey = "", tagsKey = "", glyphKey = "";
    private TextBlock? elapsedBlock;
    private Tone elapsedTone;

    public PanelRow()
    {
        var grid = new Grid { ColumnSpacing = Ui.Space(3) };
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(Ui.Space(5)) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        // The state's glyph repeats what the status word says, so a screen reader skips it.
        AutomationProperties.SetAccessibilityView(glyph, Microsoft.UI.Xaml.Automation.Peers.AccessibilityView.Raw);
        grid.Children.Add(glyph);
        // One line, as the Mac's row (lineLimit 1): a narrow panel shortens the title and never hides it.
        title.TextWrapping = TextWrapping.NoWrap;
        title.MaxLines = 1;
        title.TextTrimming = TextTrimming.CharacterEllipsis;
        var text = Ui.Column(Ui.Space(1));
        text.Children.Add(title);
        text.Children.Add(detail);
        text.Children.Add(tags);
        Grid.SetColumn(text, 1);
        grid.Children.Add(text);
        Content = grid;
        HorizontalContentAlignment = HorizontalAlignment.Stretch;
        // A list item has no vertical padding of its own: without it the focus ring cuts through the labels' last line.
        Padding = new Thickness(Ui.Space(3), Ui.Space(2), Ui.Space(3), Ui.Space(2));
        MinHeight = 0;
    }

    public Job? Job { get; private set; }

    /// <summary>The row's detail line as text, which the launch check compares across an update.</summary>
    public string DetailText => string.Concat(detail.Children.OfType<TextBlock>().Select(b => b.Text + " "));

    public string TitleText => title.Text;

    public void Update(Job job)
    {
        Job = job;
        Tag = job.Id;
        // ItemClick reports a row that is its own list item by its content, so the job is named on that too.
        if (Content is FrameworkElement body) body.Tag = job.Id;
        title.Text = job.Title;
        var key = $"{job.Icon}/{job.Tone}";
        if (key != glyphKey)
        {
            glyph.Text = JobRowView.Glyph(job.Icon);
            glyph.Style = Ui.ToneStyle(job.Tone);
            glyphKey = key;
        }
        var line = string.Join("\u001f", Parts(job).Select(p => (p.Elapsed ? "elapsed" : p.Text) + "|" + p.Tone));
        if (line != detailKey)
        {
            detail.Children.Clear();
            elapsedBlock = null;
            foreach (var part in Parts(job))
            {
                var block = part.Tone is null ? Ui.Secondary(part.Text) : Ui.Text(part.Text, tone: Ui.ToneStyle(part.Tone.Value));
                block.TextWrapping = TextWrapping.NoWrap;
                block.MaxLines = 1;
                block.TextTrimming = TextTrimming.CharacterEllipsis;
                if (part.Elapsed) (elapsedBlock, elapsedTone) = (block, part.Tone ?? Tone.Neutral);
                detail.Children.Add(block);
            }
            detailKey = line;
        }
        Tick();
        var tagKey = string.Join("\n", job.Tags.Select(t => (t.Accent ? "+" : "-") + t.Text));
        if (tagKey != tagsKey)
        {
            tags.Children.Clear();
            foreach (var tag in job.Tags) tags.Children.Add(Ui.Chip(tag.Text, tag.Accent));
            tags.Visibility = job.Tags.Count > 0 ? Visibility.Visible : Visibility.Collapsed;
            tagsKey = tagKey;
        }
        // The row is one item to a screen reader: the job, its state and its labels, and where a click goes. The ticking time is not in the name.
        AutomationProperties.SetName(this, JobLine.AccessibleName(job, Clock.Now(), CultureInfo.CurrentCulture));
        var help = PanelWords.OpenJob(job.Id);
        AutomationProperties.SetHelpText(this, help);
        ToolTipService.SetToolTip(this, help);
    }

    /// <summary>Advances a running job's elapsed time, which the panel does every second while it is open (the Mac's row ticks the same way).</summary>
    public void Tick()
    {
        if (elapsedBlock is null || Job is null) return;
        var part = Parts(Job).FirstOrDefault(p => p.Elapsed);
        if (part.Text is null) return;
        elapsedBlock.Text = part.Text;
        var tone = part.Tone ?? Tone.Neutral;
        if (tone != elapsedTone)
        {
            elapsedBlock.Style = Ui.Style(part.Tone is null ? "AqToneNeutralCaptionText" : $"AqTone{tone}Text");
            elapsedTone = tone;
        }
    }

    private static List<LinePart> Parts(Job job) => JobLine.Parts(job, Clock.Now(), CultureInfo.CurrentCulture);
}
