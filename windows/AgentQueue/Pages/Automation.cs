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

    public void Invoke() => owner.Activate();

    public bool IsSelected => owner.IsSelected;

    // The sections are separate lists and only one job's detail is open, so there is no container to name.
    public IRawElementProviderSimple SelectionContainer => null!;

    public void AddToSelection() => owner.Activate();

    public void RemoveFromSelection()
    {
        // Closing the detail is Done's; a selection pattern asks for the row to be deselected, which there is no other way to do.
    }

    public void Select() => owner.Activate();

    protected override string GetClassNameCore() => nameof(JobRowView);

    protected override int GetPositionInSetCore() => AutomationProperties.GetPositionInSet(Owner);

    protected override int GetSizeOfSetCore() => AutomationProperties.GetSizeOfSet(Owner);
}
