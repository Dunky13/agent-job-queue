using System.Globalization;
using AgentQueue.Core.Contract;
using AgentQueue.Core.Shell;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Automation.Provider;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Controls.Primitives;

namespace AgentQueue.Pages;

/// <summary>
/// One learned group's row, created once and then updated in place as Go's answers arrive: its text and tags change, the elements do not, which keeps the keyboard
/// focus and Narrator's place in the list. A click, or Enter or Space on the row, opens the group beside the list; the row is one tab stop. The name, the confidence word
/// and its tone, the tags and the line are Go's numbers worded as the Mac words them.
/// </summary>
internal sealed class LearningRowView : UserControl
{
    private readonly Action<string> open;
    private readonly Border card;
    private readonly TextBlock title = Ui.Text("", "BodyStrongTextBlockStyle"), confidence = new(), line = Ui.Secondary("");
    private readonly FlowPanel tags = new() { Spacing = Ui.Space(1) };
    private string key = "";

    public LearningRowView(Action<string> open)
    {
        this.open = open;
        Profile = null!;
        // One line, as the Mac's row (lineLimit 1), so a narrow row shortens the name and never hides it.
        title.TextWrapping = TextWrapping.NoWrap;
        title.MaxLines = 1;
        title.TextTrimming = TextTrimming.CharacterEllipsis;
        confidence.TextWrapping = TextWrapping.NoWrap;
        var first = new Grid { ColumnSpacing = Ui.Space(2) };
        first.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        first.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        first.Children.Add(title);
        Grid.SetColumn(confidence, 1);
        first.Children.Add(confidence);
        line.TextWrapping = TextWrapping.WrapWholeWords;
        var text = Ui.Column(Ui.Space(1));
        text.Children.Add(first);
        text.Children.Add(tags);
        text.Children.Add(line);
        Content = card = new Border { Child = text, Padding = new Thickness(Ui.Space(3)), CornerRadius = Ui.Radius("M"), Style = Ui.Style("AqRowCardStyle") };
        IsTabStop = true;
        UseSystemFocusVisuals = true;
        HorizontalContentAlignment = HorizontalAlignment.Stretch;
        Tapped += (_, args) => OnTapped(args.OriginalSource as DependencyObject);
        KeyDown += (_, args) => args.Handled = OnKey(args.Key, args.OriginalSource);
        ToolTipService.SetToolTip(this, LearningWords.ShowGroup);
        AutomationProperties.SetHelpText(this, LearningWords.ShowGroup);
    }

    public LearningProfile Profile { get; private set; }

    public bool IsSelected { get; private set; }

    /// <summary>The words of the row's name for a screen reader, which the proof reads.</summary>
    public string AccessibleName => AutomationProperties.GetName(this);

    /// <summary>The confidence word as the row draws it, in Go's own words.</summary>
    public string ConfidenceText => confidence.Text;

    public string TitleText => title.Text;

    public string LineText => line.Text;

    public IReadOnlyList<string> TagTexts => tags.Children.OfType<Border>().Select(b => ((TextBlock)b.Child).Text).ToList();

    /// <summary>Draws a group; the elements are rebuilt only when what they say changed.</summary>
    public void Update(LearningProfile profile, CultureInfo culture, TimeZoneInfo zone)
    {
        Profile = profile;
        var name = LearningWords.RowName(profile, culture, zone);
        var next = name + "\u001f" + profile.ConfidenceTone;
        if (next == key) return;
        key = next;
        title.Text = profile.Label;
        confidence.Text = profile.ConfidenceText;
        confidence.Style = Ui.ToneCaptionStyle(profile.ConfidenceTone);
        line.Text = LearningWords.GroupLine(profile, culture, zone);
        tags.Children.Clear();
        foreach (var tag in LearningWords.Tags(profile)) tags.Children.Add(Ui.Chip(tag));
        // A significant parameter is accented and also read as one, so the color is never the only thing that says it.
        foreach (var feature in profile.SignificantFeatures)
        {
            var chip = Ui.Chip(feature, accent: true);
            ToolTipService.SetToolTip(chip, LearningWords.SignificantTagHelp);
            AutomationProperties.SetName(chip, Words.Fill(LearningWords.SignificantParameter, feature));
            tags.Children.Add(chip);
        }
        tags.Visibility = tags.Children.Count > 0 ? Visibility.Visible : Visibility.Collapsed;
        AutomationProperties.SetName(this, name);
    }

