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
internal sealed class LearningRowView : UserControl, IDetailRow
{
    private readonly LearningRowCommands commands;
    private readonly Button pick = LearningPage.IconButton("\uE710", LearningWords.AddToMerge);
    private readonly MenuFlyoutItem menuShow = new() { Text = LearningWords.ShowGroupItem }, menuPick = new() { Text = LearningWords.AddItem }, menuMerge = new() { Text = LearningWords.MergeIntoItem };
    private readonly Border card;
    private readonly TextBlock title = Ui.Text("", "BodyStrongTextBlockStyle"), confidence = new(), line = Ui.Secondary("");
    private readonly FlowPanel tags = new() { Spacing = Ui.Space(1) };
    private readonly FontIcon chevron = RowCard.Chevron();
    private string key = "";
    private bool pointerOver;

    public LearningRowView(LearningRowCommands commands)
    {
        this.commands = commands;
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
        // The Mac's trailing button adds the group to the merge selection; it is the row's one other stop.
        var grid = new Grid { ColumnSpacing = Ui.Space(2) };
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        grid.Children.Add(text);
        pick.VerticalAlignment = VerticalAlignment.Top;
        pick.Click += (_, _) => commands.Toggle(Profile);
        Grid.SetColumn(pick, 1);
        grid.Children.Add(pick);
        grid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        Grid.SetColumn(chevron, 2);
        grid.Children.Add(chevron);
        RowCard.Watch(this, PointerOver);
        Content = card = new Border { Child = grid, Padding = new Thickness(Ui.Space(3)), CornerRadius = Ui.Radius("M"), Style = Ui.Style("AqRowCardStyle") };
        // The Mac's context menu (a right click, Shift+F10 or the Menu key): show the group, add it to the selection, merge the selection into it.
        var menu = new MenuFlyout();
        menuShow.Click += (_, _) => Activate();
        menuPick.Click += (_, _) => commands.Toggle(Profile);
        menuMerge.Click += (_, _) => commands.MergeInto(Profile);
        menu.Items.Add(menuShow);
        menu.Items.Add(menuPick);
        menu.Items.Add(menuMerge);
        menu.Opening += (_, _) => menuMerge.Visibility = commands.OthersSelected(Profile) ? Visibility.Visible : Visibility.Collapsed;
        ContextFlyout = menu;
        IsTabStop = true;
        UseSystemFocusVisuals = true;
        HorizontalContentAlignment = HorizontalAlignment.Stretch;
        Tapped += (_, args) => OnTapped(args.OriginalSource as DependencyObject, Microsoft.UI.Input.InputKeyboardSource.GetKeyStateForCurrentThread(Windows.System.VirtualKey.Control).HasFlag(Windows.UI.Core.CoreVirtualKeyStates.Down));
        KeyDown += (_, args) => args.Handled = OnKey(args.Key, args.OriginalSource);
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
        // The name is cut to one line, so the whole of it is in the tip, before what a click does.
        ToolTipService.SetToolTip(this, $"{profile.Label}\n{LearningWords.ShowGroup}");
        confidence.Text = profile.ConfidenceText;
        confidence.Style = Ui.ToneCaptionStyle(profile.ConfidenceTone);
        line.Text = LearningWords.GroupLine(profile, culture, zone);
        tags.Children.Clear();
        foreach (var tag in LearningWords.Tags(profile)) tags.Children.Add(Chip(tag, accent: false, help: null));
        // A significant parameter is accented and also read as one, so the color is never the only thing that says it.
        foreach (var feature in profile.SignificantFeatures)
        {
            var chip = Chip(feature, accent: true, help: LearningWords.SignificantTagHelp);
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
        card.Style = RowCard.Style(selected, pointerOver);
        AutomationProperties.SetFullDescription(this, selected ? "Showing details" : "");
        if (changed) FrameworkElementAutomationPeer.FromElement(this)?.RaisePropertyChangedEvent(SelectionItemPatternIdentifiers.IsSelectedProperty, !selected, selected);
    }

    /// <summary>Opens the group: a click on the row, Enter or Space on it, or UI Automation's Invoke.</summary>
    public void Activate(bool moveFocus = true) => commands.Open(Profile.Id, moveFocus);

    public Button PickButton => pick;

    internal void PointerOver(bool over)
    {
        pointerOver = over;
        card.Style = RowCard.Style(IsSelected, over);
    }

#if TEST_HOOKS
    internal Border Card => card;

    internal bool ShowsChevron => chevron.Visibility == Visibility.Visible && chevron.ActualWidth > 0;
#endif

    /// <summary>Whether the group is in the merge selection: the button says what it will do, and what it is for.</summary>
    public bool IsPicked { get; private set; }

    public void SetPicked(bool picked)
    {
        IsPicked = picked;
        var label = picked ? LearningWords.RemoveFromMerge : LearningWords.AddToMerge;
        ((FontIcon)pick.Content).Glyph = picked ? "\uE73E" : "\uE710";
        AutomationProperties.SetName(pick, $"{label}: {Profile.Label}");
        ToolTipService.SetToolTip(pick, label);
        menuPick.Text = picked ? LearningWords.RemoveItem : LearningWords.AddItem;
    }

    /// <summary>Whether a group can be added to or taken out of the selection now, from the session's gates.</summary>
    public void SetCanPick(bool can) => pick.IsEnabled = menuPick.IsEnabled = menuMerge.IsEnabled = can;

    internal IReadOnlyList<MenuFlyoutItem> MenuItems => ((MenuFlyout)ContextFlyout).Items.OfType<MenuFlyoutItem>().ToList();

    /// <summary>A click opens the group; a Ctrl+click picks it for a merge, or puts it back (the Mac's Command-click).</summary>
    internal void OnTapped(DependencyObject? source, bool control = false)
    {
        if (InsideButton(source)) return;
        if (control) commands.Pick(Profile);
        else Activate();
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

    protected override AutomationPeer OnCreateAutomationPeer() => new RowPeer<LearningRowView>(this);

    /// <summary>A tag as a chip. A chip is cut to one line, so its whole text is its tip, with what it means after it.</summary>
    internal static Border Chip(string text, bool accent, string? help)
    {
        var chip = Ui.Chip(text, accent);
        ToolTipService.SetToolTip(chip, help is null ? text : $"{text}\n{help}");
        return chip;
    }
}

/// <summary>What a row asks the page for: to open its group, to add it to or take it out of the merge selection (by its button or menu, or by a Ctrl+click), and to merge the selection into it.</summary>
internal sealed record LearningRowCommands(Action<string, bool> Open, Action<LearningProfile> Toggle, Action<LearningProfile> Pick, Action<LearningProfile> MergeInto, Func<LearningProfile, bool> OthersSelected);
