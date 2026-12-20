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