    public void SetPosition(int index, int count)
    {
        AutomationProperties.SetPositionInSet(this, index);
        AutomationProperties.SetSizeOfSet(this, count);
    }

    /// <summary>Marks the row whose group is open: an accent outline, and the state in its accessible description.</summary>
    public void SetSelected(bool selected)
    {
        var changed = IsSelected != selected;
        IsSelected = selected;
        card.Style = Ui.Style(selected ? "AqRowCardSelectedStyle" : "AqRowCardStyle");
        AutomationProperties.SetFullDescription(this, selected ? "Showing details" : "");
        if (changed) FrameworkElementAutomationPeer.FromElement(this)?.RaisePropertyChangedEvent(SelectionItemPatternIdentifiers.IsSelectedProperty, !selected, selected);
    }

    /// <summary>Opens the group: a click on the row, Enter or Space on it, or UI Automation's Invoke.</summary>
    public void Activate() => open(Profile.Id);

    internal void OnTapped(DependencyObject? source)
    {
        if (!InsideButton(source)) Activate();
    }

    /// <summary>Enter and Space on the row itself open the group; on a button inside it they are the button's. True when handled.</summary>
    internal bool OnKey(Windows.System.VirtualKey key, object? source)
    {
        if (key is not (Windows.System.VirtualKey.Enter or Windows.System.VirtualKey.Space) || !ReferenceEquals(source, this)) return false;
        Activate();
        return true;
    }

    private static bool InsideButton(DependencyObject? element)
    {
        for (; element is not null; element = Microsoft.UI.Xaml.Media.VisualTreeHelper.GetParent(element))
        {
            if (element is ButtonBase) return true;
        }
        return false;
    }

    protected override AutomationPeer OnCreateAutomationPeer() => new LearningRowPeer(this);
}

// A row opens the group, so it is invokable, and the row whose group is open is the selected item of its list.
internal sealed class LearningRowPeer(LearningRowView owner) : FrameworkElementAutomationPeer(owner), IInvokeProvider, ISelectionItemProvider
{
    protected override AutomationControlType GetAutomationControlTypeCore() => AutomationControlType.ListItem;

    protected override object GetPatternCore(PatternInterface pattern) =>
        pattern is PatternInterface.Invoke or PatternInterface.SelectionItem ? this : base.GetPatternCore(pattern);

    public void Invoke()
    {
        if (!owner.IsEnabled) throw new ElementNotEnabledException();
        owner.Activate();
        RaiseAutomationEvent(AutomationEvents.InvokePatternOnInvoked);
    }

    public bool IsSelected => owner.IsSelected;

    // One list, and one group open or none.
    public IRawElementProviderSimple SelectionContainer => null!;

    public void AddToSelection() => Select();

    // A group is closed by Close, not by deselecting its row.
    public void RemoveFromSelection() => throw new InvalidOperationException("A row is deselected by closing the group.");

    public void Select()
    {
        if (!owner.IsEnabled) throw new ElementNotEnabledException();
        if (!owner.IsSelected) owner.Activate();
        RaiseAutomationEvent(AutomationEvents.SelectionItemPatternOnElementSelected);
    }

    protected override string GetClassNameCore() => nameof(LearningRowView);

    protected override int GetPositionInSetCore() => AutomationProperties.GetPositionInSet(Owner);

    protected override int GetSizeOfSetCore() => AutomationProperties.GetSizeOfSet(Owner);
}
