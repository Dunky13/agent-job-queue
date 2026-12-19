using Microsoft.UI.Xaml.Automation;
using Microsoft.UI.Xaml.Automation.Peers;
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

internal sealed class JobRowPeer(JobRowView owner) : FrameworkElementAutomationPeer(owner)
{
    protected override AutomationControlType GetAutomationControlTypeCore() => AutomationControlType.ListItem;

    protected override string GetClassNameCore() => nameof(JobRowView);

    protected override int GetPositionInSetCore() => AutomationProperties.GetPositionInSet(Owner);

    protected override int GetSizeOfSetCore() => AutomationProperties.GetSizeOfSet(Owner);
}
