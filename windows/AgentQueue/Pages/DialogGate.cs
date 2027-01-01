using Microsoft.UI.Xaml.Controls;

namespace AgentQueue.Pages;

/// <summary>
/// One dialog at a time in the window. <see cref="ContentDialog.ShowAsync"/> throws when another dialog is open on the same root, which ends the app, and two presses can
/// arrive in the same dispatcher turn. A dialog asked for while another is open is not opened: it counts as declined (nothing is done, nothing is said, nothing throws).
/// Ask agent, the Queue's confirmations and Learning's questions all go through here.
/// </summary>
internal static class DialogGate
{
    /// <summary>Whether a dialog is open now.</summary>
    public static bool IsOpen { get; private set; }

    /// <summary>Shows the dialog, or answers <see cref="ContentDialogResult.None"/> at once when another one is open.</summary>
    public static async Task<ContentDialogResult> ShowAsync(ContentDialog dialog)
    {
        if (IsOpen) return ContentDialogResult.None;
        IsOpen = true;
        try
        {
            return await dialog.ShowAsync();
        }
        finally
        {
            IsOpen = false;
        }
    }
}
