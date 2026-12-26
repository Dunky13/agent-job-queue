using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
using Microsoft.UI.Xaml.Automation.Provider;
using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Pages;

// A Panel has no automation peer of its own and a UserControl's is a generic one, so without these the sections and
// rows are anonymous groups to UI Automation. The section is a List named for it ("Waiting jobs") and each row a
// ListItem that reports its place in the set, which is what Narrator reads as "item x of y".

/// <summary>The stack of a section's rows.</summary>
internal sealed class JobListPanel : StackPanel
{
    protected override AutomationPeer OnCreateAutomationPeer() => new JobListPeer(this);
}

internal sealed class JobListPeer(JobListPanel owner) : FrameworkElementAutomationPeer(owner)
{
    protected override AutomationControlType GetAutomationControlTypeCore() => AutomationControlType.List;

    protected override string GetClassNameCore() => nameof(JobListPanel);
}

// A row opens the job's detail, so it is invokable, and the row whose detail is open is the selected item of its list.
internal sealed class JobRowPeer(JobRowView owner) : FrameworkElementAutomationPeer(owner), IInvokeProvider, ISelectionItemProvider
{
    protected override AutomationControlType GetAutomationControlTypeCore() => AutomationControlType.ListItem;

    protected override object GetPatternCore(PatternInterface pattern) =>
        pattern is PatternInterface.Invoke or PatternInterface.SelectionItem ? this : base.GetPatternCore(pattern);

    public void Invoke()
    {
        if (!owner.IsEnabled) throw new ElementNotEnabledException();
        owner.Activate(moveFocus: true);
        RaiseAutomationEvent(AutomationEvents.InvokePatternOnInvoked);
    }

    public bool IsSelected => owner.IsSelected;

    // The sections are separate lists and only one job's detail is open, so there is no container to name.
    public IRawElementProviderSimple SelectionContainer => null!;

    // Selecting a row shows its detail without taking the keyboard from the screen reader's cursor.
    public void AddToSelection() => Select();

    // One detail is open or none: a row cannot be deselected on its own (Done closes the detail), and a pattern asks for that.
    public void RemoveFromSelection() => throw new InvalidOperationException("A row is deselected by closing the detail.");

    public void Select()
    {
        if (!owner.IsEnabled) throw new ElementNotEnabledException();
        if (owner.IsSelected) return;
        owner.Activate(moveFocus: false);
        RaiseAutomationEvent(AutomationEvents.SelectionItemPatternOnElementSelected);
    }

    protected override string GetClassNameCore() => nameof(JobRowView);

    protected override int GetPositionInSetCore() => AutomationProperties.GetPositionInSet(Owner);

    protected override int GetSizeOfSetCore() => AutomationProperties.GetSizeOfSet(Owner);
}

// The System page's sections and rows (a hog's name, chip and numbers are one row to a screen reader, as the Mac combines them),
// and the Queue page's meters as one named group, so the bars and words inside are not read twice.

/// <summary>A stack of rows that UI Automation sees as a List with the name it was given.</summary>
internal sealed class AccessibleList : StackPanel
{
    protected override AutomationPeer OnCreateAutomationPeer() => new AccessibleListPeer(this);
}

internal sealed class AccessibleListPeer(AccessibleList owner) : FrameworkElementAutomationPeer(owner)
{
    protected override AutomationControlType GetAutomationControlTypeCore() => AutomationControlType.List;

    protected override string GetClassNameCore() => nameof(AccessibleList);
}

/// <summary>A row that UI Automation sees as a ListItem, named for everything it shows, with its place in the set.</summary>
internal sealed class AccessibleItem : Grid
{
    protected override AutomationPeer OnCreateAutomationPeer() => new AccessibleItemPeer(this);
}

internal sealed class AccessibleItemPeer(AccessibleItem owner) : FrameworkElementAutomationPeer(owner)
{
    protected override AutomationControlType GetAutomationControlTypeCore() => AutomationControlType.ListItem;

    protected override string GetClassNameCore() => nameof(AccessibleItem);

    protected override int GetPositionInSetCore() => AutomationProperties.GetPositionInSet(Owner);

    protected override int GetSizeOfSetCore() => AutomationProperties.GetSizeOfSet(Owner);
}

/// <summary>A panel that UI Automation sees as one Group with the name it was given; what it holds is hidden from the control view.</summary>
internal class AccessibleGroup : StackPanel
{
    protected override AutomationPeer OnCreateAutomationPeer() => new AccessibleGroupPeer(this);
}

internal sealed class AccessibleGroupPeer(AccessibleGroup owner) : FrameworkElementAutomationPeer(owner)
{
    protected override AutomationControlType GetAutomationControlTypeCore() => AutomationControlType.Group;

    protected override string GetClassNameCore() => nameof(AccessibleGroup);
}
